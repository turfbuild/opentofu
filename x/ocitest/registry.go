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
// to that repository's Basic credentials, and records each request's scopes
// and Basic username. Each repository answers its own token and no other.
// Rotate replaces a repository's credentials and its token, as a registry
// that rotates a password and revokes the tokens issued for it does.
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
	// keeps a repository's client, and the token the registry issued it, by
	// registry and repository name for as long as the static credentials it
	// selects for the repository stay the same, so no two registries in one
	// test binary share a repository name, even on a reused port.
	NS string
	// DenyRevoked makes a request that carries a token Rotate has revoked
	// answer 403 DENIED rather than a 401 challenge, as a registry that
	// reports an expired login does. A client that asks for new credentials
	// only on a 401 goes on failing with that token. Set it before the first
	// request.
	DenyRevoked bool

	backend http.Handler
	// repos is by full repository name. The map is fixed at NewRegistry; a
	// repository's credentials and token change under mu (Rotate).
	repos map[string]*repository

	mu       sync.Mutex
	requests int
	pings    int
	tokens   []TokenRequest
}

// TokenRequest is one request the token endpoint received.
type TokenRequest struct {
	// Scopes are the scopes the request asked for.
	Scopes []string
	// Username is the Basic username the request carried, "" for none.
	Username string
}

type repository struct {
	Repository
	token   string
	revoked []string // the tokens Rotate replaced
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
	requests := r.TokenRequests()
	ret := make([][]string, len(requests))
	for i, req := range requests {
		ret[i] = req.Scopes
	}
	return ret
}

// TokenRequests lists each token request, in order, whether the token was
// issued or not.
func (r *Registry) TokenRequests() []TokenRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	ret := make([]TokenRequest, len(r.tokens))
	for i, req := range r.tokens {
		ret[i] = TokenRequest{Scopes: slices.Clone(req.Scopes), Username: req.Username}
	}
	return ret
}

// TokenRequestsFor lists, in order, the token requests that asked for the
// pull scope of repository name (without NS) and nothing else, whether the
// token was issued or not.
func (r *Registry) TokenRequestsFor(name string) []TokenRequest {
	scope := "repository:" + r.NS + "/" + name + ":pull"
	var ret []TokenRequest
	for _, req := range r.TokenRequests() {
		if len(req.Scopes) == 1 && req.Scopes[0] == scope {
			ret = append(ret, req)
		}
	}
	return ret
}

// Rotate replaces the Basic credentials the token endpoint accepts for
// repository name (without NS) and issues the repository a new token, so the
// token issued before stops authorizing its requests: they are challenged
// again, or denied under DenyRevoked. It panics if the registry serves no
// such repository.
func (r *Registry) Rotate(name, username, password string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	repo, ok := r.repos[r.NS+"/"+name]
	if !ok {
		panic(fmt.Sprintf("ocitest: no repository %q to rotate", name))
	}
	repo.Username, repo.Password = username, password
	repo.revoked = append(repo.revoked, repo.token)
	repo.token = rand.Text()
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
		bearer, _ := strings.CutPrefix(req.Header.Get("Authorization"), "Bearer ")
		r.mu.Lock()
		token := r.repos[name].token
		revoked := slices.Contains(r.repos[name].revoked, bearer)
		r.mu.Unlock()
		if revoked && r.DenyRevoked {
			ociError(w, http.StatusForbidden, "DENIED", "authorization token has expired")
			return
		}
		if bearer != token {
			r.challenge(w, "repository:"+name+":pull")
			return
		}
		r.backend.ServeHTTP(w, req)
	default:
		http.NotFound(w, req)
	}
}

// serveToken issues a repository's token when the request asks for exactly
// that repository's pull scope with that repository's Basic credentials. It
// records every request, whether it issues the token or not.
func (r *Registry) serveToken(w http.ResponseWriter, req *http.Request) {
	scopes := req.URL.Query()["scope"]
	user, pass, ok := req.BasicAuth()

	r.mu.Lock()
	r.tokens = append(r.tokens, TokenRequest{Scopes: slices.Clone(scopes), Username: user})
	token := ""
	if ok && len(scopes) == 1 {
		for name, repo := range r.repos {
			if scopes[0] == "repository:"+name+":pull" && user == repo.Username && pass == repo.Password {
				token = repo.token
				break
			}
		}
	}
	r.mu.Unlock()

	if token == "" {
		ociError(w, http.StatusUnauthorized, "UNAUTHORIZED", "authentication required")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"token": token})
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
