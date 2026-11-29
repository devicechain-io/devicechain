// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package intentseam_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-device-management/model"
)

func readiness(t *testing.T, api *model.Api, f *fleet) *bool {
	t.Helper()
	got, err := api.IntentBulkChangeReadiness(f.ctx)
	if err != nil {
		t.Fatalf("readiness for %s: %v", f.tenant, err)
	}
	return got
}

// On the real migrations the guard is installed and enforced, so a tenant with no orphaned
// attribute rows is ready; an orphan left by a device delete that skipped the attribute cascade
// (what a previous-release pod did) makes that tenant, and only that tenant, not ready.
func TestReadinessIsTheCallersTenantOnPostgres(t *testing.T) {
	api := newSeamApi(t)
	a, b := newFleet(t, api, "ready-a"), newFleet(t, api, "ready-b")
	for _, f := range []*fleet{a, b} {
		f.profile("p", true, dimLong)
		f.deviceType("t", "p")
		f.device("lamp", "t", "dim", "LONG", "40")
		if got := readiness(t, api, f); got == nil || !*got {
			t.Fatalf("%s with nothing orphaned = %v; want ready", f.tenant, got)
		}
	}
	b.exec(`DELETE FROM devices WHERE tenant_id = ? AND token = ?`, b.tenant, "lamp")
	if got := readiness(t, api, b); got == nil || *got {
		t.Fatalf("%s holding an orphaned attribute row = %v; want not ready", b.tenant, got)
	}
	if got := readiness(t, api, a); got == nil || !*got {
		t.Fatalf("%s answered by another tenant's orphan: %v; want ready", a.tenant, got)
	}
}

// A readiness statement held past its budget is SEAM_TIMEOUT, never an answer.
func TestReadinessOverItsTimeoutGivesNoAnswer(t *testing.T) {
	f := newFleet(t, newSeamApi(t), "ready-timeout")
	slow := model.NewApi(seamManager(t))
	slow.IntentSeam = intentseam.NewWithBudgets(intentseam.BusyWait, map[string]time.Duration{intentseam.OpReadiness: 300 * time.Millisecond}, 0)

	pool, err := seamManager(t).Database.DB()
	if err != nil {
		t.Fatal(err)
	}
	conn, err := pool.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	tx, err := conn.BeginTx(context.Background(), &sql.TxOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`LOCK TABLE "device-management".entity_attributes IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	got, err := slow.IntentBulkChangeReadiness(f.ctx)
	var se *intentseam.Error
	if !errors.As(err, &se) || se.Code != intentseam.CodeSeamTimeout || got != nil {
		t.Fatalf("readiness behind a held lock = %v, %v; want SEAM_TIMEOUT and no answer", got, err)
	}
}
