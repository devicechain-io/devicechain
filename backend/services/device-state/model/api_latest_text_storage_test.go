// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
)

func mustServedReading(t *testing.T, api *Api, ctx context.Context, token, name string) LatestMeasurement {
	t.Helper()
	rows, err := api.LatestMeasurementsByDeviceToken(ctx, token)
	require.NoError(t, err)
	var found *LatestMeasurement
	for _, row := range rows {
		if row.Name == name {
			require.Nil(t, found, "a tenant's device has only one reading per name")
			found = row
		}
	}
	require.NotNil(t, found, "missing reading %s/%s", token, name)
	return *found
}

// seedStoredLongTexts models an earlier v1.11 dual-writer (or the v1.12
// contract writer before clearing inline text). Only legacy/hydration fixtures
// call it; ordinary writer tests must not manufacture siblings.
func seedStoredLongTexts(t *testing.T, api *Api, ctx context.Context) {
	t.Helper()
	var rows []LatestMeasurement
	require.NoError(t, api.RDB.DB(ctx).Where("text_value IS NOT NULL AND length(text_digest) > 0").Find(&rows).Error)
	byTenant := make(map[string][]*LatestMeasurementText)
	for _, row := range rows {
		byTenant[row.TenantId] = append(byTenant[row.TenantId], &LatestMeasurementText{TenantId: row.TenantId, DeviceToken: row.DeviceToken, Name: row.Name,
			TextDigest: row.TextDigest, TextValue: *row.TextValue, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt})
	}
	for tenant, texts := range byTenant {
		_, err := latestTextUpsert.Upsert(api.RDB.DB(core.WithTenant(context.Background(), tenant)), texts)
		require.NoError(t, err)
	}
}

var latestTextUpsert = rdb.NewColumnUpsert(func(r *LatestMeasurementText) *string { return &r.TenantId },
	[]string{"tenant_id", "device_token", "name"}, rdb.Upsert{
		Set: []rdb.Assignment{
			rdb.SetTo("text_digest", "excluded.text_digest"),
			rdb.SetTo("text_value", "excluded.text_value"),
			rdb.SetTo("updated_at", "excluded.updated_at"),
		},
		Where:  "t.text_digest IS DISTINCT FROM excluded.text_digest",
		Source: &rdb.SourceMatch{Model: &LatestMeasurement{}, Columns: []string{"device_token", "name", "text_digest"}},
	},
	rdb.TextColumn("device_token", func(r *LatestMeasurementText) string { return r.DeviceToken }),
	rdb.TextColumn("name", func(r *LatestMeasurementText) string { return r.Name }),
	rdb.BytesColumn("text_digest", func(r *LatestMeasurementText) []byte { return r.TextDigest }),
	rdb.TextColumn("text_value", func(r *LatestMeasurementText) string { return r.TextValue }),
	rdb.TimeColumn("created_at", func(r *LatestMeasurementText) time.Time { return r.CreatedAt }),
	rdb.TimeColumn("updated_at", func(r *LatestMeasurementText) time.Time { return r.UpdatedAt }),
)

// dropInlineCopies simulates the later contract release's writer, which stops
// writing long text inline: it clears text_value wherever a digest names a
// sibling. This release's readers must then serve the text from the sibling.
func dropInlineCopies(t *testing.T, api *Api, ctx context.Context) {
	t.Helper()
	require.NoError(t, api.RDB.DB(ctx).Model(&LatestMeasurement{}).Where("length(text_digest) > 0").UpdateColumn("text_value", nil).Error)
}

// oldPodRead is how a pod that predates the sibling reads a reading: the raw
// text_value column, with no hydration. During the roll it must see full text.
func oldPodRead(t *testing.T, api *Api, ctx context.Context, token, name string) *string {
	t.Helper()
	var got []*string
	require.NoError(t, api.RDB.DB(ctx).Model(&LatestMeasurement{}).Where("device_token = ? AND name = ?", token, name).Pluck("text_value", &got).Error)
	require.Len(t, got, 1)
	return got[0]
}

// requireDualWritten asserts a long reading's two copies agree: the inline text,
// the main row's digest of it, and the sibling's digest and text.
func requireDualWritten(t *testing.T, api *Api, ctx context.Context, token, name, want string) {
	t.Helper()
	var main LatestMeasurement
	require.NoError(t, api.RDB.DB(ctx).Where("device_token = ? AND name = ?", token, name).Take(&main).Error)
	require.NotNil(t, main.TextValue, "long text must stay inline while old pods may read it")
	require.Equal(t, want, *main.TextValue)
	digest := sha256.Sum256([]byte(want))
	require.Equal(t, digest[:], main.TextDigest)
	var sibling LatestMeasurementText
	require.NoError(t, api.RDB.DB(ctx).Where("device_token = ? AND name = ?", token, name).Take(&sibling).Error)
	require.Equal(t, digest[:], sibling.TextDigest)
	require.Equal(t, want, sibling.TextValue)
}

func TestLatestTextStorageBoundaries(t *testing.T) {
	latestTextBoundaries(t, newSQLiteProjectionApi(t, "textstorage"))
}

func TestBatchLongTextIsReadAndDeletedWithItsDevice(t *testing.T) {
	api := newSQLiteProjectionApi(t, "batchtext")
	ctx := core.WithTenant(context.Background(), "acme")
	at := time.Now().UTC()
	text := strings.Repeat("x", 4096)
	u := data("acme", "batchtext", at)
	u.Measurements = []LatestMeasurementInput{{Name: "mode", TextValue: &text, OccurredTime: at}}
	require.NoError(t, api.MergeProjectionBatch(context.Background(), []ProjectionUpdate{u}))
	require.Equal(t, text, *mustServedReading(t, api, ctx, "batchtext", "mode").TextValue)
	applied, err := api.ApplyDeviceDeleted(ctx, "batchtext", 0, at.Add(time.Hour))
	require.NoError(t, err)
	require.True(t, applied)
	rows, err := api.LatestMeasurementsByDeviceToken(ctx, "batchtext")
	require.NoError(t, err)
	require.Empty(t, rows)
	var n int64
	require.NoError(t, api.RDB.DB(ctx).Model(&LatestMeasurementText{}).Count(&n).Error)
	require.Zero(t, n)
}

func TestParentlessDeletionKeepsAnUnchangedTextStillReferencedByANewerReading(t *testing.T) {
	latestTextParentlessDeletion(t, newSQLiteProjectionApi(t, "referencedtext"))
}

func latestTextParentlessDeletion(t *testing.T, api *Api) {
	t.Helper()
	ctx := core.WithTenant(context.Background(), "acme")
	at := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	now := at
	originalClock := api.RDB.Database.Config.NowFunc
	defer func() { api.RDB.Database.Config.NowFunc = originalClock }()
	api.RDB.Database.Config.NowFunc = func() time.Time { return now }
	text := strings.Repeat("x", 4096)
	write := func() {
		t.Helper()
		require.NoError(t, api.MergeLatestMeasurements(ctx, "parentless", []LatestMeasurementInput{{Name: "mode", TextValue: &text, OccurredTime: now}}))
	}
	write()
	seedStoredLongTexts(t, api, ctx)
	now = at.Add(2 * time.Hour)
	write() // Main advances; the digest-gated sibling's timestamps stay at 'at'.
	_, err := api.ApplyDeviceDeleted(ctx, "parentless", 0, at.Add(time.Hour))
	require.NoError(t, err)
	got := mustServedReading(t, api, ctx, "parentless", "mode")
	require.NotNil(t, got.TextValue)
	require.Equal(t, text, *got.TextValue)
	// The inline copy hides a lost sibling from every reader today; the contract
	// release would not. The sibling a retained reading names must survive.
	requireDualWritten(t, api, ctx, "parentless", "mode", text)
	_, err = api.ApplyDeviceDeleted(ctx, "parentless", 0, now.Add(time.Hour))
	require.NoError(t, err)
	var n int64
	require.NoError(t, api.RDB.DB(ctx).Model(&LatestMeasurementText{}).Where("device_token = ?", "parentless").Count(&n).Error)
	require.Zero(t, n)
}

func TestLatestTextHydratesMoreThanOneLookupBatch(t *testing.T) {
	api := newSQLiteProjectionApi(t, "manytexts")
	ctx := core.WithTenant(context.Background(), "acme")
	text := strings.Repeat("x", 257)
	count := rdb.MaxLookupKeys + 1
	inputs := make([]LatestMeasurementInput, count)
	for i := range inputs {
		inputs[i] = LatestMeasurementInput{Name: fmt.Sprintf("mode-%04d", i), TextValue: &text, OccurredTime: time.Now()}
	}
	require.NoError(t, api.MergeLatestMeasurements(ctx, "many", inputs))
	seedStoredLongTexts(t, api, ctx)
	dropInlineCopies(t, api, ctx)
	rows, err := api.LatestMeasurementsByDeviceToken(ctx, "many")
	require.NoError(t, err)
	require.Len(t, rows, len(inputs))
	for _, row := range rows {
		require.NotNil(t, row.TextValue)
		require.Equal(t, text, *row.TextValue)
	}
}

func TestLatestTextSiblingRewritesAndOldWriters(t *testing.T) {
	latestTextRewrites(t, newSQLiteProjectionApi(t, "rewrites"))
}

func latestTextRewrites(t *testing.T, api *Api) {
	t.Helper()
	ctx := core.WithTenant(context.Background(), "acme")
	at := time.Now().UTC()
	text := strings.Repeat("large", 820)[:4096]
	write := func(s string, n int) {
		t.Helper()
		require.NoError(t, api.MergeLatestMeasurements(ctx, "rewrite", []LatestMeasurementInput{{Name: "mode", TextValue: &s, OccurredTime: at.Add(time.Duration(n) * time.Second)}}))
	}
	sibling := func() LatestMeasurementText {
		t.Helper()
		var row LatestMeasurementText
		require.NoError(t, api.RDB.DB(ctx).Where("device_token = ?", "rewrite").Take(&row).Error)
		return row
	}
	write(text, 0)
	seedStoredLongTexts(t, api, ctx)
	requireDualWritten(t, api, ctx, "rewrite", "mode", text)
	first := sibling()
	write(text, 1)
	require.Equal(t, first, sibling(), "unchanged digest must not rewrite even updated_at")
	changed := strings.Repeat("different", 456)[:4096]
	write(changed, 2)
	second := sibling()
	require.Equal(t, first, second, "new writes must leave the existing sibling untouched")
	require.Equal(t, changed, *mustServedReading(t, api, ctx, "rewrite", "mode").TextValue)
	require.True(t, second.CreatedAt.Equal(first.CreatedAt))
	write(text, 0)
	require.Equal(t, second, sibling(), "late text cannot replace the accepted digest")
	require.Equal(t, changed, *mustServedReading(t, api, ctx, "rewrite", "mode").TextValue)
	require.Equal(t, changed, *oldPodRead(t, api, ctx, "rewrite", "mode"))
	// Simulate the old writer's update arm: inline text wins over a stale digest.
	old := strings.Repeat("legacy", 600)
	require.NoError(t, api.RDB.DB(ctx).Model(&LatestMeasurement{}).Where("device_token = ?", "rewrite").Updates(map[string]any{"text_value": old, "value": nil}).Error)
	require.Equal(t, old, *mustServedReading(t, api, ctx, "rewrite", "mode").TextValue)
	// An old numeric writer leaves the digest but clears text_value.
	require.NoError(t, api.RDB.DB(ctx).Model(&LatestMeasurement{}).Where("device_token = ?", "rewrite").Updates(map[string]any{"text_value": nil, "value": 3}).Error)
	got := mustServedReading(t, api, ctx, "rewrite", "mode")
	require.Nil(t, got.TextValue)
	require.Equal(t, 3.0, got.Value.Float64)
	write(text, 3)
	require.Equal(t, text, *mustServedReading(t, api, ctx, "rewrite", "mode").TextValue)
	requireDualWritten(t, api, ctx, "rewrite", "mode", text)
	write("short", 4)
	require.Equal(t, "short", *mustServedReading(t, api, ctx, "rewrite", "mode").TextValue)
	// Pre-upgrade rows need no digest or backfill, including empty and long text.
	for i, s := range []string{"", "x", text} {
		name := fmt.Sprintf("old-%d", i)
		require.NoError(t, api.RDB.DB(ctx).Create(&LatestMeasurement{DeviceToken: "legacy", Name: name, TextValue: &s, OccurredTime: at}).Error)
		require.Equal(t, s, *mustServedReading(t, api, ctx, "legacy", name).TextValue)
	}
}

func TestLatestTextTenantDigestAndDeviceDeletion(t *testing.T) {
	api := newSQLiteProjectionApi(t, "tenants")
	// SQLite compares the stored times as text, so write them in the cutoff's zone: under
	// a local clock west of UTC every row read as older than the deletion fact below.
	api.RDB.Database.Config.NowFunc = func() time.Time { return time.Now().UTC() }
	at := time.Now().UTC()
	for _, tenant := range []string{"acme", "other"} {
		ctx := core.WithTenant(context.Background(), tenant)
		text := strings.Repeat(tenant, 100)
		require.NoError(t, api.MergeLatestMeasurements(ctx, "same", []LatestMeasurementInput{{Name: "mode", TextValue: &text, OccurredTime: at}}))
	}
	ctx := core.WithTenant(context.Background(), "acme")
	require.Equal(t, strings.Repeat("acme", 100), *mustServedReading(t, api, ctx, "same", "mode").TextValue)
	// Internal system reads previously returned both tenants' values. Keep their
	// hydration keys separate even when a device token and name are reused.
	seedStoredLongTexts(t, api, core.WithSystemContext(context.Background()))
	dropInlineCopies(t, api, core.WithSystemContext(context.Background()))
	all, err := api.LatestMeasurementsByDeviceToken(core.WithSystemContext(context.Background()), "same")
	require.NoError(t, err)
	require.Len(t, all, 2)
	for _, row := range all {
		require.NotNil(t, row.TextValue)
		require.Equal(t, strings.Repeat(row.TenantId, 100), *row.TextValue)
	}
	// A mismatching sibling must never supply an obsolete value.
	require.NoError(t, api.RDB.DB(ctx).Model(&LatestMeasurementText{}).Where("device_token = ?", "same").UpdateColumn("text_digest", []byte("wrong")).Error)
	require.Nil(t, mustServedReading(t, api, ctx, "same", "mode").TextValue)
	// Parentless deletion keeps children newer than the deletion fact.
	_, err = api.ApplyDeviceDeleted(ctx, "same", 0, at.Add(-time.Hour))
	require.NoError(t, err)
	var n int64
	require.NoError(t, api.RDB.DB(ctx).Model(&LatestMeasurementText{}).Count(&n).Error)
	require.EqualValues(t, 1, n)
	_, err = api.ApplyDeviceDeleted(ctx, "same", 0, at.Add(time.Hour))
	require.NoError(t, err)
	require.NoError(t, api.RDB.DB(ctx).Model(&LatestMeasurementText{}).Count(&n).Error)
	require.Zero(t, n)
	other := core.WithTenant(context.Background(), "other")
	require.Equal(t, strings.Repeat("other", 100), *mustServedReading(t, api, other, "same", "mode").TextValue)
	// Exercise the purge's real deletion engine; catalog discovery is covered on PG.
	plan := &tenantpurge.Plan{Entries: []tenantpurge.Entry{{Table: tenantpurge.Table{Schema: "main", Name: "latest_measurement_texts"}, Class: tenantpurge.ClassDirect, Column: "tenant_id"}}}
	_, err = tenantpurge.Sweep(context.Background(), api.RDB.Database, plan, "other", at, nil)
	require.NoError(t, err)
	require.NoError(t, api.RDB.DB(other).Model(&LatestMeasurementText{}).Count(&n).Error)
	require.Zero(t, n)
}

func latestTextBoundaries(t *testing.T, api *Api) {
	t.Helper()
	ctx := core.WithTenant(context.Background(), "acme")
	for _, n := range []int{0, 1, 255, 256, 257, 4095, 4096} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			text := strings.Repeat("\u754c", n/3) + strings.Repeat("x", n%3)
			name := fmt.Sprint(n)
			require.NoError(t, api.MergeLatestMeasurements(ctx, "d1", []LatestMeasurementInput{{Name: name, TextValue: &text, OccurredTime: time.Now()}}))
			got := mustServedReading(t, api, ctx, "d1", name)
			require.NotNil(t, got.TextValue)
			require.Equal(t, text, *got.TextValue)
			require.False(t, got.Value.Valid)
			var stored LatestMeasurement
			require.NoError(t, api.RDB.DB(ctx).Where("device_token = ? AND name = ?", "d1", name).First(&stored).Error)
			// A pod that predates the sibling reads text_value raw: it must get the
			// full text at every length while old and new pods overlap.
			old := oldPodRead(t, api, ctx, "d1", name)
			require.NotNil(t, old, "an old pod must never read NULL text mid-upgrade")
			require.Equal(t, text, *old)
			var siblings int64
			require.NoError(t, api.RDB.DB(ctx).Model(&LatestMeasurementText{}).Where("device_token = ? AND name = ?", "d1", name).Count(&siblings).Error)
			require.Zero(t, siblings, "v1.11 writes text inline only")
			if n > 256 {
				require.Len(t, stored.TextDigest, 32)
			} else {
				require.Empty(t, stored.TextDigest)
				require.Zero(t, siblings, "short text stays inline only")
			}
		})
	}
}

// Existing siblings may come from an earlier v1.11 build; neither a changed long
// reading nor a short replacement may refresh them or let them override inline.
func TestInlineWriteLeavesStaleSiblingAndServesCurrentText(t *testing.T) {
	for _, batch := range []bool{false, true} {
		for _, text := range []string{"short", strings.Repeat("B", 4096)} {
			t.Run(fmt.Sprintf("batch=%v/bytes=%d", batch, len(text)), func(t *testing.T) {
				api := newSQLiteProjectionApi(t, "stalesibling")
				ctx := core.WithTenant(context.Background(), "acme")
				at := time.Now().UTC()
				write := func(value string, when time.Time) {
					t.Helper()
					inputs := []LatestMeasurementInput{{Name: "mode", TextValue: &value, OccurredTime: when}}
					if batch {
						u := data("acme", "d", when)
						u.Measurements = inputs
						require.NoError(t, api.MergeProjectionBatch(ctx, []ProjectionUpdate{u}))
					} else {
						require.NoError(t, api.MergeLatestMeasurements(ctx, "d", inputs))
					}
				}
				first := strings.Repeat("A", 4096)
				write(first, at)
				requireSiblings(t, api, ctx, "d", 0)
				seedStoredLongTexts(t, api, ctx)
				var before LatestMeasurementText
				require.NoError(t, api.RDB.DB(ctx).Take(&before).Error)
				write(text, at.Add(time.Second))
				var after LatestMeasurementText
				require.NoError(t, api.RDB.DB(ctx).Take(&after).Error)
				require.Equal(t, before, after, "v1.11 must not write an existing sibling either")
				require.Equal(t, text, *oldPodRead(t, api, ctx, "d", "mode"))
				require.Equal(t, text, *mustServedReading(t, api, ctx, "d", "mode").TextValue)
				// Even a stale but matching digest left by a v1.10-shaped writer
				// cannot override a present inline value.
				require.NoError(t, api.RDB.DB(ctx).Model(&LatestMeasurement{}).Where("device_token = ?", "d").UpdateColumn("text_digest", before.TextDigest).Error)
				require.Equal(t, text, *mustServedReading(t, api, ctx, "d", "mode").TextValue)
			})
		}
	}
}
