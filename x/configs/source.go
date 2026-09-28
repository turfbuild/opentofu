// Copyright (c) The Turf Authors
// SPDX-License-Identifier: MPL-2.0

package configs

import (
	"context"
	"fmt"

	"github.com/opentofu/opentofu/internal/getmodules"
	xaddrs "github.com/opentofu/opentofu/x/addrs"
)

// ResolveModuleSource pins an "oci:" module source address to the image
// manifest it selects now: the address with its tag (or no argument, "latest")
// replaced by the manifest's digest, its subdirectory kept. An address that
// already names a digest is asked of the repository too, and returned as it
// is.
//
// For a host that names one package to several processes, or to one process
// more than once: a tag may select another manifest by the next fetch, a
// digest cannot. It authenticates as a module install does (NewInstallerFS):
// the CLI configuration's OCI credentials policy, read now, and fixed per
// repository for the life of the process.
func ResolveModuleSource(ctx context.Context, source string) (string, error) {
	src, err := xaddrs.ParseOCIModuleSource(source)
	if err != nil {
		return "", err
	}
	digest, err := getmodules.ResolveOCIPackageDigest(ctx, src.Package(), ociPackageEnvironment{})
	if err != nil {
		return "", fmt.Errorf("resolving %s: %w", source, err)
	}
	src.Tag, src.Digest = "", digest
	return src.String(), nil
}

// FetchModulePackage fetches the whole package of an "oci:" module source
// address into dir, and returns the directory inside it the address's
// subdirectory selects (dir itself when it names none).
//
// It is the fetch `tofu init` makes for a module block with that source
// (initwd's installGoGetterModule): the package extracted as it is, hidden
// files included, with everything beside the selected subdirectory, so a
// module there can call a sibling by a relative path. It is not `tofu init
// -from-module`, which copies only the subdirectory and leaves hidden files
// out, the dependency lock file among them.
//
// Each call fetches: OpenTofu's package fetcher answers a second request for
// an address by copying the directory its first one filled, which a host may
// since have moved or removed, so every call here builds a fetcher of its
// own. dir is created if absent, and should hold nothing. The credentials are
// ResolveModuleSource's.
func FetchModulePackage(ctx context.Context, source, dir string) (string, error) {
	src, err := xaddrs.ParseOCIModuleSource(source)
	if err != nil {
		return "", err
	}
	fetcher := getmodules.NewPackageFetcher(ctx, ociPackageEnvironment{})
	if err := fetcher.FetchPackage(ctx, dir, src.Package()); err != nil {
		return "", err
	}
	return getmodules.ExpandSubdirGlobs(dir, src.Subdir)
}
