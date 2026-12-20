// Copyright (c) The Turf Authors
// SPDX-License-Identifier: MPL-2.0

package convert

import (
	"errors"
	"testing"

	"github.com/zclconf/go-cty/cty"

	"github.com/opentofu/opentofu/internal/tfdiags"
	proto "github.com/opentofu/opentofu/internal/tfplugin5"
)

func TestAppendProtoDiagTFDiags(t *testing.T) {
	var diags tfdiags.Diagnostics
	diags = diags.Append(errors.New("plain"))
	diags = diags.Append(tfdiags.Sourceless(tfdiags.Warning, "careful", "why"))
	diags = diags.Append(tfdiags.AttributeValue(tfdiags.Error, "bad value", "it is null", cty.GetAttrPath("config").GetAttr("path")))

	got := AppendProtoDiag([]*proto.Diagnostic{{Summary: "first"}}, diags)
	if len(got) != 4 {
		t.Fatalf("%d diagnostics, want 4: %v", len(got), got)
	}
	if got[1].Severity != proto.Diagnostic_ERROR || got[1].Summary != "plain" || got[1].Attribute != nil {
		t.Errorf("error: %v", got[1])
	}
	if got[2].Severity != proto.Diagnostic_WARNING || got[2].Summary != "careful" || got[2].Detail != "why" {
		t.Errorf("warning: %v", got[2])
	}
	if got[3].Detail != "it is null" || !AttributePathToPath(got[3].Attribute).Equals(cty.GetAttrPath("config").GetAttr("path")) {
		t.Errorf("attribute diagnostic: %v", got[3])
	}
	if got := AppendProtoDiag(nil, tfdiags.Diagnostics(nil)); len(got) != 0 {
		t.Errorf("no diagnostics became %v", got)
	}
}
