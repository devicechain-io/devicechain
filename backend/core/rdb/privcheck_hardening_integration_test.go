// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// Hardening of the verify-only startup checks against a real PostgreSQL server: sequences
// outside the area's schema, grant options, and the upgrade window between a migration job's
// chain and its grants. Same fixture and invocation as privcheck_integration_test.go.
package rdb_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/rdb"
)

// TestVerifyRefusesWritesOnAnotherAreasSequence: a sequence's UPDATE (setval) and USAGE (nextval)
// are checked on the relation alone — a function given the sequence's OID never looks the schema
// up — so they are a write into another area even where the role has no USAGE on that area's
// schema. The control half shows the privilege really is usable that way, so the refusal is not
// guarding a dead end.
func TestVerifyRefusesWritesOnAnotherAreasSequence(t *testing.T) {
	for _, priv := range []string{"UPDATE", "USAGE"} {
		t.Run(priv, func(t *testing.T) {
			f := newGrantFixture(t)
			require.NoError(t, f.migrate(1, fxManifest()))
			fxExec(t, f.asInstance(), `CREATE SCHEMA "other-area"`,
				`CREATE TABLE "other-area".purged_tenants (token text)`,
				`CREATE TABLE "other-area".things (id bigserial PRIMARY KEY)`)
			var oid uint32
			require.NoError(t, f.super.Raw(`SELECT '"other-area".things_id_seq'::regclass::oid`).Scan(&oid).Error)
			call := fmt.Sprintf(`SELECT setval(%d::oid::regclass, 1, false)`, oid)
			if priv == "USAGE" {
				call = fmt.Sprintf(`SELECT nextval(%d::oid::regclass)`, oid)
			}
			err := f.asRole().Exec(call).Error
			assert.Equal(t, "42501", sqlState(err), "before the plant: %v", err)
			_, err = f.serve(1, fxManifest())
			require.NoError(t, err, "control: verifies clean before the plant")

			fxExec(t, f.asInstance(), fmt.Sprintf(`GRANT %s ON SEQUENCE "other-area".things_id_seq TO %s`,
				priv, rdb.QuoteIdentifier(f.role)))
			var usage bool
			require.NoError(t, f.super.Raw(`SELECT has_schema_privilege(?, 'other-area', 'USAGE')`, f.role).
				Scan(&usage).Error)
			require.False(t, usage, "premise: the role has no USAGE on the other schema")
			require.NoError(t, f.asRole().Exec(call).Error,
				"control: the planted privilege must be usable by OID, or the refusal below proves nothing")

			_, err = f.serve(1, fxManifest())
			require.Error(t, err)
			assert.Equal(t, []int{7}, refusedChecks(t, err), "%v", err)
			assert.Contains(t, err.Error(), `"other-area".things_id_seq `+priv)
		})
	}
}

// TestVerifyRefusesGrantOptions: a privilege held WITH GRANT OPTION lets the role hand it on —
// to PUBLIC, and so to every other login on the server. It is refused whatever the privilege and
// whatever the stamp, even where the privilege itself is exactly the manifest's. Each case's
// control shows the option really delegates once the startup check has refused it.
func TestVerifyRefusesGrantOptions(t *testing.T) {
	type optionCase struct {
		name     string
		plant    string // {role} is the role, {db} the database; "; " separates statements
		delegate string // what the role may then run
		reach    string // true once PUBLIC holds it
	}
	cases := []optionCase{
		{"schema usage", `GRANT USAGE ON SCHEMA "fx-area" TO {role} WITH GRANT OPTION`,
			`GRANT USAGE ON SCHEMA "fx-area" TO PUBLIC`,
			`SELECT has_schema_privilege('public', 'fx-area', 'USAGE')`},
		{"table select", `GRANT SELECT ON "fx-area".fx_widgets TO {role} WITH GRANT OPTION`,
			`GRANT SELECT ON "fx-area".fx_widgets TO PUBLIC`,
			`SELECT has_table_privilege('public', '"fx-area".fx_widgets', 'SELECT')`},
		{"column update", `GRANT UPDATE (name) ON "fx-area".fx_widgets TO {role} WITH GRANT OPTION`,
			`GRANT UPDATE (name) ON "fx-area".fx_widgets TO PUBLIC`,
			`SELECT has_column_privilege('public', '"fx-area".fx_widgets', 'name', 'UPDATE')`},
		{"sequence usage", `GRANT USAGE ON SEQUENCE "fx-area".fx_widgets_id_seq TO {role} WITH GRANT OPTION`,
			`GRANT USAGE ON SEQUENCE "fx-area".fx_widgets_id_seq TO PUBLIC`,
			`SELECT has_sequence_privilege('public', '"fx-area".fx_widgets_id_seq', 'USAGE')`},
		{"another schema's table", `GRANT USAGE ON SCHEMA "other-area" TO {role}; GRANT SELECT ON "other-area".things TO {role} WITH GRANT OPTION`,
			`GRANT SELECT ON "other-area".things TO PUBLIC`,
			`SELECT has_table_privilege('public', '"other-area".things', 'SELECT')`},
		{"database connect", `GRANT CONNECT ON DATABASE "{db}" TO {role} WITH GRANT OPTION`,
			`GRANT CONNECT ON DATABASE "{db}" TO PUBLIC`,
			`SELECT has_database_privilege('public', current_database(), 'CONNECT')`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newGrantFixture(t)
			require.NoError(t, f.migrate(1, fxManifest()))
			fxExec(t, f.asInstance(), `CREATE SCHEMA "other-area"`, `CREATE TABLE "other-area".things (a int)`)
			_, err := f.serve(1, fxManifest())
			require.NoError(t, err, "control: verifies clean before the plant")

			reach := func() bool {
				var held bool
				require.NoError(t, f.super.Raw(tc.reach).Scan(&held).Error)
				return held
			}
			require.False(t, reach(), "premise: PUBLIC does not hold it yet")
			fill := strings.NewReplacer("{role}", rdb.QuoteIdentifier(f.role), "{db}", f.instance).Replace
			fxExec(t, f.asInstance(), strings.Split(fill(tc.plant), "; ")...)

			_, err = f.serve(1, fxManifest())
			require.Error(t, err)
			assert.Equal(t, []int{9}, refusedChecks(t, err), "%v", err)
			assert.Contains(t, err.Error(), "WITH GRANT OPTION")
			_, err = rdb.VerifyRuntimePrivileges(context.Background(), f.asRole(), fxArea, fxManifest())
			require.Error(t, err)
			assert.Equal(t, []int{9}, refusedChecks(t, err))

			// Control: the option is real — the role can hand the privilege to PUBLIC.
			fxExec(t, f.asRole(), fill(tc.delegate))
			require.True(t, reach(), "control: the planted option must delegate, or the refusal proves nothing")
		})
	}
}

// admin is a superuser session on the server's maintenance database.
func (f *grantFixture) admin() *gorm.DB {
	return fxOpen(f.t, f.host, f.port, "postgres", "postgres", "postgres")
}

// waitingBackends counts the instance role's sessions on the fixture database blocked on a lock.
func (f *grantFixture) waitingBackends() int64 {
	var n int64
	require.NoError(f.t, f.super.Raw(`SELECT count(*) FROM pg_stat_activity
		WHERE usename = ? AND datname = ? AND wait_event_type = 'Lock'`, f.instance, f.instance).Scan(&n).Error)
	return n
}

// blockedGrantsJob runs an UPGRADE migration job (the chain grows from one migration to two, the
// manifest to newer) and returns once the job has committed its second migration id and is
// blocked inside its grants transaction: a superuser transaction holds an uncommitted update of
// fx_widgets' catalog row, which the job's REVOKE waits on. unblock rolls the holder back, so the
// job then completes unchanged.
func (f *grantFixture) blockedGrantsJob(newer []rdb.Grant) (unblock func(), done <-chan error) {
	f.t.Helper()
	holder := fxOpen(f.t, f.host, f.port, "postgres", "postgres", f.instance).Begin()
	require.NoError(f.t, holder.Error)
	require.NoError(f.t, holder.Exec(`GRANT SELECT ON "fx-area".fx_widgets TO PUBLIC`).Error)
	var once sync.Once
	unblock = func() { once.Do(func() { _ = holder.Rollback().Error }) }
	f.t.Cleanup(unblock)

	result := make(chan error, 1)
	go func() { result <- f.migrate(2, newer) }()
	deadline := time.Now().Add(30 * time.Second)
	for f.waitingBackends() == 0 {
		select {
		case err := <-result:
			f.t.Fatalf("the job finished without blocking on its grants: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			f.t.Fatal("the job never blocked inside its grants transaction")
		}
		time.Sleep(100 * time.Millisecond)
	}
	return unblock, result
}

// TestVerifyOnlyWaitsThroughAnUpgradeJobsGrants: on an UPGRADE the runtime role can already read
// the migration table, and the job records the new migration ids before its grants transaction
// commits. A new pod polling in between sees its whole chain; it must keep waiting for its grants
// rather than refuse on the privileges the job is about to grant — while a dangerous privilege is
// still refused at once, without waiting out the bound.
func TestVerifyOnlyWaitsThroughAnUpgradeJobsGrants(t *testing.T) {
	newer := append(fxManifest(), rdb.Grant{Table: "fx_gadgets", Privs: []rdb.Priv{rdb.PrivSelect}, Sequences: true})
	serveNewer := func(f *grantFixture, wait time.Duration) <-chan error {
		m := f.manager(f.role, fxRuntimePw, rdb.ModeVerifyOnly, 2, newer)
		m.ChainWait = wait
		result := make(chan error, 1)
		go func() {
			err := m.ExecuteInitialize(context.Background())
			if err == nil {
				if sqldb, e := m.Database.DB(); e == nil {
					_ = sqldb.Close()
				}
			}
			result <- err
		}()
		return result
	}
	premise := func(t *testing.T, f *grantFixture) {
		var ids []string
		require.NoError(t, f.super.Raw(`SELECT id FROM "fx-area".fx_area_migrations ORDER BY id`).Scan(&ids).Error)
		require.Equal(t, []string{fxMigration1, fxMigration2}, ids, "premise: the job has recorded its whole chain")
		var read, gadgets bool
		require.NoError(t, f.super.Raw(`SELECT has_table_privilege(?, '"fx-area".fx_area_migrations', 'SELECT')`,
			f.role).Scan(&read).Error)
		require.True(t, read, "premise: the runtime role can already read the migration table")
		require.NoError(t, f.super.Raw(`SELECT has_table_privilege(?, '"fx-area".fx_gadgets', 'SELECT')`,
			f.role).Scan(&gadgets).Error)
		require.False(t, gadgets, "premise: the new table's grants are not committed yet")
	}

	t.Run("the pod waits for the grants, then serves", func(t *testing.T) {
		f := newGrantFixture(t)
		require.NoError(t, f.migrate(1, fxManifest()))
		unblock, job := f.blockedGrantsJob(newer)
		premise(t, f)

		pod := serveNewer(f, 2*time.Minute)
		select {
		case err := <-pod:
			t.Fatalf("the pod must wait for the job's grants, not return: %v", err)
		case <-time.After(7 * time.Second):
		}
		unblock()
		require.NoError(t, <-job)
		select {
		case err := <-pod:
			require.NoError(t, err, "once the job has granted, the pod serves")
		case <-time.After(time.Minute):
			t.Fatal("the pod never noticed the job's grants")
		}
	})

	t.Run("a dangerous privilege is refused at once while waiting", func(t *testing.T) {
		f := newGrantFixture(t)
		require.NoError(t, f.migrate(1, fxManifest()))
		unblock, job := f.blockedGrantsJob(newer)
		premise(t, f)

		pod := serveNewer(f, 2*time.Minute)
		select {
		case err := <-pod:
			t.Fatalf("the pod must be waiting before the plant: %v", err)
		case <-time.After(2 * time.Second):
		}
		fxExec(t, f.admin(), fmt.Sprintf(`GRANT TEMPORARY ON DATABASE %s TO %s`,
			rdb.QuoteIdentifier(f.instance), rdb.QuoteIdentifier(f.role)))
		select {
		case err := <-pod:
			require.Error(t, err)
			assert.Equal(t, []int{3}, refusedChecks(t, err), "%v", err)
		case <-time.After(30 * time.Second):
			t.Fatal("a dangerous privilege planted during the wait must be refused within a poll, not after the wait")
		}
		unblock()
		require.NoError(t, <-job)
	})

	t.Run("the wait runs out naming the missing grants", func(t *testing.T) {
		f := newGrantFixture(t)
		require.NoError(t, f.migrate(1, fxManifest()))
		unblock, job := f.blockedGrantsJob(newer)
		err := <-serveNewer(f, time.Second)
		require.Error(t, err)
		assert.Equal(t, []int{8}, refusedChecks(t, err), "%v", err)
		assert.Contains(t, err.Error(), "table fx_gadgets SELECT")
		unblock()
		require.NoError(t, <-job)
	})
}
