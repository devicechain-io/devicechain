// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestBindingMoveLosingCASLeavesCredentialUnchanged(t *testing.T) {
	for _, mode := range []string{"replace", "clear"} {
		t.Run(mode, func(t *testing.T) {
			api := newTestApiDSN(t, filepath.Join(t.TempDir(), "connectors.db"))
			pool, err := api.RDB.Database.DB()
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, pool.Close()) })
			ctx := core.WithTenant(context.Background(), "acme")
			row, err := api.CreateConnector(ctx, &ConnectorCreateRequest{
				Token: "sink", Type: "mqtt", Config: mqttConfig, Secret: strp("original"),
			})
			require.NoError(t, err)
			expected := dcgraphql.FormatTime(row.UpdatedAt)

			// The first writer holds a connection and has checked expectedUpdatedAt.
			// Commit a second writer on another connection just before the actual CAS.
			won := false
			require.NoError(t, api.RDB.Database.Callback().Update().Before("gorm:update").Register("test:win_cas", func(tx *gorm.DB) {
				if _, ok := tx.Statement.Model.(*Connector); !ok || won {
					return
				}
				won = true
				_, err := api.UpdateConnector(ctx, "sink", &ConnectorUpdateRequest{
					Name: dcgraphql.OptionalStringOf("winner"),
				}, expected)
				require.NoError(t, err)
			}))
			req := &ConnectorUpdateRequest{
				Config: dcgraphql.OptionalStringOf(`{"urls":["tcp://other:1883"],"topic":"alerts"}`),
				Secret: dcgraphql.OptionalStringOf("replacement"),
			}
			if mode == "clear" {
				req.Secret = dcgraphql.OptionalString{Set: true}
			}
			_, err = api.UpdateConnector(ctx, "sink", req, expected)
			require.ErrorIs(t, err, ErrConflict)
			_, stored := connectorOf(t, api, ctx, "sink")
			require.Equal(t, "winner", stored.Name.String)
			require.JSONEq(t, mqttConfig, string(stored.Config))
			require.Equal(t, "original", secretValue(t, api, ctx, "sink"))
		})
	}
}

var errBindingSecretWrite = errors.New("simulated secret write failure")

// Fail the real store's statements inside the transaction.
func failSecretWrites(t *testing.T, api *Api) {
	t.Helper()
	fail := func(tx *gorm.DB) {
		if _, ok := tx.Statement.Model.(*secrets.Secret); ok {
			tx.AddError(errBindingSecretWrite)
		}
	}
	callbacks := api.RDB.Database.Callback()
	require.NoError(t, callbacks.Create().Before("gorm:create").Register("test:fail_create", fail))
	require.NoError(t, callbacks.Update().Before("gorm:update").Register("test:fail_put", fail))
	require.NoError(t, callbacks.Delete().Before("gorm:delete").Register("test:fail_delete", fail))
}

func TestConnectorBindingMoveSecretFailureKeepsOldDestination(t *testing.T) {
	for _, optimistic := range []bool{false, true} {
		t.Run(map[bool]string{false: "unconditional", true: "precondition"}[optimistic], func(t *testing.T) {
			for _, mode := range []string{"null", "empty", "replace", "neutral"} {
				t.Run(mode, func(t *testing.T) {
					api := newTestApi(t)
					ctx := core.WithTenant(context.Background(), "acme")
					before := mqttConfig
					row, err := api.CreateConnector(ctx, &ConnectorCreateRequest{Token: "sink", Type: "mqtt", Config: before, Secret: strp("old")})
					require.NoError(t, err)
					failSecretWrites(t, api)
					req := &ConnectorUpdateRequest{Config: dcgraphql.OptionalStringOf(`{"urls":["tcp://other:1883"],"topic":"alerts"}`)}
					switch mode {
					case "null":
						req.Secret = dcgraphql.OptionalString{Set: true}
					case "empty":
						req.Secret = dcgraphql.OptionalStringOf("")
					case "replace":
						req.Secret = dcgraphql.OptionalStringOf("new")
					case "neutral":
						req = &ConnectorUpdateRequest{Name: dcgraphql.OptionalStringOf("renamed")}
					}
					var expected *string
					if optimistic {
						expected = dcgraphql.FormatTime(row.UpdatedAt)
					}
					_, updateErr := api.UpdateConnector(ctx, "sink", req, expected)
					if mode == "neutral" {
						require.NoError(t, updateErr)
					} else {
						require.ErrorIs(t, updateErr, errBindingSecretWrite)
					}
					rows, err := api.ConnectorsByToken(ctx, []string{"sink"})
					require.NoError(t, err)
					require.Len(t, rows, 1)
					after := rows[0]
					require.Equal(t, before, string(after.Config))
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
