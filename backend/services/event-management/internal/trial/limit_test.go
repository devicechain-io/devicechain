// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package trial

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/test"
	"github.com/devicechain-io/dc-microservice/comparison"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

func TestCombinedCandidateLimit(t *testing.T) {
	checkLimit(t, test.MemoryHistory(t))
}

func checkLimit(t *testing.T, manager *rdb.RdbManager) {
	db := manager.Database.WithContext(core.WithSystemContext(t.Context()))
	w := comparison.Window{Start: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	// Split candidates across both names. The final one crosses the shared cap.
	source := `WITH RECURSIVE n(i) AS (VALUES (1) UNION ALL SELECT i+1 FROM n WHERE i < ?)`
	id := "CAST(i AS blob)"
	if db.Dialector.Name() == "postgres" {
		source = "WITH n(i) AS (SELECT generate_series(1, CAST(? AS integer)))"
		id = "int4send(i)"
	}
	const capRows = 250_000
	require.NoError(t, db.Exec(source+`
		INSERT INTO measurement_events (tenant_id, device_token, event_id, payload_id, occurred_time,
			event_type, name, unit, data_type, value)
		SELECT 'sample', 'meter', `+id+`, `+id+`, ?, 1, 'power', 'kW', 'INT', 1 FROM n`,
		capRows-1, w.Start).Error)
	for count := capRows - 1; count <= capRows+1; count++ {
		if count >= capRows {
			require.NoError(t, db.Exec(`INSERT INTO measurement_events (tenant_id, device_token, event_id, payload_id,
				occurred_time, event_type, name, unit, data_type, value)
				VALUES ('sample', 'meter', ?, ?, ?, 1, 'flow', 'L', 'INT', 1)`,
				[]byte{1}, []byte{byte(count - capRows + 1)}, w.Start).Error)
		}
		got, err := Read(test.Viewer(t), manager, frozen(), w, metric, Retention{})
		if count > capRows {
			refusal, ok := limit.As(err)
			require.True(t, ok, "expected limit, got %v", err)
			require.Equal(t, count, refusal.Got)
			require.Zero(t, got)
		} else {
			require.NoError(t, err)
			require.True(t, got.Verified)
			require.Len(t, got.Samples[5], count)
		}
	}
}
