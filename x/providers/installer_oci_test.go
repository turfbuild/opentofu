// Copyright (c) The Turf Authors
// SPDX-License-Identifier: MPL-2.0

package providers_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/opentofu/opentofu/x/ocitest"
	xproviders "github.com/opentofu/opentofu/x/providers"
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

// TestEnsureProviderFromOCIMirror installs a provider from an oci_mirror
// through a registry that hands the repository's token only to its own
// credentials, as the CLI configuration's oci_credentials block gives them.
// Ambient OCI credentials are off, so the developer's Docker credentials take
// no part.
func TestEnsureProviderFromOCIMirror(t *testing.T) {
	foo := ocitest.Repository{
		Layout:   ocitest.ProviderLayout(t, "foo", "1.0.0"),
		Username: "user-foo",
		Password: "secret-foo",
	}
	reg := ocitest.NewRegistry(t, map[string]ocitest.Repository{"foo": foo})
	cliConfig(t, fmt.Sprintf(`oci_default_credentials {
  discover_ambient_credentials = false
}

oci_credentials %q {
  username = %q
  password = %q
}

provider_installation {
  oci_mirror {
    repository_template = "%s/%s/${type}"
    include             = ["example.com/test/*"]
  }
}
`, reg.Ref("foo"), foo.Username, foo.Password, reg.Host, reg.NS))

	inst, err := xproviders.NewInstaller(context.Background(), t.TempDir(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	facts, err := inst.EnsureProviderFacts(context.Background(), "example.com/test/foo", "~> 1.0")
	if err != nil {
		t.Fatal(err)
	}
	if facts.Provider != "example.com/test/foo" || facts.Version != "1.0.0" {
		t.Errorf("facts = %+v, want example.com/test/foo 1.0.0", facts)
	}
	if filepath.Base(facts.Binary) != "terraform-provider-foo" {
		t.Errorf("binary = %q", facts.Binary)
	}
	if _, err := os.Stat(facts.Binary); err != nil {
		t.Errorf("binary: %v", err)
	}
	h1 := false
	for _, h := range facts.Hashes {
		h1 = h1 || strings.HasPrefix(h, "h1:")
	}
	if !h1 {
		t.Errorf("hashes = %v, want an h1: checksum of the package", facts.Hashes)
	}

	if n := reg.Pings(); n != 0 {
		t.Errorf("GET /v2/ requested %d times, want never", n)
	}
	scopes := reg.TokenScopes()
	if len(scopes) == 0 {
		t.Error("no token requested")
	}
	for _, s := range scopes {
		if len(s) != 1 || s[0] != "repository:"+reg.NS+"/foo:pull" {
			t.Errorf("token requested for scopes %q, want the repository's pull scope alone", s)
		}
	}
}

// ociMirrorConfig is a CLI configuration with ambient OCI credentials off,
// then extra, then an oci_mirror serving example.com/test/* from reg.
func ociMirrorConfig(reg *ocitest.Registry, extra string) string {
	return fmt.Sprintf(`oci_default_credentials {
  discover_ambient_credentials = false
}

%s
provider_installation {
  oci_mirror {
    repository_template = "%s/%s/${type}"
    include             = ["example.com/test/*"]
  }
}
`, extra, reg.Host, reg.NS)
}

// ociCredentials is an oci_credentials block for one repository.
func ociCredentials(ref, username, password string) string {
	return fmt.Sprintf("oci_credentials %q {\n  username = %q\n  password = %q\n}\n", ref, username, password)
}

// rewrite replaces a file's content.
func rewrite(t *testing.T, file, content string) {
	t.Helper()
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// tokenUsernames lists the Basic username of each token request in reqs.
func tokenUsernames(reqs []ocitest.TokenRequest) []string {
	ret := make([]string, len(reqs))
	for i, req := range reqs {
		ret[i] = req.Username
	}
	return ret
}

// TestEnsureProviderOCICredentialsAddedLater: one Installer, built while the
// CLI configuration names an oci_mirror but no credentials for it, installs
// from the mirror once oci_credentials are written into that configuration.
// The Installer reads its installation methods once, and OCI credentials at
// each fetch.
func TestEnsureProviderOCICredentialsAddedLater(t *testing.T) {
	foo := ocitest.Repository{
		Layout:   ocitest.ProviderLayout(t, "foo", "1.0.0"),
		Username: "user-foo",
		Password: "secret-foo",
	}
	reg := ocitest.NewRegistry(t, map[string]ocitest.Repository{"foo": foo})
	file := cliConfig(t, ociMirrorConfig(reg, ""))

	inst, err := xproviders.NewInstaller(context.Background(), t.TempDir(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = inst.EnsureProviderFacts(context.Background(), "example.com/test/foo", "~> 1.0")
	if err == nil || (!strings.Contains(err.Error(), "401") && !strings.Contains(strings.ToLower(err.Error()), "unauthorized")) {
		t.Fatalf("error = %v, want the registry's refusal", err)
	}

	rewrite(t, file, ociMirrorConfig(reg, ociCredentials(reg.Ref("foo"), foo.Username, foo.Password)))
	facts, err := inst.EnsureProviderFacts(context.Background(), "example.com/test/foo", "~> 1.0")
	if err != nil {
		t.Fatalf("after adding oci_credentials: %v", err)
	}
	if facts.Version != "1.0.0" {
		t.Errorf("facts = %+v, want 1.0.0", facts)
	}
	if got, want := tokenUsernames(reg.TokenRequestsFor("foo")), []string{"", foo.Username}; !slices.Equal(got, want) {
		t.Errorf("token requests carried usernames %q, want %q", got, want)
	}
}

// TestEnsureProviderOCICredentialsRotated: after the registry rotates the
// mirror repository's credentials and the CLI configuration follows, a new
// Installer in the same process installs with the new credentials.
func TestEnsureProviderOCICredentialsRotated(t *testing.T) {
	foo := ocitest.Repository{
		Layout:   ocitest.ProviderLayout(t, "foo", "1.0.0"),
		Username: "user-old",
		Password: "secret-old",
	}
	reg := ocitest.NewRegistry(t, map[string]ocitest.Repository{"foo": foo})
	file := cliConfig(t, ociMirrorConfig(reg, ociCredentials(reg.Ref("foo"), "user-old", "secret-old")))

	inst, err := xproviders.NewInstaller(context.Background(), t.TempDir(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inst.EnsureProviderFacts(context.Background(), "example.com/test/foo", "~> 1.0"); err != nil {
		t.Fatalf("before the rotation: %v", err)
	}

	reg.Rotate("foo", "user-new", "secret-new")
	rewrite(t, file, ociMirrorConfig(reg, ociCredentials(reg.Ref("foo"), "user-new", "secret-new")))
	inst, err = xproviders.NewInstaller(context.Background(), t.TempDir(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inst.EnsureProviderFacts(context.Background(), "example.com/test/foo", "~> 1.0"); err != nil {
		t.Fatalf("after the rotation: %v", err)
	}
	if got, want := tokenUsernames(reg.TokenRequestsFor("foo")), []string{"user-old", "user-new"}; !slices.Equal(got, want) {
		t.Errorf("token requests carried usernames %q, want %q", got, want)
	}
}
