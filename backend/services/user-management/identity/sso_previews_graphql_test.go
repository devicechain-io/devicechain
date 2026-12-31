// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

// Each switch is told apart from the other, to whoever may read connections and nobody else.
func TestSsoPreviewsOverTheWire(t *testing.T) {
	s := newSsoServed(t)
	s.s.EnsureRole("system", "user-reader", "user:read")
	s.s.EnsureRole("system", "bystander", "tenant:read")
	signIn := func(email, role string) string {
		s.s.CreateIdentity(email, "its-password")
		s.s.GrantSystemRole(email, role)
		var out struct{ IdentityToken string }
		post(t, s.pub, loginSu, map[string]any{"e": email, "p": "its-password"}, "", "", "").field(t, "login", &out)
		return out.IdentityToken
	}
	reader, bystander := signIn("reader@example.com", "user-reader"), signIn("bystander@example.com", "bystander")
	const doc = `{ssoPreviews{saml scim}}`
	type previews struct{ Saml, Scim bool }
	for _, want := range []previews{{}, {Saml: true}, {Scim: true}} {
		s.s.Manager.SetSamlPreview(want.Saml)
		s.s.Manager.SetScimPreview(want.Scim)
		var got previews
		post(t, s.admin, doc, nil, reader, "", "").field(t, "ssoPreviews", &got)
		require.Equal(t, want, got)
	}
	require.Equal(t, http.StatusUnauthorized, post(t, s.admin, doc, nil, "", "", "").Status)
	require.Contains(t, post(t, s.admin, doc, nil, bystander, "", "").failed(t), "missing required authority")
}
