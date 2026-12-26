// Copyright (c) The OpenTofu Authors
// SPDX-License-Identifier: MPL-2.0
// Copyright (c) 2023 HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package getmodules

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
)

// TestPackageFetchersShareNoGetter: go-getter keeps the current client inside
// each getter, so package fetchers used at once in one process must have
// none in common.
func TestPackageFetchersShareNoGetter(t *testing.T) {
	a := NewPackageFetcher(t.Context(), nil).getter.getters
	b := NewPackageFetcher(t.Context(), nil).getter.getters
	if len(a) == 0 || len(a) != len(b) {
		t.Fatalf("the two fetchers have %d and %d getters", len(a), len(b))
	}
	for scheme, g := range a {
		if g == nil {
			t.Errorf("no getter for %q", scheme)
		}
		if g == b[scheme] {
			t.Errorf("two package fetchers share the %q getter", scheme)
		}
	}
}

// TestPackageFetchersConcurrent fetches a git package through several package
// fetchers at once, for the race detector.
func TestPackageFetchersConcurrent(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "main.tf"), []byte("# a module\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "--quiet"},
		{"add", "."},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "--quiet", "-m", "a module"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	src := "git::file://" + filepath.ToSlash(repo)

	var wg sync.WaitGroup
	into := t.TempDir()
	for i := range 4 {
		wg.Go(func() {
			dir := filepath.Join(into, fmt.Sprint(i))
			if err := NewPackageFetcher(t.Context(), nil).FetchPackage(t.Context(), dir, src); err != nil {
				t.Error(err)
				return
			}
			if _, err := os.Stat(filepath.Join(dir, "main.tf")); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}
