// Copyright (c) The Turf Authors
// SPDX-License-Identifier: MPL-2.0

package tf

// Downstream: terraform_data's store block, for a host that stands in for
// Terraform 1.16. NewProviderWithStore serves the same provider NewProvider
// does, with one more block on terraform_data; NewProvider, and so tofu
// itself, is unchanged.
//
// The block holds a value across plan and apply without the value passing
// through state or the plan on its way in: store.input is write-only, so it
// may be ephemeral, and what is kept is the copy the provider makes of it at
// apply, in store.output, or in store.sensitive_output when store.sensitive is
// true. The behaviour below is Terraform 1.16's as its documentation states it
// and as its binary was observed to plan and apply; nothing of its source was
// consulted.

import (
	"context"
	"fmt"

	"github.com/zclconf/go-cty/cty"
	ctyjson "github.com/zclconf/go-cty/cty/json"

	"github.com/opentofu/opentofu/internal/configs/configschema"
	"github.com/opentofu/opentofu/internal/providers"
	"github.com/opentofu/opentofu/internal/tfdiags"
)

// NewProviderWithStore returns the built-in terraform provider with
// terraform_data's store block, as Terraform 1.16 serves it:
//
//   - store.input (write-only, any type) is copied at apply into
//     store.output, or into store.sensitive_output when store.sensitive is
//     true. The other of the two is null.
//   - With store.version unset, the copy is taken again whenever input
//     differs from the value stored. With it set, input is not consulted
//     until version changes to another value (unsetting it only returns to
//     comparing input).
//   - store.replace = true makes a new copy replace the instance rather than
//     update it, through the write-only path store.input.
//   - Toggling store.sensitive alone moves the stored value between the two
//     attributes without reading input.
//
// Everything else is the provider NewProvider returns.
func NewProviderWithStore() providers.Interface {
	return storeProvider{Provider: &Provider{funcs: getProviderFuncs()}}
}

// storeProvider is the built-in provider with terraform_data's store block.
// The upstream methods plan and apply the top-level attributes as they always
// have — they carry the block through untouched — and these finish the block.
type storeProvider struct {
	*Provider
}

// dataStoreBlock is terraform_data's store block.
func dataStoreBlock() *configschema.NestedBlock {
	return &configschema.NestedBlock{
		Nesting: configschema.NestingSingle,
		Block: configschema.Block{
			Attributes: map[string]*configschema.Attribute{
				"input":            {Type: cty.DynamicPseudoType, Optional: true, WriteOnly: true},
				"version":          {Type: cty.DynamicPseudoType, Optional: true},
				"replace":          {Type: cty.Bool, Optional: true},
				"sensitive":        {Type: cty.Bool, Optional: true},
				"output":           {Type: cty.DynamicPseudoType, Computed: true},
				"sensitive_output": {Type: cty.DynamicPseudoType, Computed: true, Sensitive: true},
			},
		},
	}
}

// dataStoreResourceSchemaWithStore is terraform_data's schema with the store
// block. The schema version stays 0, as Terraform's does: a state written
// without the block decodes with it null.
func dataStoreResourceSchemaWithStore() providers.Schema {
	schema := dataStoreResourceSchema()
	schema.Block.BlockTypes = map[string]*configschema.NestedBlock{
		"store": dataStoreBlock(),
	}
	return schema
}

// GetProviderSchema is the upstream schema with the store block on
// terraform_data.
func (p storeProvider) GetProviderSchema(ctx context.Context) providers.GetProviderSchemaResponse {
	resp := p.Provider.GetProviderSchema(ctx)
	resp.ResourceTypes["terraform_data"] = dataStoreResourceSchemaWithStore()
	return resp
}

// UpgradeResourceState decodes a stored object against the schema with the
// block; one written without it, by this provider's upstream form, decodes
// with store null.
func (p storeProvider) UpgradeResourceState(_ context.Context, req providers.UpgradeResourceStateRequest) (resp providers.UpgradeResourceStateResponse) {
	ty := dataStoreResourceSchemaWithStore().Block.ImpliedType()
	val, err := ctyjson.Unmarshal(req.RawStateJSON, ty)
	if err != nil {
		resp.Diagnostics = resp.Diagnostics.Append(err)
		return resp
	}
	resp.UpgradedState = val
	return resp
}

// ImportResourceState imports as upstream does, with no store block.
func (p storeProvider) ImportResourceState(ctx context.Context, req providers.ImportResourceStateRequest) providers.ImportResourceStateResponse {
	resp := p.Provider.ImportResourceState(ctx, req)
	for i := range resp.ImportedResources {
		resp.ImportedResources[i].State = withNullStore(resp.ImportedResources[i].State)
	}
	return resp
}

// MoveResourceState moves a null_resource as upstream does, with no store
// block.
func (p storeProvider) MoveResourceState(ctx context.Context, req providers.MoveResourceStateRequest) providers.MoveResourceStateResponse {
	resp := p.Provider.MoveResourceState(ctx, req)
	resp.TargetState = withNullStore(resp.TargetState)
	return resp
}

// PlanResourceChange plans the top-level attributes as upstream does, then
// the store block.
func (p storeProvider) PlanResourceChange(ctx context.Context, req providers.PlanResourceChangeRequest) providers.PlanResourceChangeResponse {
	resp := p.Provider.PlanResourceChange(ctx, req)
	if resp.Diagnostics.HasErrors() || resp.PlannedState == cty.NilVal || resp.PlannedState.IsNull() {
		return resp
	}
	return planDataStoreBlock(req, resp)
}

// ApplyResourceChange applies the top-level attributes as upstream does, then
// takes the store block's copy of its input where the plan left one unknown.
func (p storeProvider) ApplyResourceChange(ctx context.Context, req providers.ApplyResourceChangeRequest) providers.ApplyResourceChangeResponse {
	resp := p.Provider.ApplyResourceChange(ctx, req)
	if resp.NewState == cty.NilVal || resp.NewState.IsNull() {
		return resp
	}
	newState := resp.NewState.AsValueMap()
	newState["store"] = applyDataStoreBlock(req.PlannedState.GetAttr("store"), storeConfig(req.Config))
	resp.NewState = cty.ObjectVal(newState)
	return resp
}

// storeConfig is the configuration's store block, null when there is none.
func storeConfig(config cty.Value) cty.Value {
	if config.IsNull() || !config.IsKnown() || !config.Type().IsObjectType() || !config.Type().HasAttribute("store") {
		return cty.NullVal(dataStoreBlock().Block.ImpliedType())
	}
	return config.GetAttr("store")
}

// withNullStore adds a null store block to an object upstream built without
// one.
func withNullStore(v cty.Value) cty.Value {
	if v == cty.NilVal || v.IsNull() || !v.IsKnown() || !v.Type().IsObjectType() || v.Type().HasAttribute("store") {
		return v
	}
	m := v.AsValueMap()
	m["store"] = cty.NullVal(dataStoreBlock().Block.ImpliedType())
	return cty.ObjectVal(m)
}

// storeSlots names the attribute the stored value goes to and the one left
// null, by the sensitive argument.
func storeSlots(sensitive cty.Value) (target, other string) {
	if sensitive.IsKnown() && !sensitive.IsNull() && sensitive.True() {
		return "sensitive_output", "output"
	}
	return "output", "sensitive_output"
}

// planDataStoreBlock finishes a plan upstream made, whose store block is still
// the proposed one.
//
// The stored value is taken again from input — unknown until apply, unless
// input and what is stored are both null — when version is set and differs
// from the prior's, or, with version unset, when input differs from the value
// stored. Otherwise the stored value is kept as it is, in whichever attribute
// sensitive now names. A replacement of the instance (a changed
// triggers_replace, or store.replace with a new copy due) plans the block as a
// create would: input null gives null, anything else is unknown.
func planDataStoreBlock(req providers.PlanResourceChangeRequest, resp providers.PlanResourceChangeResponse) providers.PlanResourceChangeResponse {
	planned := resp.PlannedState.AsValueMap()
	proposed := req.ProposedNewState.GetAttr("store")
	switch {
	case proposed.IsNull():
		resp.PlannedState = cty.ObjectVal(planned)
		return resp
	case !proposed.IsKnown():
		// The block as a whole is not known yet; apply reads it from the
		// configuration.
		planned["store"] = cty.UnknownVal(dataStoreBlock().Block.ImpliedType())
		resp.PlannedState = cty.ObjectVal(planned)
		return resp
	}

	config := storeConfig(req.Config)
	if config.IsNull() || !config.IsKnown() {
		config = proposed
	}

	store := proposed.AsValueMap()
	// Write-only: null in every planned value.
	store["input"] = cty.NullVal(cty.DynamicPseudoType)

	for _, name := range []string{"sensitive", "replace"} {
		if !config.GetAttr(name).IsKnown() {
			resp.Diagnostics = resp.Diagnostics.Append(tfdiags.AttributeValue(
				tfdiags.Error,
				"unexpected unknown value",
				fmt.Sprintf("the %q attribute must be known in order to plan changes to this resource", name),
				cty.GetAttrPath("store").GetAttr(name),
			))
		}
	}
	if resp.Diagnostics.HasErrors() {
		planned["store"] = cty.ObjectVal(store)
		resp.PlannedState = cty.ObjectVal(planned)
		return resp
	}

	input := config.GetAttr("input")
	version := config.GetAttr("version")
	replace := config.GetAttr("replace")

	// What is stored: the proposed value carries the prior's, or one the
	// configuration sets, which Terraform takes as stored too.
	stored := proposed.GetAttr("output")
	if stored.IsNull() {
		stored = proposed.GetAttr("sensitive_output")
	}
	priorExists := !req.PriorState.IsNull()
	priorVersion := cty.NullVal(cty.DynamicPseudoType)
	if priorExists {
		if prior := req.PriorState.GetAttr("store"); !prior.IsNull() && prior.IsKnown() {
			priorVersion = prior.GetAttr("version")
		}
	}
	// The instance is being replaced already (upstream's triggers_replace).
	replacing := priorExists && len(resp.RequiresReplace) > 0

	// A version set and changed takes a new copy; with none set (removing one
	// included) input is compared with what is stored.
	refresh := replacing ||
		(!version.IsNull() && !version.RawEquals(priorVersion)) ||
		(version.IsNull() && !input.RawEquals(stored))

	target, other := storeSlots(config.GetAttr("sensitive"))
	store[other] = cty.NullVal(cty.DynamicPseudoType)
	fresh := func() cty.Value {
		if input.IsNull() {
			return input
		}
		return cty.UnknownVal(input.Type())
	}
	switch {
	case !refresh:
		store[target] = stored
	case replacing:
		store[target] = fresh()
	case priorExists && !replace.IsNull() && replace.True():
		// The write-only path, as Terraform names it: core replaces on a
		// write-only path whatever its before and after (both null).
		resp.RequiresReplace = append(resp.RequiresReplace, cty.GetAttrPath("store").GetAttr("input"))
		planned["id"] = cty.UnknownVal(cty.String).RefineNotNull()
		store[target] = fresh()
	case input.IsNull() && stored.IsNull():
		store[target] = stored
	default:
		store[target] = cty.UnknownVal(input.Type())
	}

	planned["store"] = cty.ObjectVal(store)
	resp.PlannedState = cty.ObjectVal(planned)
	return resp
}

// applyDataStoreBlock is the store block's new state: the planned block, with
// the stored value the plan left unknown taken from the configuration's input
// as it is at apply.
func applyDataStoreBlock(planned, config cty.Value) cty.Value {
	if planned.IsNull() {
		return planned
	}
	if !planned.IsKnown() {
		// Unknown as a whole at plan: the configuration says it all now.
		if config.IsNull() {
			return cty.NullVal(dataStoreBlock().Block.ImpliedType())
		}
		m := config.AsValueMap()
		target, other := storeSlots(config.GetAttr("sensitive"))
		m[target] = cty.UnknownVal(cty.DynamicPseudoType)
		m[other] = cty.NullVal(cty.DynamicPseudoType)
		planned = cty.ObjectVal(m)
	}

	input := cty.NullVal(cty.DynamicPseudoType)
	if !config.IsNull() {
		input = config.GetAttr("input")
	}
	store := planned.AsValueMap()
	for _, name := range []string{"output", "sensitive_output"} {
		if !store[name].IsKnown() {
			store[name] = input
		}
	}
	// An argument unknown at plan is known in the configuration by now.
	for _, name := range []string{"version", "replace", "sensitive"} {
		if !store[name].IsKnown() && !config.IsNull() {
			store[name] = config.GetAttr(name)
		}
	}
	store["input"] = cty.NullVal(cty.DynamicPseudoType)
	return cty.ObjectVal(store)
}
