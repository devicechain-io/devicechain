// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestOTAReceiptReplacementOnPostgres(t *testing.T) {
	for _, finished := range []bool{false, true} {
		name := "closed-unknown"
		if finished {
			name = "finished"
		}
		t.Run(name, func(t *testing.T) {
			e := newPGRollouts(t, 1)
			api := e.replica()
			ctx, cancel := context.WithTimeout(e.ctx(), 30*time.Second)
			defer cancel()
			const token, id, successor = "dev-0", 11, 7
			e.devices.incarnations = map[string]uint64{e.tenant + "/" + token: id}
			devices := &rolloutUnitLookup{syncDevices: e.devices}
			api.Devices, api.PhysicalUnits = devices, true
			a := otaRequest(t, ctx, api, token, "fw-2")
			a.DeviceIncarnation = id
			a.UnitGeneration = sql.NullInt64{Valid: true}
			accepted, err := api.AssignWithOTAReceipt(ctx, a)
			require.NoError(t, err)
			old, err := api.AssignmentByToken(ctx, accepted.AssignmentToken)
			require.NoError(t, err)
			require.NotNil(t, old)
			report := func(generation uint, rep ota.Report, want ota.Verdict) {
				t.Helper()
				got, err := api.ApplyReport(WithReportUnit(ctx, generation), token, rep)
				require.NoError(t, err)
				require.Equal(t, want, got)
			}
			for i, stage := range []ota.ReportStage{ota.StageReceived, ota.StageDownloading, ota.StageDownloaded, ota.StageVerified, ota.StageInstalling} {
				report(0, progress(old, uint64(i+1), stage, "boot-a"), ota.VerdictApplied)
			}
			if finished {
				report(0, running(old, 6, "reboot-a"), ota.VerdictApplied)
			} else {
				state, err := api.tickOne(ctx, old.Attempt.ID, time.Now().Add(24*time.Hour))
				require.NoError(t, err)
				require.Equal(t, ota.StateUnknown, state)
			}
			read := func(req OTAAssignmentRequest, refs OTAAssignmentDecision) *ota.FleetAttemptStatus {
				t.Helper()
				status, err := api.ReadOTAAttemptStatus(ctx, req, refs.AssignmentToken, refs.AttemptToken)
				require.NoError(t, err)
				return status
			}
			before := read(a, accepted)
			binding := unitswap.Binding{Tenant: e.tenant, Incarnation: rdb.TenantIncarnation{Known: true}, DeviceID: id, Next: successor, Operation: "8b13afd7-547a-43fc-a814-fc4b6e66596c"}
			owner := unitswap.Owner{Store: api.RDB, CloseWork: func(tx *gorm.DB, key unitswap.Binding) error {
				_, err := api.CloseUnit(tx, key.DeviceID, key.Expected)
				return err
			}}
			_, err = owner.Close(ctx, binding)
			require.NoError(t, err)
			unposted := a
			unposted.LineID++
			_, err = api.AssignWithOTAReceipt(ctx, unposted)
			require.ErrorIs(t, err, unitswap.ErrBlocked)
			_, err = owner.Release(ctx, binding, successor)
			require.NoError(t, err)
			devices.generation.Store(successor)

			recovered, err := api.ReadOTAReceipt(ctx, a)
			require.NoError(t, err)
			require.Equal(t, &accepted, recovered)
			replayed, err := api.AssignWithOTAReceipt(ctx, a)
			require.NoError(t, err)
			require.Equal(t, accepted, replayed)
			refused, err := api.AssignWithOTAReceipt(ctx, unposted)
			require.NoError(t, err)
			require.Equal(t, CodeDeviceReplaced, refused.RefusalCode)
			require.Empty(t, refused.AssignmentToken)
			rejected, err := api.ReadOTAReceipt(ctx, unposted)
			require.NoError(t, err)
			require.Equal(t, &refused, rejected)
			future := unposted
			future.LineID += 2
			future.UnitGeneration.Int64 = successor + 1
			_, err = api.AssignWithOTAReceipt(ctx, future)
			require.ErrorIs(t, err, unitswap.ErrUnavailable)

			b := a
			b.LineID += 2
			b.UnitGeneration.Int64 = successor
			next, err := api.AssignWithOTAReceipt(ctx, b)
			require.NoError(t, err)
			current, err := api.AssignmentByToken(ctx, next.AssignmentToken)
			require.NoError(t, err)
			require.NotNil(t, current)
			report(successor, running(old, 6, "reboot-b"), VerdictUnknownAssignment)
			report(0, progress(current, 1, ota.StageReceived, "boot-a"), VerdictStaleIncarnation)
			require.Equal(t, ota.StateQueued, read(b, next).State)
			report(successor, progress(current, 1, ota.StageReceived, "boot-b"), ota.VerdictApplied)
			require.Nil(t, read(a, next))
			require.Nil(t, read(b, accepted))
			substituted := b
			substituted.UnitGeneration = a.UnitGeneration
			require.Nil(t, read(substituted, next))
			after := read(a, accepted)
			if finished {
				require.Equal(t, ota.StateUpdated, after.State)
				require.Equal(t, before, after)
			} else {
				require.Equal(t, ota.StateUnknown, after.State)
				require.Equal(t, CodeDeviceReplaced, after.FailureCode)
				require.Equal(t, before.Version+1, after.Version)
			}
			// A receipt with mismatched references still cannot expose B as A's evidence.
			require.NoError(t, a.OTAReceiptKey.query(api.RDB.DB(ctx)).Updates(map[string]any{
				"assignment_token": next.AssignmentToken, "attempt_token": next.AttemptToken,
			}).Error)
			require.Nil(t, read(a, next))
		})
	}
}

// Run with DC_IT_PGHOST=127.0.0.1 and DC_IT_PGPORT pointing to PostgreSQL 16 or 17.
func TestOTAReceiptSerializesConcurrentFirstDeliveryOnPostgres(t *testing.T) {
	e := newPGRollouts(t, 1)
	a, b := e.replica(), e.replica()
	ctx, cancel := context.WithTimeout(e.ctx(), 30*time.Second)
	defer cancel()
	req := otaRequest(t, ctx, a, "dev-0", "fw-2")

	replies, errs := concurrentOTAAssignments(ctx, req, a, b)
	require.NotEmpty(t, replies[0].AssignmentToken)
	require.NotEmpty(t, replies[0].AttemptToken)
	for i, reply := range replies {
		require.NoError(t, errs[i])
		require.Equal(t, replies[0], reply)
	}
	var assignments []UpdateAssignment
	require.NoError(t, a.RDB.DB(ctx).Find(&assignments).Error)
	require.Len(t, assignments, 1)
	require.Equal(t, replies[0].AssignmentToken, assignments[0].Token)
	require.Equal(t, []string{"update.assignment"}, e.desired.kinds(t, req.DeviceToken))
}

func TestOTAReceiptReplaysLostReplyAfterTerminalAttemptOnPostgres(t *testing.T) {
	e := newPGRollouts(t, 1)
	a, b := e.replica(), e.replica()
	ctx, cancel := context.WithTimeout(e.ctx(), 30*time.Second)
	defer cancel()
	req := otaRequest(t, ctx, a, "dev-0", "fw-2")
	judgeLostOTAReply(t, ctx, req, a, b)
}

func TestOTAReceiptRejectsPreviousTenantAfterPurgeOnPostgres(t *testing.T) {
	e := newPGRollouts(t, 1)
	ctx, cancel := context.WithTimeout(e.ctx(), 30*time.Second)
	defer cancel()
	receiver := e.replica()
	old := otaRequest(t, ctx, receiver, "dev-0", "fw-2")
	sys := core.WithSystemContext(ctx)
	db := e.mgr.Database
	plan, err := tenantpurge.Classify(sys, db)
	require.NoError(t, err)
	epoch := time.Now().UTC().Truncate(time.Microsecond)
	_, err = tenantpurge.PlantFence(sys, db, plan, e.tenant, epoch, epoch, nil)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(sys, db, plan, e.tenant, epoch, nil)
	require.NoError(t, err)
	require.NoError(t, tenantpurge.LiftFence(sys, db, plan, e.tenant, epoch, nil))

	receiver = e.replica()
	_, err = receiver.AssignWithOTAReceipt(ctx, old)
	require.ErrorIs(t, err, rdb.ErrTenantPurged)
	residue, err := tenantpurge.Residue(sys, db, plan, e.tenant, epoch)
	require.NoError(t, err)
	require.Zero(t, residue.Rows)
	e.availableArtifact(t, "fw-2", "1.0.0", []byte("replacement firmware"))
	fresh := otaRequest(t, ctx, receiver, "dev-0", "fw-2")
	fresh.TenantEpoch = epoch
	judgeLostOTAReply(t, ctx, fresh, receiver, e.replica())
	_, err = receiver.ReadOTAReceipt(ctx, old)
	require.ErrorIs(t, err, rdb.ErrTenantPurged)
}
