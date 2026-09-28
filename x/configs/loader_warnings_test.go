// Copyright (c) The Turf Authors
// SPDX-License-Identifier: MPL-2.0

package configs

import (
	"context"
	"errors"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
)

// loadWarnings runs both warning-returning entry points over dir and checks
// they agree, returning the warnings of the plain load.
func loadWarnings(t *testing.T, dir string) hcl.Diagnostics {
	t.Helper()
	loader, err := NewLoader(filepath.Join(dir, ".terraform", "modules"))
	if err != nil {
		t.Fatal(err)
	}
	call := RootModuleCall(dir, "", nil)

	cfg, warnings, err := loader.LoadConfigWarnings(context.Background(), dir, call)
	if err != nil {
		t.Fatalf("LoadConfigWarnings: %v", err)
	}
	if cfg == nil {
		t.Fatal("LoadConfigWarnings returned no configuration")
	}

	cfg, snap, snapWarnings, err := loader.LoadConfigWithSnapshotWarnings(context.Background(), dir, call)
	if err != nil {
		t.Fatalf("LoadConfigWithSnapshotWarnings: %v", err)
	}
	if cfg == nil || snap == nil {
		t.Fatal("LoadConfigWithSnapshotWarnings returned no configuration or snapshot")
	}
	if got, want := summaries(snapWarnings), summaries(warnings); got != want {
		t.Errorf("the snapshot load warned %q, the plain load %q", got, want)
	}

	for _, w := range warnings {
		if w.Severity != hcl.DiagWarning {
			t.Errorf("non-warning returned among the warnings: %s", w)
		}
	}
	return warnings
}

func summaries(diags hcl.Diagnostics) string {
	var s []string
	for _, d := range diags {
		s = append(s, d.Summary)
	}
	sort.Strings(s)
	return strings.Join(s, "; ")
}

// TestLoadConfigWarnings_ProviderForEach proves a load hands back the
// warnings BuildConfig raises, which LoadConfig drops: a provider
// configuration repeating over the same for_each expression as the resource
// and the module call that use it (adapted from upstream's
// testdata/provider_for_each).
func TestLoadConfigWarnings_ProviderForEach(t *testing.T) {
	dir := filepath.Join("testdata", "provider-for-each")
	warnings := loadWarnings(t, dir)

	want := "Provider configuration for_each matches module; Provider configuration for_each matches resource"
	if got := summaries(warnings); got != want {
		t.Errorf("warnings = %q, want %q", got, want)
	}
	for _, w := range warnings {
		if !strings.HasPrefix(w.Detail, "This provider configuration uses the same for_each expression as a ") {
			t.Errorf("warning %q has an unexpected detail: %s", w.Summary, w.Detail)
		}
		if w.Subject == nil || filepath.Base(w.Subject.Filename) != "main.tf" {
			t.Errorf("warning %q has no subject in main.tf: %v", w.Summary, w.Subject)
		}
	}

	// The old entry point still loads it, warnings dropped.
	loader, err := NewLoader(filepath.Join(dir, ".terraform", "modules"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg, err := loader.LoadConfig(context.Background(), dir, RootModuleCall(dir, "", nil)); err != nil || cfg == nil {
		t.Errorf("LoadConfig = %v, %v; want a configuration and no error", cfg, err)
	}
}

// TestLoadConfigWarnings_None proves a clean load returns no warnings.
func TestLoadConfigWarnings_None(t *testing.T) {
	dir := writeFiles(t, map[string]string{
		"main.tf": `resource "null_resource" "real" {}`,
	})
	if warnings := loadWarnings(t, dir); warnings != nil {
		t.Errorf("warnings = %v, want none", warnings)
	}
}

// TestLoadConfigWarnings_ErrorUnchanged proves the error a broken
// configuration fails with is the old entry points', unchanged, and that the
// new ones still hand back the warnings raised beside it.
func TestLoadConfigWarnings_ErrorUnchanged(t *testing.T) {
	dir := writeFiles(t, map[string]string{
		"main.tf": `
terraform {
  required_providers {
    dummy = {
      source = "my/dummy"
    }
  }
}

locals {
  fe = {}
}

provider "dummy" {
  alias    = "key"
  for_each = local.fe
}

resource "dummy_warning" "test" {
  for_each = local.fe
  provider = dummy.key[each.key]
}

resource "dummy_error" "test" {
  for_each = local.fe
  provider = dumme.key[each.key]
}
`,
	})
	loader, err := NewLoader(filepath.Join(dir, ".terraform", "modules"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, call := context.Background(), RootModuleCall(dir, "", nil)

	cfg, oldErr := loader.LoadConfig(ctx, dir, call)
	if oldErr == nil || cfg != nil {
		t.Fatalf("LoadConfig = %v, %v; want an error and no configuration", cfg, oldErr)
	}
	var diag *hcl.Diagnostic
	if !errors.As(oldErr, &diag) || diag.Summary != "Invalid resource provider configuration" {
		t.Errorf("LoadConfig error = %v, want the first error diagnostic, %q", oldErr, "Invalid resource provider configuration")
	}

	cfg, warnings, err := loader.LoadConfigWarnings(ctx, dir, call)
	if cfg != nil || err == nil || err.Error() != oldErr.Error() {
		t.Errorf("LoadConfigWarnings = %v, %v; want no configuration and LoadConfig's error %v", cfg, err, oldErr)
	}
	if got, want := summaries(warnings), "Provider configuration for_each matches resource"; got != want {
		t.Errorf("LoadConfigWarnings warnings = %q, want %q", got, want)
	}

	cfg, snap, oldSnapErr := loader.LoadConfigWithSnapshot(ctx, dir, call)
	if cfg != nil || snap != nil || oldSnapErr == nil || oldSnapErr.Error() != oldErr.Error() {
		t.Errorf("LoadConfigWithSnapshot = %v, %v, %v; want only LoadConfig's error %v", cfg, snap, oldSnapErr, oldErr)
	}
	cfg, snap, warnings, err = loader.LoadConfigWithSnapshotWarnings(ctx, dir, call)
	if cfg != nil || snap != nil || err == nil || err.Error() != oldErr.Error() {
		t.Errorf("LoadConfigWithSnapshotWarnings = %v, %v, %v; want only LoadConfig's error %v", cfg, snap, err, oldErr)
	}
	if got, want := summaries(warnings), "Provider configuration for_each matches resource"; got != want {
		t.Errorf("LoadConfigWithSnapshotWarnings warnings = %q, want %q", got, want)
	}
}
