// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"database/sql"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/rdb"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAlarmDisplayUnknown(t *testing.T) {
	f := newScopeFixture(t)
	ctx := f.operator()
	require.NoError(t, f.db.WithContext(ctx).Create(&model.Alarm{
		TokenReference: rdb.TokenReference{Token: "legacy-display"},
		OriginatorType: "device", OriginatorId: 99999, AlarmKey: "room-hot", MetricKey: "temp",
	}).Error)
	out := serve(t, ctx, `{ alarmsByToken(tokens:["legacy-display"]) {
		metricKey alarmName lastValueMetricKey unit originatorName
	} }`, nil)
	requireServed(t, out, "legacy alarm display")
	require.Equal(t, []any{map[string]any{
		"metricKey": "temp", "alarmName": nil, "lastValueMetricKey": nil, "unit": nil, "originatorName": nil,
	}}, out.data["alarmsByToken"])
}

func TestAlarmDisplayAuthority(t *testing.T) {
	f := suppressionWireFixture(t)
	publishedAt := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	f.seedAlarmDisplayVersion(t, 1, "Poor air quality", "ppm", publishedAt)
	f.raiseDisplayAlarm(t, "acme-pump", "display-authority", "air@1", publishedAt.Add(time.Second))
	selection := `{ alarms(criteria:{pageNumber:1,pageSize:1}) { results { alarmName lastValueMetricKey unit originatorName } } }`
	for _, caller := range []struct {
		name string
		ctx  *auth.Claims
		want map[string]any
	}{
		{"operator", &auth.Claims{Authorities: []string{"*"}}, map[string]any{
			"alarmName": "Poor air quality", "lastValueMetricKey": "co2", "unit": "ppm", "originatorName": "acme-pump name",
		}},
		{"alarm-only", &auth.Claims{Authorities: []string{string(auth.AlarmRead), string(auth.LocationRead)}}, nil},
		{"scoped", &auth.Claims{Authorities: []string{string(auth.AlarmRead), string(auth.DeviceRead), string(auth.LocationRead)}, ScopeAnchors: []string{"customer:acme"}}, nil},
	} {
		t.Run(caller.name, func(t *testing.T) {
			caller.ctx.TokenType = auth.TokenTypeAccess
			caller.ctx.Tenant = scopeTenant
			out := serve(t, f.withClaims(caller.ctx), selection, nil)
			requireServed(t, out, "alarm display authority")
			want := caller.want
			if want == nil {
				want = map[string]any{"alarmName": nil, "lastValueMetricKey": nil, "unit": nil, "originatorName": nil}
			}
			require.Equal(t, []any{want}, out.data["alarms"].(map[string]any)["results"])
		})
	}
}

func (f scopeFixture) seedAlarmDisplayVersion(t *testing.T, version int32, name, unit string, publishedAt time.Time) {
	t.Helper()
	db := f.db.WithContext(f.operator())
	profile := model.DeviceProfile{TokenReference: rdb.TokenReference{Token: "air"}}
	require.NoError(t, db.Where("token = ?", "air").FirstOrCreate(&profile).Error)
	snapshot, err := json.Marshal(model.ProfileSnapshot{
		Rules: []*model.DetectionRule{
			{TokenReference: rdb.TokenReference{Token: "hot"}, NamedEntity: rdb.NamedEntity{Name: sql.NullString{String: name, Valid: true}}, Enabled: true},
			{TokenReference: rdb.TokenReference{Token: "silent"}, NamedEntity: rdb.NamedEntity{Name: sql.NullString{String: "No readings", Valid: true}}, Enabled: true},
		},
		Metrics: []*model.MetricDefinition{{MetricKey: "co2", Unit: sql.NullString{String: unit, Valid: true}}},
	})
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.DeviceProfileVersion{
		Model:           gorm.Model{CreatedAt: publishedAt},
		DeviceProfileId: profile.ID, Version: version, Snapshot: snapshot,
	}).Error)
}

func (f scopeFixture) raiseDisplayAlarm(t *testing.T, device, key, version string, triggeredAt time.Time) uint {
	t.Helper()
	ctx := f.operator()
	devices, err := f.api.DevicesByToken(ctx, []string{device})
	require.NoError(t, err)
	require.Len(t, devices, 1)
	require.NoError(t, f.db.WithContext(ctx).Model(devices[0]).Update("name", device+" name").Error)
	value := 1364.0
	require.NoError(t, f.api.ApplyRaiseAlarmRequest(ctx, devices[0].ID, &contract.RaiseAlarmRequest{
		AlarmKey: key, RuleID: "air/hot", MetricKey: "watched", Value: &value, OccurredTime: triggeredAt, RequiresPosition: new(bool),
		DisplaySource: &contract.AlarmDisplaySource{ProfileVersionToken: version, TriggeredAt: triggeredAt, ValueMetricKey: "co2", UsesMetricUnit: true},
	}, "MAJOR"))
	return devices[0].ID
}

func TestAlarmDisplayBatchesPage(t *testing.T) {
	f := suppressionWireFixture(t)
	ctx := f.operator()
	// A detection must strictly postdate its profile version for display provenance to be accepted.
	publishedAt := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	f.seedAlarmDisplayVersion(t, 1, "Poor air quality", "ppm", publishedAt)
	device := f.raiseDisplayAlarm(t, "acme-pump", "air-quality", "air@1", publishedAt.Add(time.Second))
	f.seedAlarmDisplayVersion(t, 2, "Air quality", "ppb", publishedAt.Add(2*time.Second))
	f.raiseDisplayAlarm(t, "globex-pump", "air-quality", "air@2", publishedAt.Add(3*time.Second))
	silenceAt := publishedAt.Add(4 * time.Second)
	require.NoError(t, f.api.ApplyRaiseAlarmRequest(ctx, device, &contract.RaiseAlarmRequest{
		AlarmKey: "air-quality", RuleID: "air/silent", OccurredTime: silenceAt, RequiresPosition: new(bool),
		DisplaySource: &contract.AlarmDisplaySource{ProfileVersionToken: "air@2", TriggeredAt: silenceAt},
	}, "MAJOR"))
	require.NoError(t, f.api.ApplyRaiseAlarmRequest(ctx, device, &contract.RaiseAlarmRequest{
		AlarmKey: "air-quality", RuleID: "air/hot", Edge: "resolved", OccurredTime: silenceAt, RequiresPosition: new(bool),
	}, "MAJOR"))

	var deviceReads, versionReads atomic.Int32
	require.NoError(t, f.db.Callback().Query().Before("gorm:query").Register("test:count-display-queries", func(db *gorm.DB) {
		switch db.Statement.Table {
		case "devices":
			deviceReads.Add(1)
		case "device_profile_versions":
			versionReads.Add(1)
		}
	}))
	bare := serve(t, ctx, `{ alarms(criteria:{pageNumber:1,pageSize:10}) { results { token } } }`, nil)
	requireServed(t, bare, "no display fields selected")
	require.Zero(t, deviceReads.Load())
	require.Zero(t, versionReads.Load())
	out := serve(t, ctx, `{ alarms(criteria:{pageNumber:1,pageSize:10}) { results {
		alarmName lastValueMetricKey unit copy:unit originatorName metricKey lastValue
	} } }`, nil)
	requireServed(t, out, "batched alarm display")
	require.ElementsMatch(t, []any{
		map[string]any{"alarmName": "No readings", "lastValueMetricKey": "co2", "unit": "ppm", "copy": "ppm", "originatorName": "acme-pump name", "metricKey": "watched", "lastValue": 1364.0},
		map[string]any{"alarmName": "Air quality", "lastValueMetricKey": "co2", "unit": "ppb", "copy": "ppb", "originatorName": "globex-pump name", "metricKey": "watched", "lastValue": 1364.0},
	}, out.data["alarms"].(map[string]any)["results"])
	require.EqualValues(t, 1, deviceReads.Load(), "one batch for both originating devices")
	require.EqualValues(t, 1, versionReads.Load(), "one batch for both profile versions")
}

// Alarm and AlarmEvent once served a `message` field that nothing ever wrote: every
// alarm read null through it. It is removed, and a client that still selects it must be
// REFUSED rather than handed a null that looks like a real, empty value. The counterweight
// documents select a field the types do serve, so a validator that rejected everything
// (or read a different schema) cannot pass this test.
func TestAlarmTypesServeNoMessageField(t *testing.T) {
	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{})

	for _, served := range []string{
		`query { alarmsByToken(tokens: ["a"]) { lastValue } }`,
		`subscription { alarmStream { lastValue } }`,
	} {
		if errs := schema.Validate(served); len(errs) != 0 {
			t.Errorf("counterweight %q: want 0 validation errors, got %v", served, errs)
		}
	}

	for _, c := range []struct {
		doc, want string
	}{
		{`query { alarmsByToken(tokens: ["a"]) { message } }`, `Cannot query field "message" on type "Alarm".`},
		{`subscription { alarmStream { message } }`, `Cannot query field "message" on type "AlarmEvent".`},
	} {
		errs := schema.Validate(c.doc)
		if len(errs) != 1 {
			t.Errorf("%q: want exactly 1 validation error, got %d: %v", c.doc, len(errs), errs)
			continue
		}
		if errs[0].Rule != "FieldsOnCorrectTypeRule" || errs[0].Message != c.want {
			t.Errorf("%q: want rule FieldsOnCorrectTypeRule / %q, got rule %q / %q",
				c.doc, c.want, errs[0].Rule, errs[0].Message)
		}
	}
}
