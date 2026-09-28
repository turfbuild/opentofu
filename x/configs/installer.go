// Copyright (c) The Turf Authors
// SPDX-License-Identifier: MPL-2.0

package configs

import (
	"context"
	"fmt"
	"os"
	"runtime/trace"

	version "github.com/hashicorp/go-version"
	"github.com/opentofu/opentofu/internal/command/cliconfig"
	"github.com/opentofu/opentofu/internal/command/cliconfig/ociauthconfig"
	"github.com/opentofu/opentofu/internal/configs/configload"
	"github.com/opentofu/opentofu/internal/getmodules"
	"github.com/opentofu/opentofu/internal/initwd"
	"github.com/opentofu/opentofu/internal/oci"
	"github.com/opentofu/opentofu/internal/registry"
	"github.com/opentofu/svchost/disco"
)

// traceModuleHooks logs each module download/install into the execution trace
// (runtime/trace) so `go tool trace` shows which modules a registry install
// resolved and fetched, and where the time went. Download fires only for
// modules pulled from a remote source (the registry/git/http hit); Install
// fires for every module including local ones. Embeds the no-op impl so new
// hook methods added upstream keep compiling. Inert when tracing is off.
type traceModuleHooks struct {
	initwd.ModuleInstallHooksImpl
	ctx context.Context
}

func (h traceModuleHooks) Download(moduleAddr, packageAddr string, _ *version.Version) {
	trace.Log(h.ctx, "module.download", moduleAddr+" <- "+packageAddr)
}

func (h traceModuleHooks) Install(moduleAddr string, _ *version.Version, _ string) {
	trace.Log(h.ctx, "module.install", moduleAddr)
}

// Installer wraps OpenTofu's module installer to download and install
// modules referenced by module blocks in HCL configuration.
type Installer struct {
	modsDir   string
	loader    configload.Loader
	installer *initwd.ModuleInstaller
}

// NewInstallerFS creates a module installer that downloads modules into
// modulesDir, creating it if it does not exist.
//
// services carries the host credentials used to reach a module registry; pass
// the same object the rest of the host uses (see x/cliconfig.NewServiceDiscovery)
// so a private registry authenticates. It is the same credential set that
// reaches provider registries and the `remote`-protocol backends — one host,
// one token. A nil services falls back to anonymous discovery, which reaches
// public registries only.
//
// An oci: package, whether a direct source or the download location a
// registry module resolves to, authenticates with the CLI configuration's OCI
// credentials policy (oci_credentials, oci_default_credentials and the
// ambient credentials it discovers), as tofu has it. The configuration is read
// at the first such fetch, not here, and again at each one after it. A
// configuration in error, or a TF_CLI_CONFIG_FILE (or TERRAFORM_CONFIG) that
// cannot be opened, refuses that fetch and leaves every other source
// unaffected. Credentials are fixed per repository for the life of the
// process: OpenTofu caches the client it builds for a registry repository,
// credentials and all, and reuses it.
//
// fs is the filesystem the installer reads the module blocks through; nil is
// the real OS filesystem. A non-nil FS must pass real-disk reads through (a
// union whose base is the OS filesystem): go-getter still writes installed
// packages and the module manifest to the real filesystem, and they are read
// back through the union base. Use it when the module blocks to install live
// in a caller-composed view rather than plain files.
func NewInstallerFS(ctx context.Context, modulesDir string, services *disco.Disco, fs FS) (*Installer, error) {
	if err := os.MkdirAll(modulesDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create modules directory: %w", err)
	}
	loader, err := configload.NewLoader(&configload.Config{
		ModulesDir:   modulesDir,
		FS:           fs,
		FSCanInstall: fs != nil,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create config loader: %w", err)
	}

	// A nil services is what registry.NewClient itself substitutes an anonymous
	// disco for, so it is passed through rather than filled in here.
	regClient := registry.NewClient(ctx, services, nil)

	// Module *packages* (git, https, S3, OCI) are fetched by go-getter, which
	// takes its credentials from the environment and from the source address
	// rather than from service discovery. Only the registry protocol —
	// resolving a registry address to a package address — authenticates through
	// services. An oci: package, direct or a registry module's download
	// location, authenticates through the fetcher environment instead, with
	// the CLI configuration's OCI credentials policy, read at the first such
	// fetch; credentials are then fixed per repository for the life of the
	// process.
	fetcher := getmodules.NewPackageFetcher(ctx, ociPackageEnvironment{})

	inst := initwd.NewModuleInstaller(modulesDir, loader, regClient, fetcher)

	return &Installer{
		modsDir:   modulesDir,
		loader:    loader,
		installer: inst,
	}, nil
}

// ociPackageEnvironment restates cmd/tofu's modulePackageFetcherEnvironment
// (cmd/tofu/module_source.go), which a library host cannot import: the
// repository store an oci: module package is fetched through, authenticated
// with the CLI configuration's OCI credentials policy.
type ociPackageEnvironment struct{}

// OCIRepositoryStore implements getmodules.PackageFetcherEnvironment.
func (ociPackageEnvironment) OCIRepositoryStore(ctx context.Context, registryDomain, repositoryPath string) (getmodules.OCIRepositoryStore, error) {
	// As tofu has it, the policy is finalized only when a package is
	// actually fetched from a repository.
	policy, err := ociCredentialsPolicy(ctx)
	if err != nil {
		return nil, err
	}
	return oci.GetOCIRepositoryStore(ctx, registryDomain, repositoryPath, policy)
}

// ociCredentialsPolicy reads the CLI configuration (`~/.tofurc`,
// `~/.terraform.d/*.tfrc`, or the one file TF_CLI_CONFIG_FILE names) and
// finalizes its OCI credentials policy.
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
func ociCredentialsPolicy(ctx context.Context) (ociauthconfig.CredentialsConfigs, error) {
	config, diags := cliconfig.LoadConfig(ctx)
	if diags.HasErrors() {
		return ociauthconfig.CredentialsConfigs{}, fmt.Errorf("the CLI configuration is in error: %w", diags.Err())
	}
	if file := cliConfigFileOverride(); file != "" {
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

// cliConfigFileOverride is internal/command/cliconfig's function of the same
// name: the one CLI configuration file the environment names, if any.
func cliConfigFileOverride() string {
	if file := os.Getenv("TF_CLI_CONFIG_FILE"); file != "" {
		return file
	}
	return os.Getenv("TERRAFORM_CONFIG")
}

// InstallModules downloads and installs all modules referenced by the configuration
// in rootDir. This is equivalent to `tofu init` for module installation.
//
// call supplies the values that statically-evaluated positions resolve
// against — a module source or version may itself reference var.* — so build
// it with RootModuleCall.
func (inst *Installer) InstallModules(ctx context.Context, rootDir string, call StaticModuleCall) error {
	defer trace.StartRegion(ctx, "registry.ModuleInstall").End()
	_, diags := inst.installer.InstallModules(
		ctx,
		rootDir,
		"",    // testsDir — not needed
		false, // upgrade — don't force re-download
		false, // installErrsOnly — report all errors
		traceModuleHooks{ctx: ctx},
		call,
	)
	if diags.HasErrors() {
		// Return the first error
		for _, diag := range diags {
			if diag.Severity().String() == "Error" {
				return fmt.Errorf("module installation failed: %s", diag.Description().Detail)
			}
		}
		return fmt.Errorf("module installation failed")
	}

	// Refresh the loader's module manifest so LoadConfig can find installed modules
	if err := inst.loader.RefreshModules(); err != nil {
		return fmt.Errorf("failed to refresh module manifest: %w", err)
	}

	return nil
}
