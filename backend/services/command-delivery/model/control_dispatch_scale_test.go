// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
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
	var cursor string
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
	var cursor uint
	api.syncDispatchEvidence(context.Background(), 0, &cursor)
	require.Equal(t, []string{"acme"}, asked)
	var verdict commandControlVerdict
	require.NoError(t, db.Where("command_id = ?", cmd.ID).Take(&verdict).Error)
	require.True(t, currentReadinessVerdict(verdict, &cmd, floor, time.Now()))
}

func TestVerdictPriorityWithinTenantTurns(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	db := api.RDB.DB(core.WithSystemContext(ctx))
	require.NoError(t, db.Exec("INSERT INTO control_admission_policies (tenant_id, effective, revision, activation_epoch) VALUES ('peer', 'ENFORCE', 3, 17)").Error)
	big := scaleCommands(t, api, "acme", dispatchFloorPage+1, CommandHeld)
	peer := scaleCommands(t, api, "peer", 1, CommandSent)[0]
	now := time.Now().UTC()
	epoch, rev := int64(17), int64(3)
	for i, cmd := range big {
		require.NoError(t, api.RDB.DB(ctx).Create(&commandControlVerdict{
			TenantId: "acme", CommandId: cmd.ID, Token: cmd.Token, ActivationEpoch: &epoch, PolicyRevision: &rev,
			RefreshAfter: now.Add(-time.Duration(i) * time.Second),
		}).Error)
	}
	// The peer has a later expiry than any member of the campaign.
	require.NoError(t, api.RDB.DB(core.WithTenant(context.Background(), "peer")).Create(&commandControlVerdict{
		TenantId: "peer", CommandId: peer.ID, Token: peer.Token, ActivationEpoch: &epoch, PolicyRevision: &rev, RefreshAfter: now.Add(time.Second),
	}).Error)
	scaleJournal(t, api)
	page, err := api.ControlJournal.EnforcingDispatchLocators(context.Background(), 0, 3, []string{CommandHeld.String(), CommandSent.String()})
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
	var cursor uint
	api.syncDispatchEvidence(context.Background(), 0, &cursor)
	require.NotEmpty(t, asked)
	require.Equal(t, "acme", asked[0], "the ENFORCE tenant goes first")
	require.Contains(t, asked, "shadow")
	var verdict commandControlVerdict
	require.NoError(t, api.RDB.DB(shadowCtx).Where("command_id = ?", shadow.ID).Take(&verdict).Error)
}
