// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type shadowRequest struct {
	tenant  string
	point   string
	effect  ControlEffect
	devices []string
}

type shadowTrace struct {
	commands []Command
	floors   []commandControlFloor
	verdicts []commandControlVerdict
	receipts []controljournal.Row
	requests []shadowRequest
}

type shadowReader struct {
	ControlEvidenceReader
	trace *shadowTrace
	now   time.Time
	claim func()
}

func (r shadowReader) ReadControlFloor(ctx context.Context) (control.ClaimFloor, error) {
	tenant, _ := core.TenantFromContext(ctx)
	r.trace.requests = append(r.trace.requests, shadowRequest{tenant: tenant})
	return control.ClaimFloor{Tenant: tenant, Presence: control.FloorPresent, Generation: 7, CoverageEpoch: 4, ObservedAt: r.now}, nil
}

func (r shadowReader) ReadDispatchEvidence(ctx context.Context, devices []string, point string, effect ControlEffect) (ControlEvidenceAnswer, error) {
	tenant, _ := core.TenantFromContext(ctx)
	r.trace.requests = append(r.trace.requests, shadowRequest{tenant, point, effect, devices})
	r.claim()
	decisions := make(map[string]control.Decision)
	for _, device := range devices {
		v := commandControlVerdict{Generation: 7, CoverageEpoch: 4, ReadAt: r.now, RefreshAfter: r.now.Add(2 * time.Second),
			Decision: control.Decision{Result: control.OutcomeAdmitted, Reason: control.ReasonNone}}
		stampReadinessDecision(&v)
		decisions[device] = v.Decision
	}
	return ControlEvidenceAnswer{Decisions: decisions}, nil
}

// A v1.18 writer wins QUEUED -> SENT while the reader is away. Its nonce
// must survive, the stale result must lose the CAS, and the next pass must
// refresh exactly that command. This pins the SHADOW behaviour only: with a SHADOW
// policy, an enforcing build leaves the same rows and asks the same questions as the
// shipped worker. Its priority passes find no tenant here. Other tests run them.
func TestShadowSchedulerMatchesV118Overlap(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	run := func(priority bool) shadowTrace {
		api, ctx := commandActivationFixture(t)
		if !priority {
			api.commandBoundary = nil
			require.False(t, api.checksControl())
		}
		db := api.RDB.DB(ctx)
		require.NoError(t, db.Where("tenant_id = ?", "acme").Delete(&commandIdentity{}).Error)
		require.NoError(t, db.Where("tenant_id = ?", "acme").Delete(&commandRelease{}).Error)
		require.NoError(t, db.Exec("UPDATE control_admission_policies SET requested='SHADOW', effective='SHADOW', activation_epoch=NULL").Error)
		require.NoError(t, db.Where("tenant_id = ?", "acme").Delete(&commandControlFloor{}).Error)
		var commands []Command
		for i, status := range []CommandStatus{CommandQueued, CommandHeld, CommandParked, CommandSent, CommandCancelled} {
			cmd := Command{DeviceToken: fmt.Sprintf("lamp-%d", i), Name: "dim", Status: status.String(),
				ControlKind: sql.NullString{String: string(control.KindDirect), Valid: true}}
			cmd.Token = fmt.Sprintf("command-%d", i)
			if status == CommandParked || status == CommandCancelled {
				cmd.ControlKind = sql.NullString{} // Missing legacy enqueue receipts.
			}
			commands = append(commands, cmd)
		}
		require.NoError(t, db.Session(&gorm.Session{NowFunc: func() time.Time { return now }}).Create(withOriginClass(commands)).Error)
		scaleJournal(t, api)
		api.dispatchNow = func() time.Time { return now }
		var trace shadowTrace
		old := NewApi(api.RDB)
		api.ControlEvidence = shadowReader{api.ControlEvidence, &trace, now, func() {
			if len(trace.requests) == 2 {
				res := old.RDB.DB(ctx).Model(&Command{}).Where("id = ? AND status = ?", commands[0].ID, CommandQueued.String()).
					UpdateColumns(map[string]any{"status": CommandSent.String(), "dispatch_nonce": "v118"})
				require.NoError(t, res.Error)
				require.EqualValues(t, 1, res.RowsAffected)
			}
		}}
		var scan controlFloorScan
		populated, complete, ok := api.syncControlFloors(t.Context(), 0, &scan)
		require.True(t, populated && complete && ok)
		var cursor dispatchScan
		api.syncDispatchEvidence(t.Context(), 0, &cursor)
		var count int64
		require.NoError(t, db.Model(&commandControlVerdict{}).Where("command_id = ?", commands[0].ID).Count(&count).Error)
		require.Zero(t, count)
		api.syncDispatchEvidence(t.Context(), 0, &cursor)
		require.NoError(t, api.ControlJournal.Close(t.Context()))
		require.NoError(t, db.Order("id").Find(&trace.commands).Error)
		require.NoError(t, db.Find(&trace.floors).Error)
		require.NoError(t, db.Order("command_id").Find(&trace.verdicts).Error)
		require.NoError(t, db.Order("attempt").Find(&trace.receipts).Error)
		for i := range trace.receipts {
			trace.receipts[i].InsertedAt = nil // Assigned by the store at flush time.
		}
		require.Len(t, trace.commands, 5)
		require.Len(t, trace.floors, 1)
		require.Len(t, trace.verdicts, 4)
		require.Equal(t, sql.NullString{String: "v118", Valid: true}, trace.verdicts[0].DispatchNonce)
		require.Len(t, trace.receipts, 2)
		require.Equal(t, []string{"command-2", "command-4"}, []string{trace.receipts[0].EffectID, trace.receipts[1].EffectID})
		key := dispatchEpoch("acme", api.RDB.EvidencePlacementOf(ctx), rdb.TenantIncarnation{Known: true})
		ready, err := readinessVerdicts(db, key, trace.floors[0], now)
		require.NoError(t, err)
		require.True(t, ready)
		require.NoError(t, db.Where("command_id = ?", commands[2].ID).Delete(&commandControlVerdict{}).Error)
		ready, err = readinessVerdicts(db, key, trace.floors[0], now)
		require.NoError(t, err)
		require.False(t, ready, "PARKED still gates readiness")
		return trace
	}
	shipped := run(false)
	effect := ControlEffect{Class: control.ClassManual, Kind: control.KindDirect}
	require.Equal(t, []shadowRequest{
		{tenant: "acme"},
		{"acme", "dim", effect, []string{"lamp-0", "lamp-1", "lamp-2", "lamp-3"}},
		{"acme", "dim", effect, []string{"lamp-0"}},
	}, shipped.requests)
	require.Equal(t, shipped, run(true))
}
