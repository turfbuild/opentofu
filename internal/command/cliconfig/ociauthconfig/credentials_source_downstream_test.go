// Copyright (c) The Turf Authors
// SPDX-License-Identifier: MPL-2.0

package ociauthconfig

import "testing"

func TestSameFixedCredentials(t *testing.T) {
	static := func(password string, spec CredentialsSpecificity) CredentialsSource {
		return NewStaticCredentialsSource(NewBasicAuthCredentials("user", password), spec)
	}
	helper := func() CredentialsSource {
		return NewDockerCredentialHelperCredentialsSource("fake-for-testing", "https://registry.example.com", GlobalCredentialsSpecificity)
	}
	repo := RepositoryCredentialsSpecificity(1)

	for _, tc := range []struct {
		name string
		a, b CredentialsSource
		want bool
	}{
		{"none and none", nil, nil, true},
		{"equal static sources, built separately", static("secret", repo), static("secret", repo), true},
		{"equal OAuth sources", NewStaticCredentialsSource(NewOAuthCredentials("access", "refresh"), repo), NewStaticCredentialsSource(NewOAuthCredentials("access", "refresh"), repo), true},
		{"none and static", nil, static("secret", repo), false},
		{"static and none", static("secret", repo), nil, false},
		{"another password", static("old", repo), static("new", repo), false},
		{"another refresh token", NewStaticCredentialsSource(NewOAuthCredentials("access", "old"), repo), NewStaticCredentialsSource(NewOAuthCredentials("access", "new"), repo), false},
		{"another specificity", static("secret", repo), static("secret", GlobalCredentialsSpecificity), false},
		{"equal helper sources", helper(), helper(), false},
		{"helper and static", helper(), static("secret", repo), false},
		{"helper and none", helper(), nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := SameFixedCredentials(tc.a, tc.b); got != tc.want {
				t.Errorf("SameFixedCredentials = %t, want %t", got, tc.want)
			}
		})
	}

	t.Run("a helper source and itself", func(t *testing.T) {
		h := helper()
		if SameFixedCredentials(h, h) {
			t.Error("a helper source is the same as itself; a helper may answer differently each time")
		}
	})
}
