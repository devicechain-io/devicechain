// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// SQLite lacks the capture triggers. Seed the retained facts independently
// of the live alarm, including equal raise times and a foreign UUID collision.
func incidentRig(t *testing.T) (*Api, *gorm.DB, *Alarm, string) {
	t.Helper()
	api := newWithholdingTestApi(t)
	api.IncidentReplay = true
	api.suppressAlarmEventKickForTest = true
	ctx := tenantCtx("t1")
	raiseWithPosition(t, api, "hot", "heat", 10, new(bool))
	a := loadAlarm(t, api, ctx, "hot")
	db := api.RDB.DB(ctx)
	require.NoError(t, api.RDB.Database.WithContext(core.WithSystemContext(ctx)).AutoMigrate(&DeviceReplacement{}))
	require.NoError(t, db.Exec(`CREATE TABLE alarm_cycles (
		tenant_id TEXT, cycle_id TEXT, alarm_id INTEGER, alarm_token TEXT,
		originator_type TEXT, originator_id INTEGER, alarm_key TEXT, metric_key TEXT,
		severity TEXT, raised_at DATETIME, scope_anchors TEXT, position_derived BOOLEAN,
		PRIMARY KEY (tenant_id, cycle_id))`).Error)
	require.NoError(t, db.Exec(`CREATE TABLE alarm_cycle_milestones (
		tenant_id TEXT, cycle_id TEXT, kind TEXT, occurred_at DATETIME, acknowledged_by TEXT,
		PRIMARY KEY (tenant_id, cycle_id, kind))`).Error)
	id := uuid.NewString()
	require.NoError(t, db.Exec(`INSERT INTO alarm_cycles VALUES
		(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, FALSE)`,
		"t1", id, a.ID, a.Token, a.OriginatorType, dev, a.AlarmKey, a.MetricKey, "MINOR", tsec(10)).Error)
	return api, db, a, id
}

func TestIncidentCycleSeparatesReraises(t *testing.T) {
	api, db, a, first := incidentRig(t)
	second := uuid.NewString()
	require.NoError(t, db.Exec(`INSERT INTO alarm_cycles
		SELECT tenant_id, ?, alarm_id, alarm_token, originator_type, originator_id,
		alarm_key, metric_key, 'MAJOR', raised_at, scope_anchors, position_derived FROM alarm_cycles`, second).Error)
	require.NoError(t, db.Exec(`INSERT INTO alarm_cycle_milestones VALUES
		('t1', ?, 'ACK', ?, 'operator'), ('t1', ?, 'CLEAR', ?, NULL),
		('other', ?, 'ACK', ?, NULL), ('t1', ?, 'ACK', ?, NULL)`,
		first, tsec(11), first, tsec(12), second, tsec(15), second, tsec(13)).Error)
	ctx := caller(auth.AlarmRead)
	latest, err := api.ReadIncidentCycle(ctx, a.Token, second)
	require.NoError(t, err)
	require.Equal(t, second, latest.CycleID)
	require.Equal(t, "MAJOR", latest.Severity)
	require.Equal(t, tsec(13), *latest.AcknowledgedAt)
	require.Nil(t, latest.ClearedAt)

	old, err := api.ReadIncidentCycle(ctx, a.Token, first)
	require.NoError(t, err)
	require.Equal(t, first, old.CycleID)
	require.Equal(t, "MINOR", old.Severity)
	require.Equal(t, latest.RaisedAt, old.RaisedAt)
	require.Equal(t, tsec(11), *old.AcknowledgedAt)
	require.Equal(t, tsec(12), *old.ClearedAt)
}

func TestIncidentCycleMissingMilestones(t *testing.T) {
	api, db, a, id := incidentRig(t)
	// A legacy alarm can have timestamps on the mutable row alone.
	require.NoError(t, db.Model(a).Updates(map[string]any{
		"acknowledged_time": tsec(20), "cleared_time": tsec(21),
	}).Error)
	ctx := caller(auth.AlarmRead)
	got, err := api.ReadIncidentCycle(ctx, a.Token, id)
	require.NoError(t, err)
	require.Equal(t, tsec(10), got.RaisedAt)
	require.Nil(t, got.AcknowledgedAt)
	require.Nil(t, got.ClearedAt)

	require.NoError(t, db.Exec("INSERT INTO alarm_cycle_milestones VALUES ('t1', ?, 'CLEAR', ?, NULL)", id, tsec(12)).Error)
	got, err = api.ReadIncidentCycle(ctx, a.Token, id)
	require.NoError(t, err)
	require.Nil(t, got.AcknowledgedAt)
	require.Equal(t, tsec(12), *got.ClearedAt)
}

func TestIncidentCyclePosition(t *testing.T) {
	api, db, a, id := incidentRig(t)
	viewer := caller(auth.AlarmRead)
	locator := caller(auth.AlarmRead, auth.LocationRead)
	for _, flag := range []any{true, nil} {
		require.NoError(t, db.Exec("UPDATE alarm_cycles SET position_derived = ?", flag).Error)
		got, err := api.ReadIncidentCycle(viewer, a.Token, id)
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		require.Nil(t, got)
		got, err = api.ReadIncidentCycle(locator, a.Token, id)
		require.NoError(t, err)
		require.Equal(t, id, got.CycleID)

		require.NoError(t, db.Exec("UPDATE alarm_cycles SET position_derived = FALSE").Error)
		require.NoError(t, db.Model(a).Update("position_derived", flag).Error)
		got, err = api.ReadIncidentCycle(viewer, a.Token, id)
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		require.Nil(t, got)
		require.NoError(t, db.Model(a).Update("position_derived", false).Error)
	}
}

func TestIncidentCycleAuthority(t *testing.T) {
	api, _, a, id := incidentRig(t)
	reader := caller(auth.AlarmRead)
	for _, tc := range []struct {
		ctx context.Context
		err error
	}{
		{tenantCtx("t1"), auth.ErrUnauthenticated},
		{caller(auth.LocationRead), auth.ErrForbidden},
		{core.WithSystemContext(reader), core.ErrNoTenant},
		{core.WithTenant(reader, "other"), auth.ErrForbidden},
		{auth.WithClaims(reader, &auth.Claims{Tenant: "t1", TokenType: auth.TokenTypeService,
			Authorities: []string{string(auth.AlarmRead)}}), auth.ErrForbidden},
	} {
		got, err := api.ReadIncidentCycle(tc.ctx, a.Token, id)
		require.ErrorIs(t, err, tc.err)
		require.Nil(t, got)
	}
}

func TestIncidentCycleEvidenceRequiresDeviceRead(t *testing.T) {
	api, _, a, id := incidentRig(t)
	reader := caller(auth.AlarmRead)
	cycle, err := api.ReadIncidentCycle(reader, a.Token, id)
	require.NoError(t, err)
	require.Equal(t, id, cycle.CycleID)

	evidence, err := api.ReadIncidentCycleEvidence(reader, a.Token, id)
	require.ErrorIs(t, err, auth.ErrForbidden)
	require.Nil(t, evidence)
}

func TestIncidentCycleIdentity(t *testing.T) {
	api, db, a, id := incidentRig(t)
	reader := caller(auth.AlarmRead)
	checkMissing := func(token, cycleID string) {
		t.Helper()
		got, err := api.ReadIncidentCycle(reader, token, cycleID)
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		require.Nil(t, got)
	}
	checkMissing(a.Token, "")
	checkMissing(a.Token, uuid.NewString())
	checkMissing("unrelated", id)
	got, err := api.ReadIncidentCycle(reader, a.Token, id)
	require.NoError(t, err)
	require.Equal(t, "t1", got.TenantID)
	require.Equal(t, a.ID, got.AlarmID)
	require.Equal(t, a.Token, got.AlarmToken)

	both := caller(auth.AlarmRead, auth.DeviceRead)
	evidence, err := api.ReadIncidentCycleEvidence(both, a.Token, id)
	require.NoError(t, err)
	require.Equal(t, *got, evidence.IncidentCycle)
	require.Equal(t, dev, evidence.DeviceID)
	require.Zero(t, evidence.CurrentUnitGeneration)

	journal := DeviceReplacement{ID: 17, DeviceId: dev, RetiredCredentialTokens: []byte("[]")}
	require.NoError(t, db.Create(&journal).Error)
	require.NoError(t, db.Delete(&journal).Error)
	evidence, err = api.ReadIncidentCycleEvidence(both, a.Token, id)
	require.NoError(t, err)
	require.EqualValues(t, 17, evidence.CurrentUnitGeneration)

	// Simulate detached history alongside a new alarm bearing the old token.
	require.NoError(t, db.Exec("UPDATE alarm_cycles SET alarm_id = ?", a.ID+1).Error)
	checkMissing(a.Token, id)
}

// SQLite lacks text[] overlap. Check the generated scoped statement here and
// exercise its result across a transfer in TestIncidentCycleCustomerScopePG.
func TestIncidentCycleCustomerPredicates(t *testing.T) {
	api, _, a, id := incidentRig(t)
	ctx := caller(auth.AlarmRead)
	claims, _ := auth.ClaimsFromContext(ctx)
	claims.ScopeAnchors = []string{"customer:orchard"}
	api.RDB.Database = api.RDB.Database.Session(&gorm.Session{DryRun: true})
	var statement string
	require.NoError(t, api.RDB.Database.Callback().Query().After("gorm:query").Register("test:capture_incident", func(q *gorm.DB) {
		statement = q.Statement.SQL.String()
	}))
	_, err := api.ReadIncidentCycle(ctx, a.Token, id)
	require.NoError(t, err)
	require.Contains(t, statement, "`alarm_cycles`.`scope_anchors` && ARRAY[?]")
	require.Contains(t, statement, "`alarms`.`scope_anchors` && ARRAY[?]")
	require.Contains(t, statement, "dc_scope_edge")
	require.NotContains(t, statement, "device_replacements")
}
