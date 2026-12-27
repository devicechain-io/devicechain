// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/devicechain-io/dc-microservice/boardreport"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/stretchr/testify/require"
)

func TestBoardReportsAreOffUnlessATenantIsNamed(t *testing.T) {
	policy, err := newBoardReportPolicy("", config.UserManagementConfiguration{})
	require.NoError(t, err)
	require.Nil(t, policy)
	_, err = newBoardReportPolicy("acme,,", config.UserManagementConfiguration{})
	require.ErrorContains(t, err, boardreport.TenantsEnv)
	policy, err = newBoardReportPolicy("acme", config.UserManagementConfiguration{})
	require.NoError(t, err)
	require.Equal(t, map[string]bool{"acme": true}, policy.Tenants)
	// Nothing mounts the caller's credential here, so it has no token and no other way to get one.
	_, err = policy.Permissions.Create(t.Context(), "acme", "a-member-token")
	require.Error(t, err)
}

type recordedQuery struct {
	url, tenant, document string
	variables             map[string]any
	answer                string
}

func (r *recordedQuery) Query(_ context.Context, url, tenant, document string, variables map[string]any, out any) error {
	r.url, r.tenant, r.document, r.variables = url, tenant, document, variables
	if out == nil {
		return nil
	}
	return json.Unmarshal([]byte(r.answer), out)
}

func TestReportPermissionClientSpeaksTheBoardReportWire(t *testing.T) {
	fake := &recordedQuery{answer: `{"permission":{"id":"p1","expiresAt":"2027-06-01T00:00:00Z"}}`}
	client := &reportPermissionClient{client: fake, base: "http://um"}
	made, err := client.Create(t.Context(), "acme", "a-member-token")
	require.NoError(t, err)
	require.Equal(t, "p1", made.ID)
	require.Equal(t, "http://um"+boardreport.CreatePath, fake.url)
	require.Equal(t, "acme", fake.tenant)
	require.Equal(t, boardreport.CreateDocument, fake.document)
	require.Equal(t, boardreport.CreateInput{OwnerToken: "a-member-token"}, fake.variables["input"])

	fake.answer = `{"permission":{"refusal":"RIGHTS_LOST"}}`
	refused, err := client.Create(t.Context(), "acme", "a-member-token")
	require.NoError(t, err)
	require.Equal(t, boardreport.RefusalRights, refused.Refusal)
	for _, empty := range []string{`{}`, `{"permission":null}`, `{"permission":{}}`} {
		fake.answer = empty
		_, err = client.Create(t.Context(), "acme", "a-member-token")
		require.Error(t, err, "an answer that says nothing is not a permission: %s", empty)
	}

	require.NoError(t, client.Revoke(t.Context(), "acme", "p1"))
	require.Equal(t, "http://um"+boardreport.RevokePath, fake.url)
	require.Equal(t, boardreport.RevokeDocument, fake.document)
	require.Equal(t, boardreport.PermissionInput{ID: "p1"}, fake.variables["input"])

	fake.answer = `{"token":{"token":"t1","recipients":["eva@x.io"]}}`
	token, err := client.Token(t.Context(), "acme", "p1", []string{"eva@x.io", "ben@x.io"})
	require.NoError(t, err)
	require.Equal(t, boardreport.Token{Token: "t1", Recipients: []string{"eva@x.io"}}, token)
	require.Equal(t, "http://um"+boardreport.TokenPath, fake.url)
	require.Equal(t, "acme", fake.tenant)
	require.Equal(t, boardreport.TokenDocument, fake.document)
	require.Equal(t, boardreport.TokenInput{ID: "p1", Recipients: []string{"eva@x.io", "ben@x.io"}}, fake.variables["input"])
	fake.answer = `{"token":{"refusal":"REVOKED"}}`
	token, err = client.Token(t.Context(), "acme", "p1", nil)
	require.NoError(t, err)
	require.Equal(t, boardreport.RefusalRevoked, token.Refusal)
	for _, neither := range []string{`{}`, `{"token":{}}`} {
		fake.answer = neither
		_, err = client.Token(t.Context(), "acme", "p1", nil)
		require.Error(t, err, neither)
	}
}
