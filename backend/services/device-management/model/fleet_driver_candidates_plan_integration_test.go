// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"os"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The driver's candidate statement runs on every replica every pass, over every tenant's operation
// headers, retained ones included. This measures what it reads with a large retained history of
// ordinary operations: the service with no firmware wiring (the statement it always had), one OR'd
// predicate that adds firmware to the same scan, and the split statement shipped (the ordinary
// predicate untouched, firmware found by a query of its own). It logs the numbers; it requires only
// that the split costs the ordinary pass about what the unwired one did.
func TestFleetDriverCandidatesSplitCostsWhatTheUnwiredStatementCost(t *testing.T) {
	api := NewApi(driverPGManager(t))
	f := newCostFixture(t, api)
	const retained, tenants = 120000, 40
	require.NoError(t, f.db.Exec(`INSERT INTO "device-management".fleet_operations
 (created_at, updated_at, tenant_id, token, kind, name, dispatch, evidence, request_digest, driver_protocol,
 intent, target_kind, target_count, max_posts_per_second, eff_posts_per_second, settle_deadline_s, initiator)
 SELECT now(), now(), ? || (g % ?), 'old' || g, 'config.set', 'retained', 'DISPATCHED', 'CLOSED', 'x', 1,
 '{"key":"k"}', 'DEVICE_LIST', 1, 50, 25, 3600, 't'
 FROM generate_series(1, ?) g`, f.prefix, tenants, retained).Error)
	require.NoError(t, f.db.Exec(`INSERT INTO "device-management".fleet_operations
 (created_at, updated_at, tenant_id, token, kind, name, dispatch, evidence, request_digest, driver_protocol,
 intent, target_kind, target_count, max_posts_per_second, eff_posts_per_second, settle_deadline_s, initiator)
 SELECT now(), now(), ? || (g % ?), 'run' || g, 'config.set', 'running', 'RUNNING', 'OPEN', 'x', 1,
 '{"key":"k"}', 'DEVICE_LIST', 1, 50, 25, 3600, 't'
 FROM generate_series(1, 60) g`, f.prefix, tenants).Error)
	require.NoError(t, f.db.Exec(`INSERT INTO "device-management".fleet_operations
 (created_at, updated_at, tenant_id, token, kind, name, dispatch, evidence, request_digest, driver_protocol,
 intent, target_kind, target_count, max_posts_per_second, eff_posts_per_second, settle_deadline_s, initiator)
 SELECT now(), now(), ? || (g % ?), 'fw' || g, 'ota.assign', 'firmware', 'RUNNING', 'OPEN', 'x', 4,
 '{}', 'DEVICE_LIST', 1, 50, 25, 3600, 't'
 FROM generate_series(1, 20) g`, f.prefix, tenants).Error)
	vacuumLedger(t, f)

	system := api.RDB.DB(core.WithSystemContext(t.Context()))
	dry := system.Session(&gorm.Session{DryRun: true})
	sqlOf := func(build func(*gorm.DB) *gorm.DB) string {
		var out []fleetDriverCandidate
		q := build(dry).Scan(&out)
		// A scan in dry-run mode reports it cannot read rows; the statement it built is what is wanted.
		require.NotEmpty(t, q.Statement.SQL.String())
		return q.Dialector.Explain(q.Statement.SQL.String(), q.Statement.Vars...)
	}
	api.OTAHandoff = nil
	unwired := sqlOf(func(tx *gorm.DB) *gorm.DB { return api.fleetDriverCandidatesQuery(tx, "") })
	api.OTAHandoff = FleetOTAPeer{}
	split := sqlOf(func(tx *gorm.DB) *gorm.DB { return api.fleetDriverCandidatesQuery(tx, "") })
	ranking := "row_number() OVER (PARTITION BY fleet_operations.tenant_id ORDER BY runtime.driver_seen_at NULLS FIRST, fleet_operations.id) AS tenant_rank"
	join := "LEFT JOIN fleet_operation_runtime AS runtime ON runtime.operation_id = fleet_operations.id AND runtime.tenant_id = fleet_operations.tenant_id"
	oneOr := sqlOf(func(tx *gorm.DB) *gorm.DB {
		running := tx.Model(&FleetOperation{}).Scopes(api.fleetDriverScope).Select("fleet_operations.tenant_id, token, " + ranking).Joins(join)
		return tx.Raw("SELECT tenant_id, token FROM (?) AS runnable ORDER BY tenant_rank, CASE WHEN tenant_id > ? THEN 0 ELSE 1 END, tenant_id LIMIT ?",
			running, "", fleetDriverOperationsPerPass)
	})
	require.NotEqual(t, unwired, split)
	require.NotEqual(t, oneOr, split)

	best := func(label, statement string) planCost {
		var cost planCost
		for i := range 5 { // the best of five: the first run pays for the cache
			c := measure(t, f.db, statement)
			if i == 0 || c.Ms < cost.Ms {
				cost = c
			}
		}
		t.Logf("%s: %d line rows, %d buffers, %.3f ms", label, cost.LineRows, cost.Buffers, cost.Ms)
		if os.Getenv("BCPERF") != "" {
			t.Log(strings.TrimSpace(statement))
		}
		return cost
	}
	base := best("unwired (the statement it always was)", unwired)
	_ = best("one OR'd predicate (not shipped)", oneOr)
	got := best("split (shipped)", split)
	require.LessOrEqual(t, got.Buffers, 2*base.Buffers+200, "the split reads about what the unwired statement read")
}
