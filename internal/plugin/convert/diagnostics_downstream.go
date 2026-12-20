// Copyright (c) The Turf Authors
// SPDX-License-Identifier: MPL-2.0

package convert

import (
	"github.com/opentofu/opentofu/internal/tfdiags"
	proto "github.com/opentofu/opentofu/internal/tfplugin5"
)

// diagnosticsToProto is ProtoToDiagnostics' inverse. Downstream: grpcwrap hands
// AppendProtoDiag a wrapped provider's tfdiags.Diagnostics, which its switch
// had no case for, so every diagnostic the provider raised was dropped and a
// refused operation answered with neither a result nor a reason.
func diagnosticsToProto(diags tfdiags.Diagnostics) []*proto.Diagnostic {
	out := make([]*proto.Diagnostic, 0, len(diags))
	for _, d := range diags {
		severity := proto.Diagnostic_ERROR
		if d.Severity() == tfdiags.Warning {
			severity = proto.Diagnostic_WARNING
		}
		desc := d.Description()
		pd := &proto.Diagnostic{Severity: severity, Summary: desc.Summary, Detail: desc.Detail}
		if path := tfdiags.GetAttribute(d); len(path) > 0 {
			pd.Attribute = PathToAttributePath(path)
		}
		out = append(out, pd)
	}
	return out
}
