// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package intentseam_test

import (
	"context"
	"errors"
	"net"
	"net/url"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/attrprotocol"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

// openSession opens one new server session on the package's database, outside the service's pool,
// so the test decides exactly when it starts and how long it lives.
func openSession(t *testing.T, db *gorm.DB) *pgx.Conn {
	t.Helper()
	var name string
	if err := db.Raw(`SELECT current_database()`).Scan(&name).Error; err != nil {
		t.Fatal(err)
	}
	dsn := url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(itEnv("DC_IT_PGUSER", "postgres"), itEnv("DC_IT_PGPASSWORD", "postgres")),
		Host:   net.JoinHostPort(itEnv("DC_IT_PGHOST", "localhost"), itEnv("DC_IT_PGPORT", "5432")),
		Path:   "/" + name,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn.String())
	if err != nil {
		t.Fatalf("open a session: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return conn
}

// sharedWrite inserts one device SHARED attribute row on conn in a transaction of its own, marked as a
// protocol writer or not, and returns the SQLSTATE that refused it ("" when it committed). The row is
// left in place only when it committed; the caller removes its tenant's rows.
func sharedWrite(t *testing.T, conn *pgx.Conn, marked bool, tenant string, entity int64) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if marked {
		if _, err := tx.Exec(ctx, attrprotocol.MarkerSQL); err != nil {
			t.Fatal(err)
		}
	}
	_, err = tx.Exec(ctx, `INSERT INTO "device-management".entity_attributes
 (created_at, updated_at, tenant_id, entity_type, entity_id, scope, attr_key, value_type, value, last_updated)
 VALUES (now(), now(), $1, 'device', $2, 'SHARED', 'k', 'STRING', 'v', now())`, tenant, entity)
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err == nil {
		return ""
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	t.Fatalf("shared write: %v", err)
	return ""
}

// sessionMarker is what the marker reads on conn outside any transaction: the value the session
// started with, unless something set it at session level since.
func sessionMarker(t *testing.T, conn *pgx.Conn) string {
	t.Helper()
	var v *string
	if err := conn.QueryRow(context.Background(), `SELECT current_setting('devicechain.attr_protocol', true)`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	if v == nil {
		return "<unset>"
	}
	return *v
}

// recyclePool closes every idle connection of the service's pool, as a pod restart or the pool's
// connection lifetime would, so the next statement runs on a session opened now.
func recyclePool(t *testing.T, db *gorm.DB) {
	t.Helper()
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxIdleConns(0)
	sqlDB.SetMaxIdleConns(2)
}

// PostgreSQL applies database and role defaults when a session STARTS. A writer-protocol marker
// default therefore outlives its own removal in every session opened while it was set: the catalog
// shows no default, readiness answers ready and the activation check activates, yet such a session
// still reads the marker as '1' without setting it. The database must refuse that session's device
// SHARED writes by itself, whatever the catalog says now, so that "the default is gone" is enough
// for readiness and activation to be right.
//
// The reproduction is the ordering below: set the default, open and KEEP a writer session, remove
// the default from another session, then write from the kept one. Without the origin guard that
// write commits unmarked while readiness and activation both report recovered (the negative control
// at the end shows it on this very server, inside a transaction that is rolled back).
func TestASessionOpenedUnderAMarkerDefaultCannotWriteAfterItIsRemoved(t *testing.T) {
	api := newSeamApi(t)
	db := api.RDB.Database
	exec := func(t *testing.T, q string) {
		t.Helper()
		if err := db.Exec(q).Error; err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	// Both defaults are scoped to this test's database (the role one with IN DATABASE), and the role
	// is the one the test's sessions log in as, so the kept session is reached by either. The service
	// pool is recycled after every removal so no other test inherits a session opened under one.
	inDatabase := func(stmt string) string {
		return `DO $$ BEGIN EXECUTE format('` + stmt + `', current_database()); END $$`
	}
	var seq int64 = 910000000
	next := func() int64 { seq++; return seq }
	for _, tc := range []struct{ name, set, reset string }{
		{
			name:  "database default",
			set:   inDatabase(`ALTER DATABASE %I SET devicechain.attr_protocol = ''1''`),
			reset: inDatabase(`ALTER DATABASE %I RESET devicechain.attr_protocol`),
		},
		{
			name:  "role default",
			set:   inDatabase(`ALTER ROLE CURRENT_USER IN DATABASE %I SET devicechain.attr_protocol = ''1''`),
			reset: inDatabase(`ALTER ROLE CURRENT_USER IN DATABASE %I RESET devicechain.attr_protocol`),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFleet(t, api, "origin")
			f.profile("p", true, dimLong)
			f.deviceType("t", "p")
			f.device("lamp", "t", "dim", "LONG", "40")
			t.Cleanup(func() {
				_ = db.Transaction(func(tx *gorm.DB) error {
					if err := tx.Exec(attrprotocol.MarkerSQL).Error; err != nil {
						return err
					}
					return tx.Exec(`DELETE FROM "device-management".entity_attributes WHERE tenant_id = ?`, f.tenant).Error
				})
			})

			// 1. the default is set; 2. a writer session opens under it and is kept.
			exec(t, tc.set)
			t.Cleanup(func() {
				_ = db.Exec(tc.reset).Error
				recyclePool(t, db)
			})
			kept := openSession(t, db)
			if got := sessionMarker(t, kept); got != "1" {
				t.Fatalf("a session opened under the default reads the marker as %q; want 1 (the setup did not take)", got)
			}

			// 3. the default is removed from another session (and the service's pool recycled, as a pod
			// restart would, so the readiness and activation reads below run on sessions opened now).
			exec(t, tc.reset)
			recyclePool(t, db)

			// 4. the catalog no longer shows a default, so readiness and activation report recovered ...
			if err := activation(t, api); err != nil {
				t.Fatalf("after removing the default: activation = %v; want activated", err)
			}
			if got := readiness(t, api, f); got == nil || !*got {
				t.Fatalf("after removing the default: readiness = %s; want ready", show(got))
			}
			// ... while the kept session still carries the marker it never set.
			if got := sessionMarker(t, kept); got != "1" {
				t.Fatalf("the kept session reads the marker as %q after the removal; want 1 (PostgreSQL applies defaults at session start)", got)
			}

			// The database refuses the kept session's unmarked write. It refuses a marked one too: it
			// cannot tell a protocol writer's mark from the default in that session, which must reconnect.
			if code := sharedWrite(t, kept, false, f.tenant, next()); code != "DCAP2" {
				t.Fatalf("an unmarked SHARED write from the kept session: SQLSTATE %q; want DCAP2 (it must not commit)", code)
			}
			if code := sharedWrite(t, kept, true, f.tenant, next()); code != "DCAP2" {
				t.Fatalf("a marked SHARED write from the kept session: SQLSTATE %q; want DCAP2", code)
			}

			// Negative controls. A session opened after the removal is an ordinary one: the first guard
			// refuses its unmarked write with the code it always had, and a protocol writer is not in the way.
			fresh := openSession(t, db)
			if got := sessionMarker(t, fresh); got == "1" {
				t.Fatal("a session opened after the removal reads the marker as 1")
			}
			if code := sharedWrite(t, fresh, false, f.tenant, next()); code != "DCAP1" {
				t.Fatalf("an unmarked SHARED write from a fresh session: SQLSTATE %q; want DCAP1", code)
			}
			if code := sharedWrite(t, fresh, true, f.tenant, next()); code != "" {
				t.Fatalf("a marked SHARED write from a fresh session was refused: SQLSTATE %q", code)
			}
			// The service's own writers, on its recycled pool, write as before.
			f.attr("lamp", "dim", "LONG", "41")

			// And the defect itself, on this server: with only the first guard (the origin guard dropped
			// inside the kept session's own transaction, which is rolled back), the kept session's
			// unmarked write goes through. That is the state every release before this one was in.
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			tx, err := kept.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(context.Background()) }()
			for _, q := range []string{
				`SET LOCAL lock_timeout = '10s'`,
				`DROP TRIGGER ` + model.FleetOperationOriginTrigger + ` ON "device-management".entity_attributes`,
			} {
				if _, err := tx.Exec(ctx, q); err != nil {
					t.Fatalf("%s: %v", q, err)
				}
			}
			if _, err := tx.Exec(ctx, `INSERT INTO "device-management".entity_attributes
 (created_at, updated_at, tenant_id, entity_type, entity_id, scope, attr_key, value_type, value, last_updated)
 VALUES (now(), now(), $1, 'device', $2, 'SHARED', 'k', 'STRING', 'v', now())`, f.tenant, next()); err != nil {
				t.Fatalf("the control: with the first guard alone the kept session's unmarked write was refused (%v), "+
					"so this test is not reproducing the defect it guards against", err)
			}
		})
	}
}
