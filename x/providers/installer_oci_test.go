// Copyright (c) The Turf Authors
// SPDX-License-Identifier: MPL-2.0

package providers_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opentofu/opentofu/x/internal/ocitest"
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
