// Copyright (c) The Turf Authors
// SPDX-License-Identifier: MPL-2.0

package addrs

import (
	"github.com/opentofu/opentofu/internal/addrs"
)

// Reference is a parsed expression reference: the subject being referenced,
// the source range it was written at, and any remaining traversal past the
// subject. It is the unit OpenTofu's evaluator consumes when building an
// hcl.EvalContext, so a consumer assembling one needs to name this type.
type Reference = addrs.Reference

// The remaining reference subjects. Referenceable and the module/variable
// subjects are declared in addrs.go; these are the ones an implementation of
// lang.Data must handle but which had no alias, which is what made that
// interface unimplementable from outside this facade.
type (
	CountAttr     = addrs.CountAttr
	ForEachAttr   = addrs.ForEachAttr
	PathAttr      = addrs.PathAttr
	TerraformAttr = addrs.TerraformAttr
	Check         = addrs.Check
)

// ProviderFunction is a call to a provider-defined function,
// provider::<name>::<function> (or provider::<name>::<alias>::<function>),
// as a reference subject: lang.References reports one for each such call, and
// the evaluator hands it to the scope's ProviderFunction resolver rather than
// to lang.Data.
type ProviderFunction = addrs.ProviderFunction

// TypeKeyword is a type keyword — string, number, bool or any — written as a
// bare symbol where a type expression stands in an expression position, as in
// convert's second argument. lang.References reports one as a reference
// subject so that static analysis succeeds before anything knows whether the
// expression is a type or a value; a consumer building a value scope ignores
// it, as OpenTofu's own evaluator does, and HCL itself reports a type keyword
// used where a value is expected.
type TypeKeyword = addrs.TypeKeyword

// Caller is the special "caller" object available inside an action's
// configuration when it is evaluated for a resource's action_trigger, where it
// aliases the triggering resource instance. It is a reference subject in its
// own right — compare a reference's Subject against it — and carries no
// address of its own: the value is supplied on the evaluation scope, not
// resolved through lang.Data.
const Caller = addrs.Caller

// Self is the special "self" object available inside a resource's
// postconditions (and its provisioner and connection blocks), where it aliases
// the resource instance being checked. Like Caller it is a reference subject
// with no address of its own: the scope names the instance it stands for.
const Self = addrs.Self
