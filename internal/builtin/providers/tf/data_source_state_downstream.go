// Copyright (c) The Turf Authors
// SPDX-License-Identifier: MPL-2.0

package tf

// Downstream: terraform_remote_state through the provider interface, for a
// host that reaches this provider over the plugin protocol.
//
// Core hands the read two things the plugin protocol does not carry: the state
// encryption, in the call's context, and the resource's address, in
// ReadDataSourceRequest.ResourceAddr. Over the wire neither arrives, and the
// provider panics on the missing encryption. NewProviderForHost puts them back: the server in front of it puts what the client
// sent beside the request in the call's context (ContextWithRemoteStateMeta),
// and the host supplies what builds the encryption from it. NewProvider, and so
// tofu itself, is unchanged.

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/zclconf/go-cty/cty"

	"github.com/opentofu/opentofu/internal/addrs"
	backendInit "github.com/opentofu/opentofu/internal/backend/init"
	"github.com/opentofu/opentofu/internal/encryption"
	"github.com/opentofu/opentofu/internal/providers"
	"github.com/opentofu/opentofu/internal/tfdiags"
	"github.com/opentofu/svchost/disco"
)

// RemoteStateMeta is what a client sends beside one terraform_remote_state
// read, where core has it in hand.
type RemoteStateMeta struct {
	// Address is the data source instance being read, as an absolute
	// address. It selects the encryption target and completes an error's
	// text. Empty is a read whose caller has no address: the error text goes
	// without one, and the state is read as plaintext, since no target can be
	// selected.
	Address string

	// Context is whatever the host's RemoteStateHost.Encryption needs to
	// build the encryption. It is opaque here. Empty is a read with no
	// encryption configured.
	Context string
}

type remoteStateMetaKey struct{}

// ContextWithRemoteStateMeta returns ctx carrying meta, for the
// ReadDataSource of a provider NewProviderForHost returned.
func ContextWithRemoteStateMeta(ctx context.Context, meta RemoteStateMeta) context.Context {
	return context.WithValue(ctx, remoteStateMetaKey{}, meta)
}

func remoteStateMetaFrom(ctx context.Context) RemoteStateMeta {
	meta, _ := ctx.Value(remoteStateMetaKey{}).(RemoteStateMeta)
	return meta
}

// RemoteStateHost is what terraform_remote_state takes from the process
// serving it, where core and the CLI supply it to tofu's own.
type RemoteStateHost struct {
	// Services returns the host credentials the remote and cloud backends
	// authenticate with. It is called once, before the first
	// terraform_remote_state is validated or read, so a process that serves
	// only terraform_data never reads the CLI configuration. Nil, or a nil
	// answer, is anonymous.
	Services func(context.Context) *disco.Disco

	// Encryption builds the encryption for one read. target is the name the
	// read's remote_state_data_source block would have ("foo",
	// "submod[1].bar"), and only RemoteState(target) is asked of the result.
	// hostContext is the request's RemoteStateMeta.Context. Nil reads every state as
	// plaintext and refuses a request that carries a context.
	Encryption func(ctx context.Context, target, hostContext string) (encryption.Encryption, tfdiags.Diagnostics)
}

// NewProviderForHost returns the provider NewProviderWithStore returns, with
// terraform_remote_state readable through ReadDataSource.
func NewProviderForHost(host RemoteStateHost) providers.Interface {
	return &hostProvider{
		storeProvider: storeProvider{Provider: &Provider{funcs: getProviderFuncs()}},
		host:          host,
	}
}

type hostProvider struct {
	storeProvider
	host RemoteStateHost
	init sync.Once
}

// initBackends fills the process's backend registry, which the CLI does at
// startup and nothing does in a plugin process.
func (p *hostProvider) initBackends(ctx context.Context) {
	p.init.Do(func() {
		var services *disco.Disco
		if p.host.Services != nil {
			services = p.host.Services(ctx)
		}
		if services == nil {
			// The remote and cloud backends dereference theirs: anonymous,
			// not none.
			services = disco.New()
		}
		backendInit.Init(services)
	})
}

// ValidateDataResourceConfig is upstream's, with the backend registry filled:
// validation builds the backend whenever its configuration is known.
func (p *hostProvider) ValidateDataResourceConfig(ctx context.Context, req providers.ValidateDataResourceConfigRequest) providers.ValidateDataResourceConfigResponse {
	if diags := remoteStateBackendNamed(req.TypeName, req.Config); diags.HasErrors() {
		return providers.ValidateDataResourceConfigResponse{Diagnostics: diags}
	}
	p.initBackends(ctx)
	return p.storeProvider.ValidateDataResourceConfig(ctx, req)
}

// ReadDataSource is core's half of the read followed by upstream's: build the
// encryption the request asks for, put it and the address where core puts them,
// then upstream's ReadDataSource.
func (p *hostProvider) ReadDataSource(ctx context.Context, req providers.ReadDataSourceRequest) providers.ReadDataSourceResponse {
	var resp providers.ReadDataSourceResponse
	if diags := remoteStateBackendNamed(req.TypeName, req.Config); diags.HasErrors() {
		resp.Diagnostics = diags
		return resp
	}
	p.initBackends(ctx)

	meta := remoteStateMetaFrom(ctx)
	address, hostContext := meta.Address, meta.Context
	if address == "" {
		if hostContext != "" {
			resp.Diagnostics = resp.Diagnostics.Append(fmt.Errorf("a terraform_remote_state read with an encryption context needs an address"))
			return resp
		}
		resp.State, resp.Diagnostics = dataSourceRemoteStateRead(ctx, req.Config, encryption.StateEncryptionDisabled(), addrs.AbsResourceInstance{})
		resp.State = withoutMarks(resp.State)
		return resp
	}

	path, diags := addrs.ParseAbsResourceInstanceStr(address)
	if diags.HasErrors() {
		resp.Diagnostics = diags
		return resp
	}
	enc := encryption.Disabled()
	if hostContext != "" {
		if p.host.Encryption == nil {
			resp.Diagnostics = resp.Diagnostics.Append(fmt.Errorf("%s: this process builds no state encryption", address))
			return resp
		}
		enc, diags = p.host.Encryption(ctx, remoteStateTarget(path), hostContext)
		if diags.HasErrors() {
			resp.Diagnostics = diags.Append(fmt.Errorf("%s: Unable to read remote state", address))
			return resp
		}
	}

	req.ResourceAddr = path
	resp = p.storeProvider.ReadDataSource(encryption.ContextWithEncryption(ctx, enc), req)
	resp.Diagnostics = diags.Append(resp.Diagnostics)
	resp.State = withoutMarks(resp.State)
	return resp
}

// remoteStateTarget is the name upstream's ReadDataSource asks its encryption
// for. It is computed inside that method and nowhere else upstream; a test
// holds the two together.
func remoteStateTarget(path addrs.AbsResourceInstance) string {
	return strings.TrimPrefix(strings.Replace(path.String(), "data.terraform_remote_state.", "", 1), "module.")
}

// remoteStateBackendNamed refuses a null configuration and a null backend,
// which upstream reads without a guard and panics on. In tofu that ends one
// command; here it would end a process other requests are using. An
// unsupported type is left to upstream to refuse.
func remoteStateBackendNamed(typeName string, config cty.Value) tfdiags.Diagnostics {
	var diags tfdiags.Diagnostics
	if typeName != "terraform_remote_state" {
		return diags
	}
	if config == cty.NilVal || config.IsNull() || !config.IsKnown() {
		return diags.Append(tfdiags.WholeContainingBody(tfdiags.Error, "Invalid configuration",
			"A terraform_remote_state read needs a configuration; it is null."))
	}
	if !config.GetAttr("backend").IsNull() {
		return diags
	}
	return diags.Append(tfdiags.AttributeValue(
		tfdiags.Error,
		"Invalid backend configuration",
		"The backend argument must name a backend type; it is null.",
		cty.GetAttrPath("backend"),
	))
}

// withoutMarks drops the mark upstream puts on an output its configuration
// declared deprecated. Marks have no encoding on the wire, so the deprecation
// warning core would raise where the output is used is lost; the value is not.
func withoutMarks(v cty.Value) cty.Value {
	if v == cty.NilVal {
		return v
	}
	v, _ = v.UnmarkDeep()
	return v
}
