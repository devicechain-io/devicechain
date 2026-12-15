// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"testing"
	"time"

	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestProviderBindingMoveLosingCASPreservesOriginalBinding(t *testing.T) {
	writeErr := errors.New("provider write failed")
	for _, tc := range []struct {
		name string
		want error
	}{
		{"lost version race", ErrConflict},
		{"row write error", writeErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newTestApi(t)
			ctx := adminCtx()
			create := claudeReq("sink", strp("old"))
			create.Endpoint = strp("https://old.example")
			row, err := api.CreateAIProvider(ctx, create)
			require.NoError(t, err)

			// Commit a competing edit after the initial read, so the in-memory
			// precondition passes and only the guarded UPDATE can see the loss.
			wantVersion := row.UpdatedAt
			wantModel := row.ModelID
			callbacks := api.RDB.Database.Callback()
			if tc.want == ErrConflict {
				fired := false
				require.NoError(t, callbacks.Query().After("gorm:query").Register("test:compete", func(tx *gorm.DB) {
					if fired || tx.Statement.Table != "ai_providers" {
						return
					}
					fired = true
					wantModel = "winner"
					wantVersion = row.UpdatedAt.Add(time.Second)
					require.NoError(t, api.sys(ctx).Model(&AIProvider{}).Where("id = ?", row.ID).
						UpdateColumns(map[string]any{"model": wantModel, "updated_at": wantVersion}).Error)
				}))
			} else {
				require.NoError(t, callbacks.Update().Before("gorm:update").Register("test:fail_provider", func(tx *gorm.DB) {
					if tx.Statement.Table == "ai_providers" {
						tx.AddError(writeErr)
					}
				}))
			}

			got, err := api.UpdateAIProvider(ctx, row.Token, &AIProviderUpdateRequest{
				Endpoint: dcgraphql.OptionalStringOf("https://new.example"),
				Secret:   dcgraphql.OptionalStringOf("new"),
			}, dcgraphql.FormatTime(row.UpdatedAt))
			require.ErrorIs(t, err, tc.want)
			require.Nil(t, got)
			_, stored := providerOf(t, api, ctx, row.Token)
			require.Equal(t, row.Endpoint, stored.Endpoint)
			require.Equal(t, wantModel, stored.ModelID)
			require.True(t, wantVersion.Equal(stored.UpdatedAt))
			require.Equal(t, "old", secretValue(t, api, ctx, row.Token))
		})
	}
}

var errBindingSecretWrite = errors.New("simulated secret write failure")

func TestProviderBindingMoveSecretFailureKeepsOldDestination(t *testing.T) {
	for _, optimistic := range []bool{false, true} {
		t.Run(map[bool]string{false: "unconditional", true: "precondition"}[optimistic], func(t *testing.T) {
			for _, mode := range []string{"null", "empty", "replace", "neutral"} {
				t.Run(mode, func(t *testing.T) {
					api := newTestApi(t)
					ctx := context.Background()
					row, err := api.CreateAIProvider(ctx, &AIProviderCreateRequest{Token: "sink", Kind: "anthropic", Model: "model", Endpoint: strp("https://old.example"), Secret: strp("old"), Enabled: true})
					require.NoError(t, err)
					failSecret := func(tx *gorm.DB) {
						if tx.Statement.Table == "secrets" {
							tx.AddError(errBindingSecretWrite)
						}
					}
					callbacks := api.RDB.Database.Callback()
					require.NoError(t, callbacks.Update().Before("gorm:update").Register("test:fail_rotation", failSecret))
					require.NoError(t, callbacks.Delete().Before("gorm:delete").Register("test:fail_clear", failSecret))
					req := &AIProviderUpdateRequest{Endpoint: dcgraphql.OptionalStringOf("https://other.example")}
					switch mode {
					case "null":
						req.Secret = dcgraphql.OptionalString{Set: true}
					case "empty":
						req.Secret = dcgraphql.OptionalStringOf("")
					case "replace":
						req.Secret = dcgraphql.OptionalStringOf("new")
					case "neutral":
						req = &AIProviderUpdateRequest{Name: dcgraphql.OptionalStringOf("renamed")}
					}
					var expected *string
					if optimistic {
						expected = dcgraphql.FormatTime(row.UpdatedAt)
					}
					_, updateErr := api.UpdateAIProvider(ctx, "sink", req, expected)
					if mode == "neutral" {
						require.NoError(t, updateErr)
					} else {
						require.ErrorIs(t, updateErr, errBindingSecretWrite)
					}
					rows, err := api.AIProvidersByToken(ctx, []string{"sink"})
					require.NoError(t, err)
					require.Len(t, rows, 1)
					after := rows[0]
					require.Equal(t, row.Endpoint, after.Endpoint)
					if mode == "neutral" {
						require.Equal(t, "renamed", after.Name.String)
					} else {
						require.True(t, row.UpdatedAt.Equal(after.UpdatedAt))
					}
					require.Equal(t, "old", secretValue(t, api, ctx, "sink"))
				})
			}
		})
	}
}

func TestProviderRotationFailureRollsBackMetadataAndVersion(t *testing.T) {
	api := newTestApi(t)
	ctx := adminCtx()
	row, err := api.CreateAIProvider(ctx, claudeReq("primary", strp("old")))
	require.NoError(t, err)
	expected := dcgraphql.FormatTime(row.UpdatedAt)
	fail := true
	require.NoError(t, api.RDB.Database.Callback().Update().Before("gorm:update").Register("test:fail_rotation", func(tx *gorm.DB) {
		if fail && tx.Statement.Table == "secrets" {
			tx.AddError(errBindingSecretWrite)
		}
	}))
	req := &AIProviderUpdateRequest{
		Model:  dcgraphql.OptionalStringOf("replacement"),
		Secret: dcgraphql.OptionalStringOf("new"),
	}
	_, err = api.UpdateAIProvider(ctx, row.Token, req, expected)
	require.ErrorIs(t, err, errBindingSecretWrite)
	_, stored := providerOf(t, api, ctx, row.Token)
	require.Equal(t, row.ModelID, stored.ModelID)
	require.True(t, row.UpdatedAt.Equal(stored.UpdatedAt))
	require.Equal(t, "old", secretValue(t, api, ctx, row.Token))

	fail = false
	got, err := api.UpdateAIProvider(ctx, row.Token, req, expected)
	require.NoError(t, err)
	require.Equal(t, "replacement", got.ModelID)
	require.Equal(t, "new", secretValue(t, api, ctx, row.Token))
}
