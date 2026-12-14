// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"testing"

	"github.com/devicechain-io/dc-ai-inference/schema"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func strp(s string) *string { return &s }

// testRootKey is a fixed 32-byte instance root key for the secret store in unit tests
// (never a real key). It only has to be 256-bit and stable across the test.
var testRootKey = []byte("0123456789abcdef0123456789abcdef")

// newTestApi spins up an in-memory sqlite database with the tenant-scope + token-grammar
// callbacks registered, the ai_providers + grant tables and their indexes + the shared
// secrets table migrated, and an envelope-encrypting secret store over the same DB, so
// the CRUD path (including the API-key round-trip and the grant invariants) is
// exercised exactly as production does.
func newTestApi(t *testing.T) *Api {
	t.Helper()
	// foreign_keys=1: SQLite ignores FOREIGN KEY constraints unless asked, so without
	// this the grant tables' ON DELETE RESTRICT would be declared by the migration and
	// enforced by nothing in these tests — leaving the claim that the database backs up
	// ErrProviderInUse resting on the Postgres golden alone. Postgres enforces it
	// always; turning it on here makes the two engines agree and makes the backstop a
	// thing the suite can actually prove.
	db, err := gorm.Open(sqlite.Open("file::memory:?_pragma=foreign_keys(1)"), &gorm.Config{})
	require.NoError(t, err)
	return newTestApiOn(t, db)
}

func newTestApiOn(t *testing.T, db *gorm.DB) *Api {
	t.Helper()
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, rdb.RegisterTokenGrammar(db))
	// Run the REAL migrations (tables + every index + the grant FKs), then the tests
	// below INSERT via the model types — so this also proves the migrations and the
	// models agree on the table names ("ai_providers", "ai_provider_tier_grants",
	// "ai_provider_tenant_grants", "ai_function_assignments"), the exact mismatch gorm's
	// initialism handling would otherwise introduce on all four. (schema imports no model
	// type, so there is no import cycle.)
	require.NoError(t, schemaMigrateAll(t, db))
	kek, err := secrets.NewInstanceKeyProvider(testRootKey)
	require.NoError(t, err)
	return NewApi(&rdb.RdbManager{Database: db}, secrets.NewStore(db, kek))
}

// schemaMigrateAll runs ai-inference's real migrations, in order, against db. Shared so
// that a harness variant (see auditedTestApi) cannot drift from this one by forgetting a
// migration — a divergence that would show up as a missing table in one suite only.
//
// It iterates schema.Migrations rather than naming the migrations, which closes that drift
// entirely rather than relying on this helper being kept in step: whatever the service
// actually ships is what the tests build. It used to enumerate three constructors, and the
// GA squash — which replaced them with a single baseline — is exactly the change that breaks
// an enumeration.
//
// 🔴 THAT LIST ALREADY CARRIES core/secrets' SCHEMA — it is schema.Migrations[0] — so do not
// run secrets.NewSecretStoreSchema() alongside this call. Both fixtures here used to, and
// the second pass is an AutoMigrate over a table that already exists: gorm's migrator reads
// its columns with a bare Table(name).Limit(1).Rows(), a statement the tenant-scope callback
// cannot classify and now refuses outside a system context.
func schemaMigrateAll(t *testing.T, db *gorm.DB) error {
	t.Helper()
	for _, m := range schema.Migrations {
		if err := m.Migrate(db); err != nil {
			return err
		}
	}
	return nil
}

// secretValue resolves a provider's stored API key (looked up by token to get its
// immutable id, the secret's key), or "" when none.
func secretValue(t *testing.T, api *Api, ctx context.Context, token string) string {
	t.Helper()
	found, err := api.AIProvidersByToken(ctx, []string{token})
	require.NoError(t, err)
	require.Len(t, found, 1)
	value, err := api.Secrets.Resolve(ctx, AIProviderSecretRef(found[0].ID))
	if errors.Is(err, secrets.ErrSecretNotFound) {
		return ""
	}
	require.NoError(t, err)
	return string(value)
}

func claudeReq(token string, secret *string) *AIProviderCreateRequest {
	return &AIProviderCreateRequest{
		Token:   token,
		Name:    strp("Claude"),
		Kind:    string(AIProviderKindAnthropic),
		Model:   "claude-opus-4-8",
		Enabled: true,
		Secret:  secret,
	}
}

// disableProvider builds an update that takes a model out of service and says NOTHING
// about anything else.
//
// 🔴 IT EXISTS TO KEEP WHAT A TEST LEAVES ABSENT VISIBLE. Under the full-replace input
// these call sites built a whole create request and flipped one flag, which restated
// every other field — including the write-only key, whose nil happened to mean
// "preserve". Under three states an absent field is left alone, so what the test is
// actually exercising is now the only thing in the literal.
func disableProvider() *AIProviderUpdateRequest {
	return &AIProviderUpdateRequest{Enabled: dcgraphql.OptionalBoolOf(false)}
}

// TestProviderCrud exercises create -> read -> update -> delete, including the
// write-only API-key round-trip.
func TestProviderCrud(t *testing.T) {
	api := newTestApi(t)
	ctx := context.Background()

	created, err := api.CreateAIProvider(ctx, claudeReq("primary", strp("sk-test-123")))
	require.NoError(t, err)
	assert.Equal(t, "primary", created.Token)
	assert.Equal(t, "sk-test-123", secretValue(t, api, ctx, "primary"))

	// Read back.
	found, err := api.AIProvidersByToken(ctx, []string{"primary"})
	require.NoError(t, err)
	require.Len(t, found, 1)
	assert.Equal(t, "claude-opus-4-8", found[0].ModelID)

	// A partial update naming the model and NOTHING else. The secret is absent, which
	// preserves the stored key — and so is every other field, which is the half the
	// full-replace shape could not express.
	_, err = api.UpdateAIProvider(ctx, "primary", &AIProviderUpdateRequest{
		Model: dcgraphql.OptionalStringOf("claude-haiku-4-5-20251001"),
	}, nil)
	require.NoError(t, err)
	found, _ = api.AIProvidersByToken(ctx, []string{"primary"})
	assert.Equal(t, "claude-haiku-4-5-20251001", found[0].ModelID)
	assert.Equal(t, "sk-test-123", secretValue(t, api, ctx, "primary"), "an absent secret preserves the stored key")

	// A value ROTATES the key.
	_, err = api.UpdateAIProvider(ctx, "primary", &AIProviderUpdateRequest{
		Secret: dcgraphql.OptionalStringOf("sk-test-999"),
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, "sk-test-999", secretValue(t, api, ctx, "primary"))

	// 🔴 AN EXPLICIT NULL DELETES IT, and that spelling is NEW. Under the old pointer the
	// clear was the empty STRING, because a pointer had no third state to give it.
	_, err = api.UpdateAIProvider(ctx, "primary", &AIProviderUpdateRequest{
		Secret: dcgraphql.ClearedString(),
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, "", secretValue(t, api, ctx, "primary"))

	// …and the empty string still clears, so a caller spelling it the old way is not
	// silently left with a live key. Re-seal first, or this asserts nothing.
	_, err = api.UpdateAIProvider(ctx, "primary", &AIProviderUpdateRequest{
		Secret: dcgraphql.OptionalStringOf("sk-test-re-sealed"),
	}, nil)
	require.NoError(t, err)
	require.Equal(t, "sk-test-re-sealed", secretValue(t, api, ctx, "primary"),
		"precondition: the empty-string clear below proves nothing against an absent key")
	_, err = api.UpdateAIProvider(ctx, "primary", &AIProviderUpdateRequest{
		Secret: dcgraphql.OptionalStringOf(""),
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, "", secretValue(t, api, ctx, "primary"))

	// Delete removes the row.
	deleted, err := api.DeleteAIProvider(ctx, "primary")
	require.NoError(t, err)
	assert.True(t, deleted)
	found, _ = api.AIProvidersByToken(ctx, []string{"primary"})
	assert.Empty(t, found)
}

// TestUnknownKindRejected pins the fail-closed vocabulary gate: a kind with no shipped
// Provider impl is refused at write.
//
// It used to name `openai-compatible` as the example, which stopped being one when that
// kind gained an impl. The example is now a value nothing will ever implement, on
// purpose: an example drawn from the "reserved but not yet built" list is a test that
// silently stops testing the day the thing is built.
func TestUnknownKindRejected(t *testing.T) {
	api := newTestApi(t)
	req := claudeReq("x", nil)
	req.Kind = "no-such-provider-family"
	_, err := api.CreateAIProvider(context.Background(), req)
	assert.ErrorIs(t, err, ErrUnknownProviderKind)
}

// TestBadEndpointRejected rejects a non-http(s) endpoint at write.
func TestBadEndpointRejected(t *testing.T) {
	api := newTestApi(t)
	req := claudeReq("x", nil)
	req.Endpoint = strp("file:///etc/passwd")
	_, err := api.CreateAIProvider(context.Background(), req)
	assert.ErrorIs(t, err, ErrInvalidEndpoint)
}

// TestEndpointQueryRejected rejects an endpoint carrying a query or fragment — the
// provider impl splices its API path onto this base, so a query/fragment would build a
// broken URL.
func TestEndpointQueryRejected(t *testing.T) {
	api := newTestApi(t)
	for _, ep := range []string{"https://host/base?x=1", "https://host/base#frag"} {
		req := claudeReq("x", nil)
		req.Endpoint = strp(ep)
		_, err := api.CreateAIProvider(context.Background(), req)
		assert.ErrorIs(t, err, ErrInvalidEndpoint, ep)
	}
}

// TestGrantToUnknownProvider rejects a grant naming a provider that does not exist.
// The FK would reject the insert regardless; this pins the friendlier error, since the
// grant surface addresses providers by token and a constraint violation names an id.
func TestGrantToUnknownProvider(t *testing.T) {
	api := newTestApi(t)
	ctx := context.Background()

	err := api.GrantProviderToTier(ctx, "gold", "nope")
	assert.ErrorIs(t, err, ErrUnknownProvider)

	err = api.GrantProviderToTenant(ctx, "acme", "nope")
	assert.ErrorIs(t, err, ErrUnknownProvider)

	// And it is still a MISS: the store's sentinel stays in the chain, which is what the
	// GraphQL boundary answers with NOT_FOUND, as it does for every other unknown token.
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	assert.ErrorIs(t, api.SetTierDefault(ctx, "gold", "nope"), gorm.ErrRecordNotFound)
}

// TestUpdateConflict pins the optimistic-concurrency precondition.
func TestUpdateConflict(t *testing.T) {
	api := newTestApi(t)
	ctx := context.Background()
	_, err := api.CreateAIProvider(ctx, claudeReq("p", nil))
	require.NoError(t, err)
	_, err = api.UpdateAIProvider(ctx, "p", &AIProviderUpdateRequest{
		Model: dcgraphql.OptionalStringOf("claude-haiku-4-5-20251001"),
	}, strp("1999-01-01T00:00:00Z"))
	assert.ErrorIs(t, err, ErrConflict)
}
