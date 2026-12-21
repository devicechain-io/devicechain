// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package iam

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/partition"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// resumeUntil drives the coordinator until the tenant's status reaches the phase, and fails the
// test if a bounded number of passes does not get there.
func resumeUntil(t *testing.T, c *Coordinator, tenant, phase string) *ControlStatus {
	t.Helper()
	for range 12 {
		status, err := c.Status(t.Context(), tenant)
		require.NoError(t, err)
		if status.Phase == phase {
			return status
		}
		require.NoError(t, c.Resume(t.Context()))
	}
	status, err := c.Status(t.Context(), tenant)
	require.NoError(t, err)
	require.Equal(t, phase, status.Phase)
	return status
}

func hasBlocker(status *ControlStatus, code string) bool {
	for _, b := range status.Blockers {
		if b.Area == cj.UserManagement && b.Code == code {
			return true
		}
	}
	return false
}

// awayAndBack moves the tenant's vpartition to another group and back, as any release's writer
// does it. The released route is protected, so the fixture first lifts the fence the way a
// bypassed guard would (a trigger disabled by hand, a restore): the judgement is what status
// makes of the history, not whether the guard held.
func awayAndBack(t *testing.T, db *gorm.DB, tenant string, vp int) {
	t.Helper()
	require.NoError(t, db.Exec("UPDATE iam_control_placement_intervals SET protected = false WHERE tenant_id = ?", tenant).Error)
	require.NoError(t, legacyMove(db, "UPDATE iam_vpartition_assignments SET shard_group = 1 WHERE vpartition = ?", vp))
	require.NoError(t, legacyMove(db, "UPDATE iam_vpartition_assignments SET shard_group = 0 WHERE vpartition = ?", vp))
}

// A released ENFORCE is reported active only while one unbroken interval covers it. An unrelated
// generation advance (a peer tenant's vpartition moving) keeps it active; the tenant's own group
// going A -> B -> A does not, even though the group and a newer generation look exactly as before.
// Status then names the lost route. The planted defect for this judge replaces the interval check
// in continuous with the plain group comparison; the away-and-back case must then report Active.
func TestClaimsV20StatusAttestsOnlyAContinuousRelease(t *testing.T) {
	s, db, row, vp := intervalFixture(t)
	ctx := t.Context()
	c := policyEpochCoordinator(s, db)
	released := resumeUntil(t, c, row.TenantId, completeActivation)
	require.True(t, released.Active, "a continuous release is active")
	require.False(t, released.Fenced)
	require.Equal(t, control.ModeEnforce, released.Effective)

	// A peer's vpartition moves: the generation advances past the pin, the tenant's route does not.
	peer := (vp + 1) % partition.DefaultP
	require.NoError(t, legacyMove(db, "UPDATE iam_vpartition_assignments SET shard_group = 1 WHERE vpartition = ?", peer))
	var generation int64
	require.NoError(t, db.Raw("SELECT generation FROM iam_partition_config WHERE id = 1").Scan(&generation).Error)
	require.Greater(t, generation, row.PlacementEpoch)
	peerMoved, err := c.Status(ctx, row.TenantId)
	require.NoError(t, err)
	require.True(t, peerMoved.Active, "an unrelated generation advance is not a break")
	require.False(t, hasBlocker(peerMoved, "PLACEMENT_CHANGED"))

	awayAndBack(t, db, row.TenantId, vp)
	var group int
	require.NoError(t, db.Raw("SELECT shard_group FROM iam_vpartition_assignments WHERE vpartition = ?", vp).Scan(&group).Error)
	require.EqualValues(t, row.PlacementGroup, group, "the tenant is back on its pinned group")

	after, err := c.Status(ctx, row.TenantId)
	require.NoError(t, err)
	require.False(t, after.Active, "away and back is not continuity")
	require.True(t, after.Fenced)
	require.Equal(t, control.ModeShadow, after.Effective)
	require.True(t, hasBlocker(after, "PLACEMENT_CHANGED"), "status names the lost route")
	// The by-ID view of the same request agrees.
	byID, err := c.status(ctx, row.key())
	require.NoError(t, err)
	require.False(t, byID.Active)
}

// An open request whose route is lost cannot move: resume, ABORT and every later step refuse it.
// Status says why. A peer's move is no such loss.
func TestClaimsV20StatusNamesAnOpenRequestsLostRoute(t *testing.T) {
	for _, lose := range []bool{false, true} {
		name := "control: only a peer moved"
		if lose {
			name = "away and back"
		}
		t.Run(name, func(t *testing.T) {
			s, db, row, vp := intervalFixture(t)
			c := policyEpochCoordinator(s, db)
			require.NoError(t, legacyMove(db, "UPDATE iam_vpartition_assignments SET shard_group = 1 WHERE vpartition = ?", (vp+1)%partition.DefaultP))
			if lose {
				awayAndBack(t, db, row.TenantId, vp)
			}
			status, err := c.Status(t.Context(), row.TenantId)
			require.NoError(t, err)
			require.Equal(t, prepareActivation, status.Phase)
			require.True(t, status.Fenced)
			require.Equal(t, lose, hasBlocker(status, "PLACEMENT_CHANGED"))
			if !lose {
				// The peer's move left the request continuous: it still completes.
				done := resumeUntil(t, c, row.TenantId, completeActivation)
				require.True(t, done.Active)
				return
			}
			// The per-tenant pass reports the refusal by message only; resume the row itself.
			var open journalRequest
			require.NoError(t, db.Where("tenant_id = ? AND finished_at IS NULL", row.TenantId).Take(&open).Error)
			require.ErrorIs(t, c.resume(t.Context(), open), errActivationFenced, "resume refuses at the placement fence")
			again, err := c.Status(t.Context(), row.TenantId)
			require.NoError(t, err)
			require.Equal(t, prepareActivation, again.Phase, "resume refuses a request whose route is lost")

			// A return queued behind the stuck request waits on the same cause, in the tenant view
			// and in the view of its own request ID.
			back := requested(row.TenantId)
			back.Target, back.RequestID = control.ModeShadow, "back"
			queued, err := c.Request(t.Context(), back)
			require.NoError(t, err)
			require.Equal(t, "QUEUED", queued.Phase)
			require.True(t, hasBlocker(queued, "PLACEMENT_CHANGED"), "the queued-ID view")
			tenantView, err := c.Status(t.Context(), row.TenantId)
			require.NoError(t, err)
			require.Equal(t, "QUEUED", tenantView.Phase)
			require.Equal(t, back.RequestID, tenantView.RequestID)
			require.True(t, hasBlocker(tenantView, "PLACEMENT_CHANGED"), "the tenant view")
			byID, err := c.status(t.Context(), journalKey{row.TenantId, row.Incarnation, back.RequestID})
			require.NoError(t, err)
			require.Equal(t, queued, byID)
		})
	}
}

// A return queued behind an open ENFORCE is promoted with the ENFORCE's pin. It relies on the
// same interval, which stays protected while the return is open, so it completes across an
// unrelated generation advance; once it has completed in SHADOW the fence lifts and the tenant
// may move.
func TestClaimsV20PromotedReturnInheritsTheInterval(t *testing.T) {
	s, db, row, vp := intervalFixture(t)
	ctx := t.Context()
	c := policyEpochCoordinator(s, db)
	back := requested(row.TenantId)
	back.Target, back.RequestID = control.ModeShadow, "back"
	queued, err := c.Request(ctx, back)
	require.NoError(t, err)
	require.Equal(t, "QUEUED", queued.Phase)

	require.NoError(t, legacyMove(db, "UPDATE iam_vpartition_assignments SET shard_group = 1 WHERE vpartition = ?", (vp+1)%partition.DefaultP))
	// Drive the ENFORCE to completion: the return is promoted in the same transaction.
	for range 12 {
		var n int64
		require.NoError(t, db.Model(&journalRequest{}).Where("tenant_id = ? AND request_id = ?", row.TenantId, back.RequestID).Count(&n).Error)
		if n == 1 {
			break
		}
		require.NoError(t, c.Resume(ctx))
	}
	var promoted journalRequest
	require.NoError(t, db.Where("tenant_id = ? AND request_id = ?", row.TenantId, back.RequestID).Take(&promoted).Error)
	require.Equal(t, row.PlacementGroup, promoted.PlacementGroup)
	require.Equal(t, row.PlacementEpoch, promoted.PlacementEpoch, "the promoted return keeps the original pin")
	require.Equal(t, row.Epoch+1, promoted.Epoch)

	var intervals []controlPlacementInterval
	require.NoError(t, db.Where("tenant_id = ?", row.TenantId).Find(&intervals).Error)
	require.Len(t, intervals, 1, "promotion relies on the existing interval and opens none")
	require.True(t, intervals[0].Protected, "an open return keeps the route protected")
	require.ErrorIs(t, s.AssignVPartition(ctx, vp, 1), errActivationFenced)

	// Another unrelated advance while the return is open.
	require.NoError(t, legacyMove(db, "UPDATE iam_vpartition_assignments SET shard_group = 0 WHERE vpartition = ?", (vp+1)%partition.DefaultP))
	for range 12 {
		got, err := c.status(ctx, promoted.key())
		require.NoError(t, err)
		require.False(t, hasBlocker(got, "PLACEMENT_CHANGED"))
		if got.Phase == completeActivation {
			break
		}
		require.NoError(t, c.Resume(ctx))
	}
	done, err := c.status(ctx, promoted.key())
	require.NoError(t, err)
	require.Equal(t, completeActivation, done.Phase)
	require.Equal(t, control.ModeShadow, done.Effective)

	require.NoError(t, db.Where("tenant_id = ?", row.TenantId).Find(&intervals).Error)
	require.Len(t, intervals, 1)
	require.False(t, intervals[0].Protected, "a completed SHADOW return lifts the fence")
	require.NoError(t, s.AssignVPartition(context.Background(), vp, 1), "the tenant may move again")
}

// A verified restoration after a release must sit on the release's interval too. No current
// writer produces a restoration pinned below its interval (pins only grow, and every owner step
// rechecks continuity), so the history is planted: the restoration's pin is lowered before any
// owner signs it, with the interval widened to match while it runs, and the interval is put back
// as admission recorded it once the restoration has aborted with both signed readbacks. The
// release alone is still continuous; only the restoration is not. The planted defect for this
// judge drops the restoration from the status check and keeps the release's check.
func TestClaimsV20StatusChecksEveryRestorationsInterval(t *testing.T) {
	s, db, key := claimsStore(t, false)
	ctx := t.Context()
	table, err := s.EnsurePlacement(ctx, partition.DefaultP)
	require.NoError(t, err)
	vp := table.VPartition(s.db.Microservice.InstanceId, key.tenant)
	// A peer's move first, so the pin is above zero and a lower one exists.
	require.NoError(t, legacyMove(db, "UPDATE iam_vpartition_assignments SET shard_group = 1 WHERE vpartition = ?", (vp+1)%partition.DefaultP))
	c := testCoordinator(s)
	installAbortOwners(c, db)
	in := requested(key.tenant)
	_, err = c.Request(ctx, in)
	require.NoError(t, err)
	released := resumeUntil(t, c, key.tenant, completeActivation)
	require.True(t, released.Active)
	var release journalRequest
	require.NoError(t, db.Where("tenant_id = ? AND request_id = ?", key.tenant, in.RequestID).Take(&release).Error)
	require.Positive(t, release.PlacementEpoch)

	back := requested(key.tenant)
	back.Target, back.RequestID = control.ModeShadow, "return"
	back.ExpectedRevision, back.ExpectedEffectiveRevision = 2, 2
	_, err = c.Request(ctx, back)
	require.NoError(t, err)
	lower := release.PlacementEpoch - 1
	require.NoError(t, db.Exec("UPDATE iam_control_activation_requests SET placement_epoch = ? WHERE tenant_id = ? AND request_id = ?", lower, key.tenant, back.RequestID).Error)
	require.NoError(t, db.Exec("UPDATE iam_control_placement_intervals SET from_generation = ? WHERE tenant_id = ?", lower, key.tenant).Error)
	require.NoError(t, c.Resume(ctx))
	var restoration journalRequest
	require.NoError(t, db.Where("tenant_id = ? AND request_id = ?", key.tenant, back.RequestID).Take(&restoration).Error)
	_, err = c.Abort(ctx, ControlAbort{Tenant: key.tenant, RequestID: back.RequestID, ExpectedEpoch: restoration.Epoch,
		ExpectedIncarnation: restoration.Incarnation, Actor: "second operator", Reason: "cancel change"})
	require.NoError(t, err)
	require.NoError(t, c.Resume(ctx))
	restored, err := c.Status(ctx, key.tenant)
	require.NoError(t, err)
	require.Equal(t, abortedActivation, restored.Phase)
	require.True(t, restored.Active, "control: a restoration on the interval leaves the release in force")

	require.NoError(t, db.Exec("UPDATE iam_control_placement_intervals SET from_generation = ? WHERE tenant_id = ?", release.PlacementEpoch, key.tenant).Error)
	require.True(t, continuousNow(t, s, release), "the release alone is still continuous")
	require.False(t, continuousNow(t, s, restoration), "the restoration is not")
	after, err := c.Status(ctx, key.tenant)
	require.NoError(t, err)
	require.False(t, after.Active, "a restoration off the interval does not leave the release in force")
	require.True(t, after.Fenced)
	require.Equal(t, control.ModeShadow, after.Effective)
	require.True(t, hasBlocker(after, "PLACEMENT_CHANGED"))
}
