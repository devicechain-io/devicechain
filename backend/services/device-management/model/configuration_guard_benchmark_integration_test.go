// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// BenchmarkConfigurationGuardCost measures what the database guard on configuration revisions
// costs a tenant that does not enforce claims: posting one whole bulk line, the part of it
// under the device's lock, and one bare revision insert, each with the trigger off and on.
// Blocks alternate off, on, on, off, so drift on the machine falls on both sides.
//
// It needs the integration fixture's PostgreSQL server. Use -benchtime=1x: one pass takes
// thousands of samples. The agreed limit is 5% on bulk-line-pct.
func BenchmarkConfigurationGuardCost(b *testing.B) {
	const blocks, warmup, inserts = 200, 10, 60
	manager := newPostgresRdbManager(b)
	previous := fleetKindExecutable
	fleetKindExecutable = func(string) bool { return true }
	b.Cleanup(func() { fleetKindExecutable = previous })
	b.Cleanup(OpenFleetActivationForTest(func(*gorm.DB) error { return nil }))
	api := NewApi(manager)
	system := manager.DB(core.WithSystemContext(context.Background()))
	const table = `"device-management".device_configuration_revisions`
	guard := func(state string) {
		require.NoError(b, system.Exec("ALTER TABLE "+table+" "+state+" TRIGGER dc_enforce_configuration_control").Error)
	}
	b.Cleanup(func() { guard("ENABLE ALWAYS") })
	// The tenant's own quota of new operations bounds how many lines one block can post.
	posts := min(ledger.TenantCreatesPerHour, ledger.TenantCreatesPerDay)
	require.Greater(b, posts, warmup)

	for b.Loop() {
		var locked, total, insert [2][]time.Duration
		for block := range blocks {
			arm := []int{0, 1, 1, 0}[block%4]
			guard([]string{"DISABLE", "ENABLE ALWAYS"}[arm])
			ctx := postgresFleetTestContext(b)
			dev := seedLockedTailTenant(b, api, ctx, "never-held")
			for round := range posts {
				op, line := startS5Forward(b, api, ctx, dev.Token, fmt.Sprintf("f-%d", round))
				underLock, elapsed := measureLockedFleetPost(b, api, ctx, op, line, false)
				if round >= warmup {
					locked[arm], total[arm] = append(locked[arm], underLock), append(total[arm], elapsed)
				}
				_, err := api.finishDriven(ctx, &FleetDriveResult{}, op)
				require.NoError(b, err)
			}
			tenant, _ := core.TenantFromContext(ctx)
			for round := range inserts {
				started := time.Now()
				require.NoError(b, system.Exec("INSERT INTO "+table+
					" (created_at, tenant_id, device_id, revision, document, digest, actor) VALUES (now(), ?, ?, ?, '{}', 'x', 'y')",
					tenant, dev.ID, 100000+round).Error)
				if round >= warmup {
					insert[arm] = append(insert[arm], time.Since(started))
				}
			}
		}
		for _, m := range []struct {
			name    string
			samples [2][]time.Duration
		}{{"bulk-line", total}, {"bulk-line-locked", locked}, {"revision-insert", insert}} {
			var median [2]time.Duration
			for arm, samples := range m.samples {
				slices.Sort(samples)
				median[arm] = samples[len(samples)/2]
			}
			delta := median[1] - median[0]
			b.ReportMetric(float64(delta)/float64(time.Microsecond), m.name+"-us")
			b.ReportMetric(100*float64(delta)/float64(median[0]), m.name+"-pct")
			b.Logf("%s: %d samples per side, median off %v, on %v", m.name, len(m.samples[0]), median[0], median[1])
		}
	}
	b.ReportMetric(0, "ns/op")
}
