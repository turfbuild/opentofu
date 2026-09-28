// Copyright (c) The Turf Authors
// SPDX-License-Identifier: MPL-2.0

// Package ocitest is test support for the facade's OCI paths: a registry
// that serves OCI image layouts behind token authentication, and the layouts
// OpenTofu installs a module package and a provider from.
//
// The registry is internal/command/e2etest/fakeocireg's handler behind a
// front that behaves as a token-authenticating registry does. GET /v2/ is
// challenged and counted, since OpenTofu must never ping. /token issues a
// repository's token only for exactly that repository's pull scope and only
// to that repository's Basic credentials. Each repository answers its own
// token and no other.
package ocitest

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/opentofu/opentofu/internal/command/e2etest/fakeocireg"
)

// TrustTestServers makes the process trust the certificate every httptest
// TLS server presents, by writing it to a file SSL_CERT_FILE names. Call it
// from TestMain before anything verifies a certificate: crypto/x509 reads its
// roots once, at first use. The returned cleanup restores the variable and
// removes the file.
//
// Since Go 1.27 (this module's go directive), SSL_CERT_FILE replaces the
// platform verifier on macOS and Windows as well, so there the test binary
// trusts that certificate alone and none of its tests may reach a real TLS
// server.
func TrustTestServers() (cleanup func(), err error) {
	// Every httptest TLS server presents the same built-in certificate.
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	cert := srv.Certificate()
	srv.Close()

	dir, err := os.MkdirTemp("", "ocitest-")
	if err != nil {
		return nil, err
	}
	file := filepath.Join(dir, "httptest.crt")
	if err := os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}), 0o644); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	prev, had := os.LookupEnv("SSL_CERT_FILE")
	if err := os.Setenv("SSL_CERT_FILE", file); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	return func() {
		if had {
			_ = os.Setenv("SSL_CERT_FILE", prev)
		} else {
			_ = os.Unsetenv("SSL_CERT_FILE")
		}
		_ = os.RemoveAll(dir)
	}, nil
}

// Repository is one repository a Registry serves.
type Repository struct {
	// Layout is the OCI image layout directory the repository serves
	// (ModuleLayout, ProviderLayout).
	Layout string
	// Username and Password are the Basic credentials the token endpoint
	// accepts for this repository's pull scope, and for nothing else.
	Username, Password string
}

// Registry is a running token-authenticating OCI registry. Its repositories
// are named NS/<name>.
type Registry struct {
	// Host is the registry's host:port, as an OCI reference names it.
	Host string
	// NS is the random first path segment of every repository name. OpenTofu
	// caches a repository's client for the life of the process by registry
	// and repository name, so no two registries in one test binary share a
	// repository name, even on a reused port.
	NS string

	backend http.Handler
	repos   map[string]*repository // by full repository name

	mu       sync.Mutex
	requests int
	pings    int
	scopes   [][]string
}

type repository struct {
	Repository
	token string
}

// NewRegistry starts a registry serving repos, keyed by name (without NS),
// and stops it when the test ends. The process must trust it
// (TrustTestServers).
func NewRegistry(t testing.TB, repos map[string]Repository) *Registry {
	t.Helper()
	r := &Registry{
		NS:    "ns" + randomHex(t, 6),
		repos: make(map[string]*repository, len(repos)),
	}
	layouts := make(map[string]string, len(repos))
	for name, repo := range repos {
		full := r.NS + "/" + name
		layouts[full] = repo.Layout
		r.repos[full] = &repository{Repository: repo, token: randomHex(t, 16)}
	}

	// fakeocireg offers its handler only inside a started server. Its
	// stores are opened up front and read-only, so the handler serves on
	// after that server is closed, behind this registry's own.
	inner, err := fakeocireg.NewServer(t.Context(), layouts)
	if err != nil {
		t.Fatalf("ocitest: %v", err)
	}
	r.backend = inner.Config.Handler
	inner.Close()

	srv := httptest.NewTLSServer(r)
	t.Cleanup(srv.Close)
	r.Host = srv.Listener.Addr().String()
	return r
}

// Ref is the repository name's reference without a tag or digest: Host/NS/name.
func (r *Registry) Ref(name string) string {
	return r.Host + "/" + r.NS + "/" + name
}

// Requests counts every request the registry has received.
func (r *Registry) Requests() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.requests
}

// Pings counts requests for GET /v2/, which OpenTofu must never make: a
// registry may challenge it even for a repository that allows anonymous pulls.
func (r *Registry) Pings() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.pings
}

// TokenScopes lists the scopes of each token request, in order, whether the
// token was issued or not.
func (r *Registry) TokenScopes() [][]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	ret := make([][]string, len(r.scopes))
	for i, s := range r.scopes {
		ret[i] = slices.Clone(s)
	}
	return ret
}

// ServeHTTP implements http.Handler.
func (r *Registry) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	path := req.URL.Path
	r.mu.Lock()
	r.requests++
	if path == "/v2/" || path == "/v2" {
		r.pings++
	}
	r.mu.Unlock()

	switch {
	case path == "/token":
		r.serveToken(w, req)
	case path == "/v2/" || path == "/v2":
		r.challenge(w, "")
	case strings.HasPrefix(path, "/v2/"):
		name, ok := r.repositoryOf(path)
		if !ok {
			ociError(w, http.StatusNotFound, "NAME_UNKNOWN", "repository name not known to registry")
			return
		}
		if req.Header.Get("Authorization") != "Bearer "+r.repos[name].token {
			r.challenge(w, "repository:"+name+":pull")
			return
		}
		r.backend.ServeHTTP(w, req)
	default:
		http.NotFound(w, req)
	}
}

// serveToken issues a repository's token when the request asks for exactly
// that repository's pull scope with that repository's Basic credentials.
func (r *Registry) serveToken(w http.ResponseWriter, req *http.Request) {
	scopes := req.URL.Query()["scope"]
	r.mu.Lock()
	r.scopes = append(r.scopes, slices.Clone(scopes))
	r.mu.Unlock()

	user, pass, ok := req.BasicAuth()
	if ok && len(scopes) == 1 {
		for name, repo := range r.repos {
			if scopes[0] == "repository:"+name+":pull" && user == repo.Username && pass == repo.Password {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]string{"token": repo.token})
				return
			}
		}
	}
	ociError(w, http.StatusUnauthorized, "UNAUTHORIZED", "authentication required")
}

// challenge answers 401 with a Bearer challenge naming this registry's token
// endpoint and, when scope is not empty, the scope a token needs.
func (r *Registry) challenge(w http.ResponseWriter, scope string) {
	value := fmt.Sprintf(`Bearer realm="https://%s/token",service="ocitest"`, r.Host)
	if scope != "" {
		value += fmt.Sprintf(`,scope=%q`, scope)
	}
	w.Header().Set("WWW-Authenticate", value)
	ociError(w, http.StatusUnauthorized, "UNAUTHORIZED", "authentication required")
}

// repositoryOf finds the repository a /v2/<name>/... path addresses.
func (r *Registry) repositoryOf(path string) (string, bool) {
	rest := strings.TrimPrefix(path, "/v2/")
	for name := range r.repos {
		if strings.HasPrefix(rest, name+"/") {
			return name, true
		}
	}
	return "", false
}

// ociError writes an OCI Distribution error response.
func ociError(w http.ResponseWriter, status int, code, message string) {
	type ociErr struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string][]ociErr{"errors": {{Code: code, Message: message}}})
}

func randomHex(t testing.TB, n int) string {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("ocitest: %v", err)
	}
	return hex.EncodeToString(b)
}
