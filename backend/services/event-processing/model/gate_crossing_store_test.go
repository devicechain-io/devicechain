// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	dccore "github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestGateCrossings(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := rdb.RegisterTenantScoping(db); err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&GateCrossing{}); err != nil {
		t.Fatal(err)
	}
	checkGateCrossings(t, NewGateCrossingStore(&rdb.RdbManager{Database: db}), "acme")
}

// checkGateCrossings runs against an empty tenant.
func checkGateCrossings(t *testing.T, s *GateCrossingStore, tenant string) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	record := func(tenant, gate, device string, ago time.Duration) {
		t.Helper()
		if err := s.Record(ctx, GateCrossing{Tenant: tenant, GateToken: gate, DeviceToken: device,
			CrossedAt: now.Add(-ago), Direction: "forward", Speed: 12}); err != nil {
			t.Fatal(err)
		}
	}
	record(tenant, "start", "drone-1", 3*time.Second)
	record(tenant, "start", "drone-1", 3*time.Second) // told of twice, stored once
	record(tenant, "start", "drone-2", 2*time.Second)
	record(tenant, "start", "drone-1", time.Second)
	record(tenant, "other", "drone-1", time.Second)
	record(tenant+"-other", "start", "drone-1", time.Second)
	record(tenant, "start", "drone-1", GateCrossingRetention+time.Hour)

	scoped := dccore.WithTenant(ctx, tenant)
	find := func(q GateCrossingQuery) ([]GateCrossing, bool, *string) {
		t.Helper()
		q.GateToken = "start"
		if q.Start.IsZero() {
			q.Start = now.Add(-time.Hour)
		}
		q.End = now
		rows, more, next, err := s.Passages(scoped, q)
		if err != nil {
			t.Fatal(err)
		}
		return rows, more, next
	}
	rows, more, next := find(GateCrossingQuery{PageSize: 2})
	if len(rows) != 2 || !more || rows[0].DeviceToken != "drone-1" || rows[1].DeviceToken != "drone-2" {
		t.Fatalf("first page: %+v more=%v", rows, more)
	}
	rows, more, _ = find(GateCrossingQuery{PageSize: 2, After: *next})
	if len(rows) != 1 || more || !rows[0].CrossedAt.Equal(now.Add(-3*time.Second)) {
		t.Fatalf("second page: %+v more=%v", rows, more)
	}
	device := "drone-1"
	if rows, _, _ = find(GateCrossingQuery{DeviceToken: &device}); len(rows) != 2 {
		t.Fatalf("one device: %+v", rows)
	}

	old := now.Add(-2 * GateCrossingRetention)
	if rows, _, _ = find(GateCrossingQuery{Start: old}); len(rows) != 4 {
		t.Fatalf("before the sweep: %+v", rows)
	}
	if err := s.SweepExpired(ctx); err != nil {
		t.Fatal(err)
	}
	if rows, _, _ = find(GateCrossingQuery{Start: old}); len(rows) != 3 {
		t.Fatalf("the sweep must take the old passage only: %+v", rows)
	}
}
