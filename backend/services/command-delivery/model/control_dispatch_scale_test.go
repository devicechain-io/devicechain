// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func scaleJournal(t *testing.T, api *Api) {
	t.Helper()
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
}

func scaleCommands(t *testing.T, api *Api, tenant string, n int, status CommandStatus) []Command {
	t.Helper()
	cmds := make([]Command, n)
	for i := range cmds {
		cmds[i] = Command{DeviceToken: fmt.Sprintf("lamp-%d", i), Name: "dim", Status: status.String(),
			ControlKind: sql.NullString{String: string(control.KindDirect), Valid: true}}
		cmds[i].Token = fmt.Sprintf("%s-%d", tenant, i)
	}
	db := api.RDB.DB(core.WithTenant(context.Background(), tenant))
	require.NoError(t, db.CreateInBatches(withOriginClass(cmds), 100).Error)
	return cmds
}

func TestEnforcingFloorsFitOneTick(t *testing.T) {
	// Measure how many pages the worker visits with instantaneous reads.
	// Real CPU contention must not spend the priority or general scan deadlines.
	synctest.Test(t, checkEnforcingFloorsFitOneTick)
}

func checkEnforcingFloorsFitOneTick(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	db := api.RDB.DB(core.WithSystemContext(ctx))
	now := time.Now().UTC()
	old := now.Add(-time.Minute)
	require.NoError(t, db.Exec("UPDATE command_control_floors SET coverage_epoch = 0, observed_at = ?, synced_at = ?", old, old).Error)
	for i := range 200 {
		scaleCommands(t, api, fmt.Sprintf("A-shadow-%03d", i), 1, CommandSent)
	}
	for i := range 130 {
		require.NoError(t, db.Exec("INSERT INTO control_admission_policies (tenant_id, effective, revision, activation_epoch) VALUES (?, 'ENFORCE', 3, 17)",
			fmt.Sprintf("B-active-%03d", i)).Error)
	}
	scaleJournal(t, api)
	now = time.Now().UTC()
	api.ControlEvidence = heldClockReader{clock: &now}
	// The lane's freshness cutoff reads the same held clock as the floors it
	// writes, so a slow run (the race detector) cannot age them between ticks.
	api.dispatchNow = func() time.Time { return now }
	var writes atomic.Int32
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:floor_batch", func(tx *gorm.DB) {
		// Count the lane's batched upserts, not the general scan's single rows.
		if tx.Statement.Table == "command_control_floors" && tx.Statement.ReflectValue.Kind() == reflect.Slice {
			writes.Add(1)
		}
	}))
	var cursor controlFloorScan
	populated, complete, ok := api.syncControlFloors(context.Background(), 0, &cursor)
	// Every ENFORCE tenant is current after one tick, although 200 SHADOW
	// tenants sort ahead of them in the general scan.
	var floors []commandControlFloor
	require.NoError(t, db.Where("tenant_id LIKE 'B-active-%'").Find(&floors).Error)
	require.Equal(t, 130, len(floors))
	require.True(t, populated && ok)
	require.False(t, complete, "the general scan still pages through the SHADOW tenants")
	for _, floor := range floors {
		require.True(t, readinessFloorCurrent(floor, now), floor.TenantId)
		require.False(t, readinessFloorCurrent(floor, now.Add(2*time.Second)), "the SHADOW scan must not extend enforcing freshness")
	}
	// The general scan still refreshes SHADOW tenants with the rest of the
	// tick: readiness needs their floors current before they can activate.
	var shadow int64
	require.NoError(t, db.Model(&commandControlFloor{}).Where("tenant_id LIKE 'A-shadow-%' AND synced_at IS NOT NULL").Count(&shadow).Error)
	require.EqualValues(t, dispatchFloorPage, shadow)
	api.syncControlFloors(context.Background(), 0, &cursor)
	require.Equal(t, int32(3), writes.Load(), "one write per page, no repeat for a late replica")
}

func TestShadowBacklogCannotSpendEnforcingVerdictTick(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	require.NoError(t, api.RDB.DB(core.WithTenant(context.Background(), "shadow")).Create(&controljournal.Policy{
		TenantId: "shadow", Effective: control.ModeShadow, Requested: control.ModeShadow, Revision: 1,
	}).Error)
	scaleCommands(t, api, "shadow", 5000, CommandParked)
	cmd := scaleCommands(t, api, "acme", 1, CommandQueued)[0]
	db := api.RDB.DB(ctx)
	var floor commandControlFloor
	require.NoError(t, db.Take(&floor).Error)
	shadow := floor
	shadow.TenantId = "shadow"
	require.NoError(t, api.RDB.DB(core.WithTenant(context.Background(), "shadow")).Create(&shadow).Error)
	scaleJournal(t, api)
	api.dispatchBudget = time.Minute // The fake clock below models the budget; a loaded machine must not end the pass early.
	// Model one page consuming the half-tick budget, without sleeping.
	now := time.Now()
	api.dispatchNow = func() time.Time {
		now = now.Add(dispatchFloorInterval / 4)
		return now
	}
	reader := api.ControlEvidence
	var asked []string
	api.ControlEvidence = readerFunc(func(ctx context.Context, devices []string) (ControlEvidenceAnswer, error) {
		tenant, _ := core.TenantFromContext(ctx)
		asked = append(asked, tenant)
		return reader.ReadControlEvidence(ctx, devices, "dim", dispatchControlEffect(cmd))
	})
	var cursor dispatchScan
	api.syncDispatchEvidence(context.Background(), 0, &cursor)
	require.Equal(t, []string{"acme", "shadow"}, asked, "the general scan still gets its turn")
	var verdict commandControlVerdict
	require.NoError(t, db.Where("command_id = ?", cmd.ID).Take(&verdict).Error)
	require.True(t, currentReadinessVerdict(verdict, &cmd, floor, time.Now()))
}

func TestVerdictPriorityWithinTenantTurns(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	db := api.RDB.DB(core.WithSystemContext(ctx))
	require.NoError(t, db.Exec("INSERT INTO control_admission_policies (tenant_id, effective, revision, activation_epoch) VALUES ('peer', 'ENFORCE', 3, 17)").Error)
	var floor commandControlFloor
	require.NoError(t, db.Take(&floor).Error)
	floor.TenantId = "peer"
	require.NoError(t, api.RDB.DB(core.WithTenant(context.Background(), "peer")).Create(&floor).Error)
	big := scaleCommands(t, api, "acme", dispatchFloorPage+1, CommandHeld)
	peer := scaleCommands(t, api, "peer", 1, CommandSent)[0]
	now := time.Now().UTC()
	epoch, rev := int64(17), int64(3)
	for i, cmd := range big {
		require.NoError(t, api.RDB.DB(ctx).Create(&commandControlVerdict{
			TenantId: "acme", CommandId: cmd.ID, Token: cmd.Token, ActivationEpoch: &epoch, PolicyRevision: &rev,
			Status: cmd.Status, Generation: 7, CoverageEpoch: 4,
			RefreshAfter: now.Add(-time.Duration(i) * time.Second),
		}).Error)
	}
	// The peer has a later expiry than any member of the campaign.
	require.NoError(t, api.RDB.DB(core.WithTenant(context.Background(), "peer")).Create(&commandControlVerdict{
		TenantId: "peer", CommandId: peer.ID, Token: peer.Token, ActivationEpoch: &epoch, PolicyRevision: &rev,
		Status: peer.Status, Generation: 7, CoverageEpoch: 4, RefreshAfter: now.Add(time.Second),
	}).Error)
	scaleJournal(t, api)
	page, err := api.ControlJournal.EnforcingDispatchLocators(context.Background(), 0, "", 3, []string{CommandHeld.String(), CommandSent.String()}, verdictKeep(now))
	require.NoError(t, err)
	require.Equal(t, []controljournal.DispatchCommandLocator{
		{TenantId: "acme", ID: big[len(big)-1].ID},
		{TenantId: "peer", ID: peer.ID},
		{TenantId: "acme", ID: big[len(big)-2].ID},
	}, page)
}

// Readiness requires current verdicts for a SHADOW tenant before it can be
// activated, so an enforcing build must keep refreshing them. Only the order
// changes: ENFORCE tenants first, then the ID scan with what is left.
func TestEnforcingBuildStillRefreshesShadowVerdicts(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	db := api.RDB.DB(ctx)
	var floor commandControlFloor
	require.NoError(t, db.Take(&floor).Error)
	shadowFloor := floor
	shadowFloor.TenantId = "shadow"
	shadowCtx := core.WithTenant(context.Background(), "shadow")
	require.NoError(t, api.RDB.DB(shadowCtx).Create(&shadowFloor).Error)
	enforced := scaleCommands(t, api, "acme", 1, CommandQueued)[0]
	shadow := scaleCommands(t, api, "shadow", 1, CommandQueued)[0]
	scaleJournal(t, api)
	reader := api.ControlEvidence
	var asked []string
	api.ControlEvidence = readerFunc(func(ctx context.Context, devices []string) (ControlEvidenceAnswer, error) {
		tenant, _ := core.TenantFromContext(ctx)
		asked = append(asked, tenant)
		return reader.ReadControlEvidence(ctx, devices, "dim", dispatchControlEffect(enforced))
	})
	var cursor dispatchScan
	api.syncDispatchEvidence(context.Background(), 0, &cursor)
	require.NotEmpty(t, asked)
	require.Equal(t, "acme", asked[0], "the ENFORCE tenant goes first")
	require.Contains(t, asked, "shadow")
	var verdict commandControlVerdict
	require.NoError(t, api.RDB.DB(shadowCtx).Where("command_id = ?", shadow.ID).Take(&verdict).Error)
}

// A full tick of slow priority reads must leave the general lane time to run.
func TestEnforcingFloorPassHasOneBudget(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	db := api.RDB.DB(core.WithSystemContext(ctx))
	for i := range 130 {
		require.NoError(t, db.Exec("INSERT INTO control_admission_policies (tenant_id, effective, revision, activation_epoch) VALUES (?, 'ENFORCE', 3, 17)",
			fmt.Sprintf("B-active-%03d", i)).Error)
	}
	scaleCommands(t, api, "A-shadow", 1, CommandQueued)
	scaleJournal(t, api)
	var mu sync.Mutex
	var lastDeadline time.Time
	api.ControlEvidence = floorScaleReader{api.ControlEvidence, func(ctx context.Context) (control.ClaimFloor, error) {
		tenant, _ := core.TenantFromContext(ctx)
		if tenant == "A-shadow" {
			return control.ClaimFloor{Tenant: tenant, Presence: control.FloorAbsent, ObservedAt: time.Now()}, nil
		}
		deadline, _ := ctx.Deadline()
		mu.Lock()
		if deadline.After(lastDeadline) {
			lastDeadline = deadline
		}
		mu.Unlock()
		<-ctx.Done()
		return control.ClaimFloor{}, ctx.Err()
	}}
	var scan controlFloorScan
	budgetEnd := time.Now().Add(dispatchFloorInterval / 2)
	api.syncControlFloors(t.Context(), 0, &scan)
	// Blocked reads on every page share the pass deadline, at half the tick.
	require.False(t, lastDeadline.IsZero())
	require.False(t, lastDeadline.After(budgetEnd), "a priority read was allowed past the pass budget")
	var floor commandControlFloor
	require.NoError(t, db.Where("tenant_id = ?", "A-shadow").Take(&floor).Error)
	require.True(t, readinessFloorCurrent(floor, time.Now()))
	require.NotEmpty(t, scan.enforcing, "the next priority pass must begin behind the blocked tenants")
}

type floorScaleReader struct {
	ControlEvidenceReader
	read func(context.Context) (control.ClaimFloor, error)
}

func (r floorScaleReader) ReadControlFloor(ctx context.Context) (control.ClaimFloor, error) {
	return r.read(ctx)
}

// A pass resumes behind the last turn and wraps, a page at a time.
func TestEnforcingFloorsResumeAcrossPages(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	scaleJournal(t, api)
	db := api.RDB.DB(core.WithSystemContext(ctx))
	now := time.Now().UTC()
	api.dispatchNow = func() time.Time { return now }
	api.ControlEvidence = heldClockReader{clock: &now}
	// Acme has a recent sync but an old observation; a fresh floor from
	// a former placement cannot hide it.
	for i := range dispatchFloorPage {
		tenant := fmt.Sprintf("A-%02d", i)
		require.NoError(t, db.Exec("INSERT INTO control_admission_policies (tenant_id, effective, revision, activation_epoch) VALUES (?, 'ENFORCE', 3, 17)", tenant).Error)
	}
	require.NoError(t, db.Exec("UPDATE command_control_floors SET coverage_epoch = 0, observed_at = ?, synced_at = ?", now.Add(-time.Minute), now).Error)
	require.NoError(t, api.RDB.DB(ctx).Create(&commandControlFloor{TenantId: "acme", PlacementEpoch: 1,
		Presence: control.FloorPresent, Generation: 7, ObservedAt: now, SyncedAt: &now}).Error)
	var pages [][]string
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:ranked_floors", func(tx *gorm.DB) {
		if rows, ok := tx.Statement.ReflectValue.Interface().([]commandControlFloor); ok {
			var page []string
			for _, row := range rows {
				page = append(page, row.TenantId)
			}
			pages = append(pages, page)
		}
	}))
	scan := controlFloorScan{enforcing: "A-62"}
	require.NoError(t, api.syncEnforcingFloors(t.Context(), 0, &scan))
	require.Len(t, pages, 2)
	require.Equal(t, []string{"A-63", "acme", "A-00"}, pages[0][:3])
	require.Equal(t, []string{"A-62"}, pages[1])
	require.Equal(t, "A-62", scan.enforcing)
}

func TestEnforcingVerdictTurnIsBoundedAndNotRepeated(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	scaleJournal(t, api)
	cmd := scaleCommands(t, api, "acme", 1, CommandParked)[0]
	var deadlines []time.Time
	api.ControlEvidence = readerFunc(func(ctx context.Context, devices []string) (ControlEvidenceAnswer, error) {
		deadline, _ := ctx.Deadline()
		deadlines = append(deadlines, deadline)
		<-ctx.Done()
		return ControlEvidenceAnswer{}, ctx.Err()
	})
	var cursor dispatchScan
	halfTick := time.Now().Add(dispatchFloorInterval / 2)
	api.syncDispatchEvidence(t.Context(), 0, &cursor)
	require.Len(t, deadlines, 1, "the general scan cannot retry a stalled priority read")
	require.False(t, deadlines[0].IsZero())
	require.True(t, deadlines[0].Before(halfTick))
	_, won, err := api.MarkSent(ctx, cmd.ID)
	require.ErrorIs(t, err, errControlDeferred)
	require.False(t, won, "an expired turn must leave no usable verdict")
}

func TestVerdictClaimRequiresRoutedTenant(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	run := func([]uint) { t.Fatal("unrouted work reached the verdict reader") }
	for _, invalid := range []context.Context{t.Context(), core.WithSystemContext(ctx)} {
		require.ErrorIs(t, api.withVerdictClaims(invalid, 0, []uint{1}, run), controljournal.ErrStoreUnavailable)
	}
	require.ErrorIs(t, api.withVerdictClaims(ctx, 1, []uint{1}, run), controljournal.ErrStoreUnavailable)
}

func TestVerdictClaimsKeepOnlyOwnedIDsInExpiryOrder(t *testing.T) {
	db, mock := commandUsageDB(t)
	api := NewApi(&rdb.RdbManager{Database: db})
	mock.ExpectBegin()
	mock.ExpectExec("SET LOCAL idle_in_transaction_session_timeout").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("SELECT key FROM json_array_elements_text.*WHERE pg_try_advisory_xact_lock").
		WithArgs(`["3","2","1"]`, "dispatch-verdict/").
		WillReturnRows(sqlmock.NewRows([]string{"key"}).AddRow("1").AddRow("3"))
	mock.ExpectCommit()
	var owned []uint
	require.NoError(t, api.withVerdictClaims(tenantCtx(), 0, []uint{3, 2, 1}, func(ids []uint) {
		owned = ids
	}))
	require.Equal(t, []uint{3, 1}, owned)
	require.NoError(t, mock.ExpectationsWereMet())
}
