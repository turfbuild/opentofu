// Copyright (c) The Turf Authors
// SPDX-License-Identifier: MPL-2.0

package builtinproviders

import (
	"context"
	"fmt"

	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/msgpack"
	"google.golang.org/protobuf/proto"

	"github.com/opentofu/opentofu/internal/builtin/providers/tf"
	"github.com/opentofu/opentofu/internal/configs/configschema"
	"github.com/opentofu/opentofu/internal/plugin/convert"
	"github.com/opentofu/opentofu/internal/tfplugin5"
)

// The provider_meta attributes of a terraform_remote_state read, both strings.
// MetaAddress is the data source instance's absolute address; MetaContext is
// Host.RemoteStateEncryption's hostContext, left null when the read has no
// encryption configured. MetaContext needs MetaAddress.
const (
	MetaAddress = "remote_state_address"
	MetaContext = "remote_state_context"
)

// metaBlock is the provider_meta schema the terraform provider declares.
var metaBlock = &configschema.Block{
	Attributes: map[string]*configschema.Attribute{
		MetaAddress: {Type: cty.String, Optional: true},
		MetaContext: {Type: cty.String, Optional: true, Sensitive: true},
	},
}

// remoteStateServer is the terraform provider's server with provider_meta
// handled here rather than by the provider: the schema declares metaBlock, and
// a ReadDataSource's meta is decoded and handed to the provider in the call's
// context. Upstream's providers.Interface no longer carries provider_meta on
// every line, and this is where the protocol does.
type remoteStateServer struct {
	tfplugin5.ProviderServer
}

func (s remoteStateServer) GetSchema(ctx context.Context, req *tfplugin5.GetProviderSchema_Request) (*tfplugin5.GetProviderSchema_Response, error) {
	resp, err := s.ProviderServer.GetSchema(ctx, req)
	if err == nil && resp != nil {
		resp.ProviderMeta = &tfplugin5.Schema{Block: convert.ConfigSchemaToProto(metaBlock)}
	}
	return resp, err
}

// ReadDataSource decodes the request's provider_meta and passes the rest on
// without it. A client that sends none (a msgpack null, as most do) reads as a
// request with neither attribute.
func (s remoteStateServer) ReadDataSource(ctx context.Context, req *tfplugin5.ReadDataSource_Request) (*tfplugin5.ReadDataSource_Response, error) {
	meta, err := decodeMeta(req.ProviderMeta)
	if err != nil {
		return &tfplugin5.ReadDataSource_Response{Diagnostics: convert.AppendProtoDiag(nil, err)}, nil
	}
	inner := proto.Clone(req).(*tfplugin5.ReadDataSource_Request)
	inner.ProviderMeta = nil
	return s.ProviderServer.ReadDataSource(tf.ContextWithRemoteStateMeta(ctx, meta), inner)
}

func decodeMeta(v *tfplugin5.DynamicValue) (tf.RemoteStateMeta, error) {
	var meta tf.RemoteStateMeta
	if v == nil || len(v.Msgpack) == 0 && len(v.Json) == 0 {
		return meta, nil
	}
	if len(v.Msgpack) == 0 {
		return meta, fmt.Errorf("provider_meta must be sent as msgpack")
	}
	val, err := msgpack.Unmarshal(v.Msgpack, metaBlock.ImpliedType())
	if err != nil {
		return meta, fmt.Errorf("decoding provider_meta: %w", err)
	}
	if val.IsNull() || !val.IsWhollyKnown() {
		return meta, nil
	}
	str := func(name string) string {
		if a := val.GetAttr(name); !a.IsNull() {
			return a.AsString()
		}
		return ""
	}
	meta.Address, meta.Context = str(MetaAddress), str(MetaContext)
	return meta, nil
}
