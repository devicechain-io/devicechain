// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// The verify-only library contract beyond tables, columns and sequences: parameter privileges,
// SECURITY DEFINER routines, default privileges, the bounded wait's budget, and a pod of the
// release before verify-only (owner mode, instance credentials) alongside the migration job and a
// verify-only pod. Same fixture and invocation as privcheck_integration_test.go.
package rdb_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
)

// serverVersion is the fixture server's server_version_num.
func (f *grantFixture) serverVersion() int {
	var v int
	require.NoError(f.t, f.super.Raw(`SELECT current_setting('server_version_num')::int`).Scan(&v).Error)
	return v
}

// TestVerifyRefusesParameterPrivileges: a privilege on a configuration parameter (PostgreSQL 15
// and later) lets the role change server behaviour the manifest never mentions —
// session_replication_role = replica switches off ordinary triggers and foreign-key enforcement
// for its session, and ALTER SYSTEM rewrites the server's configuration. The manifest grants no
// parameter privilege, so any held by the role or by PUBLIC is refused, grant options included.
// Each case's control shows the planted privilege is really usable.
func TestVerifyRefusesParameterPrivileges(t *testing.T) {
	type paramCase struct {
		name    string
		grantee string // "role" or "PUBLIC"
		grant   string // the privilege clause, e.g. "SET ON PARAMETER session_replication_role"
		option  bool
		use     string // what the role may then run
		undo    string // run as superuser after use, if use changed the server
	}
	cases := []paramCase{
		{name: "set session_replication_role, direct", grantee: "role",
			grant: "SET ON PARAMETER session_replication_role", use: `SET session_replication_role = replica`},
		{name: "set session_replication_role, through PUBLIC", grantee: "PUBLIC",
			grant: "SET ON PARAMETER session_replication_role", use: `SET session_replication_role = replica`},
		{name: "alter system, direct", grantee: "role",
			grant: "ALTER SYSTEM ON PARAMETER log_min_duration_statement",
			use:   `ALTER SYSTEM SET log_min_duration_statement = 12345`,
			undo:  `ALTER SYSTEM RESET log_min_duration_statement`},
		{name: "set with grant option", grantee: "role", option: true,
			grant: "SET ON PARAMETER log_statement", use: `SET log_statement = 'none'`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newGrantFixture(t)
			if f.serverVersion() < 150000 {
				t.Skip("parameter privileges exist from PostgreSQL 15")
			}
			require.NoError(t, f.migrate(1, fxManifest()))
			_, err := f.serve(1, fxManifest())
			require.NoError(t, err, "control: verifies clean before the plant")

			grantee := "PUBLIC"
			if tc.grantee == "role" {
				grantee = rdb.QuoteIdentifier(f.role)
			}
			role := f.asRole()
			err = role.Exec(tc.use).Error
			assert.Equal(t, "42501", sqlState(err), "premise: the role cannot do it before the plant: %v", err)

			// Parameter ACLs are cluster-wide: revoke before the fixture drops the role, and so
			// that no other test on the server sees a PUBLIC grant.
			admin := f.admin()
			grant := fmt.Sprintf(`GRANT %s TO %s`, tc.grant, grantee)
			if tc.option {
				grant += " WITH GRANT OPTION"
			}
			t.Cleanup(func() {
				_ = admin.Exec(fmt.Sprintf(`REVOKE %s FROM %s CASCADE`, tc.grant, grantee)).Error
			})
			fxExec(t, admin, grant)
			require.NoError(t, role.Exec(tc.use).Error,
				"control: the planted parameter privilege must be usable, or the refusal proves nothing")
			if tc.undo != "" {
				fxExec(t, admin, tc.undo)
			}

			_, err = f.serve(1, fxManifest())
			require.Error(t, err, "a parameter privilege must refuse the start")
			assert.Equal(t, []int{10}, refusedChecks(t, err), "%v", err)
			param := strings.Fields(tc.grant)[len(strings.Fields(tc.grant))-1]
			assert.Contains(t, err.Error(), "parameter "+param)
			_, err = rdb.VerifyRuntimePrivileges(context.Background(), f.asRole(), fxArea, fxManifest())
			require.Error(t, err)
			assert.Equal(t, []int{10}, refusedChecks(t, err))
		})
	}
}

// otherAreaSentinel creates another area's table holding a sentinel row, owned by the instance
// role, and returns a reader of the sentinel's value.
func (f *grantFixture) otherAreaSentinel() func() string {
	f.t.Helper()
	fxExec(f.t, f.asInstance(), `CREATE SCHEMA "device-management"`,
		`CREATE TABLE "device-management".entity_attributes (tenant_id text, value text)`,
		fmt.Sprintf(`INSERT INTO "device-management".entity_attributes VALUES ('tenant-keep', '%s')`, fxSentinelVal))
	return func() string {
		var v string
		require.NoError(f.t, f.super.Raw(`SELECT value FROM "device-management".entity_attributes`).Scan(&v).Error)
		return v
	}
}

// fxDefiner is an owner-authorized write beyond the area: a SECURITY DEFINER function in the area
// schema that updates another area's sentinel as its owner, the instance role.
const fxDefiner = `CREATE FUNCTION "fx-area".fx_escalate() RETURNS void LANGUAGE sql SECURITY DEFINER AS ` +
	`$$ UPDATE "device-management".entity_attributes SET value = 'pwned' $$`

// TestVerifyRefusesExecutableSecurityDefinerRoutines: a SECURITY DEFINER routine runs as its
// owner, so one the runtime role may execute is a write with the owner's privileges, outside
// anything the manifest lists. PUBLIC holds EXECUTE on a new function by default. The migration
// job revokes EXECUTE on the area's routines and makes new ones executable by nobody but their
// owner, and the start refuses an executable SECURITY DEFINER routine wherever the role reaches.
func TestVerifyRefusesExecutableSecurityDefinerRoutines(t *testing.T) {
	call := `SELECT "fx-area".fx_escalate()`

	t.Run("granted to PUBLIC explicitly, the start refuses", func(t *testing.T) {
		f := newGrantFixture(t)
		require.NoError(t, f.migrate(1, fxManifest()))
		sentinel := f.otherAreaSentinel()
		fxExec(t, f.asInstance(), fxDefiner, `GRANT EXECUTE ON FUNCTION "fx-area".fx_escalate() TO PUBLIC`)

		_, err := f.serve(1, fxManifest())
		require.Error(t, err, "an executable SECURITY DEFINER routine must refuse the start")
		assert.Equal(t, []int{11}, refusedChecks(t, err), "%v", err)
		assert.Contains(t, err.Error(), `"fx-area".fx_escalate()`)

		// Control: the routine really is the escape the refusal names.
		require.NoError(t, f.asRole().Exec(call).Error)
		require.Equal(t, "pwned", sentinel(), "control: the planted routine must write the other area")
	})

	t.Run("created before the job, the job takes EXECUTE away", func(t *testing.T) {
		f := newGrantFixture(t)
		require.NoError(t, f.migrate(1, fxManifest()))
		sentinel := f.otherAreaSentinel()
		// Created as the default would have left it before this build's job normalized the
		// owner's defaults: PUBLIC holds EXECUTE.
		fxExec(t, f.asInstance(), fxDefiner, `GRANT EXECUTE ON FUNCTION "fx-area".fx_escalate() TO PUBLIC`)
		require.NoError(t, f.migrate(1, fxManifest()))

		err := f.asRole().Exec(call).Error
		assert.Equal(t, "42501", sqlState(err), "after the job the role must not execute it: %v", err)
		assert.Equal(t, fxSentinelVal, sentinel())
		// The job takes EXECUTE away, and the routine still exists: it is refused all the same,
		// since a trigger or a referential action runs it without asking for EXECUTE.
		_, err = f.serve(1, fxManifest())
		require.Error(t, err)
		assert.Equal(t, []int{11}, refusedChecks(t, err), "%v", err)
	})

	t.Run("created after the job, PUBLIC gets no EXECUTE", func(t *testing.T) {
		f := newGrantFixture(t)
		require.NoError(t, f.migrate(1, fxManifest()))
		sentinel := f.otherAreaSentinel()
		fxExec(t, f.asInstance(), fxDefiner)

		var public bool
		require.NoError(t, f.super.Raw(`SELECT has_function_privilege('public', '"fx-area".fx_escalate()', 'EXECUTE')`).
			Scan(&public).Error)
		assert.False(t, public, "the job's default privileges must give PUBLIC no EXECUTE on a new routine")
		err := f.asRole().Exec(call).Error
		assert.Equal(t, "42501", sqlState(err), "%v", err)
		assert.Equal(t, fxSentinelVal, sentinel())
		_, err = f.serve(1, fxManifest())
		require.Error(t, err, "a definer routine is refused whatever its ACL")
		assert.Equal(t, []int{11}, refusedChecks(t, err), "%v", err)
	})

	t.Run("a routine grant option is refused", func(t *testing.T) {
		f := newGrantFixture(t)
		require.NoError(t, f.migrate(1, fxManifest()))
		fxExec(t, f.asInstance(),
			`CREATE FUNCTION "fx-area".fx_plain() RETURNS int LANGUAGE sql AS 'SELECT 1'`,
			fmt.Sprintf(`GRANT EXECUTE ON FUNCTION "fx-area".fx_plain() TO %s WITH GRANT OPTION`,
				rdb.QuoteIdentifier(f.role)))
		_, err := f.serve(1, fxManifest())
		require.Error(t, err)
		assert.Equal(t, []int{9}, refusedChecks(t, err), "%v", err)
		assert.Contains(t, err.Error(), `routine "fx-area".fx_plain() EXECUTE`)

		// Control: the option delegates.
		fxExec(t, f.asRole(), `GRANT EXECUTE ON FUNCTION "fx-area".fx_plain() TO PUBLIC`)
		var public bool
		require.NoError(t, f.super.Raw(`SELECT has_function_privilege('public', '"fx-area".fx_plain()', 'EXECUTE')`).
			Scan(&public).Error)
		require.True(t, public, "control: the planted option must delegate")
	})
}

// pausedUpgrade runs an UPGRADE migration job (chain 1 already applied, chain 2 and manifest
// now) whose second migration pauses AFTER it has created its table, and returns once it has:
// fx_gadgets exists and is committed (migrations run outside a transaction), and the job has not
// reached its grants. release lets it finish; done receives its result.
func (f *grantFixture) pausedUpgrade(manifest []rdb.Grant) (release func(), done <-chan error) {
	f.t.Helper()
	paused, gate := make(chan struct{}), make(chan struct{})
	var once sync.Once
	release = func() { once.Do(func() { close(gate) }) }
	f.t.Cleanup(release)
	chain := fxChain(2)
	second := chain[1].Migrate
	chain[1] = &gormigrate.Migration{ID: fxMigration2, Migrate: func(tx *gorm.DB) error {
		if err := second(tx); err != nil {
			return err
		}
		close(paused)
		<-gate
		return nil
	}}
	m := f.manager(f.instance, fxInstancePw, rdb.ModeOwner, 2, manifest)
	m.Migrations = chain
	result := make(chan error, 1)
	go func() { result <- m.RunMigrate(context.Background()) }()
	select {
	case <-paused:
	case err := <-result:
		f.t.Fatalf("the job finished before its paused migration: %v", err)
	case <-time.After(30 * time.Second):
		f.t.Fatal("the job never reached its paused migration")
	}
	return release, result
}

// TestDefaultPrivilegesCannotReopenANewTable: default privileges (ALTER DEFAULT PRIVILEGES) grant
// on every table the owner creates from then on, the moment it is created. A migration job runs
// its chain outside a transaction while pods already serve, so a table a migration creates is
// live before the job's grants transaction; a default granting PUBLIC or the runtime role
// TRUNCATE would hand an already-connected runtime session TRUNCATE on it in between. The job
// normalizes the owner's default privileges BEFORE it migrates, and the start refuses a default
// privilege that grants the role or PUBLIC anything.
func TestDefaultPrivilegesCannotReopenANewTable(t *testing.T) {
	newer := append(fxManifest(), rdb.Grant{Table: "fx_gadgets", Privs: []rdb.Priv{rdb.PrivSelect}, Sequences: true})
	cases := map[string]func(f *grantFixture) string{
		"in the area schema, to PUBLIC": func(f *grantFixture) string {
			return `ALTER DEFAULT PRIVILEGES IN SCHEMA "fx-area" GRANT TRUNCATE ON TABLES TO PUBLIC`
		},
		"for every schema, to the runtime role": func(f *grantFixture) string {
			return fmt.Sprintf(`ALTER DEFAULT PRIVILEGES GRANT TRUNCATE ON TABLES TO %s`, rdb.QuoteIdentifier(f.role))
		},
	}
	for name, plant := range cases {
		t.Run(name, func(t *testing.T) {
			f := newGrantFixture(t)
			require.NoError(t, f.migrate(1, fxManifest()))
			// A runtime session that is already serving when the default is planted.
			existing := f.asRole()
			var one int
			require.NoError(t, existing.Raw(`SELECT 1`).Scan(&one).Error)

			fxExec(t, f.asInstance(), plant(f))
			_, err := f.serve(1, fxManifest())
			require.Error(t, err, "a default privilege granting the role or PUBLIC must refuse the start")
			assert.Equal(t, []int{12}, refusedChecks(t, err), "%v", err)
			assert.Contains(t, err.Error(), "TRUNCATE")

			release, job := f.pausedUpgrade(newer)
			var held bool
			require.NoError(t, f.super.Raw(`SELECT has_table_privilege(?, '"fx-area".fx_gadgets', 'TRUNCATE')`, f.role).
				Scan(&held).Error)
			assert.False(t, held, "mid-upgrade, the new table must carry no default grant to the runtime role")
			err = existing.Exec(`TRUNCATE "fx-area".fx_gadgets`).Error
			assert.Equal(t, "42501", sqlState(err),
				"an existing runtime session must not TRUNCATE a table the job has just created: %v", err)
			release()
			require.NoError(t, <-job)

			_, err = f.serve(2, newer)
			require.NoError(t, err, "the job normalized the default privileges")
		})
	}
}

// TestVerifyOnlyWaitHonoursItsBudget: a wait shorter than the poll interval is still a wait —
// the start stays pending for the whole budget and succeeds when what it waits for lands inside
// it — on the job's grants (an upgrade) and on the chain (a first migration).
func TestVerifyOnlyWaitHonoursItsBudget(t *testing.T) {
	newer := append(fxManifest(), rdb.Grant{Table: "fx_gadgets", Privs: []rdb.Priv{rdb.PrivSelect}, Sequences: true})
	start := func(f *grantFixture, chain int, manifest []rdb.Grant, wait time.Duration) <-chan error {
		m := f.manager(f.role, fxRuntimePw, rdb.ModeVerifyOnly, chain, manifest)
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
	// pending asserts the start has not returned within d.
	pending := func(t *testing.T, pod <-chan error, d time.Duration) {
		t.Helper()
		select {
		case err := <-pod:
			t.Fatalf("the start returned inside its budget: %v", err)
		case <-time.After(d):
		}
	}

	// Two budgets: one shorter than the poll interval, and one longer but not a multiple of it,
	// whose last poll must come at the deadline rather than one interval early.
	for _, budget := range []time.Duration{3 * time.Second, 7 * time.Second} {
		// The job is released soon after the start is seen pending, and its commit time is logged, so a
		// slow runner cannot push the commit past the budget. The end-of-budget timing is judged by the
		// clock-controlled tests in mode_test.go.
		land := 500 * time.Millisecond
		t.Run(fmt.Sprintf("%v grants: stays pending, then runs out", budget), func(t *testing.T) {
			f := newGrantFixture(t)
			require.NoError(t, f.migrate(1, fxManifest()))
			unblock, job := f.blockedGrantsJob(newer)
			began := time.Now()
			pod := start(f, 2, newer, budget)
			pending(t, pod, budget-500*time.Millisecond)
			err := <-pod
			assert.GreaterOrEqual(t, time.Since(began), budget-100*time.Millisecond)
			require.Error(t, err)
			assert.Equal(t, []int{8}, refusedChecks(t, err), "%v", err)
			unblock()
			require.NoError(t, <-job)
		})

		t.Run(fmt.Sprintf("%v grants: land inside the budget", budget), func(t *testing.T) {
			f := newGrantFixture(t)
			require.NoError(t, f.migrate(1, fxManifest()))
			unblock, job := f.blockedGrantsJob(newer)
			began := time.Now()
			pod := start(f, 2, newer, budget)
			pending(t, pod, land)
			unblock()
			require.NoError(t, <-job)
			t.Logf("grants committed %s after the start, budget %s", time.Since(began), budget)
			select {
			case err := <-pod:
				require.NoError(t, err, "grants landed inside the budget: the start must serve")
			case <-time.After(30 * time.Second):
				t.Fatal("the start never returned")
			}
		})

		t.Run(fmt.Sprintf("%v chain: stays pending, then runs out", budget), func(t *testing.T) {
			f := newGrantFixture(t)
			release, job := f.pausedJob()
			began := time.Now()
			pod := start(f, 2, fxManifest(), budget)
			pending(t, pod, budget-500*time.Millisecond)
			err := <-pod
			assert.GreaterOrEqual(t, time.Since(began), budget-100*time.Millisecond)
			assert.ErrorIs(t, err, rdb.ErrChainNotApplied, "%v", err)
			release()
			require.NoError(t, <-job)
		})

		t.Run(fmt.Sprintf("%v chain: lands inside the budget", budget), func(t *testing.T) {
			f := newGrantFixture(t)
			release, job := f.pausedJob()
			began := time.Now()
			pod := start(f, 2, fxManifest(), budget)
			pending(t, pod, land)
			release()
			require.NoError(t, <-job)
			t.Logf("chain committed %s after the start, budget %s", time.Since(began), budget)
			select {
			case err := <-pod:
				require.NoError(t, err, "the job finished inside the budget: the start must serve")
			case <-time.After(30 * time.Second):
				t.Fatal("the start never returned")
			}
		})
	}
}

// closeManager closes a manager's pool.
func closeManager(m *rdb.RdbManager) {
	if m != nil && m.Database != nil {
		if sqldb, err := m.Database.DB(); err == nil {
			_ = sqldb.Close()
		}
	}
}

// ownerPod is a pod of the release before verify-only: owner mode, the instance role's own
// credentials, its own (older) chain and no manifest. The owner start path is this build's, which
// is that release's: verify-only changed it only by branching away from it on Mode.
func (f *grantFixture) ownerPod(chain int) *rdb.RdbManager {
	m := f.manager(f.instance, fxInstancePw, rdb.ModeOwner, chain, nil)
	f.t.Cleanup(func() { closeManager(m) })
	return m
}

// widgetCRUD does a pod's row work through its own handle and callbacks.
func widgetCRUD(t *testing.T, m *rdb.RdbManager, name string) {
	t.Helper()
	ctx := core.WithTenant(context.Background(), "tenant-a")
	w := &fxWidget{TenantId: "tenant-a", Name: name, Secret: "s"}
	require.NoError(t, m.DB(ctx).Create(w).Error, "%s: create", name)
	require.NoError(t, m.DB(ctx).Model(w).Update("name", name+"-renamed").Error, "%s: update", name)
	var got fxWidget
	require.NoError(t, m.DB(ctx).First(&got, w.ID).Error, "%s: read", name)
	assert.Equal(t, name+"-renamed", got.Name)
	require.NoError(t, m.DB(ctx).Delete(&fxWidget{}, w.ID).Error, "%s: delete", name)
}

// lockHolders counts the instance role's sessions holding (granted) or waiting on (not granted)
// an advisory lock on the fixture database.
func (f *grantFixture) advisory(granted bool) int64 {
	var n int64
	require.NoError(f.t, f.super.Raw(`SELECT count(*) FROM pg_locks l JOIN pg_stat_activity a ON a.pid = l.pid
		WHERE l.locktype = 'advisory' AND l.granted = ? AND a.usename = ? AND a.datname = ?`,
		granted, f.instance, f.instance).Scan(&n).Error)
	return n
}

// advisoryPolling counts the instance role's sessions waiting for an advisory lock. A waiter
// polls pg_try_advisory_lock instead of queueing in pg_locks, so a waiter is a session whose last
// statement was that poll and that holds no advisory lock.
func (f *grantFixture) advisoryPolling() int64 {
	var n int64
	require.NoError(f.t, f.super.Raw(`SELECT count(*) FROM pg_stat_activity a
		WHERE a.usename = ? AND a.datname = ? AND a.query = 'SELECT pg_try_advisory_lock($1)'
		AND a.pid NOT IN (SELECT pid FROM pg_locks WHERE locktype = 'advisory' AND granted)`,
		f.instance, f.instance).Scan(&n).Error)
	return n
}

func (f *grantFixture) eventually(what string, cond func() bool) {
	f.t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			f.t.Fatalf("timed out waiting: %s", what)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// schemaACLs renders every ACL in the area schema, its default privileges included.
func (f *grantFixture) schemaACLs() string {
	var out []string
	require.NoError(f.t, f.super.Raw(`SELECT format('%s %s', c.relname, coalesce(c.relacl::text, '-'))
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = ?
		UNION ALL
		SELECT format('%s.%s %s', c.relname, a.attname, a.attacl::text)
		FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = ? AND a.attacl IS NOT NULL
		UNION ALL
		SELECT format('schema %s', coalesce(nspacl::text, '-')) FROM pg_namespace WHERE nspname = ?
		UNION ALL
		SELECT format('default %s %s %s', pg_get_userbyid(d.defaclrole), d.defaclobjtype, d.defaclacl::text)
		FROM pg_default_acl d
		ORDER BY 1`, fxArea, fxArea, fxArea).Scan(&out).Error)
	return strings.Join(out, "\n")
}

// TestAnOwnerModePodAlongsideTheJobAndAVerifyOnlyPod is the rolling upgrade INTO verify-only:
// the area was installed and served by owner-mode pods (instance credentials, chain 1, no
// manifest); the upgrade's migration job (chain 2, runtime grants) and a new verify-only pod
// start while an old pod is restarting — the old pod holding the migration lock first, or the
// job. Every party must finish, old and new row work must succeed, the final ACLs must be
// exactly the manifest, and an old-pod restart after the job must leave them so.
//
// The old pod is approximated by this build's owner path, which is the previous release's: the
// owner branch of ExecuteInitialize, initializePostgres and the core-table models are unchanged
// since then apart from the branch on Mode. What it cannot reproduce is a binary of that release.
func TestAnOwnerModePodAlongsideTheJobAndAVerifyOnlyPod(t *testing.T) {
	newer := append(fxManifest(), rdb.Grant{Table: "fx_gadgets", Privs: []rdb.Priv{rdb.PrivSelect}, Sequences: true})

	run := func(t *testing.T, jobFirst bool) {
		f := newGrantFixture(t)
		// The installed release: owner-mode pods, the instance role, chain 1, no job ever.
		install := f.ownerPod(1)
		require.NoError(t, install.ExecuteInitialize(context.Background()))
		widgetCRUD(t, install, "installed")
		closeManager(install)

		var releaseJob, releaseOld func()
		var job <-chan error
		old := f.ownerPod(1)
		oldDone := make(chan error, 1)
		if jobFirst {
			releaseJob, job = f.pausedUpgrade(newer)
			require.EqualValues(t, 1, f.advisory(true), "premise: the job holds the migration lock")
			go func() { oldDone <- old.ExecuteInitialize(context.Background()) }()
			f.eventually("the old pod waits on the migration lock", func() bool { return f.advisoryPolling() == 1 })
		} else {
			// Hold the migration table so the old pod, once inside the lock, stops at the chain.
			holder := fxOpen(t, f.host, f.port, "postgres", "postgres", f.instance).Begin()
			require.NoError(t, holder.Error)
			require.NoError(t, holder.Exec(`LOCK TABLE "fx-area".fx_area_migrations IN ACCESS EXCLUSIVE MODE`).Error)
			var once sync.Once
			releaseOld = func() { once.Do(func() { _ = holder.Rollback().Error }) }
			t.Cleanup(releaseOld)
			go func() { oldDone <- old.ExecuteInitialize(context.Background()) }()
			f.eventually("the old pod holds the migration lock", func() bool { return f.advisory(true) == 1 })
			m := f.manager(f.instance, fxInstancePw, rdb.ModeOwner, 2, newer)
			jobDone := make(chan error, 1)
			go func() { jobDone <- m.RunMigrate(context.Background()) }()
			job = jobDone
			f.eventually("the job waits on the migration lock", func() bool { return f.advisoryPolling() == 1 })
		}

		// The new verify-only pod starts while both are in flight, and waits.
		pod := f.manager(f.role, fxRuntimePw, rdb.ModeVerifyOnly, 2, newer)
		pod.ChainWait = 2 * time.Minute
		t.Cleanup(func() { closeManager(pod) })
		podDone := make(chan error, 1)
		go func() { podDone <- pod.ExecuteInitialize(context.Background()) }()
		select {
		case err := <-podDone:
			t.Fatalf("the new pod must wait for the job: %v", err)
		case <-time.After(2 * time.Second):
		}

		if jobFirst {
			releaseJob()
		} else {
			releaseOld()
		}
		for name, ch := range map[string]<-chan error{"old pod": oldDone, "job": job, "new pod": podDone} {
			select {
			case err := <-ch:
				require.NoError(t, err, name)
			case <-time.After(time.Minute):
				t.Fatalf("%s never finished", name)
			}
		}

		widgetCRUD(t, old, "old")
		widgetCRUD(t, pod, "new")
		rep, err := rdb.VerifyRuntimePrivileges(context.Background(), f.asRole(), fxArea, newer)
		require.NoError(t, err, "the final ACLs are exactly the manifest")
		assert.True(t, rep.StampMatched)
		final := f.schemaACLs()

		// An old pod restarts after the job: it finds a migration id it does not know, migrates
		// nothing, serves, and leaves the job's grants as they were.
		closeManager(old)
		restarted := f.ownerPod(1)
		require.NoError(t, restarted.ExecuteInitialize(context.Background()), "an old pod restarts after the job")
		widgetCRUD(t, restarted, "restarted")
		assert.Equal(t, final, f.schemaACLs(), "an old-pod restart must leave the job's ACLs as they were")
		_, err = rdb.VerifyRuntimePrivileges(context.Background(), f.asRole(), fxArea, newer)
		require.NoError(t, err)
		again, err := f.serve(2, newer)
		require.NoError(t, err, "a new pod still starts after the old pod's restart")
		widgetCRUD(t, again, "new-again")
	}

	t.Run("the old pod holds the lock first", func(t *testing.T) { run(t, false) })
	t.Run("the job holds the lock first", func(t *testing.T) { run(t, true) })
}
