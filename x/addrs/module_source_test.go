// Copyright (c) The Turf Authors
// SPDX-License-Identifier: MPL-2.0

package addrs

import (
	"strings"
	"testing"
)

func TestParseOCIModuleSource(t *testing.T) {
	const digest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	for _, tc := range []struct {
		raw  string
		want OCIModuleSource
		pkg  string
	}{
		{"oci://example.com/acme/network", OCIModuleSource{Repository: "example.com/acme/network"},
			"oci://example.com/acme/network"},
		{"oci://example.com:5000/acme/network?tag=v1", OCIModuleSource{Repository: "example.com:5000/acme/network", Tag: "v1"},
			"oci://example.com:5000/acme/network?tag=v1"},
		{"oci://example.com/acme/network//stacks/prod?digest=" + digest,
			OCIModuleSource{Repository: "example.com/acme/network", Subdir: "stacks/prod", Digest: digest},
			"oci://example.com/acme/network?digest=" + digest},
	} {
		got, err := ParseOCIModuleSource(tc.raw)
		if err != nil {
			t.Errorf("%s: %v", tc.raw, err)
			continue
		}
		if got != tc.want {
			t.Errorf("%s parsed to %+v, want %+v", tc.raw, got, tc.want)
		}
		if got.Package() != tc.pkg {
			t.Errorf("%s: package %s, want %s", tc.raw, got.Package(), tc.pkg)
		}
		if got.String() != tc.raw {
			t.Errorf("%s spelled again as %s", tc.raw, got.String())
		}
	}

	for raw, want := range map[string]string{
		"./local":          "not an oci:// module source",
		"acme/network/aws": "not an oci:// module source",
		"git::https://example.com/acme/network.git":              "not an oci:// module source",
		"oci://example.com":                                      "names no registry repository",
		"oci://example.com/acme/network?tag=":                    "tag argument must not be empty",
		"oci://example.com/acme/network?digest=sha256:1":         "invalid digest",
		"oci://example.com/acme/network?ref=v1":                  `unsupported argument "ref"`,
		"oci://example.com/acme/network?tag=a&tag=b":             `too many "tag" arguments`,
		"oci://example.com/acme/network?tag=v1&digest=" + digest: "cannot set both",
		"oci://example.com/acme/network//../up?tag=v1":           "leads outside of the module package",
	} {
		if got, err := ParseOCIModuleSource(raw); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %+v, %v; want an error holding %q", raw, got, err, want)
		}
	}
}
