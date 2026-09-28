// Copyright (c) The Turf Authors
// SPDX-License-Identifier: MPL-2.0

package builtinproviders

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/msgpack"

	"github.com/opentofu/opentofu/internal/tfplugin5"
	xconfigs "github.com/opentofu/opentofu/x/configs"
	"github.com/opentofu/opentofu/x/encryption"
)

const remoteState = `{"version":4,"terraform_version":"1.13.10","serial":3,"lineage":"a-lineage","resources":[],` +
	`"outputs":{"n":{"value":3,"type":"number"},"tags":{"value":["a"],"type":["list","string"]},"secret":{"value":"s","type":"string","sensitive":true}}}`

const remoteStateEncryption = `
terraform {
  encryption {
    key_provider "pbkdf2" "k" {
      passphrase = "correct-horse-battery-staple"
    }
    method "aes_gcm" "m" {
      keys = key_provider.pbkdf2.k
    }
    remote_state_data_sources {
      default {
        method = method.aes_gcm.m
      }
    }
  }
}
`

var (
	remoteStateTy = cty.Object(map[string]cty.Type{
		"backend": cty.String, "config": cty.DynamicPseudoType, "defaults": cty.DynamicPseudoType,
		"outputs": cty.DynamicPseudoType, "workspace": cty.String,
	})
	metaTy = cty.Object(map[string]cty.Type{MetaAddress: cty.String, MetaContext: cty.String})
)

func readRemoteState(t *testing.T, server tfplugin5.ProviderServer, path string, meta []byte) (cty.Value, string) {
	t.Helper()
	config := cty.ObjectVal(map[string]cty.Value{
		"backend":   cty.StringVal("local"),
		"config":    cty.ObjectVal(map[string]cty.Value{"path": cty.StringVal(path)}),
		"defaults":  cty.ObjectVal(map[string]cty.Value{"n": cty.NumberIntVal(1), "d": cty.True}),
		"outputs":   cty.NullVal(cty.DynamicPseudoType),
		"workspace": cty.NullVal(cty.String),
	})
	resp, err := server.ReadDataSource(context.Background(), &tfplugin5.ReadDataSource_Request{
		TypeName:     "terraform_remote_state",
		Config:       &tfplugin5.DynamicValue{Msgpack: mustMsgpack(t, config, remoteStateTy)},
		ProviderMeta: &tfplugin5.DynamicValue{Msgpack: meta},
	})
	if err != nil {
		t.Fatal(err)
	}
	var failure []string
	for _, d := range resp.Diagnostics {
		failure = append(failure, d.Summary+": "+d.Detail)
	}
	if resp.State == nil {
		return cty.NilVal, strings.Join(failure, "\n")
	}
	state, err := msgpack.Unmarshal(resp.State.Msgpack, remoteStateTy)
	if err != nil {
		t.Fatal(err)
	}
	return state.GetAttr("outputs"), strings.Join(failure, "\n")
}

// TestServerReadsRemoteState reads over the served protocol: a plaintext state
// from a client that sends no provider_meta (a msgpack null, as provider-client
// sends), and an encrypted one whose key the host builds from the request's
// context.
func TestServerReadsRemoteState(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.tf"), []byte(remoteStateEncryption), 0o600); err != nil {
		t.Fatal(err)
	}
	build := func(ctx context.Context, target, root string) (encryption.Encryption, hcl.Diagnostics) {
		mod, err := xconfigs.ParseModule(root, xconfigs.RootModuleCall(root, "default", nil))
		if err != nil {
			return nil, hcl.Diagnostics{{Severity: hcl.DiagError, Summary: err.Error()}}
		}
		return encryption.FromModuleForRemoteState(ctx, mod, "", target)
	}
	server, err := serverFor("terraform", Host{RemoteStateEncryption: build})
	if err != nil {
		t.Fatal(err)
	}
	if schema, err := server.GetSchema(ctx, &tfplugin5.GetProviderSchema_Request{}); err != nil || len(schema.ProviderMeta.Block.Attributes) != 2 {
		t.Fatalf("provider_meta schema %v, error %v", schema.GetProviderMeta(), err)
	}

	enc, diags := build(ctx, "foo", dir)
	if diags.HasErrors() {
		t.Fatal(diags.Error())
	}
	sealed, err := enc.RemoteState("foo").EncryptState([]byte(remoteState))
	if err != nil {
		t.Fatal(err)
	}
	plainPath, sealedPath := filepath.Join(dir, "plain.tfstate"), filepath.Join(dir, "sealed.tfstate")
	for path, content := range map[string][]byte{plainPath: []byte(remoteState), sealedPath: sealed} {
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	noMeta := []byte{0xc0}
	meta := func(address, hostContext cty.Value) []byte {
		return mustMsgpack(t, cty.ObjectVal(map[string]cty.Value{MetaAddress: address, MetaContext: hostContext}), metaTy)
	}
	address := cty.StringVal("data.terraform_remote_state.foo")
	want := cty.ObjectVal(map[string]cty.Value{
		"n": cty.NumberIntVal(3), "d": cty.True, "secret": cty.StringVal("s"), "tags": cty.ListVal([]cty.Value{cty.StringVal("a")}),
	})

	for name, c := range map[string]struct {
		path, refused string
		meta          []byte
	}{
		"plaintext, no meta":            {path: plainPath, meta: noMeta},
		"plaintext, address":            {path: plainPath, meta: meta(address, cty.NullVal(cty.String))},
		"encrypted":                     {path: sealedPath, meta: meta(address, cty.StringVal(dir))},
		"encrypted, no context":         {path: sealedPath, meta: meta(address, cty.NullVal(cty.String)), refused: "encrypted"},
		"plaintext, encrypted expected": {path: plainPath, meta: meta(address, cty.StringVal(dir)), refused: "Unable to read remote state"},
	} {
		t.Run(name, func(t *testing.T) {
			got, failure := readRemoteState(t, server, c.path, c.meta)
			switch {
			case c.refused != "":
				if !strings.Contains(failure, c.refused) {
					t.Errorf("failure %q lacks %q", failure, c.refused)
				}
			case failure != "":
				t.Error(failure)
			case !got.RawEquals(want):
				t.Errorf("outputs %#v, want %#v", got, want)
			}
		})
	}

	// terraform_data's requests carry provider_meta too: the null every client
	// sends still decodes now that the schema has attributes.
	read, err := server.ReadResource(ctx, &tfplugin5.ReadResource_Request{
		TypeName:     "terraform_data",
		CurrentState: &tfplugin5.DynamicValue{Msgpack: noMeta},
		ProviderMeta: &tfplugin5.DynamicValue{Msgpack: noMeta},
	})
	if err != nil || len(read.Diagnostics) > 0 {
		t.Errorf("ReadResource of terraform_data with a null provider_meta: %v, %v", read.GetDiagnostics(), err)
	}
}
