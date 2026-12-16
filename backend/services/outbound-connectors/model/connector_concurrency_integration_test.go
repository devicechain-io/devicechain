// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-outbound-connectors/schema"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Uses the migration-backed PostgreSQL harness (DC_IT_PGHOST / DC_IT_PGPORT).
func pgConnectorApi(t *testing.T) (*Api, context.Context) {
	t.Helper()
	host, port := "localhost", 5432
	if h := os.Getenv("DC_IT_PGHOST"); h != "" {
		host = h
	}
	if raw := os.Getenv("DC_IT_PGPORT"); raw != "" {
		p, err := strconv.Atoi(raw)
		require.NoError(t, err, "DC_IT_PGPORT must be a port number")
		port = p
	}
	ctx := context.Background()
	const instance = "occonc"
	require.NoError(t, rdbtest.EnsureDatabase(ctx, host, port, "postgres", "postgres", instance, ""))
	mgr := &rdb.RdbManager{
		Microservice: &core.Microservice{InstanceId: instance, FunctionalArea: "outbound-connectors"},
		Migrations:   schema.Migrations,
		InstanceConfig: config.DatastoreConfiguration{
			Type: "postgres",
			Configuration: map[string]interface{}{
				"hostname": host, "port": port, "username": "postgres", "password": "postgres", "sslMode": "disable",
			},
		},
	}
	require.NoError(t, mgr.ExecuteInitialize(ctx))
	t.Cleanup(func() {
		if sqldb, err := mgr.Database.DB(); err == nil {
			_ = sqldb.Close()
		}
	})
	kek, err := secrets.NewInstanceKeyProvider(testRootKey)
	require.NoError(t, err)
	api := NewApi(mgr, secrets.NewStore(mgr.Database, kek))
	// A fresh tenant per test keeps reruns against the same server independent.
	return api, core.WithTenant(ctx, "occ"+strconv.FormatInt(time.Now().UnixNano(), 36))
}

func TestV116DeleteOverlappingRenameAndTokenReuseOnPostgres(t *testing.T) {
	api, ctx := pgConnectorApi(t)
	checkV116DeleteOverlappingRenameAndTokenReuse(t, api, ctx)
}

// holdDraft opens a transaction that has written the draft row and not committed it.
func holdDraft(t *testing.T, api *Api, ctx context.Context, token string, changes map[string]any) *gorm.DB {
	t.Helper()
	tx := api.RDB.DB(ctx).Begin()
	require.NoError(t, tx.Error)
	require.NoError(t, tx.Model(&Connector{}).Where("token = ?", token).Updates(changes).Error)
	return tx
}

// blocked reports whether done stayed open for the window.
func blocked[T any](done <-chan T) bool {
	select {
	case <-done:
		return false
	case <-time.After(750 * time.Millisecond):
		return true
	}
}

func TestRollbackWaitsForAConcurrentDraftWriteAndThenConflictsOnPostgres(t *testing.T) {
	api, ctx := pgConnectorApi(t)
	_, err := api.CreateConnector(ctx, &ConnectorCreateRequest{Token: "c", Type: string(ConnectorTypeMQTT), Config: mqttConfig})
	require.NoError(t, err)
	_, err = api.PublishConnector(ctx, "c", nil, nil, "t", nil)
	require.NoError(t, err)
	_, err = api.UpdateConnector(ctx, "c", connectorEdit(ConnectorTypeKafka, `{"addresses":["k:9092"],"topic":"t"}`), nil)
	require.NoError(t, err)

	tx := holdDraft(t, api, ctx, "c", map[string]any{"description": "edited"})
	done := make(chan error, 1)
	go func() { _, err := api.RollbackConnector(ctx, "c", 1); done <- err }()
	require.True(t, blocked(done), "the rollback wrote the draft while another write held its row")
	require.NoError(t, tx.Commit().Error)
	require.ErrorIs(t, <-done, ErrConflict, "the rollback was decided against a draft that has since moved")

	got, err := api.ConnectorsByToken(ctx, []string{"c"})
	require.NoError(t, err)
	require.Equal(t, string(ConnectorTypeKafka), got[0].Type, "the lost rollback left the draft as the other writer made it")
}

func TestUnconditionalPartialUpdateFoldsOntoConcurrentDestinationChangeOnPostgres(t *testing.T) {
	api, ctx := pgConnectorApi(t)
	_, err := api.CreateConnector(ctx, &ConnectorCreateRequest{
		Token: "c", Type: "mqtt", Config: mqttConfig, Secret: strp("original"),
	})
	require.NoError(t, err)

	const destination = `{"urls":["tcp://other:1883"],"topic":"alerts"}`
	tx := api.RDB.DB(ctx).Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	var current Connector
	require.NoError(t, tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("token = ?", "c").First(&current).Error)
	require.NoError(t, api.updateDraft(ctx, tx, &current, &ConnectorUpdateRequest{
		Config: dcgraphql.OptionalStringOf(destination),
		Secret: dcgraphql.OptionalStringOf("replacement"),
	}))

	type result struct {
		row *Connector
		err error
	}
	done := make(chan result, 1)
	go func() {
		row, err := api.UpdateConnector(ctx, "c", &ConnectorUpdateRequest{Description: dcgraphql.OptionalStringOf("edited")}, nil)
		done <- result{row, err}
	}()
	// Wait for real contention, so scheduling the second writer late cannot
	// turn this into two sequential updates.
	require.Eventually(t, func() bool {
		var waiting bool
		return tx.Raw(`SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE pg_backend_pid() = ANY(pg_blocking_pids(pid)))`).Scan(&waiting).Error == nil && waiting
	}, 5*time.Second, 20*time.Millisecond)
	require.NoError(t, tx.Commit().Error)
	got := <-done
	require.NoError(t, got.err)
	require.Equal(t, "edited", got.row.Description.String)
	require.JSONEq(t, destination, string(got.row.Config))
	require.Equal(t, "replacement", secretValue(t, api, ctx, "c"))
}

func TestCredentialReadWaitsForADestinationWriteOnPostgres(t *testing.T) {
	api, ctx := pgConnectorApi(t)
	secret := "s3cret"
	_, err := api.CreateConnector(ctx, &ConnectorCreateRequest{Token: "c", Type: string(ConnectorTypeMQTT), Config: mqttConfig, Secret: &secret})
	require.NoError(t, err)
	published, err := api.PublishConnector(ctx, "c", nil, nil, "t", nil)
	require.NoError(t, err)

	got, err := api.ResolveConnectorSecret(ctx, published)
	require.NoError(t, err)
	require.Equal(t, secret, got)

	tx := holdDraft(t, api, ctx, "c", map[string]any{"config": `{"urls":["tcp://elsewhere:1883"],"topic":"alerts"}`})
	type result struct {
		value string
		err   error
	}
	done := make(chan result, 1)
	go func() { v, err := api.ResolveConnectorSecret(ctx, published); done <- result{v, err} }()
	require.True(t, blocked(done), "the credential was read while a destination write was uncommitted")
	require.NoError(t, tx.Commit().Error)
	r := <-done
	require.Error(t, r.err)
	require.Empty(t, r.value, "the credential sealed for the old destination must not be released for the new one")
}

func TestPublishFreezesTheDraftItCheckedOnPostgres(t *testing.T) {
	api, ctx := pgConnectorApi(t)
	_, err := api.CreateConnector(ctx, &ConnectorCreateRequest{Token: "c", Type: string(ConnectorTypeMQTT), Config: mqttConfig})
	require.NoError(t, err)
	loaded, err := api.ConnectorsByToken(ctx, []string{"c"})
	require.NoError(t, err)
	expected := *dcgraphql.FormatTime(loaded[0].UpdatedAt)

	tx := holdDraft(t, api, ctx, "c", map[string]any{"config": `{"urls":["tcp://elsewhere:1883"],"topic":"alerts"}`})
	done := make(chan error, 1)
	go func() { _, err := api.PublishConnector(ctx, "c", nil, nil, "t", &expected); done <- err }()
	require.True(t, blocked(done), "the publish decided against the draft while a write to it was uncommitted")
	require.NoError(t, tx.Commit().Error)
	require.ErrorIs(t, <-done, ErrConflict)

	var versions int64
	require.NoError(t, api.RDB.DB(ctx).Model(&ConnectorVersion{}).Count(&versions).Error)
	require.Zero(t, versions, "a stale config must not be frozen into a version")
}

// A delete waits for a publisher holding the connector's row, then removes the version that
// publisher committed: the parent goes first, so no snapshot outlives its connector.
func TestDeleteWaitsForAPublisherAndLeavesNoOrphanOnPostgres(t *testing.T) {
	api, ctx := pgConnectorApi(t)
	c, err := api.CreateConnector(ctx, &ConnectorCreateRequest{Token: "c", Type: string(ConnectorTypeMQTT), Config: mqttConfig})
	require.NoError(t, err)

	tx := api.RDB.DB(ctx).Begin()
	require.NoError(t, tx.Error)
	var locked Connector
	require.NoError(t, tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", c.ID).First(&locked).Error)
	require.NoError(t, tx.Create(&ConnectorVersion{ConnectorID: c.ID, Version: 1, Type: c.Type, Config: c.Config}).Error)

	type result struct {
		deleted bool
		err     error
	}
	done := make(chan result, 1)
	go func() { d, err := api.DeleteConnector(ctx, "c"); done <- result{d, err} }()
	require.True(t, blocked(done), "the delete went ahead while a publisher held the connector")
	require.NoError(t, tx.Commit().Error)
	got := <-done
	require.NoError(t, got.err)
	require.True(t, got.deleted)

	var versions int64
	require.NoError(t, api.RDB.DB(ctx).Unscoped().Model(&ConnectorVersion{}).Where("connector_id = ?", c.ID).Count(&versions).Error)
	require.Zero(t, versions, "the version published while the delete waited must not be orphaned")
}
