// Copyright (c) The OpenTofu Authors
// SPDX-License-Identifier: MPL-2.0
// Copyright (c) 2023 HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package oci

import (
	"context"
	"errors"
	"iter"
	"os"
	"strings"
	"testing"

	"github.com/opentofu/opentofu/internal/command/cliconfig/ociauthconfig"
	"github.com/opentofu/opentofu/internal/command/e2etest/fakeocireg"
	orasRemote "oras.land/oras-go/v2/registry/remote"
)

func TestOCICredentialsLookupEnv_DockerCredHelper(t *testing.T) {
	// This ociCredentialsLookupEnv is the concrete implementation of
	// the abstraction that is created in package ociauthconfig, and
	// so it depends directly on a real (non-substitutable)
	// implementation of Docker credential helpers.
	//
	// Properly testing this would require a functioning credential
	// helper executable, which is difficult to arrange for in a
	// portable manner to allow this test to run across multiple
	// platforms. It's just a thin wrapper around the ORAS-Go
	// implementation anyway, and that has its own tests upstream
	// so this test just settles for the compromise of making a
	// call that we expect to fail and checking that it fails in
	// the way we expect, to give confidence that we really did
	// ask the ORAS-Go library to attempt to fetch credentials.

	// To prevent this from accidentally executing some real
	// credential helper that might be installed on the system
	// where the tests are running, we'll temporarily override
	// the PATH environment variable to include only an empty
	// directory.
	emptyDir := os.TempDir()
	os.Setenv("PATH", emptyDir)

	env := ociCredentialsLookupEnv{}
	_, err := env.QueryDockerCredentialHelper(t.Context(), "fake-for-testing", "https://example.com")

	if err == nil {
		t.Fatal("unexpected success; want error")
	}

	// The exact details of the error message can vary between
	// platforms, but it should always mention that it was
	// trying to execute the specified credential helper
	// executable.
	wantErr := `docker-credential-fake-for-testing`
	if gotErr := err.Error(); !strings.Contains(gotErr, wantErr) {
		t.Errorf("wrong error\ngot: %s\nwant substring: %s", gotErr, wantErr)
	}
}

// Test that getOCIRepositoryORASClient uses the correct credentials for each repository
// when a registry has multiple repositories with different credentials.
func TestGetOCIRepositoryORASClient_PerRepositoryCredentials(t *testing.T) {
	// Configure two repositories with different credentials for same registry
	credsPolicy := ociauthconfig.NewCredentialsConfigs([]ociauthconfig.CredentialsConfig{
		&testPerRepoCredentialsConfig{
			domain: "registry.example.com",
			repos: map[string]ociauthconfig.Credentials{
				"repo-a": ociauthconfig.NewBasicAuthCredentials("user-a", "password-a"),
				"repo-b": ociauthconfig.NewBasicAuthCredentials("user-b", "password-b"),
			},
		},
	})

	for _, id := range [...]string{"a", "b"} {
		t.Run(id, func(t *testing.T) {
			ctx := t.Context()
			client, err := getOCIRepositoryORASClient(ctx, "registry.example.com", "repo-"+id, credsPolicy)

			if err != nil {
				t.Fatalf("failed creating credential: %s", err)
			}

			credentials, err := client.Credential(ctx, "registry.example.com")
			if err != nil {
				t.Fatalf("failed resolving credential: %s", err)
			}

			want, got := "user-"+id, credentials.Username
			if want != got {
				t.Fatalf("username mismatch: %s != %s", got, want)
			}

			want, got = "password-"+id, credentials.Password
			if want != got {
				t.Fatalf("password mismatch: %s != %s", got, want)
			}

		})
	}
}

// TestGetOciRepositoryNoPing verifies that getOCIRepositoryStore can successfully
// connect to an OCI registry that returns a 401 Unauthorized response for
// the `GET /v2/` endpoint, which is a behavior seen with some registries.
//
// This test ensures that OpenTofu does not use the problematic `oras.Ping()`
// function, which would fail against such registries. Instead, authentication
// is handled transparently by ORAS on the first real API call.
func TestGetOciRepositoryNoPing(t *testing.T) {
	ctx := t.Context()

	// No authentication, empty credentials
	credsPolicy := ociauthconfig.NewCredentialsConfigs(nil)

	registryServer, err := fakeocireg.NewServer(t.Context(), map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	defer registryServer.Close()

	registryAddr := registryServer.Listener.Addr().String()
	repositoryName := "repo-a"

	store, err := GetOCIRepositoryStore(ctx, registryAddr, repositoryName, credsPolicy)

	if err != nil {
		t.Fatalf("failed creating oci repository store: %s", err)
	}

	if store == nil {
		t.Fatal("failed creating oci repository store, expected non-nil store")
	}

	repo, ok := store.(*orasRemote.Repository)
	if !ok {
		t.Fatal("failed creating oci repository store, expected orasRemote.Repository")
	}

	if repo.Reference.Registry != registryAddr {
		t.Errorf("wrong registry; got %q, want %q", repo.Reference.Registry, registryAddr)
	}

	if repo.Reference.Repository != repositoryName {
		t.Errorf("wrong repository name; got %q, want %q", repo.Reference.Repository, repositoryName)
	}
}

// TestGetOCIRepositoryStore_SameSourceReusesStore verifies that a second call
// whose policy selects a source equal to the one the cached store was built
// with returns that same store, whether the policy object is the same one or
// was built again from the same configuration.
func TestGetOCIRepositoryStore_SameSourceReusesStore(t *testing.T) {
	const domain = "registry.example.com"
	static := func() ociauthconfig.CredentialsConfigs {
		return ociauthconfig.NewCredentialsConfigs([]ociauthconfig.CredentialsConfig{
			&testPerRepoCredentialsConfig{
				domain: domain,
				repos: map[string]ociauthconfig.Credentials{
					"reuse-static": ociauthconfig.NewBasicAuthCredentials("user", "password"),
				},
			},
		})
	}
	none := func() ociauthconfig.CredentialsConfigs {
		return ociauthconfig.NewCredentialsConfigs(nil)
	}

	for _, tc := range []struct {
		name, repo string
		policy     func() ociauthconfig.CredentialsConfigs
	}{
		{"static credentials", "reuse-static", static},
		{"no credentials", "reuse-none", none},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first := getStore(t, domain, tc.repo, tc.policy())
			if got := getStore(t, domain, tc.repo, tc.policy()); got != first {
				t.Error("a policy built again from the same configuration got a new store; want the cached one")
			}
		})
	}
}

// TestGetOCIRepositoryStore_OtherSourceReplacesStore verifies that a call
// whose policy selects a source other than the one the cached store was built
// with gets a new store, and that the new store replaces the cached one.
func TestGetOCIRepositoryStore_OtherSourceReplacesStore(t *testing.T) {
	const domain = "registry.example.com"
	static := func(repo, password string) ociauthconfig.CredentialsConfigs {
		return ociauthconfig.NewCredentialsConfigs([]ociauthconfig.CredentialsConfig{
			&testPerRepoCredentialsConfig{
				domain: domain,
				repos: map[string]ociauthconfig.Credentials{
					repo: ociauthconfig.NewBasicAuthCredentials("user", password),
				},
			},
		})
	}
	none := ociauthconfig.NewCredentialsConfigs(nil)

	for _, tc := range []struct {
		name, repo    string
		before, after ociauthconfig.CredentialsConfigs
	}{
		{"changed static credentials", "replace-static", static("replace-static", "old"), static("replace-static", "new")},
		{"none to some", "replace-none-to-some", none, static("replace-none-to-some", "password")},
		{"some to none", "replace-some-to-none", static("replace-some-to-none", "password"), none},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := getStore(t, domain, tc.repo, tc.before)
			after := getStore(t, domain, tc.repo, tc.after)
			if after == before {
				t.Fatal("a policy selecting another credentials source got the cached store; want a new one")
			}
			if got := getStore(t, domain, tc.repo, tc.after); got != after {
				t.Error("the new store was not cached in place of the old one")
			}
		})
	}
}

// TestGetOCIRepositoryStore_HelperSourceNeverReusesStore verifies that a
// Docker-style credential helper source gets a new store at each call, even
// from the same policy: the cached store holds the token issued for the
// helper's earlier answer, and only asking the helper again tells whether that
// answer still stands. Selecting a helper source does not run the helper, so
// none needs to exist.
func TestGetOCIRepositoryStore_HelperSourceNeverReusesStore(t *testing.T) {
	const domain = "registry.example.com"
	helper := ociauthconfig.NewCredentialsConfigs([]ociauthconfig.CredentialsConfig{
		ociauthconfig.NewGlobalDockerCredentialHelperCredentialsConfig("test fixture", "fake-for-testing"),
	})
	first := getStore(t, domain, "helper", helper)
	if got := getStore(t, domain, "helper", helper); got == first {
		t.Error("a credential helper source got the cached store; want a new one")
	}
}

// TestGetOCIRepositoryStore_SelectionErrorKeepsStore verifies that a policy
// that fails to select a source returns its error rather than the cached
// store, and leaves that store in place for the next policy that selects its
// credentials.
func TestGetOCIRepositoryStore_SelectionErrorKeepsStore(t *testing.T) {
	const domain = "registry.example.com"
	credentials := &testPerRepoCredentialsConfig{
		domain: domain,
		repos: map[string]ociauthconfig.Credentials{
			"selection-error": ociauthconfig.NewBasicAuthCredentials("user", "password"),
		},
	}
	static := ociauthconfig.NewCredentialsConfigs([]ociauthconfig.CredentialsConfig{credentials})
	// A failure is reported only beside a source another configuration gave:
	// with none, the policy reports that it found no credentials instead.
	failing := ociauthconfig.NewCredentialsConfigs([]ociauthconfig.CredentialsConfig{testFailingCredentialsConfig{}, credentials})

	first := getStore(t, domain, "selection-error", static)
	store, err := GetOCIRepositoryStore(t.Context(), domain, "selection-error", failing)
	if err == nil || !strings.Contains(err.Error(), "fixture cannot select") {
		t.Fatalf("a policy that fails to select: store %v, error %v; want its error", store, err)
	}
	if got := getStore(t, domain, "selection-error", static); got != first {
		t.Error("the cached store did not survive a failed selection")
	}
}

// testFailingCredentialsConfig fails to select a source for any repository.
type testFailingCredentialsConfig struct{}

func (testFailingCredentialsConfig) CredentialsSourcesForRepository(context.Context, string, string) iter.Seq2[ociauthconfig.CredentialsSource, error] {
	return func(yield func(ociauthconfig.CredentialsSource, error) bool) {
		yield(nil, errors.New("fixture cannot select"))
	}
}

func (testFailingCredentialsConfig) CredentialsConfigLocationForUI() string {
	return "failing test fixture"
}

func getStore(t *testing.T, registryDomain, repositoryName string, credsPolicy ociauthconfig.CredentialsConfigs) ociRepositoryStore {
	t.Helper()
	store, err := GetOCIRepositoryStore(t.Context(), registryDomain, repositoryName, credsPolicy)
	if err != nil {
		t.Fatalf("failed creating oci repository store: %s", err)
	}
	return store
}

// testPerRepoCredentialsConfig is a test-only implementation of
// [ociauthconfig.CredentialsConfig] that maps repository paths within a fixed
// domain to static credentials.
type testPerRepoCredentialsConfig struct {
	domain string
	repos  map[string]ociauthconfig.Credentials
}

func (c *testPerRepoCredentialsConfig) CredentialsSourcesForRepository(_ context.Context, registryDomain, repositoryPath string) iter.Seq2[ociauthconfig.CredentialsSource, error] {
	return func(yield func(ociauthconfig.CredentialsSource, error) bool) {
		if registryDomain != c.domain {
			return
		}
		creds, ok := c.repos[repositoryPath]
		if !ok {
			return
		}
		yield(ociauthconfig.NewStaticCredentialsSource(creds, ociauthconfig.RepositoryCredentialsSpecificity(1)), nil)
	}
}

func (c *testPerRepoCredentialsConfig) CredentialsConfigLocationForUI() string {
	return "test fixture"
}
