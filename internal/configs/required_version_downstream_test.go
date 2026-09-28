// Copyright (c) The Turf Authors
// SPDX-License-Identifier: MPL-2.0

package configs

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"testing"

	hcVersion "github.com/hashicorp/go-version"
	"github.com/hashicorp/hcl/v2"

	"github.com/opentofu/opentofu/version"
)

// setHostTerraformVersionForTesting sets the process-wide host Terraform
// version for one test and unsets it afterwards. A test that calls it must
// not run in parallel.
func setHostTerraformVersionForTesting(t *testing.T, host, v string) {
	t.Helper()
	SetHostTerraformVersion(host, hcVersion.Must(hcVersion.NewVersion(v)))
	t.Cleanup(func() { SetHostTerraformVersion("", nil) })
}

const hostTerraformIncompatibleDetail = "This module's required_version excludes Terraform v1.16.0, the Terraform version Turf is compatible with.\n\nTo proceed, update this version constraint. Version constraints are normally set for good reason, so updating the constraint may lead to other errors or unexpected behavior."

// assertOnlyIncompatibleModule checks diags is exactly one "Incompatible
// module" error with the given detail, marked as [finalizeModuleLoadDiagnostics]
// expects, on a subject in wantFile.
func assertOnlyIncompatibleModule(t *testing.T, diags hcl.Diagnostics, wantDetail, wantFile string) {
	t.Helper()
	if len(diags) != 1 {
		t.Fatalf("got %d diagnostics, want exactly one:\n%s", len(diags), diags)
	}
	diag := diags[0]
	if diag.Severity != hcl.DiagError || diag.Summary != "Incompatible module" {
		t.Errorf("got %q (severity %d), want the error \"Incompatible module\"", diag.Summary, diag.Severity)
	}
	if diag.Detail != wantDetail {
		t.Errorf("wrong detail\n got: %s\nwant: %s", diag.Detail, wantDetail)
	}
	if _, ok := diag.Extra.(incompatibleModuleDiagnosticExtra); !ok {
		t.Errorf("Extra is %#v, want incompatibleModuleDiagnosticExtra", diag.Extra)
	}
	if diag.Subject == nil || diag.Subject.Filename != wantFile {
		t.Errorf("subject is %v, want a range in %s", diag.Subject, wantFile)
	}
}

// TestHostTerraformVersion_TerraformFiles: with a host's Terraform version
// set, required_version in a .tf or .tf.json file is checked against it. A
// constraint that excludes it refuses the module and drops the file's other
// diagnostics (an unknown block here), as the .tofu case does; one that
// admits it loads.
func TestHostTerraformVersion_TerraformFiles(t *testing.T) {
	setHostTerraformVersionForTesting(t, "Turf", "1.16.0")

	refused := map[string]string{
		"mod/versions.tf": `
terraform {
  required_version = ">= 99.0.0"
}

construct_from_the_future "x" {}
`,
		"mod/versions.tf.json": `{
  "terraform": {"required_version": ">= 99.0.0"},
  "construct_from_the_future": {"x": {}}
}`,
		"mod/versions_override.tf": `
terraform {
  required_version = "< 1.16.0"
}
`,
	}
	for name, content := range refused {
		t.Run("refused/"+path.Base(name), func(t *testing.T) {
			parser := testParser(map[string]string{name: content})
			_, diags := parser.LoadConfigDir("mod")
			assertOnlyIncompatibleModule(t, diags, hostTerraformIncompatibleDetail, name)
			subject := diags[0].Subject
			if got := content[subject.Start.Byte:subject.End.Byte]; !strings.Contains(got, "required_version") {
				t.Errorf("the subject is %q, want the required_version argument", got)
			}
		})
	}

	for _, constraint := range []string{">= 1.16.0", ">= 1.5.0", "~> 1.16", ">= 1.5.0, < 2.0.0"} {
		t.Run("admitted/"+constraint, func(t *testing.T) {
			parser := testParser(map[string]string{
				"mod/versions.tf":      fmt.Sprintf("terraform {\n  required_version = %q\n}\n", constraint),
				"mod/versions.tf.json": fmt.Sprintf(`{"terraform": {"required_version": %q}}`, constraint),
			})
			mod, diags := parser.LoadConfigDir("mod")
			assertNoDiagnostics(t, diags)
			if mod == nil {
				t.Fatal("no module")
			}
		})
	}
}

// TestHostTerraformVersion_Prerelease: a prerelease in a .tf file's
// constraint is refused in Terraform's words, not OpenTofu's, and without the
// incompatibility mark; a host's own prerelease version checks by its core.
func TestHostTerraformVersion_Prerelease(t *testing.T) {
	setHostTerraformVersionForTesting(t, "Turf", "1.16.0-beta1")

	parser := testParser(map[string]string{"mod/versions.tf": `
terraform {
  required_version = ">= 1.5.0-beta1"
}
`})
	_, diags := parser.LoadConfigDir("mod")
	if len(diags) != 1 {
		t.Fatalf("got %d diagnostics, want exactly one:\n%s", len(diags), diags)
	}
	if got, want := diags[0].Summary, "Invalid required_version constraint"; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
	if got, want := diags[0].Detail, "Prerelease version constraints are not supported: >= 1.5.0-beta1. Remove the prerelease information from the constraint. Prerelease versions of Terraform will match constraints using their version core only."; got != want {
		t.Errorf("wrong detail\n got: %s\nwant: %s", got, want)
	}
	if isIncompatibleModuleDiagnostic(diags[0]) {
		t.Error("an invalid constraint is marked as an incompatible module")
	}

	parser = testParser(map[string]string{"mod/versions.tf": `
terraform {
  required_version = ">= 1.16.0"
}
`})
	_, diags = parser.LoadConfigDir("mod")
	assertNoDiagnostics(t, diags)
}

// TestHostTerraformVersion_TofuFilesUnaffected: a .tofu file's
// required_version is still checked against OpenTofu's version and never
// against the host's Terraform version, in both directions.
func TestHostTerraformVersion_TofuFilesUnaffected(t *testing.T) {
	setHostTerraformVersionForTesting(t, "Turf", "1.16.0")

	t.Run("refused against OpenTofu", func(t *testing.T) {
		for _, name := range []string{"mod/versions.tofu", "mod/versions.tofu.json"} {
			content := "terraform {\n  required_version = \">= 99.0.0\"\n}\n"
			if strings.HasSuffix(name, ".json") {
				content = `{"terraform": {"required_version": ">= 99.0.0"}}`
			}
			parser := testParser(map[string]string{name: content})
			_, diags := parser.LoadConfigDir("mod")
			wantDetail := fmt.Sprintf("This module is not compatible with OpenTofu v%s.\n\nTo proceed, either choose another supported OpenTofu version or update this version constraint. Version constraints are normally set for good reason, so updating the constraint may lead to other errors or unexpected behavior.", version.SemVer)
			assertOnlyIncompatibleModule(t, diags, wantDetail, name)
		}
	})

	t.Run("admitted where Terraform's version is excluded", func(t *testing.T) {
		// OpenTofu's own version exactly: it admits OpenTofu and excludes
		// Terraform 1.16.0, which a .tofu file does not answer to.
		constraint := "= " + version.SemVer.String()
		if hcVersion.MustConstraints(hcVersion.NewConstraint(constraint)).Check(hcVersion.Must(hcVersion.NewVersion("1.16.0"))) {
			t.Skipf("OpenTofu's version is 1.16.0 itself; %q no longer tells the two apart", constraint)
		}
		parser := testParser(map[string]string{
			"mod/versions.tofu": fmt.Sprintf("terraform {\n  required_version = %q\n}\n", constraint),
		})
		_, diags := parser.LoadConfigDir("mod")
		assertNoDiagnostics(t, diags)
	})

	t.Run("a .tofu file shadows its .tf twin", func(t *testing.T) {
		parser := testParser(map[string]string{
			"mod/versions.tf":   "terraform {\n  required_version = \">= 99.0.0\"\n}\n",
			"mod/versions.tofu": "terraform {\n  required_version = \">= 1.0.0\"\n}\n",
		})
		_, diags := parser.LoadConfigDir("mod")
		assertNoDiagnostics(t, diags)
	})
}

// TestHostTerraformVersion_OtherFilesUnchecked: only .tf and .tf.json files
// answer to the host's Terraform version. A Turf overlay's required_version
// stays ignored, and so does a test file's terraform block.
func TestHostTerraformVersion_OtherFilesUnchecked(t *testing.T) {
	setHostTerraformVersionForTesting(t, "Turf", "1.16.0")

	parser := testParser(map[string]string{
		"mod/main.tf": `
resource "null_resource" "web" {}
`,
		"mod/gates.turf.hcl": `
terraform {
  required_version = ">= 99.0.0"
}
`,
		"mod/more.turf.json": `{"terraform": {"required_version": ">= 99.0.0"}}`,
	})
	mod, diags := parser.LoadConfigDir("mod")
	assertNoDiagnostics(t, diags)
	if mod == nil {
		t.Fatal("no module")
	}

	for _, name := range []string{"x.tf", "x.tf.json"} {
		if !isTerraformConfigFile(name) {
			t.Errorf("isTerraformConfigFile(%q) = false, want true", name)
		}
	}
	for _, name := range []string{
		"x.tofu", "x.tofu.json", "x.turf.hcl", "x.turf.json",
		"x.tftest.hcl", "x.tftest.json", "x.tofutest.hcl", "x.tfvars", "x.tf.bak", "x.hcl", "x.json",
	} {
		if isTerraformConfigFile(name) {
			t.Errorf("isTerraformConfigFile(%q) = true, want false", name)
		}
	}
}

// TestHostTerraformVersion_ChildModule: a child module's .tf file is refused
// through a whole configuration load, the root admitting the version.
func TestHostTerraformVersion_ChildModule(t *testing.T) {
	setHostTerraformVersionForTesting(t, "Turf", "1.16.0")

	parser := testParser(map[string]string{
		"root/main.tf": `
terraform {
  required_version = ">= 1.5.0"
}

module "child" {
  source = "./child"
}
`,
		"root/child/versions.tf": `
terraform {
  required_version = ">= 99.0.0"
}

construct_from_the_future "x" {}
`,
	})
	mod, diags := parser.LoadConfigDir("root")
	assertNoDiagnostics(t, diags)

	_, diags = BuildConfig(t.Context(), mod, RootModuleCallForTesting(), ModuleWalkerFunc(
		func(_ context.Context, req *ModuleRequest) (*Module, *hcVersion.Version, hcl.Diagnostics) {
			mod, modDiags := parser.LoadConfigDir(path.Join("root", req.SourceAddr.String()))
			return mod, nil, modDiags
		}, parser.LoadSymbolFilesInDir,
	))
	assertOnlyIncompatibleModule(t, diags, hostTerraformIncompatibleDetail, "root/child/versions.tf")
}

// TestHostTerraformVersion_Unset: with no host version, as in OpenTofu
// itself, a .tf file's required_version is ignored. These are upstream's own
// fixtures; set, the same files are refused, and unsetting restores upstream's
// answer.
func TestHostTerraformVersion_Unset(t *testing.T) {
	const file = "testdata/valid-files/required-version-ignored.tf"
	const dir = "testdata/valid-modules/predecessor-version-constraints-ignored"

	load := func() (fileDiags, dirDiags hcl.Diagnostics) {
		parser := NewParser(nil)
		_, fileDiags = parser.LoadConfigFile(file)
		_, dirDiags = parser.LoadConfigDir(dir)
		return fileDiags, dirDiags
	}

	fileDiags, dirDiags := load()
	assertNoDiagnostics(t, fileDiags)
	assertNoDiagnostics(t, dirDiags)

	setHostTerraformVersionForTesting(t, "Turf", "1.16.0")
	fileDiags, dirDiags = load()
	if !fileDiags.HasErrors() || !isIncompatibleModuleDiagnostic(fileDiags[0]) {
		t.Errorf("%s loaded with the version set; want it refused: %s", file, fileDiags)
	}
	assertOnlyIncompatibleModule(t, dirDiags, hostTerraformIncompatibleDetail,
		filepath.Join(dir, "predecessor-version-constraints-ignored.tf"))

	SetHostTerraformVersion("", nil)
	fileDiags, dirDiags = load()
	assertNoDiagnostics(t, fileDiags)
	assertNoDiagnostics(t, dirDiags)
}
