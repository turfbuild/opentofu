// Copyright (c) The Turf Authors
// SPDX-License-Identifier: MPL-2.0

package configs

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/opentofu/opentofu/x/ocitest"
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

// noAmbientOCICredentials is a CLI configuration block that turns ambient OCI
// credentials off.
const noAmbientOCICredentials = "oci_default_credentials {\n  discover_ambient_credentials = false\n}\n"

// ociCLIConfig writes body as the one CLI configuration file the process
// reads, after a block that turns ambient OCI credentials off, so neither the
// developer's Docker credentials nor their CLI configuration take part. It
// returns the file.
func ociCLIConfig(t *testing.T, body string) string {
	t.Helper()
	return cliConfig(t, noAmbientOCICredentials+body)
}

// cliConfig writes src as the one CLI configuration file the process reads,
// and returns the file.
func cliConfig(t *testing.T, src string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "turf.tfrc")
	writeFile(t, file, src)
	t.Setenv("TF_CLI_CONFIG_FILE", file)
	t.Setenv("TF_PLUGIN_CACHE_DIR", "")
	t.Setenv("TF_PLUGIN_CACHE_MAY_BREAK_DEPENDENCY_LOCK_FILE", "")
	return file
}

// writeFile writes content to file, replacing what it held.
func writeFile(t *testing.T, file, content string) {
	t.Helper()
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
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

// ociRoot is a root module calling the package ref's tag v1 as module key.
func ociRoot(key, ref string) map[string]string {
	return map[string]string{"main.tf": fmt.Sprintf("module %q {\n  source = \"oci://%s?tag=v1\"\n}\n", key, ref)}
}

// tokenUsernames lists the Basic username of each token request in reqs.
func tokenUsernames(reqs []ocitest.TokenRequest) []string {
	ret := make([]string, len(reqs))
	for i, req := range reqs {
		ret[i] = req.Username
	}
	return ret
}

// wantUnauthorized fails the test unless err is the registry's refusal.
func wantUnauthorized(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("installed, want the registry's refusal")
	}
	msg := err.Error()
	if !strings.Contains(msg, "401") && !strings.Contains(strings.ToLower(msg), "unauthorized") {
		t.Fatalf("error = %v, want the registry's refusal", err)
	}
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
		for _, key := range []string{"a", "b"} {
			if got, want := tokenUsernames(reg.TokenRequestsFor(key)), []string{repos[key].Username}; !slices.Equal(got, want) {
				t.Errorf("token requests for %s carried usernames %q, want %q", key, got, want)
			}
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
		reqs := reg.TokenRequestsFor("c")
		if len(reqs) == 0 {
			t.Error("no token requested for c")
		}
		for _, req := range reqs {
			if req.Username != "" {
				t.Errorf("a token request for c carried the username %q, want none", req.Username)
			}
		}
	})
}

// TestInstallModulesOCICredentialsAddedLater: credentials written into the
// CLI configuration after an anonymous fetch failed reach the repository at
// the next fetch, in the same process.
func TestInstallModulesOCICredentialsAddedLater(t *testing.T) {
	dir, _ := ociModule(t, "late")
	repo := ocitest.Repository{Layout: dir, Username: "user-late", Password: "secret-late"}
	reg := ocitest.NewRegistry(t, map[string]ocitest.Repository{"late": repo})
	file := ociCLIConfig(t, "")

	_, err := installRoot(t, ociRoot("late", reg.Ref("late")))
	wantUnauthorized(t, err)

	writeFile(t, file, noAmbientOCICredentials+ociCredentials(reg.Ref("late"), repo))
	modulesDir, err := installRoot(t, ociRoot("late", reg.Ref("late")))
	if err != nil {
		t.Fatalf("after adding oci_credentials: %v", err)
	}
	if got := installedFile(t, modulesDir, "late", "main.tf"); !strings.Contains(got, `"late"`) {
		t.Errorf("late installed\n%s", got)
	}
	if got, want := tokenUsernames(reg.TokenRequestsFor("late")), []string{"", "user-late"}; !slices.Equal(got, want) {
		t.Errorf("token requests carried usernames %q, want %q", got, want)
	}
}

// TestInstallModulesOCIDockerConfigRotated: the registry rotates a
// repository's credentials, which come from a Docker-style config file the
// CLI configuration names. The file still holding the old ones, a fetch
// fails; rewritten with the new ones, the next fetch in the same process
// succeeds with them.
func TestInstallModulesOCIDockerConfigRotated(t *testing.T) {
	dir, _ := ociModule(t, "rotated")
	reg := ocitest.NewRegistry(t, map[string]ocitest.Repository{
		"rotated": {Layout: dir, Username: "user-old", Password: "secret-old"},
	})
	dockerConfig := filepath.Join(t.TempDir(), "config.json")
	writeFile(t, dockerConfig, dockerAuths(t, reg.Ref("rotated"), "user-old", "secret-old"))
	cliConfig(t, fmt.Sprintf("oci_default_credentials {\n  docker_style_config_files = [%q]\n}\n", dockerConfig))
	root := ociRoot("rotated", reg.Ref("rotated"))

	if _, err := installRoot(t, root); err != nil {
		t.Fatalf("before the rotation: %v", err)
	}

	reg.Rotate("rotated", "user-new", "secret-new")
	_, err := installRoot(t, root)
	wantUnauthorized(t, err)

	writeFile(t, dockerConfig, dockerAuths(t, reg.Ref("rotated"), "user-new", "secret-new"))
	modulesDir, err := installRoot(t, root)
	if err != nil {
		t.Fatalf("after rewriting the Docker-style config file: %v", err)
	}
	if got := installedFile(t, modulesDir, "rotated", "main.tf"); !strings.Contains(got, `"rotated"`) {
		t.Errorf("rotated installed\n%s", got)
	}
	// The failed fetch asked again with the file's old credentials.
	if got, want := tokenUsernames(reg.TokenRequestsFor("rotated")), []string{"user-old", "user-old", "user-new"}; !slices.Equal(got, want) {
		t.Errorf("token requests carried usernames %q, want %q", got, want)
	}
}

// TestInstallModulesOCIUnchangedSourceKeepsToken: two installs of one
// repository, whose credentials come from a configuration that does not
// change in between, share the registry's token: one token request.
func TestInstallModulesOCIUnchangedSourceKeepsToken(t *testing.T) {
	dirBlock, _ := ociModule(t, "block")
	dirDocker, _ := ociModule(t, "docker")
	repos := map[string]ocitest.Repository{
		"block":  {Layout: dirBlock, Username: "user-block", Password: "secret-block"},
		"docker": {Layout: dirDocker, Username: "user-docker", Password: "secret-docker"},
	}
	reg := ocitest.NewRegistry(t, repos)

	for _, tc := range []struct {
		name, key string
		setup     func(t *testing.T)
	}{
		{
			name: "oci_credentials block",
			key:  "block",
			setup: func(t *testing.T) {
				ociCLIConfig(t, ociCredentials(reg.Ref("block"), repos["block"]))
			},
		},
		{
			name: "Docker-style config file",
			key:  "docker",
			setup: func(t *testing.T) {
				dockerConfig := filepath.Join(t.TempDir(), "config.json")
				writeFile(t, dockerConfig, dockerAuths(t, reg.Ref("docker"), repos["docker"].Username, repos["docker"].Password))
				cliConfig(t, fmt.Sprintf("oci_default_credentials {\n  docker_style_config_files = [%q]\n}\n", dockerConfig))
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.setup(t)
			for range 2 {
				if _, err := installRoot(t, ociRoot(tc.key, reg.Ref(tc.key))); err != nil {
					t.Fatal(err)
				}
			}
			if got, want := tokenUsernames(reg.TokenRequestsFor(tc.key)), []string{repos[tc.key].Username}; !slices.Equal(got, want) {
				t.Errorf("token requests carried usernames %q, want %q", got, want)
			}
		})
	}
}

// TestInstallModulesOCICredentialHelperRotated: the registry rotates a
// repository's credentials, which come from a Docker-style credential helper
// the CLI configuration names, and the helper starts answering with the new
// ones. With no change to the configuration, the next fetch in the same
// process succeeds with them, whether the registry challenges the token it
// issued before or denies it: a fetch asks the helper again rather than
// reuse the client that holds that token, which asks again only when
// challenged.
func TestInstallModulesOCICredentialHelperRotated(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake credential helper is a shell script")
	}
	answer := fakeCredentialHelper(t, "ocitest")
	for _, tc := range []struct {
		name        string
		denyRevoked bool
	}{
		{"the old token is challenged", false},
		{"the old token is denied", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, _ := ociModule(t, "helper")
			reg := ocitest.NewRegistry(t, map[string]ocitest.Repository{
				"helper": {Layout: dir, Username: "user-old", Password: "secret-old"},
			})
			reg.DenyRevoked = tc.denyRevoked
			writeHelperAnswer(t, answer, "https://"+reg.Host, "user-old", "secret-old")
			ociCLIConfig(t, fmt.Sprintf("oci_credentials %q {\n  docker_credentials_helper = \"ocitest\"\n}\n", reg.Host))
			root := ociRoot("helper", reg.Ref("helper"))

			if _, err := installRoot(t, root); err != nil {
				t.Fatalf("before the rotation: %v", err)
			}

			reg.Rotate("helper", "user-new", "secret-new")
			writeHelperAnswer(t, answer, "https://"+reg.Host, "user-new", "secret-new")
			modulesDir, err := installRoot(t, root)
			if err != nil {
				t.Fatalf("after the helper's answer changed: %v", err)
			}
			if got := installedFile(t, modulesDir, "helper", "main.tf"); !strings.Contains(got, `"helper"`) {
				t.Errorf("helper installed\n%s", got)
			}
			if got, want := tokenUsernames(reg.TokenRequestsFor("helper")), []string{"user-old", "user-new"}; !slices.Equal(got, want) {
				t.Errorf("token requests carried usernames %q, want %q", got, want)
			}
		})
	}
}

// dockerAuths is a Docker-style config file whose one auths entry gives ref
// username and password.
func dockerAuths(t *testing.T, ref, username, password string) string {
	t.Helper()
	src, err := json.Marshal(map[string]any{
		"auths": map[string]any{
			ref: map[string]string{"auth": base64.StdEncoding.EncodeToString([]byte(username + ":" + password))},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(src)
}

// fakeCredentialHelper puts an executable docker-credential-<name> first on
// PATH, answering "get" with the content of the file it returns.
func fakeCredentialHelper(t *testing.T, name string) (answer string) {
	t.Helper()
	bin := t.TempDir()
	answer = filepath.Join(t.TempDir(), "answer.json")
	script := fmt.Sprintf("#!/bin/sh\ncat >/dev/null\n[ \"$1\" = get ] || exit 1\nexec cat '%s'\n", answer)
	if err := os.WriteFile(filepath.Join(bin, "docker-credential-"+name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return answer
}

// writeHelperAnswer writes the credential helper protocol's answer to "get".
func writeHelperAnswer(t *testing.T, file, serverURL, username, secret string) {
	t.Helper()
	src, err := json.Marshal(map[string]string{"ServerURL": serverURL, "Username": username, "Secret": secret})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, file, string(src))
}

// TestInstallRegistryModuleFromOCILocation installs a registry module whose
// download location is an oci: address, with the repository's credentials.
func TestInstallRegistryModuleFromOCILocation(t *testing.T) {
	dir, digest := ocitest.ModuleLayout(t, "v1", map[string]string{
		"main.tf":     "output \"name\" {\n  value = \"root\"\n}\n",
		"sub/main.tf": "output \"name\" {\n  value = \"sub\"\n}\n",
	})
	repo := ocitest.Repository{Layout: dir, Username: "user-r", Password: "secret-r"}
	reg := ocitest.NewRegistry(t, map[string]ocitest.Repository{"r": repo})
	ociCLIConfig(t, ociCredentials(reg.Ref("r"), repo))

	for _, tc := range []struct{ name, location, source, want string }{
		{"digest", fmt.Sprintf("oci://%s?digest=%s", reg.Ref("r"), digest), "acme/mod/aws", `"root"`},
		{"subdirectory in the registry address", fmt.Sprintf("oci://%s?tag=v1", reg.Ref("r")), "acme/mod/aws//sub", `"sub"`},
		{"subdirectory in the location", fmt.Sprintf("oci://%s//sub?tag=v1", reg.Ref("r")), "acme/mod/aws", `"sub"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := moduleRegistry(t, tc.location)
			modulesDir, err := installRoot(t, map[string]string{"main.tf": fmt.Sprintf("module \"m\" {\n  source  = %q\n  version = \"1.0.0\"\n}\n", host+"/"+tc.source)})
			if err != nil {
				t.Fatal(err)
			}
			if got := installedFile(t, modulesDir, "m", "main.tf"); !strings.Contains(got, tc.want) {
				t.Errorf("m installed\n%s\nwant %s", got, tc.want)
			}
		})
	}
}

// moduleRegistry serves one registry module, acme/mod/aws 1.0.0, whose
// download location is loc, given the module registry protocol's way: a 204
// with X-Terraform-Get. It returns the registry's host:port.
func moduleRegistry(t *testing.T, loc string) string {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/terraform.json":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"modules.v1":"/v1/modules/"}`)
		case "/v1/modules/acme/mod/aws/versions":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"modules":[{"versions":[{"version":"1.0.0"}]}]}`)
		case "/v1/modules/acme/mod/aws/1.0.0/download":
			w.Header().Set("X-Terraform-Get", loc)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().String()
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
