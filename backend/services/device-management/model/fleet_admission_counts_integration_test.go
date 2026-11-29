// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestCreateAdmissionInstanceRetainedLinesCountsOtherTenantsOnPostgres(t *testing.T) {
	openTheEngine(t)
	// Instance quotas need an isolated database, independent of other integration fixtures' history.
	api := NewApi(driverPGManager(t))
	ctx := core.WithTenant(context.Background(), "acme")
	_, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "sensor"})
	require.NoError(t, err)
	_, err = api.CreateDevice(ctx, &DeviceCreateRequest{Token: "d1", DeviceTypeToken: "sensor"})
	require.NoError(t, err)
	const tenants = 10
	perTenant := ledger.InstanceRetainedLines / (tenants * ledger.MaxLinesPerOperation)
	require.Equal(t, ledger.InstanceRetainedLines, tenants*perTenant*ledger.MaxLinesPerOperation)
	createdAt := time.Now().Add(-2 * time.Hour)
	var firstID uint
	for tenant := 0; tenant < tenants; tenant++ {
		foreignCtx := core.WithTenant(ctx, fmt.Sprintf("t%d", tenant))
		rows := make([]FleetOperation, perTenant)
		for i := range rows {
			rows[i] = fleetAdmissionHeaderForTest(fmt.Sprintf("retained%d", i), FleetDispatchAborted, createdAt)
			rows[i].TargetCount = ledger.MaxLinesPerOperation
			rows[i].PlanDigest = "sha256:retained"
		}
		// Retained admission reads headers: no line rows are needed to fill this budget.
		require.NoError(t, api.RDB.DB(foreignCtx).CreateInBatches(&rows, 100).Error)
		if tenant == 0 {
			firstID = rows[0].ID
		}
	}
	var own, lines int64
	require.NoError(t, api.RDB.DB(ctx).Model(&FleetOperation{}).Count(&own).Error)
	require.Zero(t, own)
	require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).Model(&FleetOperationLine{}).Count(&lines).Error)
	require.Zero(t, lines)
	_, err = api.CreateFleetOperation(ctx, setReq("next", "d1"), "alice")
	var fe *FleetOperationError
	require.True(t, errors.As(err, &fe), "%v", err)
	require.Equal(t, FleetCodeQuotaExceeded, fe.Code)
	require.Equal(t, "instance.retainedLines", fe.Quota)
	require.Equal(t, "the instance-wide limit retainedLines is reached; retry later", fe.Message)
	require.NotRegexp(t, `[0-9]`, fe.Message)

	// Free exactly one retained line in another tenant and the same create is admitted.
	foreignCtx := core.WithTenant(ctx, "t0")
	require.NoError(t, api.RDB.DB(foreignCtx).Model(&FleetOperation{ID: firstID}).Update("target_count", ledger.MaxLinesPerOperation-1).Error)
	op, err := api.CreateFleetOperation(ctx, setReq("next", "d1"), "alice")
	require.NoError(t, err)
	require.Equal(t, FleetDispatchReady, op.Dispatch)
}

// Admission's retained-lines budget is read from the operation headers, and its evidence-open
// budget along the partial index of exactly the lines it counts: neither reads the settled history.
func TestFleetAdmissionCountsDoNotReadTheRetainedLedgerOnPostgres(t *testing.T) {
	api := NewApi(driverPGManager(t))
	f := newCostFixture(t, api)
	// The tenant's AMBIGUOUS backlog (6 x 1480 open lines), one RUNNING change (740 open, 1260
	// planned), and settled history across noise tenants, many times larger than either.
	f.addOperations(t, f.active, "history", 6, 1)
	f.addOperations(t, f.active, "running", 1, 1)
	for i := 0; i < 12; i++ {
		f.addOperations(t, f.prefix+"noise"+string(rune('a'+i)), "noise", 2, 1)
	}
	// Every fixture change went through create step two.
	require.NoError(t, f.db.Exec(`UPDATE "device-management".fleet_operations SET plan_digest = 'sha256:p' WHERE tenant_id LIKE ?`, f.prefix+"%").Error)
	vacuumLedger(t, f)
	var retainedAll, open, planned int64
	require.NoError(t, f.db.Raw(`SELECT count(*) FROM "device-management".fleet_operation_lines`).Scan(&retainedAll).Error)
	require.NoError(t, f.db.Raw(`SELECT count(*) FROM "device-management".fleet_operation_lines WHERE posting = 'POSTED' AND (settlement IS NULL OR settlement = 'AMBIGUOUS') AND code <> 'TARGET_ERASED'`).Scan(&open).Error)
	require.NoError(t, f.db.Raw(`SELECT count(*) FROM "device-management".fleet_operation_lines WHERE posting = 'PLANNED'`).Scan(&planned).Error)
	require.Greater(t, retainedAll, 3*(open+planned), "the fixture's settled history dominates the ledger")

	tenant := core.WithTenant(context.Background(), f.active)
	// The answers first: exactly the counts of the lines.
	for _, c := range []context.Context{tenant, core.WithSystemContext(tenant)} {
		got, err := fleetRetainedLines(api.RDB.DB(c))
		require.NoError(t, err)
		require.Equal(t, retainedLinesOracleForTest(t, api.RDB.DB(c)), got)
	}

	// Create admission, tenant and instance scopes, on one transaction as create runs it.
	admit, statements := linesRead(t, api, func(a *Api) error {
		return a.RDB.DB(tenant).Transaction(func(tx *gorm.DB) error { return a.fleetAdmit(tenant, tx, 1) })
	})
	t.Logf("create admission: %d line rows read over %d statements; ledger %d lines, %d planned", admit, len(statements), retainedAll, planned)
	// The two planned-line counts (tenant, instance) are all it reads of the lines table.
	require.LessOrEqual(t, admit, 2*planned+64, "admission reads the planned lines, never the retained ledger")

	// Start/resume admission's evidence-open count, tenant and instance.
	var running FleetOperation
	require.NoError(t, api.RDB.DB(tenant).Where("dispatch = 'RUNNING'").First(&running).Error)
	var tenantOpen int64
	require.NoError(t, f.db.Raw(`SELECT count(*) FROM "device-management".fleet_operation_lines WHERE tenant_id = ? AND posting = 'POSTED' AND (settlement IS NULL OR settlement = 'AMBIGUOUS') AND code <> 'TARGET_ERASED'`, f.active).Scan(&tenantOpen).Error)
	read, _ := linesRead(t, api, func(a *Api) error {
		for _, c := range []context.Context{tenant, core.WithSystemContext(tenant)} {
			if _, err := fleetEvidenceOpenCount(a.RDB.DB(c), &running); err != nil {
				return err
			}
		}
		return nil
	})
	t.Logf("evidence-open counts: %d line rows read; %d open (%d the tenant's), %d planned, ledger %d", read, open, tenantOpen, planned, retainedAll)
	// Each count reads its own lines: the open lines (twice: tenant, instance) and, at most, the
	// candidate's own lines for its plans.
	require.LessOrEqual(t, read, tenantOpen+open+2*costLinesPerOp, "the evidence-open counts read the open lines, not the ledger")
}
