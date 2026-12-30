// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package outcomeobserve

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/outcome"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	re "github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// doorStore, when set, replaces door's in-memory store with a migrated one.
var doorStore func(*testing.T) *rdb.RdbManager

func door(t *testing.T) (*fixture, *model.Api, outcome.Batch) {
	f := setup(t)
	mgr := &rdb.RdbManager{}
	if doorStore != nil {
		mgr = doorStore(t)
	} else {
		mgr.Database = sqlitetest.OpenMemory(t, nil)
		require.NoError(t, mgr.Database.AutoMigrate(&rdb.PurgedTenant{}, &model.DeviceReplacement{}, &model.UnitReplacement{}))
	}
	db := mgr.Database
	const spec = `{"groupToken":"g","groupVersion":1,"deviceToken":"thermostat","profileVersion":"room@1",
	"measurement":"temp","unit":"C","scale":10,"plausibleMin":-400,"plausibleMax":600,
	"settingMeasurement":{"name":"setting","unit":"C","scale":1},"minProgress":2,"responseDeadlineSeconds":900,
	"configKey":"heat","settingUnit":"C","settingType":"LONG","direction":"DIRECT","low":200,"high":220,
	"minSetting":15,"maxSetting":25,"step":2,"maxAgeSeconds":300,"minIntervalSeconds":1800,
	"settleSeconds":60,"maxPosts":4,"maxMovement":8}`
	body := `{"heat":21}`
	digest := model.ConfigurationDigest([]byte(body))
	at := sample().OccurredTime.Add(-time.Hour)
	rows := []any{
		&model.EntityGroup{TokenReference: rdb.TokenReference{Token: "g"}, MemberType: "device", MembershipMode: "dynamic"},
		&model.EntityGroupVersion{EntityGroupId: 1, Version: 1, MemberType: "device", Selector: `!("excluded" in attr)`},
		&model.DeviceProfile{TokenReference: rdb.TokenReference{Token: "room"}, ActiveVersion: sql.NullInt32{Int32: 1, Valid: true}},
		&model.DeviceProfileVersion{DeviceProfileId: 1, Version: 1, Snapshot: []byte(`{"configuration":[{"key":"heat","valueType":"LONG"}],
		"outcome":{"profileVersion":"room@1","measurement":"temp","unit":"C","scale":10,"plausibleMin":-400,"plausibleMax":600,
		"settingMeasurement":{"name":"setting","unit":"C","scale":1},"minProgress":2,"responseDeadlineSeconds":900,
		"configKey":"heat","settingUnit":"C","settingType":"LONG","direction":"DIRECT","minSetting":15,"maxSetting":25,
		"step":2,"maxAgeSeconds":300,"minIntervalSeconds":1800,"settleSeconds":60,"maxPosts":4,"maxMovement":8},
		"metrics":[{"ID":11,"MetricKey":"temp","DataType":"DOUBLE","Unit":{"Valid":true,"String":"C"}},
		{"ID":12,"MetricKey":"setting","DataType":"INT","Unit":{"Valid":true,"String":"C"}}]}`)},
		&model.DeviceType{TokenReference: rdb.TokenReference{Token: "thermostats"}, ProfileId: new(uint(1))},
		&model.Device{Model: gorm.Model{ID: 7}, TokenReference: rdb.TokenReference{Token: "thermostat"}, DeviceTypeId: 1},
		&model.EntityAttribute{EntityType: "device", EntityId: 7, Scope: "SHARED", AttrKey: "heat", ValueType: "LONG", Value: sql.NullString{String: "21", Valid: true}},
		&model.AttributeGeneration{DeviceId: 7, Scope: "SHARED", AttrKey: "heat", Generation: 9},
		&model.DeviceConfigurationRevision{CreatedAt: at.Add(-time.Minute), DeviceId: 7, Revision: 2, Document: body, Digest: digest},
		&model.DeviceConfigurationReport{DeviceId: 7, Revision: 2, Digest: digest, Status: "APPLIED", Source: "REPORT", CreatedAt: at},
		&model.DeviceConfigurationState{DeviceId: 7, CapturedRevision: sql.NullInt64{Int64: 2, Valid: true},
			CapturedStatus: sql.NullString{String: "APPLIED", Valid: true}, CapturedReportedAt: sql.NullTime{Time: at, Valid: true},
			CaptureCompleteSince: sql.NullTime{Time: at, Valid: true}, ReportedRevision: sql.NullInt64{Int64: 2, Valid: true},
			ReportedStatus: sql.NullString{String: "APPLIED", Valid: true}, ReportedDigest: sql.NullString{String: digest, Valid: true}, ReportedAt: sql.NullTime{Time: at, Valid: true}},
	}
	if doorStore == nil {
		require.NoError(t, db.AutoMigrate(rows...))
		require.NoError(t, rdb.RegisterTenantScoping(db))
		require.NoError(t, rdb.RegisterTokenGrammar(db))
	}
	seed(t, db.WithContext(f.ctx), rows...)
	api := &model.Api{RDB: mgr, IntentSeam: intentseam.New()}
	return f, api, outcome.Batch{After: f.start, Targets: []outcome.Target{{Token: "trial", Version: 1, Spec: spec, Incarnation: 7}}}
}

// seed writes rows as they stand. PostgreSQL's write guards want each row's own protocol. The database
// is this test's own, so it turns off those it can and carries the attribute writer's marker.
func seed(t *testing.T, db *gorm.DB, rows ...any) {
	t.Helper()
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		if tx.Name() == "postgres" {
			for _, set := range []string{
				"SET LOCAL session_replication_role = replica",
				"SET LOCAL devicechain.attr_protocol = '1'",
				`ALTER TABLE "device-management".device_replacements DISABLE TRIGGER USER`,
			} {
				if err := tx.Exec(set).Error; err != nil {
					return err
				}
			}
		}
		for _, row := range rows {
			if err := tx.Create(row).Error; err != nil {
				return err
			}
		}
		return nil
	}))
}

func TestLateReadingsCannotRebuildStep(t *testing.T) {
	for _, clock := range []string{"both", "sample", "receipt"} {
		t.Run(clock, func(t *testing.T) {
			f, api, b := door(t)
			s, err := outcome.ParseCandidate([]byte(b.Targets[0].Spec))
			require.NoError(t, err)
			for i, value := range []string{"21", "18", "19", "18", "19"} {
				e := sample()
				lag := time.Duration([]int{2, 0, 1, 3, 4}[i]) * time.Second
				entries := e.Payload.(*re.ResolvedMeasurementsPayload).Entries
				entries[0].Entries[0].Value = value
				entries[0].OccurredTime = e.OccurredTime.Add(lag)
				e.ProcessedTime = e.ProcessedTime.Add(lag + 10*time.Second)
				if clock == "receipt" {
					entries[0].OccurredTime = e.OccurredTime.Add(time.Duration(i) * time.Second)
				}
				if clock == "sample" {
					e.ProcessedTime = e.OccurredTime.Add(time.Duration(i+10) * time.Second)
				}
				entries[1].OccurredTime = e.ProcessedTime
				f.publish(t, message(t, "one", e))
				a := Observe(f.ctx, api, f.manager, b)
				require.True(t, a.Complete)
				row := a.Rows[0]
				require.Empty(t, row.Reason)
				d := outcome.Evaluate(s, row.Value, row.Window.Evidence(row.AppliedAt()), nil, e.ProcessedTime)
				require.Equal(t, i == 4, d.Action == outcome.Step, "arrival %d: %+v", i, d)
				wire, err := json.Marshal(a)
				require.NoError(t, err)
				var saved outcome.Answer
				require.True(t, outcome.Decode(string(wire), &saved))
				b.After, b.Targets[0].Window = saved.Position, saved.Rows[0].Window
			}
		})
	}
}

func TestObserveInterveningDisagreement(t *testing.T) {
	f, api, b := door(t)
	for i, value := range []string{"19", "21", "21"} {
		e := sample()
		m := e.Payload.(*re.ResolvedMeasurementsPayload).Entries
		m[0].Entries[0].Value, m[1].Entries[0].Value = "18.00", value
		m[0].OccurredTime = m[0].OccurredTime.Add(time.Duration(i) * time.Second)
		e.ProcessedTime = e.ProcessedTime.Add(time.Duration(i) * time.Second)
		f.publish(t, message(t, "one", e))
	}
	a := Observe(f.ctx, api, f.manager, b)
	require.True(t, a.Complete, "%+v", a)
	row := a.Rows[0]
	require.EqualValues(t, 9, row.KeyGeneration)
	require.Len(t, row.Window.Readings, 2)
	require.Equal(t, "18.00", row.Window.Readings[0].Raw)
	require.Equal(t, "21", row.Window.Actual.Raw)
	require.NotNil(t, row.Window.Conflict)
	require.Equal(t, "19", row.Window.Conflict.Actual.Raw)
	b.After, b.Targets[0].Window = a.Position, row.Window
	require.Equal(t, a, Observe(f.ctx, api, f.manager, b))
}

func TestObserveReplacement(t *testing.T) {
	f, api, b := door(t)
	before, err := api.InspectOutcomeTarget(f.ctx, b.Targets[0].Spec)
	require.NoError(t, err)
	released := sample().OccurredTime.Add(-2 * time.Hour)
	seed(t, api.RDB.DB(f.ctx), &model.DeviceReplacement{DeviceId: 7, RetiredCredentialTokens: []byte("[]")},
		&model.UnitReplacement{DeviceID: 7, Generation: new(uint(1)), CommandsReleased: &released, UpdatesReleased: &released})
	require.Equal(t, outcome.TargetChanged, Observe(f.ctx, api, f.manager, b).Rows[0].Reason)
	after, err := api.InspectOutcomeTarget(f.ctx, b.Targets[0].Spec)
	require.NoError(t, err)
	require.NotEqual(t, before.TargetDigest, after.TargetDigest)
	b.Targets[0].Generation = 1
	require.Empty(t, Observe(f.ctx, api, f.manager, b).Rows[0].Reason)
	require.NoError(t, api.RDB.DB(f.ctx).Model(&model.UnitReplacement{}).Where("device_id = ?", 7).Update("commands_released", nil).Error)
	require.Equal(t, outcome.TargetChanged, Observe(f.ctx, api, f.manager, b).Rows[0].Reason)
}

func TestObserveSharedHole(t *testing.T) {
	f, api, b := door(t)
	for range 3 {
		f.publish(t, message(t, "two", sample()))
	}
	require.NoError(t, f.stream.DeleteMsg(f.ctx, 2))
	require.Equal(t, outcome.Answer{Position: f.start, Reason: outcome.Unavailable}, Observe(f.ctx, api, f.manager, b))
}

// Trying the same interval again can never succeed, so the trial starts again from the present.
func TestObserveOversizedMinuteResets(t *testing.T) {
	f, api, b := door(t)
	e := sample()
	e.Source = strings.Repeat("s", 768<<10)
	msg := message(t, "one", e)
	for range 11 {
		f.publish(t, msg)
	}
	require.Equal(t, outcome.Answer{Position: f.start, Reason: outcome.ResetRequired}, Observe(f.ctx, api, f.manager, b))
}

func TestObserveOneChangedOfFour(t *testing.T) {
	f, api, b := door(t)
	for _, token := range []string{"b", "c", "d"} {
		target := b.Targets[0]
		target.Token = token
		b.Targets = append(b.Targets, target)
	}
	b.Targets[0].Incarnation++
	f.publish(t, message(t, "one", sample()))
	a := Observe(f.ctx, api, f.manager, b)
	require.True(t, a.Complete, "%+v", a)
	require.Len(t, a.Rows, 4)
	require.Empty(t, a.Rows[0].Window)
	require.Equal(t, outcome.TargetChanged, a.Rows[0].Reason)
	for _, row := range a.Rows[1:] {
		require.NotEmpty(t, row.Window.Readings)
	}
}

func TestObserveLaterPublication(t *testing.T) {
	f, api, b := door(t)
	f.publish(t, message(t, "one", sample()))
	first := b.After
	b.After = Position{}
	head := Observe(f.ctx, api, f.manager, b)
	require.True(t, head.Complete)
	later := b.Targets[0]
	later.Start, later.Window = head.Position.Sequence, head.Rows[0].Window
	b.Targets[0].Token = "earlier"
	b.After, b.Targets = first, append(b.Targets, later)
	a := Observe(f.ctx, api, f.manager, b)
	require.True(t, a.Complete)
	require.NotEmpty(t, a.Rows[0].Window.Readings)
	require.Equal(t, head.Rows[0], a.Rows[1])
	b.Targets[1].Window.Binding = "stale"
	a = Observe(f.ctx, api, f.manager, b)
	require.True(t, a.Complete)
	require.EqualValues(t, "BASELINE_CHANGED", a.Rows[1].Reason)
	require.Equal(t, head.Rows[0].Facts, a.Rows[1].Facts)
	require.Empty(t, a.Rows[1].Window)
}

func TestObserveMissingConfigurationWaits(t *testing.T) {
	f, api, b := door(t)
	require.NoError(t, api.RDB.DB(f.ctx).Where("device_id = ?", 7).Delete(&model.DeviceConfigurationRevision{}).Error)
	replaced := b.Targets[0]
	replaced.Token, replaced.Incarnation = "other", 8
	b.Targets = append(b.Targets, replaced)
	a := Observe(f.ctx, api, f.manager, b)
	require.True(t, a.Complete)
	require.Equal(t, outcome.Unavailable, a.Rows[0].Reason)
	require.Equal(t, outcome.TargetChanged, a.Rows[1].Reason)
}

func TestObserveAppliedAfterPublication(t *testing.T) {
	f, api, b := door(t)
	db := api.RDB.DB(f.ctx).Model(&model.DeviceConfigurationState{}).Where("device_id = ?", 7)
	require.NoError(t, db.Updates(map[string]any{"reported_status": "RECEIVED", "captured_status": "RECEIVED"}).Error)
	require.NoError(t, api.RDB.DB(f.ctx).Where("device_id = ?", 7).Delete(&model.DeviceConfigurationReport{}).Error)
	a := Observe(f.ctx, api, f.manager, b)
	require.Zero(t, a.Rows[0].AppliedAt())
	b.After, b.Targets[0].Window = a.Position, a.Rows[0].Window
	require.NoError(t, db.Updates(map[string]any{"reported_status": "APPLIED", "captured_status": "APPLIED"}).Error)
	_, digest, _ := strings.Cut(a.Rows[0].Digest, "#")
	seed(t, api.RDB.DB(f.ctx), &model.DeviceConfigurationReport{DeviceId: 7, Revision: 2, Digest: digest, Status: "APPLIED", Source: "REPORT"})
	f.publish(t, message(t, "one", sample()))
	row := Observe(f.ctx, api, f.manager, b).Rows[0]
	require.EqualValues(t, "BASELINE_CHANGED", row.Reason)
	require.NotZero(t, row.AppliedAt())
	require.Empty(t, row.Window)
}
