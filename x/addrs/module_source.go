// Copyright (c) The Turf Authors
// SPDX-License-Identifier: MPL-2.0

package addrs

import (
	"fmt"
	"net/url"
	"strings"

	ociDigest "github.com/opencontainers/go-digest"

	"github.com/opentofu/opentofu/internal/addrs"
)

// OCIModuleSource is an "oci:" module source address taken apart:
//
//	oci://<repository>[//<subdir>][?tag=<tag> | ?digest=<digest>]
//
// It is what a module block's source, or `tofu init -from-module`, accepts for
// a module package in an OCI registry. At most one of Tag and Digest is set;
// with neither the address selects the tag "latest".
type OCIModuleSource struct {
	// Repository is the registry's domain name (with its port, when the
	// address gives one) and the repository's path: "example.com/acme/network".
	Repository string
	// Subdir selects a directory inside the package, slash-separated; empty is
	// the package's root.
	Subdir string
	// Tag and Digest are the address's arguments of those names.
	Tag    string
	Digest string
}

// ParseOCIModuleSource parses raw as an "oci:" module source address. Any
// other source, a local path, a registry address or another getter's, is an
// error.
//
// The arguments are held to the rules OpenTofu's getter applies when it
// fetches (internal/getmodules, ociDistributionGetter.resolveManifestDescriptor):
// only tag and digest, each at most once and not empty, never both, and a
// digest in the OCI form. The repository reference and a tag's spelling are
// checked when the address is resolved or fetched.
func ParseOCIModuleSource(raw string) (OCIModuleSource, error) {
	parsed, err := addrs.ParseModuleSource(raw)
	if err != nil {
		return OCIModuleSource{}, err
	}
	remote, ok := parsed.(addrs.ModuleSourceRemote)
	if !ok || !strings.HasPrefix(remote.Package.String(), "oci://") {
		return OCIModuleSource{}, fmt.Errorf("%q is not an oci:// module source address", raw)
	}
	u, err := url.Parse(remote.Package.String())
	if err != nil {
		return OCIModuleSource{}, fmt.Errorf("invalid oci source address: %w", err)
	}
	src := OCIModuleSource{
		Repository: u.Host + u.Path,
		Subdir:     remote.Subdir,
	}
	if u.Host == "" || strings.Trim(u.Path, "/") == "" {
		return OCIModuleSource{}, fmt.Errorf("%q names no registry repository", raw)
	}
	for name, values := range u.Query() {
		if len(values) > 1 {
			return OCIModuleSource{}, fmt.Errorf("too many %q arguments", name)
		}
		switch value := values[0]; name {
		case "tag":
			if value == "" {
				return OCIModuleSource{}, fmt.Errorf("tag argument must not be empty")
			}
			src.Tag = value
		case "digest":
			if value == "" {
				return OCIModuleSource{}, fmt.Errorf("digest argument must not be empty")
			}
			if _, err := ociDigest.Parse(value); err != nil {
				return OCIModuleSource{}, fmt.Errorf("invalid digest: %w", err)
			}
			src.Digest = value
		default:
			return OCIModuleSource{}, fmt.Errorf("unsupported argument %q", name)
		}
	}
	if src.Tag != "" && src.Digest != "" {
		return OCIModuleSource{}, fmt.Errorf("cannot set both \"tag\" and \"digest\" arguments")
	}
	return src, nil
}

// Package is the address of the whole package, without the subdirectory: what
// OpenTofu's package fetcher is given.
func (s OCIModuleSource) Package() string {
	base := "oci://" + s.Repository
	switch {
	case s.Digest != "":
		return base + "?digest=" + s.Digest
	case s.Tag != "":
		return base + "?tag=" + s.Tag
	}
	return base
}

// String is the address as a module block's source spells it, the
// subdirectory before the arguments.
func (s OCIModuleSource) String() string {
	return addrs.ModuleSourceRemote{Package: addrs.ModulePackage(s.Package()), Subdir: s.Subdir}.String()
}
