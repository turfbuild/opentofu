// Copyright (c) The Turf Authors
// SPDX-License-Identifier: MPL-2.0

package configs

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opentofu/opentofu/x/ocitest"
)

// configurationPackage is a module package laid out as a repository of
// configurations is: a root under a subdirectory, with its lock file, calling
// a module beside it in the package.
func configurationPackage(t *testing.T, name string) (dir, digest string) {
	return ocitest.ModuleLayout(t, "v1", map[string]string{
		"README.md":                           name + "\n",
		"modules/label/main.tf":               "output \"label\" {\n  value = \"" + name + "\"\n}\n",
		"stacks/prod/main.tf":                 "module \"label\" {\n  source = \"../../modules/label\"\n}\n",
		"stacks/prod/.terraform.lock.hcl":     "# locked for " + name + "\n",
		"stacks/prod/templates/motd.tftpl":    "hello from " + name + "\n",
		"stacks/prod/.hidden/kept-as-fetched": "",
	})
}

func readFile(t *testing.T, elem ...string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(elem...))
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

// TestResolveModuleSource pins a tag, the default tag and a digest to the
// manifest's digest, and keeps the subdirectory.
func TestResolveModuleSource(t *testing.T) {
	dir, digest := configurationPackage(t, "one")
	latest, latestDigest := ocitest.ModuleLayout(t, "latest", map[string]string{"main.tf": "# latest\n"})
	repos := map[string]ocitest.Repository{
		"cfg":    {Layout: dir, Username: "u", Password: "p"},
		"latest": {Layout: latest, Username: "u", Password: "p"},
	}
	reg := ocitest.NewRegistry(t, repos)
	ociCLIConfig(t, ociCredentials(reg.Ref("cfg"), repos["cfg"])+ociCredentials(reg.Ref("latest"), repos["latest"]))

	for _, tc := range []struct{ name, source, want string }{
		{"tag", "oci://" + reg.Ref("cfg") + "?tag=v1", "oci://" + reg.Ref("cfg") + "?digest=" + digest},
		{"tag and subdirectory", "oci://" + reg.Ref("cfg") + "//stacks/prod?tag=v1",
			"oci://" + reg.Ref("cfg") + "//stacks/prod?digest=" + digest},
		{"digest", "oci://" + reg.Ref("cfg") + "//stacks/prod?digest=" + digest,
			"oci://" + reg.Ref("cfg") + "//stacks/prod?digest=" + digest},
		{"no argument is latest", "oci://" + reg.Ref("latest"), "oci://" + reg.Ref("latest") + "?digest=" + latestDigest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveModuleSource(t.Context(), tc.source)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("got  %s\nwant %s", got, tc.want)
			}
		})
	}
	if n := reg.Pings(); n != 0 {
		t.Errorf("GET /v2/ requested %d times, want never", n)
	}

	t.Run("a tag the repository does not have", func(t *testing.T) {
		_, err := ResolveModuleSource(t.Context(), "oci://"+reg.Ref("cfg")+"?tag=v9")
		if err == nil || !strings.Contains(err.Error(), "resolving tag") {
			t.Errorf("got %v, want the tag's resolution to fail", err)
		}
	})
	t.Run("not an oci source", func(t *testing.T) {
		for _, source := range []string{"./local", "acme/network/aws", "git::https://example.com/acme/network.git?ref=v1"} {
			if got, err := ResolveModuleSource(t.Context(), source); err == nil {
				t.Errorf("%s resolved to %s, want it refused", source, got)
			}
		}
	})
}

// TestFetchModulePackage fetches a whole package: the subdirectory the address
// selects is returned, its hidden files are there, and so is what lies beside
// it in the package.
func TestFetchModulePackage(t *testing.T) {
	dir, digest := configurationPackage(t, "one")
	repo := ocitest.Repository{Layout: dir, Username: "u", Password: "p"}
	reg := ocitest.NewRegistry(t, map[string]ocitest.Repository{"cfg": repo})
	ociCLIConfig(t, ociCredentials(reg.Ref("cfg"), repo))
	source := fmt.Sprintf("oci://%s//stacks/prod?digest=%s", reg.Ref("cfg"), digest)

	pkg := filepath.Join(t.TempDir(), "pkg")
	root, err := FetchModulePackage(t.Context(), source, pkg)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(pkg, "stacks", "prod"); root != want {
		t.Errorf("root is %s, want %s", root, want)
	}
	if got := readFile(t, root, ".terraform.lock.hcl"); got != "# locked for one\n" {
		t.Errorf("the lock file holds %q", got)
	}
	if got := readFile(t, root, "templates", "motd.tftpl"); got != "hello from one\n" {
		t.Errorf("the template holds %q", got)
	}
	if _, err := os.Stat(filepath.Join(root, ".hidden", "kept-as-fetched")); err != nil {
		t.Errorf("a hidden directory was left out: %v", err)
	}
	if got := readFile(t, pkg, "modules", "label", "main.tf"); !strings.Contains(got, `"one"`) {
		t.Errorf("the module beside the root holds %q", got)
	}

	t.Run("the fetched root loads with its sibling module", func(t *testing.T) {
		modulesDir := filepath.Join(t.TempDir(), "modules")
		inst, err := NewInstallerFS(t.Context(), modulesDir, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		call := RootModuleCall(root, "default", nil)
		if err := inst.InstallModules(t.Context(), root, call); err != nil {
			t.Fatal(err)
		}
		loader, err := NewLoader(modulesDir)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := loader.LoadConfig(t.Context(), root, call)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := cfg.Children["label"]; !ok {
			t.Errorf("module.label is not in the tree: %v", cfg.Children)
		}
	})

	t.Run("a second fetch of the address is a fetch", func(t *testing.T) {
		// OpenTofu's fetcher would copy the first directory, gone by now.
		if err := os.RemoveAll(pkg); err != nil {
			t.Fatal(err)
		}
		before := reg.Requests()
		again := filepath.Join(t.TempDir(), "again")
		root, err := FetchModulePackage(t.Context(), source, again)
		if err != nil {
			t.Fatal(err)
		}
		if got := readFile(t, root, "main.tf"); !strings.Contains(got, "../../modules/label") {
			t.Errorf("the second fetch holds %q", got)
		}
		if reg.Requests() == before {
			t.Error("the second fetch asked the registry nothing")
		}
	})

	t.Run("the package root", func(t *testing.T) {
		pkg := filepath.Join(t.TempDir(), "pkg")
		root, err := FetchModulePackage(t.Context(), fmt.Sprintf("oci://%s?tag=v1", reg.Ref("cfg")), pkg)
		if err != nil {
			t.Fatal(err)
		}
		if root != pkg {
			t.Errorf("root is %s, want the package directory %s", root, pkg)
		}
	})

	t.Run("a subdirectory the package does not have", func(t *testing.T) {
		_, err := FetchModulePackage(t.Context(), fmt.Sprintf("oci://%s//stacks/absent?tag=v1", reg.Ref("cfg")),
			filepath.Join(t.TempDir(), "pkg"))
		if err == nil {
			t.Error("fetched, want the subdirectory refused")
		}
	})
}

// TestModuleSourceRefusesOtherArtifacts: an object that is not a module
// package, here a provider's index, is refused at the resolution and at the
// fetch, in OpenTofu's words.
func TestModuleSourceRefusesOtherArtifacts(t *testing.T) {
	repo := ocitest.Repository{Layout: ocitest.ProviderLayout(t, "thing", "1.0.0"), Username: "u", Password: "p"}
	reg := ocitest.NewRegistry(t, map[string]ocitest.Repository{"provider": repo})
	ociCLIConfig(t, ociCredentials(reg.Ref("provider"), repo))
	source := "oci://" + reg.Ref("provider") + "?tag=1.0.0"
	const want = "selected object is not an OCI image manifest"

	if got, err := ResolveModuleSource(t.Context(), source); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("resolved to %q, %v; want %q", got, err, want)
	}
	if _, err := FetchModulePackage(t.Context(), source, filepath.Join(t.TempDir(), "pkg")); err == nil ||
		!strings.Contains(err.Error(), want) {
		t.Errorf("fetch: %v; want %q", err, want)
	}
}
