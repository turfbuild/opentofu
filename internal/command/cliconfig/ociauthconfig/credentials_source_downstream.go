// Copyright (c) The Turf Authors
// SPDX-License-Identifier: MPL-2.0

package ociauthconfig

// SameFixedCredentials reports whether two selected credentials sources, each
// nil for a repository with no credentials configured, are sure to give the
// same credentials: both nil, or both static sources holding equal credentials
// at equal specificity. A source that asks a credential helper is the same as
// no source, itself included, since a helper may answer differently each time
// it is asked.
//
// This is for a downstream host that keeps a registry client only for as long
// as the credentials it was built with stand.
func SameFixedCredentials(a, b CredentialsSource) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	sa, ok := a.(*staticCredentialsSource)
	if !ok || sa == nil {
		return false
	}
	sb, ok := b.(*staticCredentialsSource)
	if !ok || sb == nil {
		return false
	}
	return *sa == *sb
}
