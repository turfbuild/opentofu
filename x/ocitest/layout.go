// Copyright (c) The Turf Authors
// SPDX-License-Identifier: MPL-2.0

package ocitest

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	ociDigest "github.com/opencontainers/go-digest"
	ociSpecs "github.com/opencontainers/image-spec/specs-go"
	ociv1 "github.com/opencontainers/image-spec/specs-go/v1"
)

// The artifact and media types OpenTofu installs from. They restate unexported
// constants: internal/getmodules' ociIndexManifestArtifactType and
// goGetterDecompressorMediaTypes, and internal/getproviders'
// ociIndexManifestArtifactType, ociPackageManifestArtifactType and
// ociPackageMediaType.
const (
	moduleArtifactType         = "application/vnd.opentofu.modulepkg"
	providerArtifactType       = "application/vnd.opentofu.provider"
	providerTargetArtifactType = "application/vnd.opentofu.provider-target"
	zipMediaType               = "archive/zip"
)

// ModuleLayout writes an OCI image layout holding one module package: an
// image manifest of artifact type application/vnd.opentofu.modulepkg whose
// one layer is a zip of files (slash-separated paths to contents), tagged
// tag. It returns the layout directory and the manifest's digest, for a
// source address's ?digest= argument.
func ModuleLayout(t testing.TB, tag string, files map[string]string) (dir, digest string) {
	t.Helper()
	l := newLayout(t)
	layer := l.blob(zipMediaType, zipOf(t, files, 0o644))
	manifest := l.manifest(ociv1.MediaTypeImageManifest, ociv1.Manifest{
		Versioned:    ociSpecs.Versioned{SchemaVersion: 2},
		MediaType:    ociv1.MediaTypeImageManifest,
		ArtifactType: moduleArtifactType,
		Config:       l.emptyConfig(),
		Layers:       []ociv1.Descriptor{layer},
	})
	manifest.ArtifactType = moduleArtifactType
	manifest.Annotations = map[string]string{ociv1.AnnotationRefName: tag}
	l.index(manifest)
	return l.dir, manifest.Digest.String()
}

// ProviderLayout writes an OCI image layout holding one provider version for
// the running platform: an index of artifact type
// application/vnd.opentofu.provider, tagged with the version ("+" written
// "_"), listing one application/vnd.opentofu.provider-target image manifest
// whose one layer is a zip holding an executable terraform-provider-<typ>.
func ProviderLayout(t testing.TB, typ, version string) (dir string) {
	t.Helper()
	l := newLayout(t)
	exe := map[string]string{"terraform-provider-" + typ: "#!/bin/sh\n# " + typ + " " + version + "\n"}
	layer := l.blob(zipMediaType, zipOf(t, exe, 0o755))
	target := l.manifest(ociv1.MediaTypeImageManifest, ociv1.Manifest{
		Versioned:    ociSpecs.Versioned{SchemaVersion: 2},
		MediaType:    ociv1.MediaTypeImageManifest,
		ArtifactType: providerTargetArtifactType,
		Config:       l.emptyConfig(),
		Layers:       []ociv1.Descriptor{layer},
	})
	target.ArtifactType = providerTargetArtifactType
	target.Platform = &ociv1.Platform{OS: runtime.GOOS, Architecture: runtime.GOARCH}

	index := l.manifest(ociv1.MediaTypeImageIndex, ociv1.Index{
		Versioned:    ociSpecs.Versioned{SchemaVersion: 2},
		MediaType:    ociv1.MediaTypeImageIndex,
		ArtifactType: providerArtifactType,
		Manifests:    []ociv1.Descriptor{target},
	})
	index.ArtifactType = providerArtifactType
	index.Annotations = map[string]string{ociv1.AnnotationRefName: strings.ReplaceAll(version, "+", "_")}

	// The untagged target manifest is listed too, so the layout's store
	// resolves it as a manifest (with its media type) rather than as a blob.
	l.index(index, target)
	return l.dir
}

// layout is an OCI image layout being written.
type layout struct {
	t   testing.TB
	dir string
}

func newLayout(t testing.TB) *layout {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ociv1.ImageBlobsDir, "sha256"), 0o755); err != nil {
		t.Fatal(err)
	}
	l := &layout{t: t, dir: dir}
	l.writeJSON(ociv1.ImageLayoutFile, ociv1.ImageLayout{Version: ociv1.ImageLayoutVersion})
	return l
}

// blob stores content and describes it.
func (l *layout) blob(mediaType string, content []byte) ociv1.Descriptor {
	d := ociDigest.FromBytes(content)
	if err := os.WriteFile(filepath.Join(l.dir, ociv1.ImageBlobsDir, d.Algorithm().String(), d.Encoded()), content, 0o644); err != nil {
		l.t.Fatal(err)
	}
	return ociv1.Descriptor{MediaType: mediaType, Digest: d, Size: int64(len(content))}
}

// manifest stores an image manifest or index of mediaType and describes it.
func (l *layout) manifest(mediaType string, v any) ociv1.Descriptor {
	content, err := json.Marshal(v)
	if err != nil {
		l.t.Fatal(err)
	}
	return l.blob(mediaType, content)
}

// emptyConfig stores the empty JSON config an artifact manifest carries.
func (l *layout) emptyConfig() ociv1.Descriptor {
	return l.blob(ociv1.MediaTypeEmptyJSON, ociv1.DescriptorEmptyJSON.Data)
}

// index writes the layout's index.json.
func (l *layout) index(manifests ...ociv1.Descriptor) {
	l.writeJSON(ociv1.ImageIndexFile, ociv1.Index{
		Versioned: ociSpecs.Versioned{SchemaVersion: 2},
		MediaType: ociv1.MediaTypeImageIndex,
		Manifests: manifests,
	})
}

func (l *layout) writeJSON(name string, v any) {
	content, err := json.Marshal(v)
	if err != nil {
		l.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.dir, name), content, 0o644); err != nil {
		l.t.Fatal(err)
	}
}

// zipOf zips files, each with mode, in name order.
func zipOf(t testing.TB, files map[string]string, mode os.FileMode) []byte {
	t.Helper()
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, name := range names {
		hdr := &zip.FileHeader{Name: name, Method: zip.Deflate}
		hdr.SetMode(mode)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(files[name])); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
