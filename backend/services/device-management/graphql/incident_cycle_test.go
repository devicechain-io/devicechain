// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

const incidentID = "00000000-0000-4000-8000-000000000001"
const incidentQuery = `{ incidentCycle(alarmToken:"hot", cycleId:"` + incidentID + `") {
	alarmToken cycleId raisedAt acknowledgedAt clearedAt
} }`

func TestIncidentReplayDefaultOffBeforeRead(t *testing.T) {
	f := newScopeFixture(t)
	f.api.RDB = nil // Any attempted read would fail before answering.
	out := serve(t, f.caller(auth.AlarmRead), incidentQuery, nil)
	require.Equal(t, "FEATURE_SWITCHED_OFF", codeOf(out))
	require.Equal(t, "FORBIDDEN", codeOf(serve(t, f.caller(auth.DeviceRead), incidentQuery, nil)))
}

func TestIncidentCycleRequiresAPerson(t *testing.T) {
	f := newScopeFixture(t)
	f.api.IncidentReplay = true
	service := serviceCaller(f, "example", auth.AlarmRead)
	agent := f.withClaims(&auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: scopeTenant,
		ClientId: "agent", Authorities: []string{string(auth.AlarmRead)}})
	require.Equal(t, "FORBIDDEN", codeOf(serve(t, service, incidentQuery, nil)))
	require.Equal(t, "FORBIDDEN", codeOf(serve(t, agent, incidentQuery, nil)))
}

func TestIncidentCycleWithheldMatchesMissing(t *testing.T) {
	f := newScopeFixture(t)
	f.api.IncidentReplay = true
	require.NoError(t, model.RegisterPositionWithholding(f.db))
	ctx := f.caller(auth.AlarmRead)
	db := f.api.RDB.DB(f.operator())
	devices, err := f.api.DevicesByToken(f.operator(), []string{"acme-pump"})
	require.NoError(t, err)
	require.Len(t, devices, 1)
	a := model.Alarm{TokenReference: rdb.TokenReference{Token: "hot"}, OriginatorType: "device",
		OriginatorId: devices[0].ID, AlarmKey: "heat", PositionDerived: new(bool)}
	require.NoError(t, db.Create(&a).Error)

	// SQLite has no capture triggers. Seed a raise independent of the live alarm.
	require.NoError(t, db.Exec(`CREATE TABLE alarm_cycles (
		tenant_id TEXT, cycle_id TEXT, alarm_id INTEGER, alarm_token TEXT,
		originator_type TEXT, originator_id INTEGER, alarm_key TEXT, metric_key TEXT,
		severity TEXT, raised_at DATETIME, scope_anchors TEXT, position_derived BOOLEAN)`).Error)
	require.NoError(t, db.Exec(`CREATE TABLE alarm_cycle_milestones (
		tenant_id TEXT, cycle_id TEXT, kind TEXT, occurred_at DATETIME)`).Error)
	post := viewHTTP(t)
	missing := post(ctx, incidentQuery)
	require.Contains(t, missing, "NOT_FOUND")
	at := time.Date(2026, 2, 1, 8, 0, 0, 123000000, time.FixedZone("east", 3600))
	require.NoError(t, db.Exec(`INSERT INTO alarm_cycles VALUES
		(?, ?, ?, ?, 'device', ?, 'heat', 'temp', 'MINOR', ?, NULL, FALSE)`,
		scopeTenant, incidentID, a.ID, a.Token, a.OriginatorId, at).Error)
	require.JSONEq(t, `{"data":{"incidentCycle":{"alarmToken":"hot","cycleId":"`+incidentID+`",
		"raisedAt":"2026-02-01T07:00:00.123Z","acknowledgedAt":null,"clearedAt":null}}}`, post(ctx, incidentQuery))

	require.NoError(t, db.Exec(`INSERT INTO alarm_cycle_milestones VALUES
		(?, ?, 'ACK', ?), (?, ?, 'CLEAR', ?)`, scopeTenant, incidentID, at.Add(time.Minute),
		scopeTenant, incidentID, at.Add(2*time.Minute)).Error)
	require.NoError(t, db.Exec("UPDATE alarm_cycles SET position_derived = TRUE").Error)
	require.Equal(t, missing, post(ctx, incidentQuery))
	require.JSONEq(t, `{"data":{"incidentCycle":{"alarmToken":"hot","cycleId":"`+incidentID+`",
		"raisedAt":"2026-02-01T07:00:00.123Z","acknowledgedAt":"2026-02-01T07:01:00.123Z",
		"clearedAt":"2026-02-01T07:02:00.123Z"}}}`, post(f.caller(auth.AlarmRead, auth.LocationRead), incidentQuery))
	require.NoError(t, db.Exec("DELETE FROM alarm_cycles").Error)
	require.Equal(t, missing, post(ctx, incidentQuery))
}
