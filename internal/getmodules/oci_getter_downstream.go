// Copyright (c) The Turf Authors
// SPDX-License-Identifier: MPL-2.0

package getmodules

import (
	"context"
	"fmt"
	"net/url"
)

// ResolveOCIPackageDigest reports the digest of the image manifest an "oci:"
// module package address selects, without fetching the package: the address's
// own digest argument, or the manifest its tag ("latest" when it names
// neither) selects in the repository now.
//
// It is the first half of the getter's own Get: the same repository reference,
// the same query arguments and the same refusals, including that of an object
// that is not an image manifest. The artifact type and the layers are checked
// only when the package is fetched, as they are there.
//
// For a downstream host that pins a package it will fetch again elsewhere:
// FetchPackage reports no digest, and a tag may name another manifest by the
// next fetch. packageAddr is an addrs.ModulePackage's string, as FetchPackage
// takes it; env is the environment a PackageFetcher is built with.
func ResolveOCIPackageDigest(ctx context.Context, packageAddr string, env PackageFetcherEnvironment) (string, error) {
	u, err := url.Parse(packageAddr)
	if err != nil {
		return "", fmt.Errorf("invalid oci source address: %w", err)
	}
	g := &ociDistributionGetter{
		getOCIRepositoryStore: preparePackageFetcherEnvironment(env).OCIRepositoryStore,
	}
	ref, err := g.resolveRepositoryRef(u)
	if err != nil {
		return "", err
	}
	store, err := g.getOCIRepositoryStore(ctx, ref.Registry, ref.Repository)
	if err != nil {
		return "", fmt.Errorf("configuring client for %s: %w", ref, err)
	}
	desc, err := g.resolveManifestDescriptor(ctx, ref, u.Query(), store)
	if err != nil {
		return "", err
	}
	return desc.Digest.String(), nil
}
