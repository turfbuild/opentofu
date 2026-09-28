// Copyright (c) The Turf Authors
// SPDX-License-Identifier: MPL-2.0

// Package builtinproviders serves OpenTofu's in-process ("built-in")
// providers as ordinary go-plugin provider servers, so that a host which
// consumes OpenTofu as a library and speaks only the plugin protocol can run
// terraform_data and read terraform_remote_state.
//
// The CLI never launches a built-in provider: Meta.internalProviders
// (internal/command/meta_providers.go) hands core an in-process factory, and
// the installer is told to skip the type. A library host that talks to every
// provider over the wire has no such path — the provider lives behind the
// internal-package boundary and no registry serves it. This package is the
// missing half: the set of built-in providers, their addresses, and Serve,
// which turns the calling process into a plugin server for one of them. The
// serving shape mirrors internal/provider-simple/main: a small binary linking
// this package calls Serve with the provider's name, and the host's plugin
// client launches it exactly as it would a downloaded provider.
//
// The terraform provider served here is Terraform 1.16's terraform_data, not
// quite OpenTofu's: it has the store block, whose write-only input keeps a
// copy of an ephemeral or sensitive value across plan and apply (a downstream
// addition, internal/builtin/providers/tf). Every terraform_data object it plans or
// reads carries "store", null when unused, as Terraform 1.16's does. A host may
// leave a null "store" out of the statefile it writes, and restore it on
// reading: Terraform 1.16 reads such an object back with "store" null, and
// stock OpenTofu, which has no store block, reads it too.
//
// That binary is its own when the host's plugin client is typed against a
// different generated tfplugin5 package than this module's (provider-client's,
// say): both register the same proto names, and a process linking both panics
// at init. So the server links this package and the client does not, and the
// two meet over the plugin handshake like any provider and any client.
//
// ServeActions is the same for a built-in provider OpenTofu does not have: an
// action-only one, built from definitions the host passes in. A host with
// actions of its own — ones it answers itself rather than handing to a
// plugin — still wants them to resolve, validate and plan the way every
// provider's do, and that is what a provider serving their schemas gives it
// (actions.go).
//
// terraform_remote_state is served too, past what the provider interface
// offers in-process: core hands its read the state encryption, in the call's
// context, and the instance address, in ReadDataSourceRequest.ResourceAddr, and
// over the wire neither arrives. Here the
// client puts what that call needs in the request's provider_meta (MetaAddress,
// MetaContext), and the process serving the provider says how the encryption is
// built from it and which host credentials the remote backends use (Host). A
// request with no provider_meta reads a plaintext state.
package builtinproviders

import (
	"context"
	"fmt"
	"sort"

	goplugin "github.com/hashicorp/go-plugin"
	"github.com/hashicorp/hcl/v2"
	"github.com/opentofu/svchost/disco"
	"google.golang.org/grpc"

	"github.com/opentofu/opentofu/internal/builtin/providers/tf"
	"github.com/opentofu/opentofu/internal/grpcwrap"
	"github.com/opentofu/opentofu/internal/plugin"
	"github.com/opentofu/opentofu/internal/tfdiags"
	"github.com/opentofu/opentofu/internal/tfplugin5"
	"github.com/opentofu/opentofu/x/encryption"
)

// factories is the set Meta.internalProviders builds, keyed by the type name
// that addrs.NewBuiltInProvider takes.
//
// The terraform provider is served with terraform_data's store block, as
// Terraform 1.16 has it, and with terraform_remote_state readable over the wire
// (tf.NewProviderForHost); the CLI's own keeps OpenTofu's terraform_data and
// its in-process read.
var factories = map[string]func(Host) (tfplugin5.ProviderServer, error){
	"terraform": func(host Host) (tfplugin5.ProviderServer, error) {
		return remoteStateServer{grpcwrap.Provider(tf.NewProviderForHost(host.remoteState()))}, nil
	},
}

// Host is what the built-in providers take from the process serving them,
// where the CLI supplies its own. The zero Host is complete: anonymous host
// credentials, and plaintext states only.
type Host struct {
	// Services returns the host credentials terraform_remote_state's remote
	// and cloud backends authenticate with (cliconfig.NewServiceDiscovery
	// builds them as the CLI does). It is called once, before the first
	// terraform_remote_state is validated or read, and never in a process that
	// serves none.
	Services func(context.Context) *disco.Disco

	// RemoteStateEncryption builds the encryption for one
	// terraform_remote_state read whose request carried a MetaContext, which
	// arrives as hostContext. target is the read's address as a
	// remote_state_data_source block's label spells it
	// (encryption.FromModuleForRemoteState takes it). What it returns is
	// asked for RemoteState(target) and nothing else.
	RemoteStateEncryption func(ctx context.Context, target, hostContext string) (encryption.Encryption, hcl.Diagnostics)
}

func (h Host) remoteState() tf.RemoteStateHost {
	out := tf.RemoteStateHost{Services: h.Services}
	if build := h.RemoteStateEncryption; build != nil {
		out.Encryption = func(ctx context.Context, target, hostContext string) (encryption.Encryption, tfdiags.Diagnostics) {
			enc, hclDiags := build(ctx, target, hostContext)
			var diags tfdiags.Diagnostics
			return enc, diags.Append(hclDiags)
		}
	}
	return out
}

// Names lists the built-in provider type names this package can serve, in a
// stable order.
func Names() []string {
	names := make([]string, 0, len(factories))
	for name := range factories {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Serve runs the named built-in provider as a go-plugin provider server over
// this process's stdio, the way a provider binary does when a plugin client
// launches it. It blocks until the client disconnects and must be the last
// thing the process does: go-plugin owns stdout for the handshake, so nothing
// may write there before it. The only way Serve returns is an unknown name,
// reported before the handshake begins. Serve is ServeFor with the zero Host.
func Serve(name string) error {
	return ServeFor(name, Host{})
}

// ServeFor is Serve with what the served provider takes from this process.
func ServeFor(name string, host Host) error {
	server, err := serverFor(name, host)
	if err != nil {
		return err
	}
	serve(server)
	return nil
}

// serve makes the calling process a go-plugin server for one protocol-5
// provider, and returns when the client disconnects. It restates plugin.Serve
// (internal/plugin/serve.go) for a provider alone: upstream's main line moved
// that function into internal/plugin/plugintest, which nothing linked into a
// shipped binary may import, and a server built on this package ships.
func serve(server tfplugin5.ProviderServer) {
	goplugin.Serve(&goplugin.ServeConfig{
		HandshakeConfig: plugin.Handshake,
		VersionedPlugins: map[int]goplugin.PluginSet{
			5: {"provider": &plugin.GRPCProviderPlugin{
				GRPCProvider: func() tfplugin5.ProviderServer { return server },
			}},
		},
		// A terraform_remote_state read's provider_meta carries the root
		// module's files; grpc's 4 MiB default would refuse a large one. The
		// limit terraform-plugin-go's servers set.
		GRPCServer: func(opts []grpc.ServerOption) *grpc.Server {
			return goplugin.DefaultGRPCServer(append(opts, grpc.MaxRecvMsgSize(256<<20)))
		},
	})
}

// serverFor wraps a built-in provider as a protocol-5 gRPC server — the same
// wrapping the provider-simple test binary uses. Unexported: tfplugin5 is an
// internal type, and a facade consumer needs Serve, not the server.
func serverFor(name string, host Host) (tfplugin5.ProviderServer, error) {
	factory, ok := factories[name]
	if !ok {
		return nil, fmt.Errorf("no built-in provider named %q (this build serves %v)", name, Names())
	}
	server, err := factory(host)
	if err != nil {
		return nil, fmt.Errorf("built-in provider %q: %w", name, err)
	}
	return server, nil
}
