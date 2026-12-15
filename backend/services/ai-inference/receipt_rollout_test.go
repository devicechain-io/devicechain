// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-ai-inference/graphql"
	"github.com/devicechain-io/dc-ai-inference/inference"
	"github.com/devicechain-io/dc-ai-inference/model"
	"github.com/devicechain-io/dc-ai-inference/schema"
	"github.com/devicechain-io/dc-microservice/auth"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/governance"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-microservice/usagereceipt"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type rolloutFacts struct{}

func (rolloutFacts) Facts(context.Context, string) (inference.TenantFacts, error) {
	return inference.TenantFacts{ExternalEnabled: true, TierToken: "gold"}, nil
}

type rolloutTransport struct{}

func (rolloutTransport) RoundTrip(*http.Request) (*http.Response, error) {
	const body = `{"model":"test","content":[{"type":"text","text":"candidate"}]}`
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestInferenceReceiptRollingUpgrade(t *testing.T) {
	checkReceiptRollout(t, sqlitetest.OpenMemory(t, nil))
}

func checkReceiptRollout(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, rdb.RegisterTenantFence(db))
	sys := db.WithContext(core.WithSystemContext(t.Context()))
	require.NoError(t, sys.AutoMigrate(&rdb.PurgedTenant{}))
	receiptID := schema.NewUsageAIReceiptsMigration().ID
	for _, m := range schema.Migrations {
		if m.ID == receiptID {
			break
		}
		require.NoError(t, m.Migrate(sys))
	}
	require.False(t, sys.Migrator().HasTable(&model.InferenceUsageReceipt{}))

	key, err := secrets.NewInstanceKeyProvider([]byte("0123456789abcdef0123456789abcdef"))
	require.NoError(t, err)
	api := model.NewApi(&rdb.RdbManager{Database: db}, secrets.NewStore(db, key))
	secret := "test"
	_, err = api.CreateAIProvider(t.Context(), &model.AIProviderCreateRequest{
		Token: "primary", Kind: "anthropic", Model: "test", Enabled: true, Secret: &secret,
	})
	require.NoError(t, err)
	require.NoError(t, api.GrantProviderToTier(t.Context(), "gold", "primary"))
	require.NoError(t, api.SetTierDefault(t.Context(), "gold", "primary"))

	// Each replica has its own limiter. Only the upgraded one admits receipts.
	pod := func(batch *usagereceipt.Batcher) *graphql.SchemaResolver {
		limit := governance.Limits{Burst: 5, RatePerSecond: 0.000001}
		rate := buildRateLimiter(limit, mscfg.InfrastructureConfiguration{}, nil, nil, db)
		resolver := inference.NewResolver(api, rolloutFacts{}, rate, inference.Bounds{
			MaxPromptBytes: 100, MaxOutputTokens: 100, Timeout: time.Second,
		}, &http.Client{Transport: rolloutTransport{}})
		return &graphql.SchemaResolver{Inference: resolver, Receipts: batch}
	}
	ctx := auth.WithClaims(core.WithTenant(t.Context(), "acme"), &auth.Claims{
		TokenType: auth.TokenTypeService, Authorities: []string{string(auth.AIInfer)},
	})
	call := func(p *graphql.SchemaResolver) error {
		t.Helper()
		got, err := p.InferRuleCandidate(ctx, struct{ Request graphql.InferenceRequestInput }{
			Request: graphql.InferenceRequestInput{Prompt: "draft a rule"},
		})
		if err == nil {
			require.Equal(t, "candidate", got.Candidate())
		}
		return err
	}
	old := pod(nil)
	require.NoError(t, call(old))
	for _, m := range schema.Migrations {
		if m.ID == receiptID {
			require.NoError(t, m.Migrate(sys))
		}
	}
	require.True(t, sys.Migrator().HasTable(&model.InferenceUsageReceipt{}))
	store := model.NewInferenceReceipts(api.RDB)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	batch := usagereceipt.NewBatcher(store, nil, "inference")
	batch.SetLinger(time.Hour)
	upgraded := pod(batch)
	for _, p := range []*graphql.SchemaResolver{upgraded, old, upgraded, old} {
		require.NoError(t, call(p))
	}
	require.ErrorIs(t, call(upgraded), inference.ErrRateLimited)
	require.ErrorIs(t, call(old), inference.ErrRateLimited)
	batch.Flush(t.Context())

	// Use database write timestamps so the check also works across UTC midnight.
	var rows []model.InferenceUsageReceipt
	require.NoError(t, api.RDB.DB(ctx).Order("admitted_at").Find(&rows).Error)
	require.Len(t, rows, 2)
	days, err := api.TenantInferenceUsage(ctx, "acme", *rows[0].AdmittedAt, *rows[1].AdmittedAt)
	require.NoError(t, err)
	var total int64
	for _, day := range days {
		require.Equal(t, "LOWER_BOUND", day.Quality)
		total += day.Count
	}
	require.Equal(t, int64(2), total)
}
