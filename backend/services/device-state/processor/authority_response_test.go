// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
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
		name, answer string
	}{
		{"unexpected", `[{"token":"truck-8","id":"23","createdAt":"2026-11-01T00:00:00Z"}]`},
		{"conflicting", `[` + truck + `,{"token":"truck-7","id":"17","createdAt":"2026-11-01T00:00:00Z"}]`},
		{"repeated", `[` + truck + `,` + truck + `]`},
		{"empty", `[]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := sqlitetest.OpenMemory(t, nil)
			require.NoError(t, rdb.RegisterTenantScoping(db))
			tables := []any{&model.DeviceState{}, &model.LatestMeasurement{}, &model.LatestMeasurementText{}, &model.LatestLocation{}, &model.DroppedMeasurement{}}
			require.NoError(t, db.AutoMigrate(tables...))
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
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{"data":{"devicesByToken":` + tc.answer + `}}`))
			}))
			defer server.Close()
			sweep := OrphanSweep{Api: api, Source: &DeviceLookup{Client: orphanLookupClient(t), DMURL: server.URL}}
			deleted, stamped, err := sweep.sweepTenant(ctx, "a")
			require.Zero(t, stamped)
			if tc.answer == "[]" {
				require.NoError(t, err)
				require.Equal(t, 1, deleted)
				for i, rows := range snapshot() {
					require.Empty(t, rows, "%T", tables[i])
				}
				return
			}
			assert.Error(t, err)
			assert.Zero(t, deleted)
			assert.Equal(t, before, snapshot())
		})
	}
}
