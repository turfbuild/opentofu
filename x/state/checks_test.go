// Copyright (c) The Turf Authors
// SPDX-License-Identifier: MPL-2.0

package state

import (
	"strings"
	"testing"

	"github.com/opentofu/opentofu/internal/encryption"
	"github.com/opentofu/opentofu/internal/states/statefile"
)

// TestNewCheckResultsRoundTrips is the only assertion that matters for this
// shim: what goes in must come back out through OpenTofu's own statefile
// writer, unchanged. Anything else would be testing this file against itself.
func TestNewCheckResultsRoundTrips(t *testing.T) {
	in := []CheckResultInput{{
		ObjectKind: "var",
		ConfigAddr: "module.leaf.var.name",
		Status:     "pass",
		Objects: []CheckResultObjectInput{
			{ObjectAddr: `module.leaf[0].var.name`, Status: "pass"},
			{ObjectAddr: `module.leaf["dev"].var.name`, Status: "unknown"},
		},
	}, {
		ObjectKind: "var",
		ConfigAddr: "var.floor",
		Status:     "fail",
		Objects: []CheckResultObjectInput{
			{ObjectAddr: "var.floor", Status: "fail", FailureMessages: []string{"floor must be positive."}},
		},
	}, {
		ObjectKind: "resource",
		ConfigAddr: "terraform_data.node",
		Status:     "fail",
		Objects: []CheckResultObjectInput{
			{ObjectAddr: `terraform_data.node["n1"]`, Status: "pass"},
			{ObjectAddr: `terraform_data.node["n2"]`, Status: "fail", FailureMessages: []string{"A second rule.", "Node n2 does not exist."}},
		},
	}, {
		ObjectKind: "resource",
		ConfigAddr: "module.leaf.data.local_file.f",
		Status:     "unknown",
		Objects: []CheckResultObjectInput{
			{ObjectAddr: "module.leaf[1].data.local_file.f", Status: "unknown"},
		},
	}, {
		ObjectKind: "check",
		ConfigAddr: "check.healthy",
		Status:     "fail",
		Objects: []CheckResultObjectInput{
			{ObjectAddr: "check.healthy", Status: "fail", FailureMessages: []string{"It is not healthy."}},
		},
	}, {
		// A module named for the keyword, so the split takes the last one.
		ObjectKind: "check",
		ConfigAddr: "module.check.check.healthy",
		Status:     "unknown",
		Objects: []CheckResultObjectInput{
			{ObjectAddr: `module.check["a"].check.healthy`, Status: "unknown"},
			{ObjectAddr: `module.check["b"].check.healthy`, Status: "pass"},
		},
	}, {
		ObjectKind: "output",
		ConfigAddr: "module.leaf.output.url",
		Status:     "pass",
		Objects: []CheckResultObjectInput{
			{ObjectAddr: "module.leaf[0].output.url", Status: "pass"},
		},
	}, {
		// An empty expansion: a checkable with no objects at all.
		ObjectKind: "resource",
		ConfigAddr: "random_integer.zero",
		Status:     "pass",
	}}

	built, err := NewCheckResults(in)
	if err != nil {
		t.Fatalf("building: %v", err)
	}
	st := NewState()
	st.CheckResults = built

	enc := encryption.StateEncryptionDisabled()
	var buf strings.Builder
	if err := statefile.Write(statefile.New(st, "lineage", 1), &buf, enc); err != nil {
		t.Fatalf("writing the statefile: %v", err)
	}
	// The objects of an empty configuration object are written as null, as
	// OpenTofu's own walk writes them for a count of zero.
	if !strings.Contains(buf.String(), `"config_addr":"random_integer.zero","status":"pass","objects":null`) {
		t.Errorf("an empty configuration object is not written with null objects:\n%s", buf.String())
	}
	back, err := statefile.Read(strings.NewReader(buf.String()), enc)
	if err != nil {
		t.Fatalf("reading it back: %v", err)
	}
	got := back.State.CheckResults
	if got == nil || got.ConfigResults.Len() != len(in) {
		t.Fatalf("round-tripped %v configuration objects; want %d", got, len(in))
	}
	for _, want := range in {
		var found bool
		for _, elem := range got.ConfigResults.Elems {
			if elem.Key.String() != want.ConfigAddr {
				continue
			}
			found = true
			if wantStatus, _ := parseCheckStatus(want.Status); elem.Value.Status != wantStatus {
				t.Errorf("%s round-tripped status %s; want %s", want.ConfigAddr, elem.Value.Status, want.Status)
			}
			if elem.Value.ObjectResults.Len() != len(want.Objects) {
				t.Errorf("%s round-tripped %d objects; want %d",
					want.ConfigAddr, elem.Value.ObjectResults.Len(), len(want.Objects))
			}
			for _, obj := range want.Objects {
				var seen bool
				for _, oe := range elem.Value.ObjectResults.Elems {
					if oe.Key.String() == obj.ObjectAddr {
						seen = true
						if len(oe.Value.FailureMessages) != len(obj.FailureMessages) {
							t.Errorf("%s round-tripped %d failure message(s); want %d",
								obj.ObjectAddr, len(oe.Value.FailureMessages), len(obj.FailureMessages))
						}
					}
				}
				if !seen {
					t.Errorf("%s did not survive the round trip", obj.ObjectAddr)
				}
			}
		}
		if !found {
			t.Errorf("%s did not survive the round trip", want.ConfigAddr)
		}
	}
}

// TestNewCheckResultsRefuses pins the refusals, because each one is a
// corruption caught here instead of a statefile that fails to decode a run
// later.
func TestNewCheckResultsRefuses(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   CheckResultInput
		want string
	}{
		{"an unknown kind", CheckResultInput{ObjectKind: "widget", ConfigAddr: "var.x", Status: "pass"}, "checkable object kind"},
		{"an unknown status", CheckResultInput{ObjectKind: "var", ConfigAddr: "var.x", Status: "maybe"}, "check status"},
		{"a check address that stops at the keyword", CheckResultInput{ObjectKind: "check", ConfigAddr: "check", Status: "pass"}, "check-block address"},
		{"a check address with a longer word for the keyword", CheckResultInput{ObjectKind: "check", ConfigAddr: "precheck.c", Status: "pass"}, "check-block address"},
		{"an address that is not an output", CheckResultInput{ObjectKind: "output", ConfigAddr: "check.c", Status: "pass"}, "output-value address"},
		{"an address that is not a variable", CheckResultInput{ObjectKind: "var", ConfigAddr: "random_pet.p", Status: "pass"}, "input-variable address"},
		{"a resource configuration address with keys", CheckResultInput{ObjectKind: "resource", ConfigAddr: "random_pet.p[0]", Status: "pass"}, "no instance keys"},
		{"a module configuration address with keys", CheckResultInput{ObjectKind: "resource", ConfigAddr: "module.m[0].random_pet.p", Status: "pass"}, "no instance keys"},
		{"an address that is not a resource", CheckResultInput{ObjectKind: "resource", ConfigAddr: "output", Status: "pass"}, "config address"},
		{"a bad resource object address", CheckResultInput{
			ObjectKind: "resource", ConfigAddr: "random_pet.p", Status: "pass",
			Objects: []CheckResultObjectInput{{ObjectAddr: "random_pet", Status: "pass"}},
		}, "object address"},
		{"an unparseable module prefix", CheckResultInput{ObjectKind: "var", ConfigAddr: "module.[.var.x", Status: "pass"}, "config address"},
		{"a bad object address", CheckResultInput{
			ObjectKind: "var", ConfigAddr: "var.x", Status: "pass",
			Objects: []CheckResultObjectInput{{ObjectAddr: "not.a.variable", Status: "pass"}},
		}, "object address"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewCheckResults([]CheckResultInput{tc.in})
			if err == nil {
				t.Fatal("accepted")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the refusal does not say %q: %v", tc.want, err)
			}
		})
	}
	if got, err := NewCheckResults(nil); got != nil || err != nil {
		t.Errorf("an empty input built %v (%v); it must be the nil section the encoder writes as null", got, err)
	}
}
