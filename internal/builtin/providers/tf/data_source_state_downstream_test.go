// Copyright (c) The Turf Authors
// SPDX-License-Identifier: MPL-2.0

package tf

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/zclconf/go-cty/cty"

	"github.com/opentofu/opentofu/internal/addrs"
	"github.com/opentofu/opentofu/internal/encryption"
	"github.com/opentofu/opentofu/internal/providers"
	"github.com/opentofu/opentofu/internal/tfdiags"
	"github.com/opentofu/svchost/disco"
)

// recordingEncryption answers every target as disabled and records which one
// was asked for.
type recordingEncryption struct {
	encryption.Encryption
	asked []string
}

func (e *recordingEncryption) RemoteState(name string) encryption.StateEncryption {
	e.asked = append(e.asked, name)
	return encryption.StateEncryptionDisabled()
}

func remoteStateConfig(t *testing.T, path string) cty.Value {
	t.Helper()
	v, err := dataSourceRemoteStateGetSchema().Block.CoerceValue(cty.ObjectVal(map[string]cty.Value{
		"backend": cty.StringVal("local"),
		"config":  cty.ObjectVal(map[string]cty.Value{"path": cty.StringVal(path)}),
	}))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func remoteStateMeta(address, hostContext string) RemoteStateMeta {
	return RemoteStateMeta{Address: address, Context: hostContext}
}

func mustAddress(t *testing.T, s string) addrs.AbsResourceInstance {
	t.Helper()
	a, diags := addrs.ParseAbsResourceInstanceStr(s)
	if diags.HasErrors() {
		t.Fatal(diags.Err())
	}
	return a
}

// TestRemoteStateTarget holds remoteStateTarget to the name upstream computes
// for itself inside ReadDataSource.
func TestRemoteStateTarget(t *testing.T) {
	p := &Provider{}
	NewProviderForHost(RemoteStateHost{}).(*hostProvider).initBackends(context.Background())
	for address, want := range map[string]string{
		`data.terraform_remote_state.foo`:                             `foo`,
		`data.terraform_remote_state.foo[4]`:                          `foo[4]`,
		`data.terraform_remote_state.foo["a"]`:                        `foo["a"]`,
		`module.submod[1].data.terraform_remote_state.bar`:            `submod[1].bar`,
		`module.a.module.b["x"].data.terraform_remote_state.bar["y"]`: `a.module.b["x"].bar["y"]`,
	} {
		path := mustAddress(t, address)
		enc := &recordingEncryption{}
		p.ReadDataSource(encryption.ContextWithEncryption(context.Background(), enc), providers.ReadDataSourceRequest{
			TypeName:     "terraform_remote_state",
			Config:       remoteStateConfig(t, "./testdata/basic.tfstate"),
			ResourceAddr: path,
		})
		if len(enc.asked) != 1 || enc.asked[0] != want || remoteStateTarget(path) != want {
			t.Errorf("%s: upstream asked for %q, remoteStateTarget is %q, want %q", address, enc.asked, remoteStateTarget(path), want)
		}
	}
}

func TestHostProviderReadDataSource(t *testing.T) {
	const address = `module.net.data.terraform_remote_state.foo["a"]`
	read := func(t *testing.T, host RemoteStateHost, config cty.Value, meta *RemoteStateMeta) providers.ReadDataSourceResponse {
		t.Helper()
		ctx := context.Background()
		if meta != nil {
			ctx = ContextWithRemoteStateMeta(ctx, *meta)
		}
		return NewProviderForHost(host).ReadDataSource(ctx, providers.ReadDataSourceRequest{
			TypeName: "terraform_remote_state", Config: config,
		})
	}
	wantFoo := func(t *testing.T, resp providers.ReadDataSourceResponse) {
		t.Helper()
		if resp.Diagnostics.HasErrors() {
			t.Fatal(resp.Diagnostics.Err())
		}
		if resp.State.ContainsMarked() {
			t.Errorf("state %#v carries marks, which the wire cannot", resp.State)
		}
		if got := resp.State.GetAttr("outputs"); !got.RawEquals(cty.ObjectVal(map[string]cty.Value{"foo": cty.StringVal("bar")})) {
			t.Errorf("outputs %#v", got)
		}
	}
	wantError := func(t *testing.T, resp providers.ReadDataSourceResponse, parts ...string) {
		t.Helper()
		if !resp.Diagnostics.HasErrors() {
			t.Fatal("no error")
		}
		for _, part := range parts {
			if got := resp.Diagnostics.Err().Error(); !strings.Contains(got, part) {
				t.Errorf("error %q lacks %q", got, part)
			}
		}
	}
	basic := remoteStateConfig(t, "./testdata/basic.tfstate")

	t.Run("no meta", func(t *testing.T) {
		wantFoo(t, read(t, RemoteStateHost{}, basic, nil))
		wantFoo(t, read(t, RemoteStateHost{}, basic, &RemoteStateMeta{}))
	})
	t.Run("address alone", func(t *testing.T) {
		wantFoo(t, read(t, RemoteStateHost{Encryption: func(context.Context, string, string) (encryption.Encryption, tfdiags.Diagnostics) {
			t.Error("encryption built for a read with no context")
			return encryption.Disabled(), nil
		}}, basic, ptr(remoteStateMeta(address, ""))))
	})
	t.Run("deprecated output", func(t *testing.T) {
		wantFoo(t, read(t, RemoteStateHost{}, remoteStateConfig(t, "./testdata/deprecation_warnings.tfstate"), ptr(remoteStateMeta(address, ""))))
	})
	t.Run("missing state", func(t *testing.T) {
		wantError(t, read(t, RemoteStateHost{}, remoteStateConfig(t, "./testdata/nonesuch.tfstate"), ptr(remoteStateMeta(address, ""))),
			"Unable to find remote state", address+": Unable to read remote state")
	})
	t.Run("null backend", func(t *testing.T) {
		config, err := dataSourceRemoteStateGetSchema().Block.CoerceValue(cty.ObjectVal(map[string]cty.Value{"backend": cty.NullVal(cty.String)}))
		if err != nil {
			t.Fatal(err)
		}
		wantError(t, read(t, RemoteStateHost{}, config, nil), "backend argument must name a backend type")
		wantError(t, read(t, RemoteStateHost{}, cty.NullVal(config.Type()), nil), "it is null")
		resp := NewProviderForHost(RemoteStateHost{}).ValidateDataResourceConfig(context.Background(),
			providers.ValidateDataResourceConfigRequest{TypeName: "terraform_remote_state", Config: config})
		if !resp.Diagnostics.HasErrors() {
			t.Error("a null backend validated")
		}
	})
	t.Run("encryption", func(t *testing.T) {
		enc := &recordingEncryption{}
		var target, hostContext string
		wantFoo(t, read(t, RemoteStateHost{Encryption: func(_ context.Context, tgt, hc string) (encryption.Encryption, tfdiags.Diagnostics) {
			target, hostContext = tgt, hc
			return enc, nil
		}}, basic, ptr(remoteStateMeta(address, "the context"))))
		if target != `net.foo["a"]` || hostContext != "the context" || len(enc.asked) != 1 || enc.asked[0] != target {
			t.Errorf("built for target %q context %q, then asked for %q", target, hostContext, enc.asked)
		}
	})
	t.Run("encryption refused", func(t *testing.T) {
		wantError(t, read(t, RemoteStateHost{Encryption: func(context.Context, string, string) (encryption.Encryption, tfdiags.Diagnostics) {
			var diags tfdiags.Diagnostics
			return nil, diags.Append(errors.New("no such key"))
		}}, basic, ptr(remoteStateMeta(address, "the context"))), "no such key", address+": Unable to read remote state")
		wantError(t, read(t, RemoteStateHost{}, basic, ptr(remoteStateMeta(address, "the context"))), "builds no state encryption")
		wantError(t, read(t, RemoteStateHost{}, basic, ptr(remoteStateMeta("", "the context"))), "needs an address")
	})
}

// TestHostProviderServicesOnFirstUse: the CLI configuration is the host's to
// read, and only for a configuration that has the data source.
func TestHostProviderServicesOnFirstUse(t *testing.T) {
	var calls int
	p := NewProviderForHost(RemoteStateHost{Services: func(context.Context) *disco.Disco { calls++; return nil }})
	p.GetProviderSchema(context.Background())
	p.ConfigureProvider(context.Background(), providers.ConfigureProviderRequest{})
	if calls != 0 {
		t.Fatalf("%d calls before any terraform_remote_state", calls)
	}
	config := remoteStateConfig(t, "./testdata/basic.tfstate")
	p.ValidateDataResourceConfig(context.Background(), providers.ValidateDataResourceConfigRequest{TypeName: "terraform_remote_state", Config: config})
	for range 2 {
		p.ReadDataSource(context.Background(), providers.ReadDataSourceRequest{TypeName: "terraform_remote_state", Config: config})
	}
	if calls != 1 {
		t.Errorf("%d calls, want 1", calls)
	}
}

// TestHostProviderServesStore: the provider for a host is still the one with
// terraform_data's store block.
func TestHostProviderServesStore(t *testing.T) {
	schema := NewProviderForHost(RemoteStateHost{}).GetProviderSchema(context.Background())
	if schema.ResourceTypes["terraform_data"].Block.BlockTypes["store"] == nil {
		t.Error("no store block")
	}
}

func ptr[T any](v T) *T { return &v }
