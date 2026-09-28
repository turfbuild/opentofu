// Copyright (c) The Turf Authors
// SPDX-License-Identifier: MPL-2.0

package configs

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opentofu/opentofu/x/internal/ocitest"
)

func TestMain(m *testing.M) {
	cleanup, err := ocitest.TrustTestServers()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	cleanup()
	os.Exit(code)
}

// ociCLIConfig writes body as the one CLI configuration file the process
// reads, after a block that turns ambient OCI credentials off, so neither the
// developer's Docker credentials nor their CLI configuration take part.
func ociCLIConfig(t *testing.T, body string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "turf.tfrc")
	src := "oci_default_credentials {\n  discover_ambient_credentials = false\n}\n" + body
	if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TF_CLI_CONFIG_FILE", file)
	t.Setenv("TF_PLUGIN_CACHE_DIR", "")
	t.Setenv("TF_PLUGIN_CACHE_MAY_BREAK_DEPENDENCY_LOCK_FILE", "")
}

// ociCredentials is an oci_credentials block for one repository.
func ociCredentials(ref string, repo ocitest.Repository) string {
	return fmt.Sprintf("oci_credentials %q {\n  username = %q\n  password = %q\n}\n", ref, repo.Username, repo.Password)
}

// installRoot writes files as a root module and installs its modules through
// the facade, as a host does. It returns the modules directory.
func installRoot(t *testing.T, files map[string]string) (string, error) {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	modulesDir := filepath.Join(t.TempDir(), "modules")
	inst, err := NewInstallerFS(t.Context(), modulesDir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return modulesDir, inst.InstallModules(t.Context(), root, RootModuleCall(root, "default", nil))
}

// installedFile reads a file of the module installed under key.
func installedFile(t *testing.T, modulesDir, key, name string) string {
	t.Helper()
	manifest, err := ReadModuleManifest(modulesDir)
	if err != nil {
		t.Fatal(err)
	}
	rec, ok := manifest[key]
	if !ok {
		t.Fatalf("module %q is not in the manifest", key)
	}
	content, err := os.ReadFile(filepath.Join(rec.Dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func ociModule(t *testing.T, name string) (dir, digest string) {
	return ocitest.ModuleLayout(t, "v1", map[string]string{
		"main.tf": fmt.Sprintf("output \"name\" {\n  value = %q\n}\n", name),
	})
}

// TestInstallModulesFromOCIRegistry installs oci: module packages through a
// registry that hands each repository's token only to that repository's
// credentials, as the CLI configuration's oci_credentials blocks give them.
func TestInstallModulesFromOCIRegistry(t *testing.T) {
	dirA, digestA := ociModule(t, "a")
	dirB, _ := ociModule(t, "b")
	dirC, _ := ociModule(t, "c")
	repos := map[string]ocitest.Repository{
		"a": {Layout: dirA, Username: "user-a", Password: "secret-a"},
		"b": {Layout: dirB, Username: "user-b", Password: "secret-b"},
		"c": {Layout: dirC, Username: "user-c", Password: "secret-c"},
	}
	reg := ocitest.NewRegistry(t, repos)
	ociCLIConfig(t, ociCredentials(reg.Ref("a"), repos["a"])+ociCredentials(reg.Ref("b"), repos["b"]))

	t.Run("per-repository credentials", func(t *testing.T) {
		modulesDir, err := installRoot(t, map[string]string{"main.tf": fmt.Sprintf(`
module "a" {
  source = "oci://%s?digest=%s"
}

module "b" {
  source = "oci://%s?tag=v1"
}
`, reg.Ref("a"), digestA, reg.Ref("b"))})
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"a", "b"} {
			if got := installedFile(t, modulesDir, key, "main.tf"); !strings.Contains(got, fmt.Sprintf("%q", key)) {
				t.Errorf("module %s installed\n%s\nwant repository %s's package", key, got, key)
			}
		}
		if n := reg.Pings(); n != 0 {
			t.Errorf("GET /v2/ requested %d times, want never", n)
		}
		got := map[string]bool{}
		for _, scopes := range reg.TokenScopes() {
			if len(scopes) != 1 {
				t.Errorf("token requested for scopes %q, want exactly one repository's", scopes)
				continue
			}
			got[scopes[0]] = true
		}
		want := map[string]bool{
			"repository:" + reg.NS + "/a:pull": true,
			"repository:" + reg.NS + "/b:pull": true,
		}
		if !maps.Equal(got, want) {
			t.Errorf("tokens requested for %v, want %v", got, want)
		}
	})

	t.Run("no credentials for the repository", func(t *testing.T) {
		_, err := installRoot(t, map[string]string{"main.tf": fmt.Sprintf(`
module "c" {
  source = "oci://%s?tag=v1"
}
`, reg.Ref("c"))})
		if err == nil {
			t.Fatal("installed with no credentials for the repository")
		}
		msg := err.Error()
		if strings.Contains(msg, "not available in this context") {
			t.Fatalf("OCI installation is not wired: %v", err)
		}
		if !strings.Contains(msg, "401") && !strings.Contains(strings.ToLower(msg), "unauthorized") {
			t.Errorf("error = %v, want the registry's refusal", err)
		}
	})
}

// TestInstallModulesOCIRefusesConfigurationInError: a CLI configuration in
// error, or a TF_CLI_CONFIG_FILE that cannot be opened, refuses an oci: fetch
// before any request, where tofu would carry on with what loaded. A local
// module installs regardless, since the configuration is read at the fetch.
func TestInstallModulesOCIRefusesConfigurationInError(t *testing.T) {
	dirA, _ := ociModule(t, "a")
	reg := ocitest.NewRegistry(t, map[string]ocitest.Repository{
		"a": {Layout: dirA, Username: "user-a", Password: "secret-a"},
	})

	for _, tc := range []struct {
		name  string
		setup func(t *testing.T)
		want  string
	}{
		{
			name: "two oci_default_credentials blocks",
			setup: func(t *testing.T) {
				ociCLIConfig(t, "oci_default_credentials {\n  discover_ambient_credentials = false\n}\n")
			},
			want: "the CLI configuration is in error",
		},
		{
			name: "TF_CLI_CONFIG_FILE names a missing file",
			setup: func(t *testing.T) {
				t.Setenv("TF_CLI_CONFIG_FILE", filepath.Join(t.TempDir(), "missing.tfrc"))
				t.Setenv("TF_PLUGIN_CACHE_DIR", "")
				t.Setenv("TF_PLUGIN_CACHE_MAY_BREAK_DEPENDENCY_LOCK_FILE", "")
			},
			want: "cannot be opened",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.setup(t)

			_, err := installRoot(t, map[string]string{"main.tf": fmt.Sprintf(`
module "a" {
  source = "oci://%s?tag=v1"
}
`, reg.Ref("a"))})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want %q", err, tc.want)
			}

			modulesDir, err := installRoot(t, map[string]string{
				"main.tf":       "module \"child\" {\n  source = \"./child\"\n}\n",
				"child/main.tf": "output \"name\" {\n  value = \"child\"\n}\n",
			})
			if err != nil {
				t.Fatalf("a local module did not install: %v", err)
			}
			if got := installedFile(t, modulesDir, "child", "main.tf"); !strings.Contains(got, `"child"`) {
				t.Errorf("child installed\n%s", got)
			}

			if n := reg.Requests(); n != 0 {
				t.Errorf("the registry received %d requests, want none", n)
			}
		})
	}
}
