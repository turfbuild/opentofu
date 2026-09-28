// Copyright (c) The Turf Authors
// SPDX-License-Identifier: MPL-2.0

package configs

import (
	"fmt"
	"strings"
	"sync/atomic"

	hcVersion "github.com/hashicorp/go-version"
	"github.com/hashicorp/hcl/v2"
)

// hostTerraformVersion is a downstream host's answer for required_version in
// a Terraform file: the Terraform version the host is compatible with, and
// the host's name for the diagnostic.
type hostTerraformVersion struct {
	host    string
	version *hcVersion.Version
}

// hostTerraform is the process-wide setting [SetHostTerraformVersion] stores.
// Nil, as in OpenTofu itself, keeps upstream's behaviour.
var hostTerraform atomic.Pointer[hostTerraformVersion]

// SetHostTerraformVersion sets the Terraform version a downstream host is
// compatible with, and the host's name as its diagnostics spell it.
//
// OpenTofu checks a required_version argument only in a .tofu or .tofu.json
// file, against its own version, and ignores one in a .tf or .tf.json file on
// the assumption that it constrains its predecessor. A host that stands in
// for that predecessor answers the other half: with a version set, a
// required_version in a .tf or .tf.json file that excludes it refuses the
// module, as an excluded OpenTofu version does in a .tofu file. The .tofu
// check and the language block's compatible_with are unaffected, and so is
// every other file (a Turf overlay, a test file).
//
// The check compares against the version's core, as Terraform compares
// against its own. A nil version unsets, which is upstream's behaviour. The
// setting is process-wide and is read at each file load: set it before
// loading any configuration.
func SetHostTerraformVersion(host string, version *hcVersion.Version) {
	if version == nil {
		hostTerraform.Store(nil)
		return
	}
	hostTerraform.Store(&hostTerraformVersion{host: host, version: version.Core()})
}

// isTerraformConfigFile reports whether path names a Terraform configuration
// file proper, .tf or .tf.json: not a .tofu file, a Turf overlay or a test
// file.
func isTerraformConfigFile(path string) bool {
	return strings.HasSuffix(path, tfExt) || strings.HasSuffix(path, tfJSONExt)
}

// checkHostTerraformVersionRequirement is [checkVersionRequirements] for a
// "terraform" block outside an OpenTofu-specific file. It returns nothing
// unless a host set its Terraform version ([SetHostTerraformVersion]) and
// the block is in a .tf or .tf.json file; otherwise it returns an error
// diagnostic if the block's required_version excludes that version.
func checkHostTerraformVersionRequirement(block *hcl.Block) hcl.Diagnostics {
	host := hostTerraform.Load()
	if host == nil || !isTerraformConfigFile(block.DefRange.Filename) {
		return nil
	}

	content, _, diags := block.Body.PartialContent(configFileLegacyVersionConstraintSniffSchema)
	attr, exists := content.Attributes["required_version"]
	if !exists {
		return diags
	}

	constraint, constraintDiags := decodeVersionConstraint(attr)
	diags = append(diags, constraintDiags...)
	if constraintDiags.HasErrors() {
		return diags
	}

	// Terraform refuses a prerelease in the constraint, as OpenTofu does
	// (validateOpenTofuCoreVersionConstraint), whose words name OpenTofu.
	valid := true
	for _, required := range constraint.Required {
		if required.Prerelease() {
			valid = false
			diags = diags.Append(&hcl.Diagnostic{
				Severity: hcl.DiagError,
				Summary:  "Invalid required_version constraint",
				Detail: fmt.Sprintf(
					"Prerelease version constraints are not supported: %s. Remove the prerelease information from the constraint. Prerelease versions of Terraform will match constraints using their version core only.",
					required.String(),
				),
				Subject: constraint.DeclRange.Ptr(),
			})
		}
	}

	if valid && !constraint.Required.Check(host.version) {
		diags = diags.Append(&hcl.Diagnostic{
			Severity: hcl.DiagError,
			Summary:  "Incompatible module",
			Detail: fmt.Sprintf(
				"This module's required_version excludes Terraform v%s, the Terraform version %s is compatible with.\n\nTo proceed, update this version constraint. Version constraints are normally set for good reason, so updating the constraint may lead to other errors or unexpected behavior.",
				host.version.String(), host.host,
			),
			Subject: constraint.DeclRange.Ptr(),
			// [finalizeModuleLoadDiagnostics] discards every other
			// diagnostic beside this one, as for the OpenTofu case.
			Extra: incompatibleModuleDiagnosticExtra{},
		})
	}
	return diags
}
