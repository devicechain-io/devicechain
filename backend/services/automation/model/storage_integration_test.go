// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// The intent resource against a real PostgreSQL server, AS THE AREA'S RUNTIME ROLE.
//
// Every fixture provisions what dcctl provisions for an area-bound area: an instance login owning
// its database, and the area's runtime login with CONNECT and nothing else. The migration job
// (rdb.RunMigrate, as the instance role) builds the chain and applies schema.RuntimeGrants; every
// Api here is then a verify-only manager logged in as the runtime role, initialized exactly as a
// serving pod would be, so the tenant scope, the audit journal and the erasure fence callbacks are
// the production ones, and every write meets the real grants.
//
// Roles are cluster-wide and the server is shared with every other integration package, so each
// fixture's names are unique and dropped at cleanup.
//
//	DC_IT_PGPORT=$PORT go test -tags integration -count=1 ./model/ -v
package model

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-automation/schema"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const (
	itInstancePw = "il4a-instance-pw"
	itRuntimePw  = "il4a-runtime-pw"
)

type pgFixture struct {
	t        *testing.T
	host     string
	port     int
	instance string
	role     string
}

func itServer(t *testing.T) (string, int) {
	t.Helper()
	port := 5432
	if raw := os.Getenv("DC_IT_PGPORT"); raw != "" {
		p, err := strconv.Atoi(raw)
		require.NoError(t, err)
		port = p
	}
	host := "localhost"
	if h := os.Getenv("DC_IT_PGHOST"); h != "" {
		host = h
	}
	return host, port
}

func itOpen(t *testing.T, host string, port int, user, password, database, searchPath string) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("host=%s port=%d user='%s' password='%s' dbname='%s' sslmode=disable connect_timeout=10",
		host, port, user, password, database)
	if searchPath != "" {
		dsn += " search_path=" + searchPath
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	sqldb, err := db.DB()
	require.NoError(t, err)
	sqldb.SetMaxOpenConns(4)
	t.Cleanup(func() { _ = sqldb.Close() })
	return db
}

func itExec(t *testing.T, db *gorm.DB, stmts ...string) {
	t.Helper()
	for _, s := range stmts {
		require.NoError(t, db.Exec(s).Error, s)
	}
}

// newPGFixture provisions the instance and runtime logins and runs the migration job.
func newPGFixture(t *testing.T) *pgFixture {
	t.Helper()
	host, port := itServer(t)
	b := make([]byte, 4)
	_, err := rand.Read(b)
	require.NoError(t, err)
	instance := "it-il4a-" + hex.EncodeToString(b)
	f := &pgFixture{t: t, host: host, port: port, instance: instance, role: rdb.AreaRoleName(instance, schema.Area)}

	admin := itOpen(t, host, port, "postgres", "postgres", "postgres", "")
	qi, qr := rdb.QuoteIdentifier(instance), rdb.QuoteIdentifier(f.role)
	itExec(t, admin,
		fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD '%s'`, qi, itInstancePw),
		fmt.Sprintf(`CREATE DATABASE %s OWNER %s`, qi, qi),
		fmt.Sprintf(`REVOKE CONNECT, TEMPORARY ON DATABASE %s FROM PUBLIC`, qi),
		fmt.Sprintf(`CREATE ROLE %s LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT NOREPLICATION NOBYPASSRLS PASSWORD '%s'`, qr, itRuntimePw),
		fmt.Sprintf(`GRANT CONNECT ON DATABASE %s TO %s`, qi, qr),
	)
	t.Cleanup(func() {
		cleanup := itOpen(t, host, port, "postgres", "postgres", "postgres", "")
		_ = cleanup.Exec(fmt.Sprintf(`DROP DATABASE IF EXISTS %s WITH (FORCE)`, qi)).Error
		_ = cleanup.Exec(fmt.Sprintf(`DROP ROLE IF EXISTS %s`, qr)).Error
		_ = cleanup.Exec(fmt.Sprintf(`DROP ROLE IF EXISTS %s`, qi)).Error
	})
	require.NoError(t, f.manager(instance, itInstancePw, rdb.ModeOwner).RunMigrate(context.Background()))
	return f
}

func (f *pgFixture) manager(user, password string, mode rdb.Mode) *rdb.RdbManager {
	return &rdb.RdbManager{
		Microservice: &core.Microservice{InstanceId: f.instance, FunctionalArea: schema.Area},
		Migrations:   schema.Migrations,
		InstanceConfig: config.DatastoreConfiguration{Type: "postgres", Configuration: map[string]interface{}{
			"hostname": f.host, "port": f.port, "username": user, "password": password, "sslMode": "disable",
		}},
		Mode:          mode,
		RuntimeGrants: schema.RuntimeGrants,
		ChainWait:     5 * time.Second,
	}
}

// serve starts one serving pod's relational manager: the runtime role, verify-only.
func (f *pgFixture) serve() *rdb.RdbManager {
	m := f.manager(f.role, itRuntimePw, rdb.ModeVerifyOnly)
	require.NoError(f.t, m.ExecuteInitialize(context.Background()))
	f.t.Cleanup(func() {
		if sqldb, err := m.Database.DB(); err == nil {
			_ = sqldb.Close()
		}
	})
	return m
}

func (f *pgFixture) asRole() *gorm.DB {
	return itOpen(f.t, f.host, f.port, f.role, itRuntimePw, f.instance, schema.Area)
}

func (f *pgFixture) asOwner() *gorm.DB {
	return itOpen(f.t, f.host, f.port, f.instance, itInstancePw, f.instance, schema.Area)
}

func (f *pgFixture) asSuper() *gorm.DB {
	return itOpen(f.t, f.host, f.port, "postgres", "postgres", f.instance, schema.Area)
}

func pgStorage(t *testing.T) storage {
	f := newPGFixture(t)
	owner := f.asOwner()
	return storage{
		api: func(seam Seam) *Api { return NewApi(f.serve(), seam) },
		raw: func(stmt string, args ...any) error { return owner.Exec(stmt, args...).Error },
	}
}

func TestIntentFeedOnPostgresRuntimeRole(t *testing.T) {
	intentFeedSuite(t, pgStorage)
}

func TestOutcomeRetentionAsRuntimeRole(t *testing.T) { outcomeRetention(t, pgStorage(t)) }

func TestStorageSuiteOnPostgresAsTheRuntimeRole(t *testing.T) { runStorageSuite(t, pgStorage) }

func TestJournalReaderOnPostgresAsTheRuntimeRole(t *testing.T) { journalReaderSuite(t, pgStorage) }

func TestRetiredIntentHistoryCannotExhaustPostgresBindParameters(t *testing.T) {
	st := pgStorage(t)
	api := st.api(newStoreSeam())
	ctx := tenantCtx(tenantA)
	template := mustPublish(t, api, tenantA, create(t, api, tenantA, "retired-template", spec{}))
	_, err := api.Retire(ctx, template.Token, person)
	require.NoError(t, err)

	// The old candidate loader bound (id, version) for each retired intent, plus
	// the tenant. At this size PG's extended query protocol refuses the statement.
	require.NoError(t, st.raw(`WITH history AS (
		INSERT INTO intents (tenant_id, token, name, owner, lifecycle, published_version)
		SELECT ?, 'retired-' || n, 'Retired history', ?, 'RETIRED', 1
		FROM generate_series(1, 32768) AS n
		RETURNING id, tenant_id
	)
	INSERT INTO intent_versions
		(tenant_id, intent_id, version, spec, spec_digest, spec_schema, compiler_build,
		 group_token, group_version, point_key, class, published_by)
	SELECT h.tenant_id, h.id, 1, v.spec, v.spec_digest, v.spec_schema, v.compiler_build,
		v.group_token, v.group_version, v.point_key, v.class, v.published_by
	FROM history h CROSS JOIN intent_versions v
	WHERE v.intent_id = ? AND v.version = 1`, tenantA, person, template.ID))

	in := create(t, api, tenantA, "live", spec{})
	preview, err := api.Preview(ctx, in.DraftSpec.String, &in.Token)
	require.NoError(t, err)
	require.Equal(t, Eligible, preview.Eligibility)
	in = mustPublish(t, api, tenantA, in)
	in, err = api.ReplaceDraft(ctx, in.Token, string(doc(spec{value: "41"})), in.DraftDigest.String, person)
	require.NoError(t, err)
	mustPublish(t, api, tenantA, in)
	rolledBack, err := api.Rollback(ctx, in.Token, 1, person)
	require.NoError(t, err)
	require.EqualValues(t, 3, rolledBack.PublishedVersion.Int32)
}

func sqlState(err error) string {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		return pg.Code
	}
	return ""
}

// The suite really runs as the runtime role, and that role cannot do what the manifest withholds:
// rewrite or delete a version, delete an intent, rewrite an event's facts, or truncate anything.
// It may redact an event's note. The control runs the same statements as the owner, where they
// succeed: the refusals are the grants', not the statements'.
func TestTheRuntimeRoleCannotRewriteHistory(t *testing.T) {
	f := newPGFixture(t)
	m := f.serve()
	api := NewApi(m, newStoreSeam())
	in := mustPublish(t, api, tenantA, create(t, api, tenantA, "history", spec{}))

	var who struct{ CurrentUser, SessionUser string }
	require.NoError(t, m.Database.Raw(`SELECT current_user AS current_user, session_user AS session_user`).Scan(&who).Error)
	require.Equal(t, f.role, who.CurrentUser)
	require.Equal(t, f.role, who.SessionUser)

	forbidden := []string{
		`UPDATE intent_versions SET spec = '{}'`,
		`DELETE FROM intent_versions`,
		`DELETE FROM intents`,
		`UPDATE intent_events SET kind = 'REWRITTEN'`,
		`UPDATE intent_events SET at = now()`,
		`DELETE FROM intent_events`,
		`TRUNCATE intents`,
		`TRUNCATE audit_events`,
		`DELETE FROM purged_tenants`,
	}
	role := f.asRole()
	for _, stmt := range forbidden {
		err := role.Exec(stmt).Error
		require.Error(t, err, stmt)
		require.Equal(t, "42501", sqlState(err), "%s: %v", stmt, err)
	}
	require.NoError(t, role.Exec(`UPDATE intent_events SET note = 'redacted', note_redacted_at = now() WHERE intent_id = ?`, int64(in.ID)).Error,
		"the note columns are the one thing the role may rewrite")

	// Control: the owner can do every one of them, so the refusals above are privilege refusals.
	owner := f.asOwner()
	for _, stmt := range forbidden {
		err := owner.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec(stmt).Error; err != nil {
				return err
			}
			return errRollback // undo it: the control only needs to show it was allowed
		})
		require.ErrorIs(t, err, errRollback, stmt)
	}
}

var errRollback = errors.New("rolled back on purpose")

// Every table the chain creates has a manifest entry, and every entry names a table. rdb's own
// checks see only the second direction.
func TestEveryTableHasAGrantAndEveryGrantATable(t *testing.T) {
	f := newPGFixture(t)
	var tables []string
	require.NoError(t, f.asOwner().Raw(`SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = ? AND c.relkind IN ('r','p') ORDER BY 1`, schema.Area).Scan(&tables).Error)
	require.Contains(t, tables, "intents", "premise: the chain was applied")
	ungranted, unknown := schema.ManifestCoverage(tables, schema.RuntimeGrants)
	require.Empty(t, ungranted, "tables the runtime role was given nothing on")
	require.Empty(t, unknown, "grants naming no table")
}

// Two pods publish two intents on one subject whose targets overlap, at once. Each Phase A sees
// the other unpublished and decides to publish; Phase B, under the tenant lock, lets exactly one
// through and refuses the other CONFLICT, because its candidate group moved.
func TestTwoPodsPublishingOverlappingIntentsWriteOneVersion(t *testing.T) {
	f := newPGFixture(t)
	seam := newStoreSeam()
	seam.overlap("g-x", "g-y")
	podX, podY := NewApi(f.serve(), seam), NewApi(f.serve(), seam)
	x := create(t, podX, tenantA, "x", spec{group: "g-x", value: "40"})
	y := create(t, podY, tenantA, "y", spec{group: "g-y", value: "41"})

	var barrier sync.WaitGroup
	barrier.Add(2)
	both := func() { barrier.Done(); barrier.Wait() }
	podX.betweenPhases, podY.betweenPhases = both, both

	errs := make([]error, 2)
	var done sync.WaitGroup
	done.Add(2)
	go func() { defer done.Done(); _, errs[0] = publish(t, podX, tenantA, x) }()
	go func() { defer done.Done(); _, errs[1] = publish(t, podY, tenantA, y) }()
	done.Wait()

	var ok, conflicts int
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case CodeOf(err) == CodeConflict:
			conflicts++
		default:
			t.Fatalf("unexpected refusal: %v", err)
		}
	}
	require.Equal(t, 1, ok)
	require.Equal(t, 1, conflicts)
	require.Len(t, append(versionsOf(t, podX, tenantA, "x"), versionsOf(t, podX, tenantA, "y")...), 1)
}

// A candidate that another pod changes while this pod's publish is between its phases moves the
// candidate group, and Phase B, re-reading it under the tenant lock, refuses CONFLICT with nothing
// written. Each pod has its own pool and its own admission state, so nothing in memory orders them:
// only the database does. Asked again, the publish decides over the new group and commits.
func TestACandidateChangedOnAnotherPodBetweenPhasesIsAConflict(t *testing.T) {
	f := newPGFixture(t)
	seam := newStoreSeam()
	podX, podY := NewApi(f.serve(), seam), NewApi(f.serve(), seam)
	y := mustPublish(t, podY, tenantA, create(t, podY, tenantA, "y", spec{group: "g-y", value: "41"}))
	x := create(t, podX, tenantA, "x", spec{group: "g-x", value: "40"})

	podX.betweenPhases = func() {
		podX.betweenPhases = nil
		_, err := podY.Suspend(tenantCtx(tenantA), y.Token, nil, person)
		require.NoError(t, err)
	}
	_, err := publish(t, podX, tenantA, x)
	require.Equal(t, CodeConflict, CodeOf(err), "%v", err)
	require.Empty(t, versionsOf(t, podX, tenantA, "x"), "nothing written on a conflict")
	require.Equal(t, x.Epoch, reread(t, podX, tenantA, "x").Epoch, "no epoch bump on a conflict")

	mustPublish(t, podX, tenantA, reread(t, podX, tenantA, "x"))
	require.Len(t, versionsOf(t, podX, tenantA, "x"), 1)
}

// holdLock holds an advisory transaction lock, or a table lock, in another session until the
// returned release is called.
func holdLock(t *testing.T, db *gorm.DB, stmt string, args ...any) (release func()) {
	t.Helper()
	tx := db.Begin()
	require.NoError(t, tx.Error)
	require.NoError(t, tx.Exec(stmt, args...).Error)
	var once sync.Once
	release = func() { once.Do(func() { _ = tx.Rollback().Error }) }
	t.Cleanup(release)
	return release
}

// Every lifecycle writer takes the tenant's intent lock, and waits for it no longer than the
// lock timeout: while another session holds it, each is refused CONFLICT promptly. Another
// tenant's lock blocks nothing. Removing the lock from any writer turns its row green-to-red.
func TestEveryWriterTakesTheTenantLockAndWaitsBoundedly(t *testing.T) {
	f := newPGFixture(t)
	seam := newStoreSeam()
	api := NewApi(f.serve(), seam)
	api.LockTimeout = 300 * time.Millisecond
	shadow := mustPublish(t, api, tenantA, create(t, api, tenantA, "shadow", spec{key: "k1"}))
	suspended := mustPublish(t, api, tenantA, create(t, api, tenantA, "suspended", spec{key: "k2"}))
	_, err := api.Suspend(tenantCtx(tenantA), suspended.Token, nil, person)
	require.NoError(t, err)
	draft := create(t, api, tenantA, "draft", spec{key: "k3"})
	ctx := tenantCtx(tenantA)

	type writer struct {
		name string
		run  func() error
	}
	writers := []writer{
		{"create", func() error {
			_, err := api.Create(ctx, CreateRequest{Token: "new", Name: "n", Spec: string(doc(spec{key: "k4"}))}, person)
			return err
		}},
		{"replaceDraft", func() error {
			cur := reread(t, api, tenantA, draft.Token)
			_, err := api.ReplaceDraft(ctx, draft.Token, string(doc(spec{key: "k3", value: "50"})), cur.DraftDigest.String, person)
			return err
		}},
		{"publish", func() error { _, err := publish(t, api, tenantA, reread(t, api, tenantA, draft.Token)); return err }},
		{"suspend", func() error { _, err := api.Suspend(ctx, shadow.Token, nil, person); return err }},
		{"resume", func() error { _, err := api.Resume(ctx, suspended.Token, person); return err }},
		{"retire", func() error { _, err := api.Retire(ctx, shadow.Token, person); return err }},
	}
	super := f.asSuper()
	release := holdLock(t, super, `SELECT pg_advisory_xact_lock(hashtextextended(?, 0))`, lockKey(tenantA))
	for _, w := range writers {
		start := time.Now()
		err := w.run()
		require.Equal(t, CodeConflict, CodeOf(err), "%s while the tenant lock is held: %v", w.name, err)
		require.Less(t, time.Since(start), 3*time.Second, "%s waited past its bound", w.name)
	}
	release()

	// Another tenant's lock does not block this tenant; with nothing held, every writer runs.
	releaseB := holdLock(t, super, `SELECT pg_advisory_xact_lock(hashtextextended(?, 0))`, lockKey(tenantB))
	defer releaseB()
	for _, w := range writers {
		require.NoError(t, w.run(), w.name)
	}
}

// The lock timeout is in force BEFORE the erasure-fence read, which is the transaction's first
// statement that can wait: with the fence table locked by another session, a write is refused
// CONFLICT within its bound instead of waiting for the lock to be released.
func TestTheFenceReadIsInsideTheLockBound(t *testing.T) {
	f := newPGFixture(t)
	api := NewApi(f.serve(), newStoreSeam())
	api.LockTimeout = 300 * time.Millisecond
	in := create(t, api, tenantA, "fenced-read", spec{})

	release := holdLock(t, f.asSuper(), `LOCK TABLE purged_tenants IN ACCESS EXCLUSIVE MODE`)
	// Release well after the bound, so a write that is not bounded before the fence read waits
	// for this, and the elapsed time shows it.
	timer := time.AfterFunc(5*time.Second, release)
	defer timer.Stop()
	start := time.Now()
	_, err := api.Suspend(tenantCtx(tenantA), in.Token, nil, person)
	elapsed := time.Since(start)
	require.Equal(t, CodeConflict, CodeOf(err), "%v", err)
	require.Less(t, elapsed, 3*time.Second, "the fence read waited past the lock bound")
}
