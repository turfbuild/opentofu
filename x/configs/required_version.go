// Copyright (c) The Turf Authors
// SPDX-License-Identifier: MPL-2.0

package configs

import (
	"errors"
	"fmt"

	goversion "github.com/hashicorp/go-version"

	"github.com/opentofu/opentofu/internal/configs"
)

// SetTerraformVersion sets the Terraform version the host is compatible with,
// and the host's name as a diagnostic spells it ("Turf").
//
// OpenTofu checks a module's required_version only in a .tofu or .tofu.json
// file, against its own version, and ignores one in a .tf or .tf.json file as
// a constraint on Terraform. With a version set here, a required_version in a
// .tf or .tf.json file that excludes it fails the load with "Incompatible
// module", as an excluded OpenTofu version does in a .tofu file, in the root
// module and in every module called beneath it. A prerelease in such a
// constraint is refused, as Terraform refuses it. The .tofu check, the
// language block's compatible_with and a Turf overlay file are unaffected.
//
// version is compared by its core ("1.16.0-beta1" checks as 1.16.0), as
// Terraform compares its own. One that does not parse is an error, and so is
// an empty host beside a version; neither changes the setting. An empty
// version unsets, and unset is upstream's behaviour: the constraint is
// ignored.
//
// The setting is process-wide, and a load reads it at each file: call this
// once, before loading any configuration.
func SetTerraformVersion(host, version string) error {
	if version == "" {
		configs.SetHostTerraformVersion("", nil)
		return nil
	}
	if host == "" {
		return errors.New("a Terraform version needs the name of the host that is compatible with it")
	}
	v, err := goversion.NewVersion(version)
	if err != nil {
		return fmt.Errorf("invalid Terraform version %q: %w", version, err)
	}
	configs.SetHostTerraformVersion(host, v)
	return nil
}
