// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rdb"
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
	forPlanPageCosts(t, checkFleetAdmissionCountsWork)
}

func checkFleetAdmissionCountsWork(t *testing.T, pageCost string) {
	api := NewApi(driverPGManager(t))
	f := newCostFixture(t, api)
	// The tenant's AMBIGUOUS backlog (6 x 1480 open lines), one RUNNING change (740 open, 1260
	// planned), and settled history across noise tenants, many times larger than either.
	f.addOperations(t, f.active, "history", 6, 1)
	f.addOperations(t, f.active, "running", 1, 1)
	tenant := core.WithTenant(context.Background(), f.active)
	var running FleetOperation
	require.NoError(t, api.RDB.DB(tenant).Where("dispatch = 'RUNNING'").First(&running).Error)
	var small, controlSmall [6]planWork
	for i, noise := range []int{6, 24} {
		f.addOperations(t, f.active, "noise", noise, 1)
		f.addOperations(t, f.prefix+"noise", "noise", noise, 1)
		// Every fixture change went through create step two.
		require.NoError(t, f.db.Exec(`UPDATE "device-management".fleet_operations
 SET plan_digest = 'sha256:p', created_at = now() - interval '2 days'
 WHERE tenant_id LIKE ? AND plan_digest IS DISTINCT FROM 'sha256:p'`, f.prefix+"%").Error)
		// The visibility map lets the count use covering partial indexes without heap visits.
		vacuumLedger(t, f)
		session, capture := capturing(api.RDB.Database)
		probe := NewApi(&rdb.RdbManager{Database: session})
		for _, c := range []context.Context{tenant, core.WithSystemContext(tenant)} {
			got, err := fleetRetainedLines(probe.RDB.DB(c))
			require.NoError(t, err)
			require.Equal(t, retainedLinesOracleForTest(t, api.RDB.DB(c)), got)
		}
		require.Len(t, capture.statements, 2)
		for _, query := range capture.statements {
			require.NotContains(t, query, "fleet_operation_lines", "the retained total comes from headers")
		}
		capture.statements = nil
		require.NoError(t, probe.RDB.DB(tenant).Transaction(func(tx *gorm.DB) error {
			return probe.fleetAdmit(tenant, tx, 1, nil)
		}))
		const wantOpenAndPlanned = int64(6*costPostedPerOp + costLinesPerOp)
		for _, c := range []context.Context{tenant, core.WithSystemContext(tenant)} {
			got, err := fleetEvidenceOpenCount(probe.RDB.DB(c), &running)
			require.NoError(t, err)
			require.Equal(t, wantOpenAndPlanned, got)
		}
		var counts []string
		for _, statement := range capture.statements {
			if strings.HasPrefix(statement, "SELECT") && strings.Contains(statement, "fleet_operation_lines") {
				counts = append(counts, statement)
			}
		}
		require.Len(t, counts, len(small), "two planned counts and two pairs of open/candidate counts")
		for j, query := range counts {
			work := measureWorkAtPageCost(t, f.db, pageCost, query, "fleet_operation_lines")
			if i == 0 {
				small[j] = work
			} else {
				require.Empty(t, work.growth(small[j], 64, 96), query)
			}
			// The same predicate with posting hidden behind an expression
			// cannot use a partial index on posting.
			control := strings.Replace(query, "posting = ", "(posting::text || '') = ", 1)
			require.NotEqual(t, query, control)
			bad := measureWorkAtPageCost(t, f.db, pageCost, control, "fleet_operation_lines")
			if i == 0 {
				controlSmall[j] = bad
			} else if !strings.Contains(query, "operation_id") {
				// Candidate counts already seek by operation. The query's
				// other counts must cross the additional settled operations.
				require.NotEmpty(t, bad.growth(controlSmall[j], 64, 96), query)
			}
		}
	}
}
