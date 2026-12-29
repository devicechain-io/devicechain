// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package outcomeobserve

import (
	"database/sql"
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

func door(t *testing.T) (*fixture, *model.Api, outcome.Batch) {
	f := setup(t)
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, db.AutoMigrate(&rdb.PurgedTenant{}, &model.DeviceReplacement{}, &model.UnitReplacement{}))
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
		"metrics":[{"ID":11,"MetricKey":"temp","DataType":"DOUBLE","Unit":{"Valid":true,"String":"C"}},
		{"ID":12,"MetricKey":"setting","DataType":"INT","Unit":{"Valid":true,"String":"C"}}]}`)},
		&model.DeviceType{ProfileId: new(uint(1))},
		&model.Device{Model: gorm.Model{ID: 7}, TokenReference: rdb.TokenReference{Token: "thermostat"}, DeviceTypeId: 1},
		&model.EntityAttribute{EntityType: "device", EntityId: 7, Scope: "SHARED", AttrKey: "heat", ValueType: "LONG", Value: sql.NullString{String: "21", Valid: true}},
		&model.AttributeGeneration{DeviceId: 7, Scope: "SHARED", AttrKey: "heat", Generation: 9},
		&model.DeviceConfigurationRevision{CreatedAt: at.Add(-time.Minute), DeviceId: 7, Revision: 2, Document: body, Digest: digest},
		&model.DeviceConfigurationState{DeviceId: 7, ReportedRevision: sql.NullInt64{Int64: 2, Valid: true},
			ReportedStatus: sql.NullString{String: "APPLIED", Valid: true}, ReportedDigest: sql.NullString{String: digest, Valid: true}, ReportedAt: sql.NullTime{Time: at, Valid: true}},
	}
	require.NoError(t, db.AutoMigrate(rows...))
	require.NoError(t, rdb.RegisterTenantScoping(db))
	for _, row := range rows {
		require.NoError(t, db.WithContext(f.ctx).Create(row).Error)
	}
	api := &model.Api{RDB: &rdb.RdbManager{Database: db}, IntentSeam: intentseam.New()}
	return f, api, outcome.Batch{After: f.start, Targets: []outcome.Target{{Token: "trial", Version: 1, Spec: spec, Incarnation: 7}}}
}

func TestObserveInterveningDisagreement(t *testing.T) {
	f, api, b := door(t)
	for i, value := range []string{"19", "21", "21"} {
		e := sample()
		m := e.Payload.(*re.ResolvedMeasurementsPayload).Entries
		m[0].Entries[0].Value, m[1].Entries[0].Value = "18.00", value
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
	require.NoError(t, api.RDB.DB(f.ctx).Create(&model.DeviceReplacement{DeviceId: 7, RetiredCredentialTokens: []byte("[]")}).Error)
	released := sample().OccurredTime.Add(-2 * time.Hour)
	require.NoError(t, api.RDB.DB(f.ctx).Create(&model.UnitReplacement{DeviceID: 7, Generation: new(uint(1)), CommandsReleased: &released, UpdatesReleased: &released}).Error)
	require.Equal(t, outcome.TargetChanged, Observe(f.ctx, api, f.manager, b).Rows[0].Reason)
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
	require.NoError(t, db.Update("reported_status", "RECEIVED").Error)
	a := Observe(f.ctx, api, f.manager, b)
	require.Zero(t, a.Rows[0].AppliedAt())
	b.After, b.Targets[0].Window = a.Position, a.Rows[0].Window
	require.NoError(t, db.Update("reported_status", "APPLIED").Error)
	f.publish(t, message(t, "one", sample()))
	row := Observe(f.ctx, api, f.manager, b).Rows[0]
	require.EqualValues(t, "BASELINE_CHANGED", row.Reason)
	require.NotZero(t, row.AppliedAt())
	require.Empty(t, row.Window)
}
