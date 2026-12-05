// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	cryptorand "crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestLatestTextSiblingOnPostgres(t *testing.T) {
	api := newPostgresProjectionApi(t, "textsplit")
	latestTextBoundaries(t, api)
	latestTextRewrites(t, api)
	latestTextParentlessDeletion(t, api)
	for _, migration := range []*gormigrate.Migration{
		NewLatestMeasurementTextDigestSchema(),
		NewLatestMeasurementTextsSchema(),
		NewProjectionTextStorageSchema(),
		NewLatestMeasurementTextInlineStorageSchema(),
	} {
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
	var target int64
	require.NoError(t, api.RDB.Database.Raw(`SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
		WHERE n.nspname='device-state' AND c.relname='latest_measurement_texts'
		AND c.reloptions @> ARRAY['toast_tuple_target=' || (current_setting('block_size')::integer - 32)]`).Scan(&target).Error)
	require.EqualValues(t, 1, target)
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
		// The writer leaves no inline copy, so the served text can only come from the
		// sibling inside the main read's snapshot.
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

// toastStats is the size and the number of rows ever inserted of table's TOAST relation, as
// this connection's statistics see them after a forced flush.
func toastStats(t *testing.T, db *gorm.DB, table string) (int64, int64) {
	t.Helper()
	require.NoError(t, db.Exec(`SELECT pg_stat_force_next_flush()`).Error)
	require.NoError(t, db.Exec(`SELECT pg_stat_clear_snapshot()`).Error)
	var got struct{ Size, Inserts int64 }
	require.NoError(t, db.Raw(`SELECT pg_relation_size(c.reltoastrelid) AS size, COALESCE(s.n_tup_ins,0) AS inserts
		FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace LEFT JOIN pg_stat_all_tables s ON s.relid=c.reltoastrelid
		WHERE n.nspname='device-state' AND c.relname=?`, table).Scan(&got).Error)
	return got.Size, got.Inserts
}

// randomText is n bytes of base64 over random bytes: text PostgreSQL cannot compress, which
// is what drives a value out of line.
func randomText(t *testing.T, n int) string {
	t.Helper()
	raw := make([]byte, n)
	_, err := cryptorand.Read(raw)
	require.NoError(t, err)
	return base64.StdEncoding.EncodeToString(raw)[:n]
}

// The cliff the off-row writer exists for: a 4 KiB incompressible reading that CHANGES on
// every event. Through the writer, neither the hot table nor the sibling inserts a single
// TOAST row or grows its TOAST relation, over a hundred distinct texts. The control writes the
// same kind of text through the hot table's own statement with the text kept inline (what the
// previous release's writer did) and must see TOAST inserts on the hot table, so a probe that
// cannot see TOAST at all fails here instead of passing.
func TestChangingLongLatestTextWritesNoToastOnPostgres(t *testing.T) {
	api := newPostgresProjectionApi(t, "textnotoast")
	ctx := core.WithTenant(context.Background(), "acme")
	at := time.Now().UTC()
	originalDB := api.RDB.Database
	defer func() { api.RDB.Database = originalDB }()
	var last string
	require.NoError(t, api.RDB.Database.Connection(func(db *gorm.DB) error {
		// Pin every statement to one connection so the forced flushes cover this writer.
		api.RDB.Database = db
		hotSize, hotInserts := toastStats(t, db, "latest_measurements")
		textSize, textInserts := toastStats(t, db, "latest_measurement_texts")
		for i := 0; i < 100; i++ {
			last = randomText(t, 4096)
			require.NoError(t, api.MergeLatestMeasurements(ctx, "random", []LatestMeasurementInput{{Name: "mode", TextValue: &last,
				OccurredTime: at.Add(time.Duration(i) * time.Second)}}))
		}
		afterHotSize, afterHotInserts := toastStats(t, db, "latest_measurements")
		afterTextSize, afterTextInserts := toastStats(t, db, "latest_measurement_texts")
		require.Equal(t, hotInserts, afterHotInserts, "a long reading wrote TOAST rows on the hot table")
		require.Equal(t, hotSize, afterHotSize, "the hot table's TOAST grew")
		require.Equal(t, textInserts, afterTextInserts, "the sibling toasted a 4 KiB text")
		require.Equal(t, textSize, afterTextSize, "the sibling's TOAST grew")

		// Control: the same load kept inline on the hot row does toast.
		for i := 0; i < 10; i++ {
			text := randomText(t, 4096)
			now := at.Add(time.Duration(i) * time.Second)
			row := &LatestMeasurement{Model: gorm.Model{CreatedAt: at, UpdatedAt: now}, DeviceToken: "inline", Name: "mode", TextValue: &text, OccurredTime: now}
			_, err := latestMeasurementUpsert.Upsert(db.WithContext(ctx), []*LatestMeasurement{row})
			require.NoError(t, err)
		}
		_, controlInserts := toastStats(t, db, "latest_measurements")
		require.Greater(t, controlInserts, afterHotInserts, "control: inline 4 KiB text must toast, or this probe sees nothing")
		return nil
	}))
	api.RDB.Database = originalDB
	requireStoredOffRow(t, api, ctx, "random", "mode", last)
	require.Equal(t, last, *mustServedReading(t, api, ctx, "random", "mode").TextValue)
	require.Equal(t, last, *v112ServedText(t, api, ctx, "random", "mode"))
}

// Repeating an unchanged long text writes nothing anywhere: the main row's text_value stays
// NULL and the sibling's digest guard skips the update.
func TestUnchangedLatestTextDoesNotWriteToastOnPostgres(t *testing.T) {
	api := newPostgresProjectionApi(t, "texttoast")
	ctx := core.WithTenant(context.Background(), "acme")
	text := randomText(t, 4096)
	at := time.Now().UTC()
	originalDB := api.RDB.Database
	defer func() { api.RDB.Database = originalDB }()
	require.NoError(t, api.RDB.Database.Connection(func(db *gorm.DB) error {
		api.RDB.Database = db
		write := func(i int) {
			require.NoError(t, api.MergeLatestMeasurements(ctx, "toast", []LatestMeasurementInput{{Name: "mode", TextValue: &text, OccurredTime: at.Add(time.Duration(i) * time.Second)}}))
		}
		// Read the sibling with plain SQL: the pinned connection carries the statistics
		// queries' statement state, which a scoped model read does not survive.
		sibling := func() (out struct {
			TextDigest []byte
			UpdatedAt  time.Time
		}) {
			t.Helper()
			require.NoError(t, db.Raw(`SELECT text_digest, updated_at FROM "device-state".latest_measurement_texts
				WHERE tenant_id = 'acme' AND device_token = 'toast' AND name = 'mode'`).Scan(&out).Error)
			require.NotEmpty(t, out.TextDigest)
			return out
		}
		write(0)
		before := sibling()
		hotSize, hotInserts := toastStats(t, db, "latest_measurements")
		textSize, textInserts := toastStats(t, db, "latest_measurement_texts")
		for i := 1; i <= 100; i++ {
			write(i)
		}
		afterHotSize, afterHotInserts := toastStats(t, db, "latest_measurements")
		afterTextSize, afterTextInserts := toastStats(t, db, "latest_measurement_texts")
		require.Equal(t, hotSize, afterHotSize)
		require.Equal(t, hotInserts, afterHotInserts)
		require.Equal(t, textSize, afterTextSize)
		require.Equal(t, textInserts, afterTextInserts)
		after := sibling()
		require.Equal(t, before.TextDigest, after.TextDigest)
		require.True(t, before.UpdatedAt.Equal(after.UpdatedAt), "an unchanged text must not rewrite its sibling")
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
