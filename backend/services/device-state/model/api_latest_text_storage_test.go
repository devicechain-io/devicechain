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

// seedStoredLongTexts writes a sibling for every row that still holds long text inline beside
// a digest: the shape an earlier v1.11 dual-writing build left. Only legacy fixtures call it;
// the writer stores long text off-row itself.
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

// rawInlineText is the text_value column as stored, with no hydration.
func rawInlineText(t *testing.T, api *Api, ctx context.Context, token, name string) *string {
	t.Helper()
	var got []*string
	require.NoError(t, api.RDB.DB(ctx).Model(&LatestMeasurement{}).Where("device_token = ? AND name = ?", token, name).Pluck("text_value", &got).Error)
	require.Len(t, got, 1)
	return got[0]
}

// requireStoredOffRow asserts a long reading is stored the way the writer stores it: no
// inline copy, the main row naming the tenant-scoped digest of the text, and the sibling
// holding that digest and the text.
func requireStoredOffRow(t *testing.T, api *Api, ctx context.Context, token, name, want string) {
	t.Helper()
	tenant, ok := core.TenantFromContext(ctx)
	require.True(t, ok)
	var main LatestMeasurement
	require.NoError(t, api.RDB.DB(ctx).Where("device_token = ? AND name = ?", token, name).Take(&main).Error)
	require.Nil(t, main.TextValue, "long text must not stay inline on the hot row")
	require.False(t, main.Value.Valid)
	digest := latestTextDigest(tenant, want)
	require.Equal(t, digest, main.TextDigest)
	var sibling LatestMeasurementText
	require.NoError(t, api.RDB.DB(ctx).Where("device_token = ? AND name = ?", token, name).Take(&sibling).Error)
	require.Equal(t, digest, sibling.TextDigest)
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
	now = at.Add(2 * time.Hour)
	write() // Main advances; the digest-gated sibling's timestamps stay at 'at'.
	_, err := api.ApplyDeviceDeleted(ctx, "parentless", 0, at.Add(time.Hour))
	require.NoError(t, err)
	got := mustServedReading(t, api, ctx, "parentless", "mode")
	require.NotNil(t, got.TextValue)
	require.Equal(t, text, *got.TextValue)
	// No inline copy hides a lost sibling any more: the sibling a retained reading names
	// must survive the deletion of everything older than the fact.
	requireStoredOffRow(t, api, ctx, "parentless", "mode", text)
	_, err = api.ApplyDeviceDeleted(ctx, "parentless", 0, now.Add(time.Hour))
	require.NoError(t, err)
	var n int64
	require.NoError(t, api.RDB.DB(ctx).Model(&LatestMeasurementText{}).Where("device_token = ?", "parentless").Count(&n).Error)
	require.Zero(t, n)
}

func TestLatestTextHydratesMoreThanOneLookupBatch(t *testing.T) {
	api := newSQLiteProjectionApi(t, "manytexts")
	ctx := core.WithTenant(context.Background(), "acme")
	text := strings.Repeat("x", latestTextInlineBytes+1)
	count := rdb.MaxLookupKeys + 1
	inputs := make([]LatestMeasurementInput, count)
	for i := range inputs {
		inputs[i] = LatestMeasurementInput{Name: fmt.Sprintf("mode-%04d", i), TextValue: &text, OccurredTime: time.Now()}
	}
	require.NoError(t, api.MergeLatestMeasurements(ctx, "many", inputs))
	rows, err := api.LatestMeasurementsByDeviceToken(ctx, "many")
	require.NoError(t, err)
	require.Len(t, rows, len(inputs))
	for _, row := range rows {
		require.NotNil(t, row.TextValue)
		require.Equal(t, text, *row.TextValue)
	}
	requireSiblings(t, api, ctx, "many", int64(count))
}

func TestLatestTextSiblingRewritesAndOldWriters(t *testing.T) {
	latestTextRewrites(t, newSQLiteProjectionApi(t, "rewrites"))
}

// latestTextRewrites: dedupe, replacement, a late reading, and the rows a v1.12 pod's writer
// leaves on top of this writer's during a rolling upgrade.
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
	requireStoredOffRow(t, api, ctx, "rewrite", "mode", text)
	first := sibling()
	// Dedupe: the same text again rewrites no sibling, not even its updated_at.
	write(text, 1)
	require.Equal(t, first, sibling(), "unchanged digest must not rewrite even updated_at")
	requireSiblings(t, api, ctx, "rewrite", 1)
	changed := strings.Repeat("different", 456)[:4096]
	write(changed, 2)
	second := sibling()
	require.Equal(t, changed, second.TextValue)
	require.True(t, second.CreatedAt.Equal(first.CreatedAt), "a replacement updates the reading's sibling in place")
	requireStoredOffRow(t, api, ctx, "rewrite", "mode", changed)
	requireSiblings(t, api, ctx, "rewrite", 1)
	// A late reading is refused by the main row's guard, so its text is refused too.
	write(text, 0)
	require.Equal(t, second, sibling(), "late text cannot replace the accepted digest")
	require.Equal(t, changed, *mustServedReading(t, api, ctx, "rewrite", "mode").TextValue)
	// A v1.12 pod's update arm keeps long text inline beside a plain digest: inline wins over
	// the stale sibling.
	old := strings.Repeat("legacy", 600)
	plain := sha256.Sum256([]byte(old))
	require.NoError(t, api.RDB.DB(ctx).Model(&LatestMeasurement{}).Where("device_token = ?", "rewrite").
		Updates(map[string]any{"text_value": old, "value": nil, "text_digest": plain[:]}).Error)
	require.Equal(t, old, *mustServedReading(t, api, ctx, "rewrite", "mode").TextValue)
	require.Equal(t, old, *v112ServedText(t, api, ctx, "rewrite", "mode"))
	// A numeric writer clears text_value and the digest.
	require.NoError(t, api.RDB.DB(ctx).Model(&LatestMeasurement{}).Where("device_token = ?", "rewrite").
		Updates(map[string]any{"text_value": nil, "value": 3, "text_digest": nil}).Error)
	got := mustServedReading(t, api, ctx, "rewrite", "mode")
	require.Nil(t, got.TextValue)
	require.Equal(t, 3.0, got.Value.Float64)
	write(text, 3)
	require.Equal(t, text, *mustServedReading(t, api, ctx, "rewrite", "mode").TextValue)
	requireStoredOffRow(t, api, ctx, "rewrite", "mode", text)
	write("short", 4)
	require.Equal(t, "short", *mustServedReading(t, api, ctx, "rewrite", "mode").TextValue)
	var main LatestMeasurement
	require.NoError(t, api.RDB.DB(ctx).Where("device_token = ?", "rewrite").Take(&main).Error)
	require.Empty(t, main.TextDigest, "short text names no sibling")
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
	long := func(tenant string) string { return strings.Repeat(tenant, 300) }
	shared := strings.Repeat("shared", 300)
	for _, tenant := range []string{"acme", "other"} {
		ctx := core.WithTenant(context.Background(), tenant)
		text := long(tenant)
		require.NoError(t, api.MergeLatestMeasurements(ctx, "same", []LatestMeasurementInput{
			{Name: "mode", TextValue: &text, OccurredTime: at}, {Name: "shared", TextValue: &shared, OccurredTime: at}}))
		requireStoredOffRow(t, api, ctx, "same", "mode", text)
		requireStoredOffRow(t, api, ctx, "same", "shared", shared)
	}
	// The digest is scoped by tenant: the same text names a different digest in each, and
	// neither is the bare content hash.
	var digests [][]byte
	require.NoError(t, api.RDB.DB(core.WithSystemContext(context.Background())).Model(&LatestMeasurementText{}).
		Where("name = ?", "shared").Order("tenant_id").Pluck("text_digest", &digests).Error)
	require.Len(t, digests, 2)
	require.NotEqual(t, digests[0], digests[1], "one text must not carry one digest across tenants")
	bare := sha256.Sum256([]byte(shared))
	require.NotEqual(t, bare[:], digests[0])
	require.NotEqual(t, bare[:], digests[1])
	ctx := core.WithTenant(context.Background(), "acme")
	require.Equal(t, long("acme"), *mustServedReading(t, api, ctx, "same", "mode").TextValue)
	// Internal system reads return both tenants' values. Keep their hydration keys separate
	// even when a device token and name are reused.
	all, err := api.LatestMeasurementsByDeviceToken(core.WithSystemContext(context.Background()), "same")
	require.NoError(t, err)
	require.Len(t, all, 4)
	for _, row := range all {
		require.NotNil(t, row.TextValue)
		if row.Name == "mode" {
			require.Equal(t, long(row.TenantId), *row.TextValue)
		} else {
			require.Equal(t, shared, *row.TextValue)
		}
	}
	// A mismatching sibling must fail the read.
	require.NoError(t, api.RDB.DB(ctx).Model(&LatestMeasurementText{}).Where("device_token = ? AND name = ?", "same", "mode").UpdateColumn("text_digest", []byte("wrong")).Error)
	rows, err := api.LatestMeasurementsByDeviceToken(ctx, "same")
	require.ErrorContains(t, err, "sibling digest mismatch")
	require.Nil(t, rows)
	// Parentless deletion keeps children newer than the deletion fact.
	_, err = api.ApplyDeviceDeleted(ctx, "same", 0, at.Add(-time.Hour))
	require.NoError(t, err)
	var n int64
	require.NoError(t, api.RDB.DB(ctx).Model(&LatestMeasurementText{}).Count(&n).Error)
	require.EqualValues(t, 2, n)
	_, err = api.ApplyDeviceDeleted(ctx, "same", 0, at.Add(time.Hour))
	require.NoError(t, err)
	require.NoError(t, api.RDB.DB(ctx).Model(&LatestMeasurementText{}).Count(&n).Error)
	require.Zero(t, n)
	other := core.WithTenant(context.Background(), "other")
	require.Equal(t, long("other"), *mustServedReading(t, api, other, "same", "mode").TextValue)
	// Exercise the purge's real deletion engine; catalog discovery is covered on PG.
	plan := &tenantpurge.Plan{Entries: []tenantpurge.Entry{{Table: tenantpurge.Table{Schema: "main", Name: "latest_measurement_texts"}, Class: tenantpurge.ClassDirect, Column: "tenant_id"}}}
	_, err = tenantpurge.Sweep(context.Background(), api.RDB.Database, plan, "other", at, nil)
	require.NoError(t, err)
	require.NoError(t, api.RDB.DB(other).Model(&LatestMeasurementText{}).Count(&n).Error)
	require.Zero(t, n)
}

func TestLatestTextMissingSiblingFailsTheRead(t *testing.T) {
	api := newSQLiteProjectionApi(t, "missing-text")
	ctx := core.WithTenant(context.Background(), "acme")
	text := strings.Repeat("x", latestTextInlineBytes+1)
	require.NoError(t, api.MergeLatestMeasurements(ctx, "d", []LatestMeasurementInput{
		{Name: "mode", TextValue: &text, OccurredTime: time.Now()},
	}))
	requireStoredOffRow(t, api, ctx, "d", "mode", text)
	require.NoError(t, api.RDB.DB(ctx).Where("device_token = ? AND name = ?", "d", "mode").Delete(&LatestMeasurementText{}).Error)
	rows, err := api.LatestMeasurementsByDeviceToken(ctx, "d")
	require.ErrorContains(t, err, "missing sibling")
	require.Nil(t, rows)
}

// latestTextBoundaries writes a reading at each length around the off-row line and the wire
// bound, reads it back through the live reader AND the frozen v1.12 reader, and checks how it
// was stored.
func latestTextBoundaries(t *testing.T, api *Api) {
	t.Helper()
	ctx := core.WithTenant(context.Background(), "acme")
	for _, n := range []int{0, 1, 255, 256, 257, latestTextInlineBytes - 1, latestTextInlineBytes, latestTextInlineBytes + 1, 4095, 4096} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			// Multi-byte text, so a byte/rune confusion at the line would show.
			text := strings.Repeat("界", n/3) + strings.Repeat("x", n%3)
			require.Len(t, text, n)
			name := fmt.Sprint(n)
			require.NoError(t, api.MergeLatestMeasurements(ctx, "d1", []LatestMeasurementInput{{Name: name, TextValue: &text, OccurredTime: time.Now()}}))
			got := mustServedReading(t, api, ctx, "d1", name)
			require.NotNil(t, got.TextValue)
			require.Equal(t, text, *got.TextValue)
			require.False(t, got.Value.Valid)
			old := v112ServedText(t, api, ctx, "d1", name)
			require.NotNil(t, old, "a v1.12 pod must never read NULL text mid-upgrade")
			require.Equal(t, text, *old)
			var siblings int64
			require.NoError(t, api.RDB.DB(ctx).Model(&LatestMeasurementText{}).Where("device_token = ? AND name = ?", "d1", name).Count(&siblings).Error)
			if n > latestTextInlineBytes {
				requireStoredOffRow(t, api, ctx, "d1", name, text)
				require.EqualValues(t, 1, siblings)
			} else {
				var stored LatestMeasurement
				require.NoError(t, api.RDB.DB(ctx).Where("device_token = ? AND name = ?", "d1", name).First(&stored).Error)
				require.Empty(t, stored.TextDigest)
				require.Equal(t, text, *rawInlineText(t, api, ctx, "d1", name))
				require.Zero(t, siblings, "short text stays inline only")
			}
		})
	}
}

// A sibling another write left behind (a reading that has since turned short, or an earlier
// build's) is replaced by a long write and ignored by a short one, which is served inline;
// reconciliation removes it once nothing names it.
func TestOffRowWriteReplacesAStaleSiblingAndAShortWriteIsServedInline(t *testing.T) {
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
				requireStoredOffRow(t, api, ctx, "d", "mode", first)
				write(text, at.Add(time.Second))
				require.Equal(t, text, *mustServedReading(t, api, ctx, "d", "mode").TextValue)
				require.Equal(t, text, *v112ServedText(t, api, ctx, "d", "mode"))
				if len(text) > latestTextInlineBytes {
					requireStoredOffRow(t, api, ctx, "d", "mode", text)
					return
				}
				require.Equal(t, text, *rawInlineText(t, api, ctx, "d", "mode"))
				requireSiblings(t, api, ctx, "d", 1)
				n, err := api.ReconcileUnreferencedTexts(ctx)
				require.NoError(t, err)
				require.EqualValues(t, 1, n)
				requireSiblings(t, api, ctx, "d", 0)
				require.Equal(t, text, *mustServedReading(t, api, ctx, "d", "mode").TextValue)
			})
		}
	}
}
