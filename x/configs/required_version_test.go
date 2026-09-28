// Copyright (c) The Turf Authors
// SPDX-License-Identifier: MPL-2.0

package configs

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
)

// setTerraformVersion sets the process-wide Terraform version for one test
// and unsets it afterwards. A test that calls it must not run in parallel.
func setTerraformVersion(t *testing.T, host, version string) {
	t.Helper()
	t.Cleanup(func() {
		if err := SetTerraformVersion("", ""); err != nil {
			t.Errorf("unsetting: %v", err)
		}
	})
	if err := SetTerraformVersion(host, version); err != nil {
		t.Fatalf("SetTerraformVersion(%q, %q): %v", host, version, err)
	}
}

// rootWithChild writes a root module that admits Terraform 1.16.0 and calls a
// local child whose .tf file carries childConstraint, with the module
// manifest an installation would have left.
func rootWithChild(t *testing.T, childConstraint string) string {
	t.Helper()
	dir := writeFiles(t, map[string]string{"main.tf": `
terraform {
  required_version = ">= 1.5.0"
}

module "child" {
  source = "./child"
}
`})
	child := filepath.Join(dir, "child")
	manifest, err := json.Marshal(map[string]any{"Modules": []map[string]string{
		{"Key": "", "Source": "", "Dir": dir},
		{"Key": "child", "Source": "./child", "Dir": child},
	}})
	if err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{
		filepath.Join(child, "versions.tf"):                         "terraform {\n  required_version = \"" + childConstraint + "\"\n}\n",
		filepath.Join(dir, ".terraform", "modules", "modules.json"): string(manifest),
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func loadTree(t *testing.T, dir string) (*Config, error) {
	t.Helper()
	loader, err := NewLoader(filepath.Join(dir, ".terraform", "modules"))
	if err != nil {
		t.Fatal(err)
	}
	return loader.LoadConfig(context.Background(), dir, RootModuleCall(dir, "", nil))
}

// TestSetTerraformVersion_ChildModuleRefused: with the host's Terraform
// version set, a whole configuration load fails on a child module's .tf file
// whose required_version excludes it, in words that name the version and the
// host; the same tree loads with the version unset, as it does in OpenTofu.
func TestSetTerraformVersion_ChildModuleRefused(t *testing.T) {
	dir := rootWithChild(t, ">= 99.0.0")

	cfg, err := loadTree(t, dir)
	if err != nil {
		t.Fatalf("unset, the load failed: %v", err)
	}
	if cfg.Children["child"] == nil {
		t.Fatal("unset, the child module did not load")
	}

	setTerraformVersion(t, "Turf", "1.16.0")
	_, err = loadTree(t, dir)
	var diag *hcl.Diagnostic
	if !errors.As(err, &diag) {
		t.Fatalf("load error is %v (%T), want a diagnostic", err, err)
	}
	if got, want := diag.Summary, "Incompatible module"; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
	wantDetail := "This module's required_version excludes Terraform v1.16.0, the Terraform version Turf is compatible with.\n\nTo proceed, update this version constraint. Version constraints are normally set for good reason, so updating the constraint may lead to other errors or unexpected behavior."
	if diag.Detail != wantDetail {
		t.Errorf("wrong detail\n got: %s\nwant: %s", diag.Detail, wantDetail)
	}
	if diag.Subject == nil || diag.Subject.Filename != filepath.Join(dir, "child", "versions.tf") {
		t.Errorf("subject is %v, want a range in child/versions.tf", diag.Subject)
	}
}

// TestSetTerraformVersion_Admitted: constraints that admit the version load,
// in the root and the child; ParseModule answers to the setting as a whole
// load does.
func TestSetTerraformVersion_Admitted(t *testing.T) {
	setTerraformVersion(t, "Turf", "1.16.0")

	for _, constraint := range []string{">= 1.16.0", ">= 1.5.0"} {
		if _, err := loadTree(t, rootWithChild(t, constraint)); err != nil {
			t.Errorf("a child requiring %q: %v", constraint, err)
		}
	}

	root := writeFiles(t, map[string]string{"versions.tf": `
terraform {
  required_version = ">= 99.0.0"
}
`})
	_, err := ParseModule(root, RootModuleCall(root, "", nil))
	if err == nil || !strings.Contains(err.Error(), "Incompatible module") {
		t.Errorf("ParseModule error = %v, want Incompatible module", err)
	}
}

// TestSetTerraformVersion_Arguments: a version that does not parse and a
// version without a host are errors that leave the setting as it was; an
// empty version unsets; a prerelease checks by its core.
func TestSetTerraformVersion_Arguments(t *testing.T) {
	root := writeFiles(t, map[string]string{"versions.tf": `
terraform {
  required_version = ">= 1.16.0"
}
`})
	parse := func() error {
		_, err := ParseModule(root, RootModuleCall(root, "", nil))
		return err
	}

	setTerraformVersion(t, "Turf", "1.15.0")
	if err := parse(); err == nil {
		t.Fatal("1.15.0 set: >= 1.16.0 loaded")
	}

	if err := SetTerraformVersion("Turf", "one point sixteen"); err == nil || !strings.Contains(err.Error(), `invalid Terraform version "one point sixteen"`) {
		t.Errorf("an unparseable version: err = %v", err)
	}
	if err := SetTerraformVersion("", "1.16.0"); err == nil {
		t.Error("a version without a host: no error")
	}
	if err := parse(); err == nil {
		t.Error("a refused call changed the setting: >= 1.16.0 loaded")
	}

	if err := SetTerraformVersion("Turf", "1.16.0-beta1"); err != nil {
		t.Fatal(err)
	}
	if err := parse(); err != nil {
		t.Errorf("1.16.0-beta1 set: >= 1.16.0 refused: %v", err)
	}

	if err := SetTerraformVersion("Turf", "1.15.0"); err != nil {
		t.Fatal(err)
	}
	if err := SetTerraformVersion("", ""); err != nil {
		t.Fatal(err)
	}
	if err := parse(); err != nil {
		t.Errorf("unset: >= 1.16.0 refused: %v", err)
	}
}
