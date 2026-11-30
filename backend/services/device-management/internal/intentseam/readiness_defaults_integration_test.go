// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package intentseam_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"gorm.io/gorm"
)

// activation runs the activation check every fleet-operation posting transaction makes, in a
// transaction of its own that writes nothing.
func activation(t *testing.T, api *model.Api) error {
	t.Helper()
	return api.RDB.Database.Transaction(func(tx *gorm.DB) error { return model.CheckFleetOperationActivation(tx) })
}

// A default for the writer-protocol marker on the database, or on a role in it, marks every writer
// and so switches the guard off while the trigger still reads as ENFORCED. The activation check
// refuses to post while one is set, so readiness must answer false for exactly as long: never
// true where activation says no, and true again once the default is removed.
//
// The role default is scoped to this test's database (ALTER ROLE ... IN DATABASE) on a role made
// for the test: a default for every database would reach the activation check of every other test
// database on the same server, which the inspection also counts.
func TestReadinessAgreesWithActivationAboutMarkerDefaults(t *testing.T) {
	api := newSeamApi(t)
	db := api.RDB.Database
	exec := func(t *testing.T, q string) {
		t.Helper()
		if err := db.Exec(q).Error; err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	role := fmt.Sprintf("dc_readiness_probe_%d", time.Now().UnixNano())
	exec(t, `CREATE ROLE `+role+` NOLOGIN`)
	t.Cleanup(func() { _ = db.Exec(`DROP ROLE IF EXISTS ` + role).Error })

	// Each statement names the current database, which a DDL statement cannot take as a parameter.
	inDatabase := func(stmt string) string {
		return `DO $$ BEGIN EXECUTE format('` + stmt + `', current_database()); END $$`
	}
	for _, tc := range []struct{ name, set, reset string }{
		{
			name:  "database default",
			set:   inDatabase(`ALTER DATABASE %I SET devicechain.attr_protocol = ''1''`),
			reset: inDatabase(`ALTER DATABASE %I RESET devicechain.attr_protocol`),
		},
		{
			name:  "role default",
			set:   inDatabase(`ALTER ROLE ` + role + ` IN DATABASE %I SET devicechain.attr_protocol = ''1''`),
			reset: inDatabase(`ALTER ROLE ` + role + ` IN DATABASE %I RESET devicechain.attr_protocol`),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFleet(t, api, "ready-default")
			f.profile("p", true, dimLong)
			f.deviceType("t", "p")
			f.device("lamp", "t", "dim", "LONG", "40")
			if got := readiness(t, api, f); got == nil || !*got {
				t.Fatalf("before the default: readiness = %s; want ready", show(got))
			}
			if err := activation(t, api); err != nil {
				t.Fatalf("before the default: activation = %v; want activated", err)
			}

			exec(t, tc.set)
			// A session the pool opens while the default is set keeps it after the removal, and the
			// origin guard refuses that session's device SHARED writes until it reconnects: recycle the
			// pool after the removal, as a pod restart would, so the next subtest writes on fresh sessions.
			t.Cleanup(func() {
				_ = db.Exec(tc.reset).Error
				recyclePool(t, db)
			})
			if err := activation(t, api); !errors.Is(err, model.ErrFleetOperationNotActivated) {
				t.Fatalf("with the default: activation = %v; want not activated", err)
			}
			if got := readiness(t, api, f); got == nil || *got {
				t.Fatalf("with the default set activation refuses, but readiness = %s; want not ready", show(got))
			}

			exec(t, tc.reset)
			recyclePool(t, db)
			if err := activation(t, api); err != nil {
				t.Fatalf("after removing the default: activation = %v; want activated", err)
			}
			if got := readiness(t, api, f); got == nil || !*got {
				t.Fatalf("after removing the default: readiness = %s; want ready", show(got))
			}
		})
	}
}

// show prints a readiness answer as the wire would: true, false or null.
func show(b *bool) string {
	if b == nil {
		return "null"
	}
	return fmt.Sprint(*b)
}
