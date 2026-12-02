// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestLatestTextSiblingOnPostgres(t *testing.T) {
	api := newPostgresProjectionApi(t, "textsplit")
	latestTextBoundaries(t, api)
	latestTextRewrites(t, api)
	latestTextParentlessDeletion(t, api)
	for _, migration := range []*gormigrate.Migration{NewLatestMeasurementTextDigestSchema(), NewLatestMeasurementTextsSchema(), NewProjectionTextStorageSchema()} {
		require.NoError(t, migration.Migrate(api.RDB.Database))
		require.NoError(t, migration.Migrate(api.RDB.Database))
	}
	var digest struct {
		DataType, IsNullable string
		ColumnDefault        *string
	}
	require.NoError(t, api.RDB.Database.Raw(`SELECT data_type, is_nullable, column_default FROM information_schema.columns
		WHERE table_schema = 'device-state' AND table_name = 'latest_measurements' AND column_name = 'text_digest'`).Scan(&digest).Error)
	require.Equal(t, "bytea", digest.DataType)
	require.Equal(t, "YES", digest.IsNullable)
	require.Nil(t, digest.ColumnDefault)
	var tuned int64
	require.NoError(t, api.RDB.Database.Raw(`SELECT count(*) FROM pg_class c
		JOIN pg_namespace n ON n.oid=c.relnamespace JOIN pg_class toast ON toast.oid=c.reltoastrelid
		WHERE n.nspname='device-state' AND c.relname IN ('latest_measurements','latest_measurement_texts')
		AND toast.reloptions @> ARRAY['autovacuum_vacuum_scale_factor=0','autovacuum_vacuum_threshold=1000','autovacuum_vacuum_cost_limit=2000']`).Scan(&tuned).Error)
	require.EqualValues(t, 2, tuned)
}

func TestLatestTextHydrationUsesOneSnapshotOnPostgres(t *testing.T) {
	api := newPostgresProjectionApi(t, "textsnapshot")
	writer := newPostgresReplica(t, api)
	ctx := core.WithTenant(context.Background(), "acme")
	at := time.Now().UTC()
	first, next := strings.Repeat("a", 4096), strings.Repeat("b", 4096)
	write := func(text string, when time.Time) {
		t.Helper()
		require.NoError(t, writer.MergeLatestMeasurements(ctx, "snapshot", []LatestMeasurementInput{{Name: "mode", TextValue: &text, OccurredTime: when}}))
		// Read as the contract release will leave rows (no inline copy), so the
		// served text can only come from the sibling inside the main read's snapshot.
		seedStoredLongTexts(t, writer, ctx)
		dropInlineCopies(t, writer, ctx)
	}
	write(first, at)
	armed := true
	const callback = "test:replace_between_main_and_text"
	require.NoError(t, api.RDB.Database.Callback().Query().After("gorm:query").Register(callback, func(tx *gorm.DB) {
		if armed && tx.Statement.Schema != nil && tx.Statement.Schema.Name == "LatestMeasurement" {
			armed = false
			write(next, at.Add(time.Second))
		}
	}))
	t.Cleanup(func() { _ = api.RDB.Database.Callback().Query().Remove(callback) })
	got := mustServedReading(t, api, ctx, "snapshot", "mode")
	require.False(t, armed, "the second writer must land between the two SELECTs")
	require.NotNil(t, got.TextValue)
	require.Equal(t, first, *got.TextValue)
	require.Equal(t, next, *mustServedReading(t, api, ctx, "snapshot", "mode").TextValue)
}

func TestLatestTextSiblingPurgeAndScopeOnPostgres(t *testing.T) {
	api := newPostgresProjectionApi(t, "textpurge")
	ctx := core.WithTenant(context.Background(), "acme")
	at := time.Now().UTC()
	u := data("acme", "secret", at)
	u.Identity.Owners = Owners{Anchors: []string{"customer:acme"}, At: at}
	u.Measurements = []LatestMeasurementInput{{Name: "mode", TextValue: str(strings.Repeat("s", 4096)), OccurredTime: at}}
	require.NoError(t, api.MergeProjectionBatch(context.Background(), []ProjectionUpdate{u}))
	seedStoredLongTexts(t, api, ctx)
	for _, anchor := range []string{"customer:acme", "customer:other"} {
		viewer := auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, ScopeAnchors: []string{anchor}})
		rows, err := api.LatestMeasurementsByDeviceToken(viewer, "secret")
		require.NoError(t, err)
		var siblings []LatestMeasurementText
		require.NoError(t, api.RDB.DB(viewer).Find(&siblings).Error)
		if anchor == "customer:acme" {
			require.Len(t, rows, 1)
			require.Equal(t, strings.Repeat("s", 4096), *rows[0].TextValue)
			require.Len(t, siblings, 1)
		} else {
			require.Empty(t, rows)
			require.Empty(t, siblings)
		}
	}
	// The production purge discovers the new tenant-bearing table from the catalog.
	plan, err := tenantpurge.Classify(context.Background(), api.RDB.Database)
	require.NoError(t, err)
	var covered bool
	for _, e := range plan.Actionable() {
		if e.Table.Schema == "device-state" && e.Table.Name == "latest_measurement_texts" {
			covered = true
		}
	}
	require.True(t, covered)
	_, err = tenantpurge.Sweep(context.Background(), api.RDB.Database, plan, "acme", at, nil)
	require.NoError(t, err)
	var n int64
	require.NoError(t, api.RDB.DB(ctx).Model(&LatestMeasurementText{}).Count(&n).Error)
	require.Zero(t, n)
}

// Incompressible text actually uses TOAST. Repeating it must leave both physical size
// and insert statistics unchanged, not merely preserve the served string.
func TestUnchangedLatestTextDoesNotWriteToastOnPostgres(t *testing.T) {
	api := newPostgresProjectionApi(t, "texttoast")
	ctx := core.WithTenant(context.Background(), "acme")
	var raw []byte
	for i := 0; len(raw) < 3072; i++ {
		sum := sha256.Sum256([]byte(fmt.Sprint(i)))
		raw = append(raw, sum[:]...)
	}
	text := base64.StdEncoding.EncodeToString(raw[:3072])
	at := time.Now().UTC()
	write := func(i int) {
		require.NoError(t, api.MergeLatestMeasurements(ctx, "toast", []LatestMeasurementInput{{Name: "mode", TextValue: &text, OccurredTime: at.Add(time.Duration(i) * time.Second)}}))
	}
	stats := func() (int64, int64) {
		require.NoError(t, api.RDB.Database.Exec(`SELECT pg_stat_force_next_flush()`).Error)
		require.NoError(t, api.RDB.Database.Exec(`SELECT pg_stat_clear_snapshot()`).Error)
		var got struct{ Size, Inserts int64 }
		require.NoError(t, api.RDB.Database.Raw(`SELECT pg_relation_size(c.reltoastrelid) AS size, COALESCE(s.n_tup_ins,0) AS inserts
			FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace LEFT JOIN pg_stat_all_tables s ON s.relid=c.reltoastrelid
			WHERE n.nspname='device-state' AND c.relname='latest_measurements'`).Scan(&got).Error)
		return got.Size, got.Inserts
	}
	// Pin all operations to one connection so forced statistics flushes cover this writer.
	originalDB := api.RDB.Database
	defer func() { api.RDB.Database = originalDB }()
	require.NoError(t, api.RDB.Database.Connection(func(db *gorm.DB) error {
		api.RDB.Database = db
		write(0)
		size, inserts := stats()
		require.Positive(t, inserts, "the baseline must include the initial TOAST insertion")
		for i := 1; i <= 100; i++ {
			write(i)
		}
		afterSize, afterInserts := stats()
		require.Positive(t, size)
		require.Equal(t, size, afterSize)
		require.Equal(t, inserts, afterInserts)
		return nil
	}))
}

// Exercise C2 directly with an old-shaped hot row, bypassing the split only in
// this test. This checks the CASE's old-Var TOAST preservation on real PostgreSQL.
func TestUnchangedLegacyInlineTextDoesNotWriteToastOnPostgres(t *testing.T) {
	api := newPostgresProjectionApi(t, "legacytoast")
	ctx := core.WithTenant(context.Background(), "acme")
	var raw []byte
	for i := 0; len(raw) < 3072; i++ {
		sum := sha256.Sum256([]byte(fmt.Sprint(i)))
		raw = append(raw, sum[:]...)
	}
	text := base64.StdEncoding.EncodeToString(raw[:3072])
	at := time.Now().UTC()
	originalDB := api.RDB.Database
	defer func() { api.RDB.Database = originalDB }()
	require.NoError(t, api.RDB.Database.Connection(func(db *gorm.DB) error {
		api.RDB.Database = db
		write := func(i int) {
			t.Helper()
			now := at.Add(time.Duration(i) * time.Second)
			row := &LatestMeasurement{Model: gorm.Model{CreatedAt: at, UpdatedAt: now}, DeviceToken: "legacy", Name: "mode", TextValue: &text, OccurredTime: now}
			_, err := latestMeasurementUpsert.Upsert(db.WithContext(ctx), []*LatestMeasurement{row})
			require.NoError(t, err)
		}
		stats := func() (int64, int64) {
			require.NoError(t, db.Exec(`SELECT pg_stat_force_next_flush()`).Error)
			require.NoError(t, db.Exec(`SELECT pg_stat_clear_snapshot()`).Error)
			var got struct{ Size, Inserts int64 }
			require.NoError(t, db.Raw(`SELECT pg_relation_size(c.reltoastrelid) AS size, COALESCE(s.n_tup_ins,0) AS inserts
				FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace LEFT JOIN pg_stat_all_tables s ON s.relid=c.reltoastrelid
				WHERE n.nspname='device-state' AND c.relname='latest_measurements'`).Scan(&got).Error)
			return got.Size, got.Inserts
		}
		write(0)
		size, inserts := stats()
		require.Positive(t, inserts, "the baseline must include the initial TOAST insertion")
		for i := 1; i <= 100; i++ {
			write(i)
		}
		afterSize, afterInserts := stats()
		require.Positive(t, size)
		require.Equal(t, size, afterSize)
		require.Equal(t, inserts, afterInserts)
		return nil
	}))
	// Read through the ordinary pool: the pinned connection above has accumulated the
	// statement state of its raw statistics queries, which no production read carries.
	api.RDB.Database = originalDB
	require.Equal(t, text, *mustServedReading(t, api, ctx, "legacy", "mode").TextValue)
}
