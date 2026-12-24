// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/blob"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestFailedReleaseDoesNotConfirmLeaseOwnership(t *testing.T) {
	api := newTestEnv(t).api
	ctx, cancel := context.WithCancel(tenantCtx("acme"))
	a, err := api.CreateArtifact(ctx, validRequest("lease", []byte("data")))
	require.NoError(t, err)
	lease, err := api.ClaimUpload(ctx, a)
	require.NoError(t, err)
	cancel()
	released, err := api.ReleaseUpload(ctx, a, lease)
	require.ErrorIs(t, err, context.Canceled)
	require.False(t, released)
}

func TestUploadLeaseOwnership(t *testing.T) {
	testUploadLeaseOwnership(t, func(t *testing.T) *Api { return newTestEnv(t).api })
}

func testUploadLeaseOwnership(t *testing.T, newAPI func(*testing.T) *Api) {
	t.Helper()
	for _, action := range []string{"release", "complete"} {
		t.Run(action, func(t *testing.T) {
			api := newAPI(t)
			start := time.Date(2026, time.October, 1, 12, 0, 0, 123456789, time.UTC)
			now := start
			api.RDB.Database = api.RDB.Database.Session(&gorm.Session{NowFunc: func() time.Time { return now }})
			ctx := tenantCtx("acme")
			a, err := api.CreateArtifact(ctx, validRequest("lease-"+action, []byte("data")))
			require.NoError(t, err)
			leaseA, err := api.ClaimUpload(ctx, a)
			require.NoError(t, err)
			now = start.Add(UploadWindow(a.SizeBytes) + claimGrace + time.Minute)
			b, err := api.ArtifactByToken(ctx, a.Token)
			require.NoError(t, err)
			leaseB, err := api.ClaimUpload(ctx, b)
			require.NoError(t, err)
			require.Zero(t, leaseB.since.Nanosecond()%1000, "lease stamps must fit PostgreSQL microsecond precision")
			stored, err := api.ArtifactByToken(ctx, b.Token)
			require.NoError(t, err)
			require.True(t, stored.UploadingSince.Valid)
			require.True(t, leaseB.since.Equal(stored.UploadingSince.Time), "claim must return the stored stamp")
			ref := blob.Ref{Backend: "filesystem", Key: "inst/acme/artifacts/lease"}
			rejectStaleOwner := func() {
				t.Helper()
				if action == "release" {
					released, err := api.ReleaseUpload(ctx, a, leaseA)
					require.NoError(t, err)
					require.False(t, released, "the previous owner must not release the current lease")
				} else {
					requireRefusal(t, api.CompleteUpload(ctx, a, leaseA, ref), CodeArtifactUploadRaceLost)
				}
			}
			rejectStaleOwner()
			_, err = api.ClaimUpload(ctx, a)
			requireRefusal(t, err, CodeUploadInProgress)
			// A failed claim must not stop the actual holder from releasing.
			released, err := api.ReleaseUpload(ctx, b, leaseB)
			require.NoError(t, err)
			require.True(t, released)

			// A retry after B releases can see A's original wall time, for example
			// after a clock correction. A may still resume with its old lease.
			now = start
			leaseC, err := api.ClaimUpload(ctx, b)
			require.NoError(t, err)
			require.True(t, leaseA.since.Equal(leaseC.since), "the retry must reuse A's timestamp")
			rejectStaleOwner()
			require.NoError(t, api.CompleteUpload(ctx, b, leaseC, ref))
		})
	}
}

// A v1.18 replica claims, completes and releases by timestamp alone and leaves whatever
// upload_lease_id the previous claim wrote. During a rolling upgrade that old replica must
// still take over an expired lease, the former holder must still be refused, and the old
// replica's own completion and release must still work.
func TestUploadLeaseWithTimestampOnlyReplica(t *testing.T) {
	for _, action := range []string{"complete", "release"} {
		t.Run(action, func(t *testing.T) {
			api := newTestEnv(t).api
			start := time.Date(2026, time.October, 1, 12, 0, 0, 123456000, time.UTC)
			now := start
			api.RDB.Database = api.RDB.Database.Session(&gorm.Session{NowFunc: func() time.Time { return now }})
			ctx := tenantCtx("acme")
			a, err := api.CreateArtifact(ctx, validRequest("legacy-"+action, []byte("data")))
			require.NoError(t, err)
			former, err := api.ClaimUpload(ctx, a)
			require.NoError(t, err)

			// The old replica's claim, release and completion, as the v1.18 code wrote them.
			now = start.Add(UploadWindow(a.SizeBytes) + claimGrace + time.Minute)
			legacySince := now.UTC().Truncate(time.Microsecond)
			stale := legacySince.Add(-(UploadWindow(a.SizeBytes) + claimGrace))
			legacy := func() *gorm.DB { return api.RDB.DB(ctx).Model(identified(a)) }
			res := legacy().Where("id = ? AND state = ? AND (uploading_since IS NULL OR uploading_since < ?)",
				a.ID, StateUploading, stale).Update("uploading_since", legacySince)
			require.NoError(t, res.Error)
			require.EqualValues(t, 1, res.RowsAffected, "the old replica takes over the expired lease")

			ref := blob.Ref{Backend: "filesystem", Key: "inst/acme/artifacts/legacy"}
			released, err := api.ReleaseUpload(ctx, a, former)
			require.NoError(t, err)
			require.False(t, released, "the former holder must not release the old replica's lease")
			requireRefusal(t, api.CompleteUpload(ctx, a, former, ref), CodeArtifactUploadRaceLost)
			_, err = api.ClaimUpload(ctx, a)
			requireRefusal(t, err, CodeUploadInProgress)

			if action == "complete" {
				res = legacy().Where("id = ? AND state = ? AND uploading_since = ?", a.ID, StateUploading, legacySince).
					Updates(map[string]any{"state": StateAvailable, "blob_ref": ref.String(), "uploading_since": nil})
				require.NoError(t, res.Error)
				require.EqualValues(t, 1, res.RowsAffected, "the old replica completes its own claim")
				return
			}
			res = legacy().Where("id = ? AND uploading_since = ?", a.ID, legacySince).Update("uploading_since", nil)
			require.NoError(t, res.Error)
			require.EqualValues(t, 1, res.RowsAffected, "the old replica releases its own claim")
			// The old ID is still in the row. A new claim replaces it, and only the new holder owns it.
			fresh, err := api.ClaimUpload(ctx, a)
			require.NoError(t, err)
			require.NotEqual(t, former.id, fresh.id)
			requireRefusal(t, api.CompleteUpload(ctx, a, former, ref), CodeArtifactUploadRaceLost)
			require.NoError(t, api.CompleteUpload(ctx, a, fresh, ref))
		})
	}
}
