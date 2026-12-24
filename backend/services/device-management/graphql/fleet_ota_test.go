// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestBulkChangeOTAVisibility(t *testing.T) {
	writer := person(auth.DeviceWrite, auth.FleetOperate, auth.ArtifactWrite, auth.ArtifactRead, auth.DeviceRead, auth.AuditRead)
	writer.Tenant = "acme"
	ctx, api := fleetWireCtx(t, writer)
	request := map[string]any{"token": "install", "name": "OTA", "kind": "ota.assign", "deviceTokens": []any{"d1"},
		"otaAssign": map[string]any{"artifactToken": "fw", "maxInFlight": 1}}
	vars := map[string]any{"request": request}
	calls := 0
	api.OTAEligibility = func(context.Context, string) (model.FleetOTAArtifact, []string, error) {
		calls++
		return model.FleetOTAArtifact{ArtifactID: "9", ArtifactToken: "fw", Component: "firmware", Digest: "sha256:" + strings.Repeat("b", 64), MinimumTrust: "SIGNED", SignerToken: "signer"}, []string{"prof"}, nil
	}
	require.False(t, ledger.Executable("ota.assign"))
	for _, query := range []string{fleetWirePlan, fleetWireCreate} {
		_, errs := execFleet(t, ctx, query, vars)
		require.Len(t, errs, 1)
		require.Equal(t, model.FleetCodeKindNotExecutable, strings.SplitN(errs[0], "|", 2)[0])
	}
	require.Zero(t, calls)

	withEngine(t)
	weak := person(auth.DeviceWrite, auth.FleetOperate, auth.DeviceRead, auth.AuditRead)
	weak.Tenant = "acme"
	noArtifact := auth.WithClaims(ctx, weak)
	for _, query := range []string{fleetWirePlan, fleetWireCreate} {
		_, errs := execFleet(t, noArtifact, query, vars)
		require.Len(t, errs, 1)
		require.Equal(t, "FORBIDDEN", strings.SplitN(errs[0], "|", 2)[0])
	}
	require.Zero(t, calls)
	request["devicesSetEnabled"] = map[string]any{"enabled": true}
	_, errs := execFleet(t, ctx, fleetWirePlan, vars)
	require.Len(t, errs, 1)
	require.Equal(t, model.FleetCodeInvalidRequest, strings.SplitN(errs[0], "|", 2)[0])
	delete(request, "devicesSetEnabled")
	const planContract = `query($request:BulkChangeCreateRequest!){planBulkChange(request:$request){otaContract}}`
	t.Run("write without read", func(t *testing.T) {
		writeOnly := person(auth.DeviceWrite, auth.FleetOperate, auth.ArtifactWrite)
		writeOnly.Tenant = "acme"
		data, errs := execFleet(t, auth.WithClaims(ctx, writeOnly), planContract, vars)
		require.Empty(t, errs)
		require.JSONEq(t, `{"planBulkChange":{"otaContract":null}}`, string(data))
	})
	data, errs := execFleet(t, ctx, planContract, vars)
	require.Empty(t, errs)
	require.Contains(t, string(data), "minimumTrust")
	db := api.RDB.DB(ctx)
	require.NoError(t, db.AutoMigrate(&rdb.AuditEvent{}))
	require.NoError(t, db.Exec("ALTER TABLE audit_events ADD COLUMN read_authority text").Error)
	require.NoError(t, rdb.RegisterAuditJournal(db))
	_, errs = execFleet(t, ctx, fleetWireCreate, fleetWireRequest("before", "d1"))
	require.Empty(t, errs)
	beforeCreate := calls
	_, errs = execFleet(t, ctx, fleetWireCreate, vars)
	require.Empty(t, errs)
	require.Equal(t, beforeCreate+1, calls)
	_, errs = execFleet(t, ctx, fleetWireCreate, fleetWireRequest("after", "d1"))
	require.Empty(t, errs)
	t.Run("single", func(t *testing.T) {
		result, err := api.FleetOperationByToken(noArtifact, "install")
		require.ErrorIs(t, err, auth.ErrForbidden)
		require.Nil(t, result)
	})
	for name, query := range map[string]string{
		"single wire": `{bulkChange(token:"install"){contract}}`,
		"lines":       `{bulkChangeLines(token:"install",criteria:{pageNumber:1,pageSize:5}){results{ordinal}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, errs := execFleet(t, noArtifact, query, nil)
			require.Len(t, errs, 1)
			require.Equal(t, "FORBIDDEN", strings.SplitN(errs[0], "|", 2)[0])
			_, errs = execFleet(t, ctx, query, nil)
			require.Empty(t, errs)
		})
	}
	t.Run("list", func(t *testing.T) {
		const list = `query($page:Int!){bulkChanges(criteria:{pageNumber:$page,pageSize:1}){results{token}}}`
		for i, token := range []string{"after", "before"} {
			data, errs := execFleet(t, noArtifact, list, map[string]any{"page": i + 1})
			require.Empty(t, errs)
			require.JSONEq(t, `{"bulkChanges":{"results":[{"token":"`+token+`"}]}}`, string(data))
		}
		data, errs := execFleet(t, ctx, list, map[string]any{"page": 2})
		require.Empty(t, errs)
		require.JSONEq(t, `{"bulkChanges":{"results":[{"token":"install"}]}}`, string(data))
	})
	t.Run("total", func(t *testing.T) {
		const total = `{bulkChanges(criteria:{pageNumber:2,pageSize:1}){pagination{pageStart pageEnd totalRecords}}}`
		data, errs := execFleet(t, noArtifact, total, nil)
		require.Empty(t, errs)
		require.JSONEq(t, `{"bulkChanges":{"pagination":{"pageStart":2,"pageEnd":2,"totalRecords":2}}}`, string(data))
		data, errs = execFleet(t, ctx, total, nil)
		require.Empty(t, errs)
		require.JSONEq(t, `{"bulkChanges":{"pagination":{"pageStart":2,"pageEnd":2,"totalRecords":3}}}`, string(data))
	})
	stopper := auth.WithClaims(ctx, person(auth.DeviceWrite))
	data, errs = execFleet(t, stopper, `mutation{abortBulkChange(token:"install"){contract}}`, nil)
	require.Equal(t, []string{"FORBIDDEN|the operation succeeded but reading its result requires artifact:read"}, errs)
	require.NotContains(t, string(data), "minimumTrust")
	op, err := api.FleetOperationByToken(ctx, "install")
	require.NoError(t, err)
	require.Equal(t, model.FleetDispatchAborted, op.Dispatch)
	t.Run("audit", func(t *testing.T) {
		// Retained audit rows still need the grant when the source rows are gone.
		require.NoError(t, db.Exec("DELETE FROM fleet_operation_contracts WHERE operation_id = ?", op.ID).Error)
		require.NoError(t, db.Exec("DELETE FROM fleet_operations WHERE id = ?", op.ID).Error)
		const audit = `query($page:Int!,$table:String){auditEvents(criteria:{pageNumber:$page,pageSize:3,tableName:$table}){
			results{tableName entityPk operation} pagination{pageStart pageEnd totalRecords}}}`
		for i, ordinaryToken := range []string{"after", "before"} {
			ordinary, err := api.FleetOperationByToken(ctx, ordinaryToken)
			require.NoError(t, err)
			data, errs := execFleet(t, noArtifact, audit, map[string]any{"page": i + 1})
			require.Empty(t, errs)
			require.Contains(t, string(data), fmt.Sprintf(`"entityPk":"%d"`, ordinary.ID))
			require.Contains(t, string(data), fmt.Sprintf(`"pageStart":%d,"pageEnd":%d,"totalRecords":6`, 3*i+1, 3*i+3))
		}
		for table, totals := range map[string][2]string{"fleet_operations": {"4", "7"}, "fleet_operation_contracts": {"2", "3"}} {
			data, errs := execFleet(t, ctx, audit, map[string]any{"page": 1, "table": table})
			require.Empty(t, errs)
			require.Contains(t, string(data), `"totalRecords":`+totals[1])
			data, errs = execFleet(t, noArtifact, audit, map[string]any{"page": 1, "table": table})
			require.Empty(t, errs)
			require.Contains(t, string(data), `"totalRecords":`+totals[0])
		}
	})
}

func TestBulkChangeOTAStopWhileAdmissionClosed(t *testing.T) {
	ctx, api := fleetWireCtx(t, person(auth.DeviceWrite))
	require.False(t, ledger.Executable(model.FleetKindOTAAssign))
	op := &model.FleetOperation{Token: "install", Kind: model.FleetKindOTAAssign, TargetKind: "DEVICE_LIST", DriverProtocol: 4, Dispatch: model.FleetDispatchRunning}
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Create(op).Error)
	require.NoError(t, db.Create(&model.FleetOperationRuntime{OperationId: int64(op.ID)}).Error)
	_, errs := execFleet(t, ctx, `mutation{pauseBulkChange(token:"install"){contract}}`, nil)
	require.Equal(t, []string{"FORBIDDEN|the operation succeeded but reading its result requires artifact:read"}, errs)
	require.NoError(t, db.First(op, op.ID).Error)
	require.Equal(t, model.FleetDispatchPaused, op.Dispatch)
	_, errs = execFleet(t, ctx, `mutation{abortBulkChange(token:"install"){dispatch}}`, nil)
	require.Equal(t, []string{"FORBIDDEN|the operation succeeded but reading its result requires artifact:read"}, errs)
	require.NoError(t, db.First(op, op.ID).Error)
	require.Equal(t, model.FleetDispatchAborted, op.Dispatch)
}

func TestBulkChangeOTAResults(t *testing.T) {
	writer := person(auth.DeviceWrite, auth.FleetOperate, auth.ArtifactWrite, auth.ArtifactRead, auth.DeviceRead)
	writer.Tenant = "acme"
	ctx, api := fleetWireCtx(t, writer)
	withEngine(t)
	profile := &model.DeviceProfile{}
	profile.Token = "prof"
	require.NoError(t, api.RDB.DB(ctx).Create(profile).Error)
	require.NoError(t, api.RDB.DB(ctx).Model(&model.DeviceType{}).Where("token = ?", "sensor").Update("profile_id", profile.ID).Error)
	api.OTAEligibility = func(context.Context, string) (model.FleetOTAArtifact, []string, error) {
		return model.FleetOTAArtifact{ArtifactID: "9", ArtifactToken: "fw", Component: "firmware",
			Digest: "sha256:" + strings.Repeat("b", 64), MinimumTrust: "SIGNED", SignerToken: "signer"}, []string{"prof"}, nil
	}
	data, errs := execFleet(t, ctx, fleetWireCreate, map[string]any{"request": map[string]any{
		"token": "install", "name": "OTA", "kind": "ota.assign", "deviceTokens": []any{"d1", "d2"},
		"otaAssign": map[string]any{"artifactToken": "fw", "maxInFlight": 1, "canaryFirst": true},
	}})
	require.Empty(t, errs)
	require.Contains(t, string(data), `\"canaryFirst\":true`)
	op, err := api.FleetOperationByToken(ctx, "install")
	require.NoError(t, err)
	db := api.RDB.DB(ctx).Model(&model.FleetOperationLine{}).Where("operation_id = ?", op.ID).Session(&gorm.Session{})
	require.NoError(t, db.Where("ordinal = 1").Updates(map[string]any{"posting": "DISPATCHING"}).Error)
	require.NoError(t, db.Where("ordinal = 2").Updates(map[string]any{
		"posting": "POSTED", "settlement": "SUPERSEDED", "code": "CANCELLED", "detail": "operator cancelled",
		"ota_assignment_token": "assign-2", "ota_attempt_token": "attempt-2", "evidence_revision": 7,
	}).Error)
	data, errs = execFleet(t, ctx, `{bulkChange(token:"install"){progress{planned dispatching posted}}}`, nil)
	require.Empty(t, errs)
	require.JSONEq(t, `{"bulkChange":{"progress":{"planned":0,"dispatching":1,"posted":1}}}`, string(data))
	const lines = `{bulkChangeLines(token:"install",criteria:{pageNumber:1,pageSize:5}){results{
		posting settlement code detail otaAssignmentToken otaAttemptToken evidenceRevision
	}}}`
	data, errs = execFleet(t, ctx, lines, nil)
	require.Empty(t, errs)
	require.JSONEq(t, `{"bulkChangeLines":{"results":[
		{"posting":"DISPATCHING","settlement":null,"code":null,"detail":null,"otaAssignmentToken":null,"otaAttemptToken":null,"evidenceRevision":null},
		{"posting":"POSTED","settlement":"SUPERSEDED","code":"CANCELLED","detail":"operator cancelled","otaAssignmentToken":"assign-2","otaAttemptToken":"attempt-2","evidenceRevision":7}
	]}}`, string(data))
	require.NoError(t, db.Where("ordinal = 2").Update("redacted_at", time.Now()).Error)
	data, errs = execFleet(t, ctx, lines, nil)
	require.Empty(t, errs)
	require.NotContains(t, string(data), "assign-2")
	require.NotContains(t, string(data), "attempt-2")
}
