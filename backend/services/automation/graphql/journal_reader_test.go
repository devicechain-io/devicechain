// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/stretchr/testify/require"
)

func TestInternalJournalReadRequiresTenantWideIntentReadAndLifecycle(t *testing.T) {
	s := newStore(t)
	s.published("acme", "journal")
	allowed := person("acme", auth.IntentRead)
	tenant := core.WithTenant(context.Background(), "acme")
	claims := func(tokenType string, scopes []string, client string) context.Context {
		return auth.WithClaims(tenant, &auth.Claims{
			Tenant: "acme", TokenType: tokenType, ScopeAnchors: scopes, ClientId: client,
			Authorities: []string{string(auth.IntentRead)},
		})
	}
	for _, caller := range []struct {
		name string
		ctx  context.Context
		want error
	}{
		{"anonymous", tenant, auth.ErrUnauthenticated},
		{"no read grant", person("acme", auth.IntentWrite), auth.ErrForbidden},
		{"scoped", claims(auth.TokenTypeAccess, []string{"customer:acme"}, ""), auth.ErrScopeUnsupported},
		{"service", claims(auth.TokenTypeService, nil, ""), auth.ErrForbidden},
	} {
		t.Run(caller.name, func(t *testing.T) {
			got, err := s.r.readIntentJournal(caller.ctx, "journal", nil, 1)
			require.ErrorIs(t, err, caller.want)
			require.Nil(t, got)
		})
	}
	for _, caller := range []context.Context{allowed, claims(auth.TokenTypeAccess, nil, "agent")} {
		got, err := s.r.readIntentJournal(caller, "journal", nil, 1)
		require.NoError(t, err)
		require.Len(t, got.Events, 1)
	}

	s.r.Lifecycle = &Lifecycle{
		Strict:  func(string) bool { return true },
		Deleted: func(string) bool { return true },
	}
	for _, token := range []string{"journal", "absent"} {
		got, err := s.r.readIntentJournal(allowed, token, nil, 0)
		var refused *RefusalError
		require.ErrorAs(t, err, &refused, "tenant lifecycle must precede journal validation and lookup")
		require.Equal(t, CodeTenantDeleted, refused.Code)
		require.Nil(t, got)
	}
}

func TestServedIntentFeed(t *testing.T) {
	s := newStore(t)
	s.published("acme", "journal")
	cursors, err := model.NewFeedCursors(strings.Repeat("01", 32))
	require.NoError(t, err)
	s.r.FeedCursors = func() (*model.FeedCursors, error) { return cursors, nil }
	ctx := person("acme", auth.IntentRead)
	schema := gqlcore.MustParseSchema(SchemaContent, s.r)
	tail := schema.Exec(ctx, `{ intentEvents(token:"journal", start:TAIL) {
		edges { event { id } } nextCursor snapshot { lifecycle epoch status { state } }
	} }`, "", nil)
	require.Empty(t, tail.Errors)
	require.Contains(t, string(tail.Data), `"snapshot":{"lifecycle":"SHADOW","epoch":"1","status":null}`)
	require.Contains(t, string(tail.Data), `"edges":[]`)
	invalid := `{ intentEvents(token:"journal", after:"malformed") { nextCursor } }`
	require.Equal(t, "INVALID_CURSOR", code(t, exec(t, s.r, ctx, invalid)))
	require.ErrorContains(t, exec(t, s.r, ctx, `{ intentEvents(token:"journal", first:101) { nextCursor } }`)[0], "page size")
	require.ErrorContains(t, exec(t, s.r, ctx, `{ intentEvents(token:"journal", start:HISTORY, after:"saved") { nextCursor } }`)[0], "cannot be combined")
	s.r.Lifecycle = &Lifecycle{Strict: func(string) bool { return true }, Deleted: func(string) bool { return true }}
	require.Equal(t, CodeTenantDeleted, code(t, exec(t, s.r, ctx, invalid)))
}
