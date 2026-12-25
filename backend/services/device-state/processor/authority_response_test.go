// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-state/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOrphanSweepRejectsUnexpectedAndDuplicateDeviceIdentities(t *testing.T) {
	const truck = `{"token":"truck-7","id":"23","createdAt":"2026-11-01T00:00:00Z"}`
	for _, tc := range []struct {
		name, answer, wantError string
	}{
		{"unexpected", `[{"token":"truck-8","id":"23","createdAt":"2026-11-01T00:00:00Z"}]`, `unexpected device token "truck-8"`},
		{"conflicting", `[` + truck + `,{"token":"truck-7","id":"17","createdAt":"2026-11-01T00:00:00Z"}]`, `duplicate device token "truck-7"`},
		{"repeated", `[` + truck + `,` + truck + `]`, `duplicate device token "truck-7"`},
		{"bad id", `[` + strings.Replace(truck, "23", "bad", 1) + `]`, `invalid identity for device "truck-7"`},
		{"zero id", `[` + strings.Replace(truck, "23", "0", 1) + `]`, `invalid identity for device "truck-7"`},
		{"missing creation time", `[{"token":"truck-7","id":"23"}]`, `invalid identity for device "truck-7"`},
		{"empty", `[]`, ""},
		{"valid", `[` + truck + `]`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := sqlitetest.OpenMemory(t, nil)
			require.NoError(t, rdb.RegisterTenantScoping(db))
			tables := []any{&model.DeviceState{}, &model.LatestMeasurement{}, &model.LatestMeasurementText{}, &model.LatestLocation{}, &model.DroppedMeasurement{}}
			require.NoError(t, db.AutoMigrate(append([]any{&model.PendingOwnership{}}, tables...)...))
			api := model.NewApi(&rdb.RdbManager{Database: db})
			ctx := core.WithTenant(t.Context(), "a")
			at := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
			long := strings.Repeat("long", 300)
			require.NoError(t, api.MergeProjectionEvent(ctx, model.ProjectionUpdate{
				Tenant: "a", DeviceToken: "truck-7", OccurredAt: at, Incarnation: 23,
				Measurements: []model.LatestMeasurementInput{{Name: "mode", TextValue: &long, OccurredTime: at}},
				Locations:    []model.LatestLocationInput{{Latitude: sql.NullFloat64{Float64: 42, Valid: true}, OccurredTime: at}},
				Dropped:      []model.DroppedMeasurementInput{{Name: "text", Reason: resolvedevent.DroppedReasons[0], OccurredTime: at}},
			}))
			snapshot := func() [][]map[string]any {
				t.Helper()
				rows := make([][]map[string]any, len(tables))
				for i, table := range tables {
					require.NoError(t, api.RDB.DB(ctx).Unscoped().Model(table).Find(&rows[i]).Error)
				}
				return rows
			}
			before := snapshot()
			for i, rows := range before {
				require.Len(t, rows, 1, "%T", tables[i])
			}
			var identities, ownership atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var in struct{ Query string }
				_ = json.NewDecoder(r.Body).Decode(&in)
				switch {
				case strings.Contains(in.Query, "deviceScopeAnchors"):
					ownership.Add(1)
					_, _ = w.Write([]byte(`{"data":{"deviceScopeAnchors":[{"deviceToken":"truck-7","anchors":["customer:new"]}]}}`))
				case strings.Contains(in.Query, "devicesByToken"):
					answer := tc.answer
					if identities.Add(1) > 1 {
						answer = `[` + truck + `]`
					}
					_, _ = w.Write([]byte(`{"data":{"devicesByToken":` + answer + `}}`))
				default:
					http.Error(w, "unexpected operation", http.StatusBadRequest)
				}
			}))
			defer server.Close()
			sweep := OrphanSweep{Api: api, Source: &DeviceLookup{Client: orphanLookupClient(t), DMURL: server.URL}}
			deleted, stamped, err := sweep.sweepTenant(ctx, "a")
			require.Zero(t, stamped)
			if tc.name == "valid" {
				require.NoError(t, err)
				require.Zero(t, deleted)
				require.EqualValues(t, 1, ownership.Load())
				require.EqualValues(t, 2, identities.Load())
				var row model.DeviceState
				require.NoError(t, api.RDB.DB(ctx).First(&row).Error)
				require.Equal(t, rdb.Anchors{"customer:new"}, row.ScopeAnchors)
				require.Equal(t, before[1:], snapshot()[1:])
				return
			}
			assert.EqualValues(t, 1, identities.Load())
			assert.Zero(t, ownership.Load())
			if tc.answer == "[]" {
				require.NoError(t, err)
				require.Equal(t, 1, deleted)
				for i, rows := range snapshot() {
					require.Empty(t, rows, "%T", tables[i])
				}
				return
			}
			assert.EqualError(t, err, tc.wantError)
			assert.Zero(t, deleted)
			assert.Equal(t, before, snapshot())
		})
	}
}
