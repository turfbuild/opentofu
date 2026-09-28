// Copyright (c) The Turf Authors
// SPDX-License-Identifier: MPL-2.0

package tf

import (
	"context"
	"strings"
	"testing"

	"github.com/zclconf/go-cty/cty"
	ctyjson "github.com/zclconf/go-cty/cty/json"

	"github.com/opentofu/opentofu/internal/addrs"
	"github.com/opentofu/opentofu/internal/configs/configschema"
	"github.com/opentofu/opentofu/internal/plans/objchange"
	"github.com/opentofu/opentofu/internal/providers"
)

// storeObj is a store block value: the named attributes, every other one
// null.
func storeObj(attrs map[string]cty.Value) cty.Value {
	m := map[string]cty.Value{
		"input":            cty.NullVal(cty.DynamicPseudoType),
		"version":          cty.NullVal(cty.DynamicPseudoType),
		"replace":          cty.NullVal(cty.Bool),
		"sensitive":        cty.NullVal(cty.Bool),
		"output":           cty.NullVal(cty.DynamicPseudoType),
		"sensitive_output": cty.NullVal(cty.DynamicPseudoType),
	}
	for k, v := range attrs {
		m[k] = v
	}
	return cty.ObjectVal(m)
}

var nullStore = cty.NullVal(dataStoreBlock().Block.ImpliedType())

// dataObj is a terraform_data object with the given id, triggers_replace and
// store block, its top-level input and output null.
func dataObj(id, triggers, store cty.Value) cty.Value {
	return cty.ObjectVal(map[string]cty.Value{
		"id":               id,
		"input":            cty.NullVal(cty.DynamicPseudoType),
		"output":           cty.NullVal(cty.DynamicPseudoType),
		"triggers_replace": triggers,
		"store":            store,
	})
}

func dataConfig(triggers, store cty.Value) cty.Value {
	return dataObj(cty.NullVal(cty.String), triggers, store)
}

func dataPrior(triggers, store cty.Value) cty.Value {
	return dataObj(cty.StringVal("prior-id"), triggers, store)
}

var noTriggers = cty.NullVal(cty.DynamicPseudoType)

func planStore(t *testing.T, prior, config cty.Value) providers.PlanResourceChangeResponse {
	t.Helper()
	schema := dataStoreResourceSchemaWithStore().Block
	if prior.IsNull() {
		prior = cty.NullVal(schema.ImpliedType())
	}
	return NewProviderWithStore().PlanResourceChange(context.Background(), providers.PlanResourceChangeRequest{
		TypeName:         "terraform_data",
		PriorState:       prior,
		Config:           config,
		ProposedNewState: objchange.ProposedNew(schema, prior, config),
	})
}

// TestManagedDataStorePlan holds the plan to what Terraform 1.16.2 was
// observed to plan for each case (E-106's write-up names the run).
func TestManagedDataStorePlan(t *testing.T) {
	str := cty.StringVal
	unknownStr := cty.UnknownVal(cty.String)
	nullDyn := cty.NullVal(cty.DynamicPseudoType)
	storeInput := cty.GetAttrPath("store").GetAttr("input")

	for name, tc := range map[string]struct {
		prior   cty.Value // null: a create
		config  cty.Value
		want    cty.Value // the planned store block
		replace []cty.Path
		newID   bool // id planned unknown
	}{
		"create": {
			config: dataConfig(noTriggers, storeObj(map[string]cty.Value{"input": str("one")})),
			want:   storeObj(map[string]cty.Value{"output": unknownStr}),
			newID:  true,
		},
		"create-empty-block": {
			config: dataConfig(noTriggers, storeObj(nil)),
			want:   storeObj(nil),
			newID:  true,
		},
		"create-sensitive": {
			config: dataConfig(noTriggers, storeObj(map[string]cty.Value{"input": str("one"), "sensitive": cty.True})),
			want:   storeObj(map[string]cty.Value{"sensitive": cty.True, "sensitive_output": unknownStr}),
			newID:  true,
		},
		"create-null-input-with-version": {
			config: dataConfig(noTriggers, storeObj(map[string]cty.Value{"version": cty.NumberIntVal(1), "sensitive": cty.True})),
			want:   storeObj(map[string]cty.Value{"version": cty.NumberIntVal(1), "sensitive": cty.True}),
			newID:  true,
		},
		"create-configured-output-counts-as-stored": {
			config: dataConfig(noTriggers, storeObj(map[string]cty.Value{"output": str("x")})),
			want:   storeObj(map[string]cty.Value{"output": cty.UnknownVal(cty.DynamicPseudoType)}),
			newID:  true,
		},
		"no-block": {
			prior:  dataPrior(noTriggers, nullStore),
			config: dataConfig(noTriggers, nullStore),
			want:   nullStore,
		},
		"block-removed": {
			prior:  dataPrior(noTriggers, storeObj(map[string]cty.Value{"output": str("x")})),
			config: dataConfig(noTriggers, nullStore),
			want:   nullStore,
		},
		"block-added-null-input": {
			prior:  dataPrior(noTriggers, nullStore),
			config: dataConfig(noTriggers, storeObj(nil)),
			want:   storeObj(nil),
		},
		"same-input-kept": {
			prior:  dataPrior(noTriggers, storeObj(map[string]cty.Value{"output": str("one")})),
			config: dataConfig(noTriggers, storeObj(map[string]cty.Value{"input": str("one")})),
			want:   storeObj(map[string]cty.Value{"output": str("one")}),
		},
		"new-input-refreshes": {
			prior:  dataPrior(noTriggers, storeObj(map[string]cty.Value{"output": str("one")})),
			config: dataConfig(noTriggers, storeObj(map[string]cty.Value{"input": str("two")})),
			want:   storeObj(map[string]cty.Value{"output": unknownStr}),
		},
		"input-compared-with-its-type": {
			prior: dataPrior(noTriggers, storeObj(map[string]cty.Value{
				"output": cty.MapVal(map[string]cty.Value{"a": str("1")}),
			})),
			config: dataConfig(noTriggers, storeObj(map[string]cty.Value{
				"input": cty.ObjectVal(map[string]cty.Value{"a": str("1")}),
			})),
			want: storeObj(map[string]cty.Value{"output": cty.UnknownVal(cty.Object(map[string]cty.Type{"a": cty.String}))}),
		},
		"input-to-null-refreshes": {
			prior:  dataPrior(noTriggers, storeObj(map[string]cty.Value{"output": str("x")})),
			config: dataConfig(noTriggers, storeObj(nil)),
			want:   storeObj(map[string]cty.Value{"output": cty.UnknownVal(cty.DynamicPseudoType)}),
		},
		"unknown-input-refreshes": {
			prior:  dataPrior(noTriggers, storeObj(map[string]cty.Value{"output": str("x")})),
			config: dataConfig(noTriggers, storeObj(map[string]cty.Value{"input": unknownStr})),
			want:   storeObj(map[string]cty.Value{"output": unknownStr}),
		},
		"version-unchanged-ignores-input": {
			prior: dataPrior(noTriggers, storeObj(map[string]cty.Value{
				"output": str("one"), "version": cty.NumberIntVal(1),
			})),
			config: dataConfig(noTriggers, storeObj(map[string]cty.Value{
				"input": str("two"), "version": cty.NumberIntVal(1),
			})),
			want: storeObj(map[string]cty.Value{"output": str("one"), "version": cty.NumberIntVal(1)}),
		},
		"version-unchanged-unknown-input": {
			prior: dataPrior(noTriggers, storeObj(map[string]cty.Value{
				"output": str("one"), "version": cty.NumberIntVal(1),
			})),
			config: dataConfig(noTriggers, storeObj(map[string]cty.Value{
				"input": unknownStr, "version": cty.NumberIntVal(1),
			})),
			want: storeObj(map[string]cty.Value{"output": str("one"), "version": cty.NumberIntVal(1)}),
		},
		"version-bump-refreshes": {
			prior: dataPrior(noTriggers, storeObj(map[string]cty.Value{
				"output": str("one"), "version": cty.NumberIntVal(1),
			})),
			config: dataConfig(noTriggers, storeObj(map[string]cty.Value{
				"input": str("two"), "version": cty.NumberIntVal(2),
			})),
			want: storeObj(map[string]cty.Value{"output": unknownStr, "version": cty.NumberIntVal(2)}),
		},
		"version-type-change-refreshes-same-input": {
			prior: dataPrior(noTriggers, storeObj(map[string]cty.Value{
				"output": str("two"), "version": cty.NumberIntVal(2),
			})),
			config: dataConfig(noTriggers, storeObj(map[string]cty.Value{
				"input": str("two"), "version": str("2"),
			})),
			want: storeObj(map[string]cty.Value{"output": unknownStr, "version": str("2")}),
		},
		"version-added-refreshes-same-input": {
			prior: dataPrior(noTriggers, storeObj(map[string]cty.Value{"output": str("x")})),
			config: dataConfig(noTriggers, storeObj(map[string]cty.Value{
				"input": str("x"), "version": cty.NumberIntVal(1),
			})),
			want: storeObj(map[string]cty.Value{"output": unknownStr, "version": cty.NumberIntVal(1)}),
		},
		"version-removed-same-input-kept": {
			prior: dataPrior(noTriggers, storeObj(map[string]cty.Value{
				"output": str("two"), "version": cty.NumberIntVal(2),
			})),
			config: dataConfig(noTriggers, storeObj(map[string]cty.Value{"input": str("two")})),
			want:   storeObj(map[string]cty.Value{"output": str("two")}),
		},
		"version-bump-null-input-null-stored": {
			prior:  dataPrior(noTriggers, storeObj(map[string]cty.Value{"version": cty.NumberIntVal(1)})),
			config: dataConfig(noTriggers, storeObj(map[string]cty.Value{"version": cty.NumberIntVal(2)})),
			want:   storeObj(map[string]cty.Value{"version": cty.NumberIntVal(2)}),
		},
		"version-bump-null-input-stored-value": {
			prior: dataPrior(noTriggers, storeObj(map[string]cty.Value{
				"output": str("x"), "version": cty.NumberIntVal(1),
			})),
			config: dataConfig(noTriggers, storeObj(map[string]cty.Value{"version": cty.NumberIntVal(2)})),
			want:   storeObj(map[string]cty.Value{"output": cty.UnknownVal(cty.DynamicPseudoType), "version": cty.NumberIntVal(2)}),
		},
		"version-unknown-refreshes": {
			prior: dataPrior(noTriggers, storeObj(map[string]cty.Value{
				"output": str("x"), "version": cty.NumberIntVal(1),
			})),
			config: dataConfig(noTriggers, storeObj(map[string]cty.Value{
				"input": str("x"), "version": cty.UnknownVal(cty.Number),
			})),
			want: storeObj(map[string]cty.Value{"output": unknownStr, "version": cty.UnknownVal(cty.Number)}),
		},
		"sensitive-toggle-moves-the-value": {
			prior: dataPrior(noTriggers, storeObj(map[string]cty.Value{
				"sensitive_output": str("one"), "sensitive": cty.True, "version": cty.NumberIntVal(1),
			})),
			config: dataConfig(noTriggers, storeObj(map[string]cty.Value{
				"input": str("two"), "sensitive": cty.False, "version": cty.NumberIntVal(1),
			})),
			want: storeObj(map[string]cty.Value{"output": str("one"), "sensitive": cty.False, "version": cty.NumberIntVal(1)}),
		},
		"sensitive-on-moves-the-value": {
			prior:  dataPrior(noTriggers, storeObj(map[string]cty.Value{"output": str("one")})),
			config: dataConfig(noTriggers, storeObj(map[string]cty.Value{"input": str("one"), "sensitive": cty.True})),
			want:   storeObj(map[string]cty.Value{"sensitive_output": str("one"), "sensitive": cty.True}),
		},
		"sensitive-on-and-refresh": {
			prior:  dataPrior(noTriggers, storeObj(map[string]cty.Value{"output": str("x")})),
			config: dataConfig(noTriggers, storeObj(map[string]cty.Value{"input": str("zzz"), "sensitive": cty.True})),
			want:   storeObj(map[string]cty.Value{"sensitive_output": unknownStr, "sensitive": cty.True}),
		},
		"replace-on-refresh": {
			prior: dataPrior(noTriggers, storeObj(map[string]cty.Value{
				"sensitive_output": str("one"), "sensitive": cty.True, "replace": cty.True, "version": cty.NumberIntVal(1),
			})),
			config: dataConfig(noTriggers, storeObj(map[string]cty.Value{
				"input": str("two"), "sensitive": cty.True, "replace": cty.True, "version": cty.NumberIntVal(2),
			})),
			want: storeObj(map[string]cty.Value{
				"sensitive_output": unknownStr, "sensitive": cty.True, "replace": cty.True, "version": cty.NumberIntVal(2),
			}),
			replace: []cty.Path{storeInput},
			newID:   true,
		},
		"replace-on-refresh-null-input": {
			prior: dataPrior(noTriggers, storeObj(map[string]cty.Value{
				"output": str("x"), "version": cty.NumberIntVal(1),
			})),
			config: dataConfig(noTriggers, storeObj(map[string]cty.Value{
				"replace": cty.True, "version": cty.NumberIntVal(2),
			})),
			want:    storeObj(map[string]cty.Value{"replace": cty.True, "version": cty.NumberIntVal(2)}),
			replace: []cty.Path{storeInput},
			newID:   true,
		},
		"replace-block-added": {
			prior:   dataPrior(noTriggers, nullStore),
			config:  dataConfig(noTriggers, storeObj(map[string]cty.Value{"input": str("x"), "replace": cty.True})),
			want:    storeObj(map[string]cty.Value{"output": unknownStr, "replace": cty.True}),
			replace: []cty.Path{storeInput},
			newID:   true,
		},
		"replace-added-without-refresh": {
			prior: dataPrior(noTriggers, storeObj(map[string]cty.Value{
				"sensitive_output": str("one"), "sensitive": cty.True, "version": cty.NumberIntVal(1),
			})),
			config: dataConfig(noTriggers, storeObj(map[string]cty.Value{
				"input": str("two"), "sensitive": cty.True, "replace": cty.True, "version": cty.NumberIntVal(1),
			})),
			want: storeObj(map[string]cty.Value{
				"sensitive_output": str("one"), "sensitive": cty.True, "replace": cty.True, "version": cty.NumberIntVal(1),
			}),
		},
		"replace-sensitive-toggle-updates": {
			prior: dataPrior(noTriggers, storeObj(map[string]cty.Value{
				"sensitive_output": str("two"), "sensitive": cty.True, "replace": cty.True, "version": cty.NumberIntVal(2),
			})),
			config: dataConfig(noTriggers, storeObj(map[string]cty.Value{
				"input": str("two"), "sensitive": cty.False, "replace": cty.True, "version": cty.NumberIntVal(2),
			})),
			want: storeObj(map[string]cty.Value{
				"output": str("two"), "sensitive": cty.False, "replace": cty.True, "version": cty.NumberIntVal(2),
			}),
		},
		"triggers-replace-rereads-input": {
			prior: dataPrior(str("a"), storeObj(map[string]cty.Value{
				"output": str("secret-one"), "version": cty.NumberIntVal(1),
			})),
			config: dataConfig(str("b"), storeObj(map[string]cty.Value{
				"input": str("secret-one"), "version": cty.NumberIntVal(1),
			})),
			want:    storeObj(map[string]cty.Value{"output": unknownStr, "version": cty.NumberIntVal(1)}),
			replace: []cty.Path{cty.GetAttrPath("triggers_replace")},
			newID:   true,
		},
		"triggers-replace-null-input": {
			prior:   dataPrior(str("a"), storeObj(map[string]cty.Value{"output": str("x")})),
			config:  dataConfig(str("b"), storeObj(nil)),
			want:    storeObj(map[string]cty.Value{"output": nullDyn}),
			replace: []cty.Path{cty.GetAttrPath("triggers_replace")},
			newID:   true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			resp := planStore(t, tc.prior, tc.config)
			if resp.Diagnostics.HasErrors() {
				t.Fatalf("unexpected error: %s", resp.Diagnostics.Err())
			}
			got := resp.PlannedState.GetAttr("store")
			if !got.RawEquals(tc.want) {
				t.Errorf("planned store\n got: %#v\nwant: %#v", got, tc.want)
			}
			if len(resp.RequiresReplace) != len(tc.replace) {
				t.Fatalf("RequiresReplace = %#v, want %#v", resp.RequiresReplace, tc.replace)
			}
			for i := range tc.replace {
				if !resp.RequiresReplace[i].Equals(tc.replace[i]) {
					t.Errorf("RequiresReplace[%d] = %#v, want %#v", i, resp.RequiresReplace[i], tc.replace[i])
				}
			}
			if id := resp.PlannedState.GetAttr("id"); id.IsKnown() == tc.newID {
				t.Errorf("planned id %#v; want unknown: %v", id, tc.newID)
			}
		})
	}
}

// TestManagedDataStorePlanUnknownArguments: sensitive and replace must be
// known to plan, in Terraform's words, on the attribute.
func TestManagedDataStorePlanUnknownArguments(t *testing.T) {
	for _, name := range []string{"sensitive", "replace"} {
		t.Run(name, func(t *testing.T) {
			config := dataConfig(noTriggers, storeObj(map[string]cty.Value{
				"input": cty.StringVal("x"),
				name:    cty.UnknownVal(cty.Bool),
			}))
			resp := planStore(t, cty.NilVal, config)
			if !resp.Diagnostics.HasErrors() {
				t.Fatal("planned an unknown argument")
			}
			diag := resp.Diagnostics[0]
			if got := diag.Description().Summary; got != "unexpected unknown value" {
				t.Errorf("summary %q", got)
			}
			want := `the "` + name + `" attribute must be known in order to plan changes to this resource`
			if got := diag.Description().Detail; got != want {
				t.Errorf("detail %q, want %q", got, want)
			}
			// The planned value stays well formed: write-only input is null.
			if in := resp.PlannedState.GetAttr("store").GetAttr("input"); !in.IsNull() {
				t.Errorf("planned store.input %#v on an error", in)
			}
		})
	}
}

// TestManagedDataStorePlanNoInputInPlan: the configured input never reaches a
// planned value, whatever the plan does with it.
func TestManagedDataStorePlanNoInputInPlan(t *testing.T) {
	secret := cty.StringVal("secret")
	for name, prior := range map[string]cty.Value{
		"create": cty.NilVal,
		"update": dataPrior(noTriggers, storeObj(map[string]cty.Value{"output": cty.StringVal("x")})),
		"kept":   dataPrior(noTriggers, storeObj(map[string]cty.Value{"output": secret})),
	} {
		t.Run(name, func(t *testing.T) {
			config := dataConfig(noTriggers, storeObj(map[string]cty.Value{"input": secret, "sensitive": cty.True}))
			resp := planStore(t, prior, config)
			if resp.Diagnostics.HasErrors() {
				t.Fatal(resp.Diagnostics.Err())
			}
			if in := resp.PlannedState.GetAttr("store").GetAttr("input"); !in.IsNull() {
				t.Errorf("planned store.input %#v; write-only must plan null", in)
			}
		})
	}
}

func TestManagedDataStoreApply(t *testing.T) {
	str := cty.StringVal
	for name, tc := range map[string]struct {
		planned cty.Value // the planned store
		config  cty.Value // the configured store
		want    cty.Value
	}{
		"takes-input": {
			planned: storeObj(map[string]cty.Value{"output": cty.UnknownVal(cty.String)}),
			config:  storeObj(map[string]cty.Value{"input": str("two")}),
			want:    storeObj(map[string]cty.Value{"output": str("two")}),
		},
		"takes-input-sensitive": {
			planned: storeObj(map[string]cty.Value{"sensitive": cty.True, "sensitive_output": cty.UnknownVal(cty.String)}),
			config:  storeObj(map[string]cty.Value{"input": str("two"), "sensitive": cty.True}),
			want:    storeObj(map[string]cty.Value{"sensitive": cty.True, "sensitive_output": str("two")}),
		},
		"takes-null-input": {
			planned: storeObj(map[string]cty.Value{"output": cty.UnknownVal(cty.DynamicPseudoType)}),
			config:  storeObj(nil),
			want:    storeObj(nil),
		},
		"keeps-what-was-planned": {
			planned: storeObj(map[string]cty.Value{"output": str("one"), "version": cty.NumberIntVal(1)}),
			config:  storeObj(map[string]cty.Value{"input": str("three"), "version": cty.NumberIntVal(1)}),
			want:    storeObj(map[string]cty.Value{"output": str("one"), "version": cty.NumberIntVal(1)}),
		},
		"version-known-at-apply": {
			planned: storeObj(map[string]cty.Value{"output": cty.UnknownVal(cty.String), "version": cty.UnknownVal(cty.String)}),
			config:  storeObj(map[string]cty.Value{"input": str("x"), "version": str("v2")}),
			want:    storeObj(map[string]cty.Value{"output": str("x"), "version": str("v2")}),
		},
		"whole-block-unknown-at-plan": {
			planned: cty.UnknownVal(dataStoreBlock().Block.ImpliedType()),
			config:  storeObj(map[string]cty.Value{"input": str("z"), "sensitive": cty.True}),
			want:    storeObj(map[string]cty.Value{"sensitive": cty.True, "sensitive_output": str("z")}),
		},
		"no-block": {
			planned: nullStore,
			config:  nullStore,
			want:    nullStore,
		},
	} {
		t.Run(name, func(t *testing.T) {
			planned := dataObj(cty.StringVal("prior-id"), noTriggers, tc.planned)
			resp := NewProviderWithStore().ApplyResourceChange(context.Background(), providers.ApplyResourceChangeRequest{
				TypeName:     "terraform_data",
				PriorState:   planned,
				PlannedState: planned,
				Config:       dataConfig(noTriggers, tc.config),
			})
			if resp.Diagnostics.HasErrors() {
				t.Fatal(resp.Diagnostics.Err())
			}
			got := resp.NewState.GetAttr("store")
			if !got.RawEquals(tc.want) {
				t.Errorf("new store\n got: %#v\nwant: %#v", got, tc.want)
			}
		})
	}
}

// TestManagedDataStoreRoundTrip: a create planned and applied, then planned
// again with the same input (no change) and a new one (update), as a host
// drives it.
func TestManagedDataStoreRoundTrip(t *testing.T) {
	p := NewProviderWithStore()
	schema := dataStoreResourceSchemaWithStore().Block
	ctx := context.Background()
	step := func(prior, config cty.Value) cty.Value {
		t.Helper()
		if prior == cty.NilVal {
			prior = cty.NullVal(schema.ImpliedType())
		}
		plan := p.PlanResourceChange(ctx, providers.PlanResourceChangeRequest{
			TypeName: "terraform_data", PriorState: prior, Config: config,
			ProposedNewState: objchange.ProposedNew(schema, prior, config),
		})
		if plan.Diagnostics.HasErrors() {
			t.Fatal(plan.Diagnostics.Err())
		}
		if errs := objchange.AssertPlanValid(schema, prior, config, plan.PlannedState); len(errs) > 0 {
			t.Fatalf("invalid plan: %v", errs)
		}
		apply := p.ApplyResourceChange(ctx, providers.ApplyResourceChangeRequest{
			TypeName: "terraform_data", PriorState: prior, PlannedState: plan.PlannedState, Config: config,
		})
		if apply.Diagnostics.HasErrors() {
			t.Fatal(apply.Diagnostics.Err())
		}
		if errs := objchange.AssertObjectCompatible(schema, plan.PlannedState, apply.NewState); len(errs) > 0 {
			t.Fatalf("applied object incompatible with the plan: %v", errs)
		}
		return apply.NewState
	}

	cfg := func(input string) cty.Value {
		return dataConfig(noTriggers, storeObj(map[string]cty.Value{"input": cty.StringVal(input)}))
	}
	state := step(cty.NilVal, cfg("one"))
	if got := state.GetAttr("store").GetAttr("output"); !got.RawEquals(cty.StringVal("one")) {
		t.Fatalf("after create store.output = %#v", got)
	}
	if !state.GetAttr("store").GetAttr("input").IsNull() {
		t.Fatal("state holds store.input")
	}
	// The state as a statefile holds it, and the provider reads it back.
	js, err := ctyjson.Marshal(state, schema.ImpliedType())
	if err != nil {
		t.Fatal(err)
	}
	up := p.UpgradeResourceState(ctx, providers.UpgradeResourceStateRequest{TypeName: "terraform_data", RawStateJSON: js})
	if up.Diagnostics.HasErrors() {
		t.Fatal(up.Diagnostics.Err())
	}
	if !up.UpgradedState.RawEquals(state) {
		t.Fatalf("upgraded %#v, want %#v", up.UpgradedState, state)
	}
	state = step(state, cfg("two"))
	if got := state.GetAttr("store").GetAttr("output"); !got.RawEquals(cty.StringVal("two")) {
		t.Fatalf("after update store.output = %#v", got)
	}
}

func TestManagedDataStoreSchema(t *testing.T) {
	resp := NewProviderWithStore().GetProviderSchema(context.Background())
	block := resp.ResourceTypes["terraform_data"].Block
	if err := block.InternalValidate(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"id", "input", "output", "triggers_replace"} {
		if block.Attributes[name] == nil {
			t.Errorf("top-level %q missing", name)
		}
	}
	store := block.BlockTypes["store"]
	if store == nil || store.Nesting != configschema.NestingSingle {
		t.Fatalf("store block %#v; want a single-nested block", store)
	}
	attrs := store.Block.Attributes
	if a := attrs["input"]; a == nil || !a.WriteOnly || !a.Optional || a.Type != cty.DynamicPseudoType {
		t.Errorf("store.input %#v; want optional, write-only, dynamic", a)
	}
	if a := attrs["sensitive_output"]; a == nil || !a.Sensitive || !a.Computed {
		t.Errorf("store.sensitive_output %#v; want computed, sensitive", a)
	}
	for _, name := range []string{"version", "replace", "sensitive", "output"} {
		if attrs[name] == nil {
			t.Errorf("store.%s missing", name)
		}
	}
	if resp.ResourceTypes["terraform_data"].Version != 0 {
		t.Error("schema version moved; Terraform 1.16 keeps 0")
	}
	if len(resp.Functions) == 0 {
		t.Error("the provider's functions are gone")
	}

	// tofu's own provider is unchanged.
	upstream := NewProvider().GetProviderSchema(context.Background())
	if _, ok := upstream.ResourceTypes["terraform_data"].Block.BlockTypes["store"]; ok {
		t.Error("NewProvider grew the store block; only NewProviderWithStore serves it")
	}
}

func TestManagedDataStoreUpgradeState(t *testing.T) {
	p := NewProviderWithStore()
	// A state written without the block, by OpenTofu's own terraform_data.
	old := `{"id":"x","input":{"value":"a","type":"string"},"output":{"value":"a","type":"string"},"triggers_replace":null}`
	resp := p.UpgradeResourceState(context.Background(), providers.UpgradeResourceStateRequest{
		TypeName: "terraform_data", RawStateJSON: []byte(old),
	})
	if resp.Diagnostics.HasErrors() {
		t.Fatal(resp.Diagnostics.Err())
	}
	if got := resp.UpgradedState.GetAttr("store"); !got.IsNull() {
		t.Errorf("store %#v; want null", got)
	}
	if got := resp.UpgradedState.GetAttr("output"); !got.RawEquals(cty.StringVal("a")) {
		t.Errorf("output %#v", got)
	}

	// One as Terraform 1.16.2 wrote it.
	tf := `{"id":"x","input":null,"output":null,"store":{"input":null,"output":null,"replace":null,"sensitive":true,` +
		`"sensitive_output":{"value":"one","type":"string"},"version":{"value":1,"type":"number"}},"triggers_replace":null}`
	resp = p.UpgradeResourceState(context.Background(), providers.UpgradeResourceStateRequest{
		TypeName: "terraform_data", RawStateJSON: []byte(tf),
	})
	if resp.Diagnostics.HasErrors() {
		t.Fatal(resp.Diagnostics.Err())
	}
	store := resp.UpgradedState.GetAttr("store")
	if got := store.GetAttr("sensitive_output"); !got.RawEquals(cty.StringVal("one")) {
		t.Errorf("sensitive_output %#v", got)
	}
	if got := store.GetAttr("version"); !got.RawEquals(cty.NumberIntVal(1)) {
		t.Errorf("version %#v", got)
	}
}

func TestManagedDataStoreImportAndMove(t *testing.T) {
	p := NewProviderWithStore()
	ty := dataStoreResourceSchemaWithStore().Block.ImpliedType()

	imp := p.ImportResourceState(context.Background(), providers.ImportResourceStateRequest{
		TypeName: "terraform_data",
		Target:   providers.ImportTarget{ID: "some-id"},
	})
	if imp.Diagnostics.HasErrors() {
		t.Fatal(imp.Diagnostics.Err())
	}
	state := imp.ImportedResources[0].State
	if !state.Type().Equals(ty) {
		t.Errorf("imported type %#v, want %#v", state.Type(), ty)
	}
	if !state.GetAttr("store").IsNull() {
		t.Error("imported store not null")
	}

	mv := p.MoveResourceState(context.Background(), providers.MoveResourceStateRequest{
		SourceTypeName:  "null_resource",
		TargetTypeName:  "terraform_data",
		SourceStateJSON: []byte(`{"id":"n","triggers":{"a":"b"}}`),
		SourceProviderAddress: addrs.Provider{
			Type: "null", Namespace: "hashicorp", Hostname: addrs.DefaultProviderRegistryHost,
		}.String(),
	})
	if mv.Diagnostics.HasErrors() {
		t.Fatal(mv.Diagnostics.Err())
	}
	if !mv.TargetState.Type().HasAttribute("store") || !mv.TargetState.GetAttr("store").IsNull() {
		t.Errorf("moved state %#v; want a null store", mv.TargetState)
	}
	if err := checkConform(mv.TargetState, ty); err != "" {
		t.Error(err)
	}
}

func checkConform(v cty.Value, ty cty.Type) string {
	if errs := v.Type().TestConformance(ty); len(errs) > 0 {
		var b strings.Builder
		for _, e := range errs {
			b.WriteString(e.Error() + "; ")
		}
		return b.String()
	}
	return ""
}
