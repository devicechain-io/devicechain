// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The driver asks whether an operation still has PLANNED lines on every pass, every second, on
// every replica. It needs only the answer to "any?", so the probe must stop at the first index
// entry of idx_fleet_operation_lines_planned however many lines are still to be posted, and read
// nothing at all for an operation whose lines were all posted.
//
// The negative control is the statement the probe replaced: a count over the same predicate, on
// the same fixture, reads every PLANNED line. It shows the fixture is big enough for the bound to
// mean something; with the probe reverted to a count, the bound fails.
func TestFleetPlannedProbeReadsOneIndexEntryOnPostgres(t *testing.T) {
	const lines = 10000
	api := NewApi(driverPGManager(t))
	f := newCostFixture(t, api)
	// A tenant shaped like a busy one: a history of changes whose lines were all posted, written
	// first, so the fresh change's PLANNED lines sit at the END of the heap (a new change's lines
	// are appended), where a scan that is not the partial index's reaches them last.
	tokens := []string{"posted", "others", "empty", "fresh"}
	for i := range 20 {
		tokens = append([]string{fmt.Sprintf("history%02d", i)}, tokens...)
	}
	require.NoError(t, f.db.Exec(`INSERT INTO "device-management".fleet_operations
 (created_at, updated_at, tenant_id, token, kind, name, dispatch, evidence, request_digest, driver_protocol,
 intent, target_kind, target_count, max_posts_per_second, eff_posts_per_second, settle_deadline_s, initiator)
 SELECT now(), now(), ?, token, 'config.set', 'planned probe', 'RUNNING', 'OPEN', 'x', 1,
 '{"key":"k"}', 'DEVICE_LIST', ?, 50, 25, 3600, 't'
 FROM unnest(?::text[]) WITH ORDINALITY AS t(token, n) ORDER BY n`, f.active, lines, "{"+strings.Join(tokens, ",")+"}").Error)
	// history* and posted: every line POSTED. others: every line in one of the other non-PLANNED
	// states. empty: no lines. fresh: every line PLANNED, inserted last.
	for _, which := range []string{"o.token <> 'fresh' AND o.token <> 'empty'", "o.token = 'fresh'"} {
		require.NoError(t, f.db.Exec(`INSERT INTO "device-management".fleet_operation_lines
 (tenant_id, operation_id, ordinal, target_id, posting)
 SELECT o.tenant_id, o.id, g, ? + o.id * 100000 + g,
 CASE WHEN o.token='fresh' THEN 'PLANNED'
      WHEN o.token='others' THEN (ARRAY['REFUSED','SKIPPED','CANCELLED','DISPATCHING','POSTING_UNKNOWN','POSTED'])[1 + g % 6]
      ELSE 'POSTED' END
 FROM "device-management".fleet_operations o CROSS JOIN generate_series(1, ?) g
 WHERE o.tenant_id=? AND `+which+` ORDER BY o.id, g`, f.devices, lines/2, f.active).Error)
	}
	vacuumLedger(t, f)

	db := api.RDB.DB(core.WithTenant(context.Background(), f.active))
	ids := map[string]uint{}
	for _, token := range []string{"fresh", "posted", "others", "empty"} {
		var op FleetOperation
		require.NoError(t, db.Where("token = ?", token).First(&op).Error)
		ids[token] = op.ID
	}

	for token, want := range map[string]bool{"fresh": true, "posted": false, "others": false, "empty": false} {
		var remains bool
		cost := measureCall(t, db, func(s *gorm.DB) error {
			var err error
			remains, err = fleetPlannedRemains(s, ids[token])
			return err
		})
		require.Equal(t, want, remains, token)
		t.Logf("%s: probe read %d line rows/index entries, %d buffers, %.3f ms", token, cost.LineRows, cost.Buffers, cost.Ms)
		require.LessOrEqual(t, cost.LineRows, int64(1), "%s: the probe stops at the first PLANNED entry", token)

		session, capture := capturing(db)
		_, err := fleetPlannedRemains(session, ids[token])
		require.NoError(t, err)
		require.Len(t, capture.statements, 1)
		var plan string
		require.NoError(t, db.Raw("EXPLAIN (FORMAT JSON) "+capture.statements[0]).Row().Scan(&plan))
		require.Contains(t, plan, `"Index Name": "idx_fleet_operation_lines_planned"`, capture.statements[0])
	}

	// Negative control: the count this replaced, on the same fixture.
	count := measureCall(t, db, func(s *gorm.DB) error {
		var n int64
		return s.Model(&FleetOperationLine{}).Where("operation_id = ? AND posting = ?", ids["fresh"], FleetPostingPlanned).Count(&n).Error
	})
	t.Logf("fresh: the count read %d line rows/index entries, %d buffers, %.3f ms", count.LineRows, count.Buffers, count.Ms)
	require.GreaterOrEqual(t, count.LineRows, int64(lines/2), "the count reads every PLANNED line: the fixture can tell the probe from a count")
}
