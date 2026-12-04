// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/presence"
	"github.com/stretchr/testify/require"
)

// requireSiblings asserts how many long-text siblings token has in ctx's tenant.
func requireSiblings(t *testing.T, api *Api, ctx context.Context, token string, want int64) {
	t.Helper()
	var n int64
	require.NoError(t, api.RDB.DB(ctx).Model(&LatestMeasurementText{}).Where("device_token = ?", token).Count(&n).Error)
	require.Equal(t, want, n, "long-text siblings of %s", token)
}

// v110DeviceDeletionSQL is SNAPSHOT v1.10.0 ApplyDeviceDeleted with the parent row present
// (backend/services/device-state/model/deletion.go at tag v1.10.0): the parent, then the
// three children that release knew of. A pod of that release keeps running it during the
// rolling upgrade that introduces latest_measurement_texts. Never derive this from the live
// deleteProjectionChildren, which is the thing that changed.
var v110DeviceDeletionSQL = []string{
	`DELETE FROM device_states WHERE device_token = ? AND tenant_id = ?`,
	`DELETE FROM latest_measurements WHERE device_token = ? AND tenant_id = ?`,
	`DELETE FROM latest_locations WHERE device_token = ? AND tenant_id = ?`,
	`DELETE FROM dropped_measurements WHERE device_token = ? AND tenant_id = ?`,
}

func v110DeleteDevice(t *testing.T, api *Api, tenant, token string) {
	t.Helper()
	tx := api.RDB.Database.Begin()
	require.NoError(t, tx.Error)
	for _, stmt := range v110DeviceDeletionSQL {
		if err := tx.Exec(stmt, token, tenant).Error; err != nil {
			tx.Rollback()
			require.NoError(t, err, stmt)
		}
	}
	require.NoError(t, tx.Commit().Error)
}

func TestAnOldPodsDeviceDeletionLeavesNoSiblingAfterReconciliation(t *testing.T) {
	latestTextOldPodDeletion(t, newSQLiteProjectionApi(t, "oldpoddelete"))
}

// latestTextOldPodDeletion: a new pod writes a device's long text (and so its sibling), an
// old pod deletes the device, and reconciliation removes what the old pod could not.
func latestTextOldPodDeletion(t *testing.T, api *Api) {
	t.Helper()
	ctx := core.WithTenant(context.Background(), "acme")
	other := core.WithTenant(context.Background(), "other")
	at := time.Now().UTC().Add(-time.Hour)
	require.NoError(t, api.MergeProjectionBatch(context.Background(), []ProjectionUpdate{
		withLongText(deletionUpdate("acme", "gone", at)), withLongText(deletionUpdate("acme", "kept", at)),
		withLongText(deletionUpdate("other", "gone", at))}))
	requireSiblings(t, api, ctx, "gone", 1)

	v110DeleteDevice(t, api, "acme", "gone")
	// The gap is real: the old release's deletion leaves the sibling, and the orphan
	// sweep's device_states pages cannot reach it, because its parent is gone.
	requireSiblings(t, api, ctx, "gone", 1)
	rows, err := api.OrphanPage(ctx, 0, 500)
	require.NoError(t, err)
	for _, row := range rows {
		require.NotEqual(t, "gone", row.DeviceToken)
	}

	n, err := api.ReconcileUnreferencedTexts(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	requireLiveCounts(t, api, "acme", "gone", 0)
	// The live device and the other tenant's device of the same token keep their text.
	requireLiveCounts(t, api, "acme", "kept", 1)
	requireSiblings(t, api, ctx, "kept", 1)
	requireStoredOffRow(t, api, ctx, "kept", "mode", strings.Repeat("long", 300))
	requireSiblings(t, api, other, "gone", 1)
	n, err = api.ReconcileUnreferencedTexts(ctx)
	require.NoError(t, err)
	require.Zero(t, n)
}

func TestReconciliationKeepsOnlySiblingsARetainedReadingNames(t *testing.T) {
	api := newSQLiteProjectionApi(t, "unreferenced")
	ctx := core.WithTenant(context.Background(), "acme")
	at := time.Now().UTC().Add(-time.Hour)
	long := func(c string) *string { s := strings.Repeat(c, 1100); return &s }
	write := func(token, name string, text *string, value float64, when time.Time) {
		t.Helper()
		in := LatestMeasurementInput{Name: name, TextValue: text, OccurredTime: when}
		if text == nil {
			in.Value = sql.NullFloat64{Float64: value, Valid: true}
		}
		require.NoError(t, api.MergeLatestMeasurements(ctx, token, []LatestMeasurementInput{in}))
	}
	write("d", "kept", long("k"), 0, at)
	write("d", "numeric", long("n"), 0, at)
	write("d", "numeric", nil, 3, at.Add(time.Minute)) // turned numeric under a new writer
	write("d", "legacy", long("l"), 0, at)
	// An old writer's numeric update leaves the stale digest but sets value.
	require.NoError(t, api.RDB.DB(ctx).Model(&LatestMeasurement{}).Where("device_token = ? AND name = ?", "d", "legacy").
		Updates(map[string]any{"text_value": nil, "value": 3}).Error)
	write("d", "short", long("s"), 0, at)
	write("d", "short", str("tiny"), 0, at.Add(time.Minute))
	requireSiblings(t, api, ctx, "d", 4)

	n, err := api.ReconcileUnreferencedTexts(ctx)
	require.NoError(t, err)
	var names []string
	require.NoError(t, api.RDB.DB(ctx).Model(&LatestMeasurementText{}).Where("device_token = ?", "d").Pluck("name", &names).Error)
	require.Equal(t, []string{"kept"}, names)
	require.EqualValues(t, 3, n)
	require.Equal(t, *long("k"), *mustServedReading(t, api, ctx, "d", "kept").TextValue)
	require.Equal(t, "tiny", *mustServedReading(t, api, ctx, "d", "short").TextValue)
	// A writer that brings the long text back writes its sibling afresh.
	write("d", "numeric", long("n"), 0, at.Add(2*time.Minute))
	requireStoredOffRow(t, api, ctx, "d", "numeric", *long("n"))
}

func TestReconciliationWorksThroughMoreThanOneBatch(t *testing.T) {
	api := newSQLiteProjectionApi(t, "unreferencedbatches")
	ctx := core.WithTenant(context.Background(), "acme")
	text := strings.Repeat("x", latestTextInlineBytes+1)
	count := 2*unreferencedTextBatch + 1
	inputs := make([]LatestMeasurementInput, count)
	for i := range inputs {
		inputs[i] = LatestMeasurementInput{Name: fmt.Sprintf("mode-%04d", i), TextValue: &text, OccurredTime: time.Now()}
	}
	require.NoError(t, api.MergeLatestMeasurements(ctx, "many", inputs))
	require.NoError(t, api.RDB.DB(ctx).Unscoped().Where("device_token = ?", "many").Delete(&LatestMeasurement{}).Error)
	n, err := api.ReconcileUnreferencedTexts(ctx)
	require.NoError(t, err)
	require.EqualValues(t, count, n)
	requireSiblings(t, api, ctx, "many", 0)
}

// A higher incarnation resets the projection: the old device's long text goes with it,
// whether or not the new device reports a reading of that name.
func TestIncarnationResetDiscardsTheOldDevicesLongText(t *testing.T) {
	for _, path := range []string{"heartbeat", "locked", "per-event"} {
		for _, replaced := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/replaced=%v", path, replaced), func(t *testing.T) {
				api := newSQLiteProjectionApi(t, "resettext")
				ctx := core.WithTenant(context.Background(), "a")
				at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
				require.NoError(t, api.MergeProjectionBatch(ctx, []ProjectionUpdate{withIncarnation(withLongText(deletionUpdate("a", "d", at)), 17)}))
				requireSiblings(t, api, ctx, "d", 1)
				u := withIncarnation(deletionUpdate("a", "d", at.Add(time.Minute)), 23)
				u.Measurements[0].Name = "new-reading"
				newText := strings.Repeat("new", 400)
				if replaced {
					u.Measurements = append(u.Measurements, LatestMeasurementInput{Name: "mode", TextValue: &newText, OccurredTime: u.OccurredAt})
				}
				switch path {
				case "locked":
					u.Presence = &PresenceTransition{Claim: presence.ClaimDisconnected, SessionId: 1}
					require.NoError(t, api.MergeProjectionBatch(ctx, []ProjectionUpdate{u}))
				case "heartbeat":
					require.NoError(t, api.MergeProjectionBatch(ctx, []ProjectionUpdate{u}))
				case "per-event":
					u.Identity.Incarnation = u.Incarnation
					_, err := api.MergeDeviceState(ctx, "d", u.OccurredAt, u.Presence, u.Identity)
					require.NoError(t, err)
					if replaced {
						require.NoError(t, api.MergeLatestMeasurements(ctx, "d", u.Measurements[1:]))
					}
				}
				var row DeviceState
				require.NoError(t, api.RDB.DB(ctx).First(&row).Error)
				require.Equal(t, eventIncarnation(23), row.Incarnation)
				if path != "per-event" { // the per-event device row carries no children
					requireLiveCounts(t, api, "a", "d", 1)
				}
				var sibling []LatestMeasurementText
				require.NoError(t, api.RDB.DB(ctx).Where("device_token = ?", "d").Find(&sibling).Error)
				if !replaced {
					require.Empty(t, sibling, "the old device's text must not survive the reset")
					return
				}
				require.Len(t, sibling, 1)
				require.Equal(t, newText, sibling[0].TextValue)
				requireStoredOffRow(t, api, ctx, "d", "mode", newText)
			})
		}
	}
}

// v110ReplaceWithText and v112ReplaceWithText are the update arms of the two earlier writers,
// frozen, for a pod of that release replacing a reading with a STRING one during the rolling
// upgrade onto the off-row writer: SNAPSHOT latestMeasurementUpsert's DO UPDATE SET of
// backend/services/device-state/model/columnar_writes.go at v1.10.1 and at v1.12, applied to a
// reading the guard admits, with the excluded row's unset classifier, unit and data type.
// v1.10 does not know text_digest and leaves whatever digest the row held; v1.12 keeps every
// STRING inline and names text longer than its 256-byte line by a plain SHA-256. Never derive
// these from the live writer, which is the thing that changed.
func v110ReplaceWithText(t *testing.T, api *Api, ctx context.Context, token, name, text string, at time.Time) {
	t.Helper()
	require.NoError(t, api.RDB.DB(ctx).Model(&LatestMeasurement{}).Where("device_token = ? AND name = ?", token, name).
		Updates(map[string]any{"value": nil, "text_value": text, "classifier": nil, "unit": nil,
			"data_type": nil, "occurred_time": at, "updated_at": at}).Error)
}

func v112ReplaceWithText(t *testing.T, api *Api, ctx context.Context, token, name, text string, at time.Time) {
	t.Helper()
	digest := []byte{}
	if len(text) > 256 {
		sum := sha256.Sum256([]byte(text))
		digest = sum[:]
	}
	require.NoError(t, api.RDB.DB(ctx).Model(&LatestMeasurement{}).Where("device_token = ? AND name = ?", token, name).
		Updates(map[string]any{"value": nil, "text_value": text, "text_digest": digest, "classifier": nil, "unit": nil,
			"data_type": nil, "occurred_time": at, "updated_at": at}).Error)
}

// oldWriterReplacement is one way a reading this writer stored off-row stops naming its
// sibling while its digest column stays non-empty: what it leaves and the text it serves.
type oldWriterReplacement struct {
	token   string
	replace func(t *testing.T, api *Api, ctx context.Context, at time.Time)
	served  *string // nil: no text is served
}

func oldWriterReplacements() []oldWriterReplacement {
	short := "B"
	long := strings.Repeat("legacy", 100) // past v1.12's digest line, under this writer's
	return []oldWriterReplacement{
		{token: "v110", served: &short, replace: func(t *testing.T, api *Api, ctx context.Context, at time.Time) {
			v110ReplaceWithText(t, api, ctx, "v110", "mode", short, at)
		}},
		{token: "v112", served: &long, replace: func(t *testing.T, api *Api, ctx context.Context, at time.Time) {
			v112ReplaceWithText(t, api, ctx, "v112", "mode", long, at)
		}},
		// No inline text, but a digest the sibling does not hold: every reader requires the
		// two to be equal, so it serves no text and nothing serves the sibling either.
		{token: "mismatch", replace: func(t *testing.T, api *Api, ctx context.Context, at time.Time) {
			require.NoError(t, api.RDB.DB(ctx).Model(&LatestMeasurement{}).Where("device_token = ? AND name = ?", "mismatch", "mode").
				Updates(map[string]any{"text_digest": latestTextDigest("acme", "another text"), "occurred_time": at, "updated_at": at}).Error)
		}},
	}
}

// requireReading asserts token's "mode" reading is still stored.
func requireReading(t *testing.T, api *Api, ctx context.Context, token string) {
	t.Helper()
	var n int64
	require.NoError(t, api.RDB.DB(ctx).Unscoped().Model(&LatestMeasurement{}).Where("device_token = ? AND name = ?", token, "mode").Count(&n).Error)
	require.EqualValues(t, 1, n, "the reading of %s", token)
}

// requireServedAfterReplacement asserts both the live reader and a v1.12 pod serve exactly
// what the old writer left.
func requireServedAfterReplacement(t *testing.T, api *Api, ctx context.Context, r oldWriterReplacement) {
	t.Helper()
	got := mustServedReading(t, api, ctx, r.token, "mode").TextValue
	v112 := v112ServedText(t, api, ctx, r.token, "mode")
	if r.served == nil {
		require.Nil(t, got, r.token)
		require.Nil(t, v112, r.token)
		return
	}
	require.NotNil(t, got, r.token)
	require.Equal(t, *r.served, *got, r.token)
	require.NotNil(t, v112, r.token)
	require.Equal(t, *r.served, *v112, r.token)
}

func TestReconciliationReleasesTheSiblingAnOldWritersReplacementLeft(t *testing.T) {
	latestTextOldWriterReconciliation(t, newSQLiteProjectionApi(t, "oldwriters"))
}

// latestTextOldWriterReconciliation: this writer stores A off-row, then a pod of an earlier
// release replaces the reading while the row keeps a non-empty digest. Readers serve what that
// pod wrote, never A, so reconciliation must release A — and must still keep the sibling of a
// reading this writer stored and nothing replaced.
func latestTextOldWriterReconciliation(t *testing.T, api *Api) {
	t.Helper()
	ctx := core.WithTenant(context.Background(), "acme")
	at := time.Now().UTC().Add(-time.Hour)
	offRow := strings.Repeat("A", 4096)
	replacements := oldWriterReplacements()
	for _, token := range []string{"v110", "v112", "mismatch", "kept"} {
		require.NoError(t, api.MergeLatestMeasurements(ctx, token, []LatestMeasurementInput{{Name: "mode", TextValue: &offRow, OccurredTime: at}}))
		requireStoredOffRow(t, api, ctx, token, "mode", offRow)
	}
	for _, r := range replacements {
		r.replace(t, api, ctx, at.Add(time.Minute))
		requireServedAfterReplacement(t, api, ctx, r)
		var digests [][]byte
		require.NoError(t, api.RDB.DB(ctx).Model(&LatestMeasurement{}).Where("device_token = ?", r.token).Pluck("text_digest", &digests).Error)
		require.Len(t, digests, 1)
		require.NotEmpty(t, digests[0], "%s: the replacement leaves a digest behind", r.token)
	}

	n, err := api.ReconcileUnreferencedTexts(ctx)
	require.NoError(t, err)
	for _, r := range replacements {
		requireSiblings(t, api, ctx, r.token, 0)
		requireServedAfterReplacement(t, api, ctx, r)
		requireReading(t, api, ctx, r.token)
	}
	require.EqualValues(t, len(replacements), n)
	requireStoredOffRow(t, api, ctx, "kept", "mode", offRow)
	require.Equal(t, offRow, *mustServedReading(t, api, ctx, "kept", "mode").TextValue)
	require.Equal(t, offRow, *v112ServedText(t, api, ctx, "kept", "mode"))
	n, err = api.ReconcileUnreferencedTexts(ctx)
	require.NoError(t, err)
	require.Zero(t, n)
}

func TestParentlessDeletionReleasesTheSiblingAnOldWritersReplacementLeft(t *testing.T) {
	latestTextOldWriterParentlessDeletion(t, newSQLiteProjectionApi(t, "oldwritersparentless"))
}

// latestTextOldWriterParentlessDeletion: the same replacements, then a deletion of a device
// with no parent row, with a cutoff between the sibling's write and the replacement. The
// replaced reading is newer than the fact and stays; the sibling it no longer names is older
// and goes, as it would have had the old writer cleared the digest.
func latestTextOldWriterParentlessDeletion(t *testing.T, api *Api) {
	t.Helper()
	ctx := core.WithTenant(context.Background(), "acme")
	at := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	clock := api.RDB.Database.Config.NowFunc
	defer func() { api.RDB.Database.Config.NowFunc = clock }()
	api.RDB.Database.Config.NowFunc = func() time.Time { return at }
	offRow := strings.Repeat("A", 4096)
	for _, r := range oldWriterReplacements() {
		t.Run(r.token, func(t *testing.T) {
			require.NoError(t, api.MergeLatestMeasurements(ctx, r.token, []LatestMeasurementInput{{Name: "mode", TextValue: &offRow, OccurredTime: at}}))
			r.replace(t, api, ctx, at.Add(2*time.Hour))
			_, err := api.ApplyDeviceDeleted(ctx, r.token, 0, at.Add(time.Hour))
			require.NoError(t, err)
			requireReading(t, api, ctx, r.token)
			requireServedAfterReplacement(t, api, ctx, r)
			requireSiblings(t, api, ctx, r.token, 0)
		})
	}
}
