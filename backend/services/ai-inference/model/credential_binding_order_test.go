// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/credbinding"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestProviderCreateHidesRowUntilKeyCommit(t *testing.T) {
	checkProviderCreateHidesRowUntilKeyCommit(t, func(t *testing.T) *Api {
		db := sqlitetest.OpenDSN(t, filepath.Join(t.TempDir(), "create.db")+"?_pragma=journal_mode(WAL)", nil)
		return newTestApiOn(t, db)
	})
}

func checkProviderCreateHidesRowUntilKeyCommit(t *testing.T, newAPI func(*testing.T) *Api) {
	t.Helper()
	for _, mode := range []string{"success", "failure"} {
		t.Run(mode, func(t *testing.T) {
			api := newAPI(t)
			db := api.RDB.Database
			ctx := adminCtx()
			req := claudeReq("primary", strp("original"))
			req.Endpoint = strp("https://original.example")

			// Use the pool for a competing edit just as Put looks up the key.
			// A split create lets this edit commit, then either sends the key
			// to the edited destination or deletes the edited row on failure.
			var editErr error
			attempted := false
			require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:edit_during_create", func(tx *gorm.DB) {
				if attempted || tx.Statement.Table != "secrets" {
					return
				}
				attempted = true
				_, editErr = api.UpdateAIProvider(ctx, req.Token, &AIProviderUpdateRequest{
					Endpoint: dcgraphql.OptionalStringOf("https://edited.example"),
				}, nil)
				if mode == "failure" {
					tx.AddError(errBindingSecretWrite)
				}
			}))
			row, err := api.CreateAIProvider(ctx, req)
			require.True(t, attempted)
			assert.ErrorIs(t, editErr, gorm.ErrRecordNotFound)
			if mode == "failure" {
				require.ErrorIs(t, err, errBindingSecretWrite)
				require.Nil(t, row)
				rows, err := api.AIProvidersByToken(ctx, []string{req.Token})
				require.NoError(t, err)
				if editErr == nil {
					require.Len(t, rows, 1, "failed create deleted a committed edit")
				} else {
					require.Empty(t, rows)
				}
				return
			}
			require.NoError(t, err)
			_, stored := providerOf(t, api, ctx, row.Token)
			require.Equal(t, *req.Endpoint, stored.Endpoint.String)
			require.Equal(t, *req.Secret, secretValue(t, api, ctx, row.Token))
		})
	}
}

func TestProviderCreateKeyFailureRollsBackWithoutDelete(t *testing.T) {
	api := newTestApi(t)
	ctx := adminCtx()
	callbacks := api.RDB.Database.Callback()
	var id uint
	require.NoError(t, callbacks.Create().After("gorm:create").Register("test:fail_after_insert", func(tx *gorm.DB) {
		switch tx.Statement.Table {
		case "ai_providers":
			id = tx.Statement.Dest.(*AIProvider).ID
		case "secrets":
			if tx.RowsAffected == 1 {
				tx.AddError(errBindingSecretWrite)
			}
		}
	}))
	require.NoError(t, callbacks.Delete().Before("gorm:delete").Register("test:no_cleanup", func(tx *gorm.DB) {
		if tx.Statement.Table == "ai_providers" {
			t.Error("failed create attempted to delete a provider")
			tx.AddError(errors.New("delete unavailable"))
		}
	}))
	row, err := api.CreateAIProvider(ctx, claudeReq("primary", strp("original")))
	require.ErrorIs(t, err, errBindingSecretWrite)
	require.Nil(t, row)
	require.NotZero(t, id)
	var count int64
	require.NoError(t, api.sys(ctx).Unscoped().Model(&AIProvider{}).Count(&count).Error)
	require.Zero(t, count)
	found, err := api.Secrets.Exists(ctx, AIProviderSecretRef(id))
	require.NoError(t, err)
	require.False(t, found)
}

func TestProviderCreateDoesNotAdoptAnExistingKey(t *testing.T) {
	api := newTestApi(t)
	ctx := adminCtx()
	// Simulate a stale handle at the ID about to be allocated in this fresh database.
	ref := AIProviderSecretRef(1)
	require.NoError(t, api.Secrets.Put(ctx, ref, []byte("existing")))
	row, err := api.CreateAIProvider(ctx, claudeReq("primary", nil))
	var refusal *credbinding.ResupplyRequiredError
	require.ErrorAs(t, err, &refusal)
	require.Nil(t, row)
	rows, err := api.AIProvidersByToken(ctx, []string{"primary"})
	require.NoError(t, err)
	require.Empty(t, rows)
	_, err = api.Secrets.Resolve(ctx, ref)
	require.NoError(t, err)
}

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
