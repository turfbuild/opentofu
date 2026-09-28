// Copyright (c) The Turf Authors
// SPDX-License-Identifier: MPL-2.0

// Package ocipolicy reads the CLI configuration's OCI credentials policy for
// the facade's OCI fetches: module packages (x/configs) and providers from an
// OCI mirror (x/providers). Each fetch reads it again, so a host that outlives
// a credentials change sees the change at its next fetch.
package ocipolicy

import (
	"context"
	"fmt"
	"os"

	"github.com/opentofu/opentofu/internal/command/cliconfig"
	"github.com/opentofu/opentofu/internal/command/cliconfig/ociauthconfig"
)

// Load reads the CLI configuration (`~/.tofurc`, `~/.terraform.d/*.tfrc`, or
// the one file TF_CLI_CONFIG_FILE names) and finalizes its OCI credentials
// policy.
//
// A configuration in error is refused, where tofu reports it and carries on.
// OCICredentialsPolicy is valid only on a configuration that validated (two
// oci_default_credentials blocks make it panic), and a block that fails to
// decode is dropped rather than kept: losing an oci_default_credentials block
// could silently re-enable ambient credentials, and losing an oci_credentials
// block could send a broader block's identity, or an ambient one, to the
// repository instead. For the same reason a TF_CLI_CONFIG_FILE (or
// TERRAFORM_CONFIG) naming a file that cannot be opened is refused, where tofu
// warns and reads no file at all.
//
// What Load cannot refuse is a file read while it is being rewritten in
// place: an empty file, or one cut off between two blocks, is a valid
// configuration that selects other credentials, for that one fetch. Whoever
// changes a configuration file under a running host replaces it in one step
// (a rename, as a Kubernetes volume and `docker login` do).
func Load(ctx context.Context) (ociauthconfig.CredentialsConfigs, error) {
	config, diags := cliconfig.LoadConfig(ctx)
	if diags.HasErrors() {
		return ociauthconfig.CredentialsConfigs{}, fmt.Errorf("the CLI configuration is in error: %w", diags.Err())
	}
	if file := CLIConfigFileOverride(); file != "" {
		// LoadConfig only warns, and goes on without the file.
		f, err := os.Open(file)
		if err != nil {
			return ociauthconfig.CredentialsConfigs{}, fmt.Errorf("the CLI configuration file the environment names cannot be opened: %w", err)
		}
		_ = f.Close()
	}
	policy, err := config.OCICredentialsPolicy(ctx)
	if err != nil {
		return ociauthconfig.CredentialsConfigs{}, fmt.Errorf("invalid credentials configuration for OCI registries: %w", err)
	}
	return policy, nil
}

// CLIConfigFileOverride is internal/command/cliconfig's cliConfigFileOverride:
// the one CLI configuration file the environment names, if any.
func CLIConfigFileOverride() string {
	if file := os.Getenv("TF_CLI_CONFIG_FILE"); file != "" {
		return file
	}
	return os.Getenv("TERRAFORM_CONFIG")
}
