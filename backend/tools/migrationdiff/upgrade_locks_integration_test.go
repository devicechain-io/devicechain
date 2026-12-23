// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Start at the real predecessor. Use a separate database per case: these
// tests keep writing across DDL commits and deliberately interrupt one.
func upgradeStep(t *testing.T, areaName, id string) (*gorm.DB, *gormigrate.Migration) {
	t.Helper()
	for _, a := range areas {
		if a.name != areaName {
			continue
		}
		for i, m := range a.migrations {
			if m.ID == id {
				db, apply := newUpgradeDatabase(t, areaName)
				require.NoError(t, apply(t.Context(), a.migrations[:i]))
				return db, m
			}
		}
	}
	t.Fatalf("missing %s migration %s", areaName, id)
	return nil, nil
}

func newUpgradeDatabase(t *testing.T, areaName string) (*gorm.DB, func(context.Context, []*gormigrate.Migration) error) {
	t.Helper()
	host, port := os.Getenv("DC_IT_PGHOST"), 5432
	if host == "" {
		host = "127.0.0.1"
	}
	if p := os.Getenv("DC_IT_PGPORT"); p != "" {
		n, err := strconv.Atoi(p)
		require.NoError(t, err)
		port = n
	}
	admin, err := openDatabase(host, port, "postgres", "postgres", "postgres")
	require.NoError(t, err)
	name := fmt.Sprintf("upgrade%d", time.Now().UnixNano())
	require.NoError(t, admin.Exec("CREATE DATABASE "+name).Error)
	t.Cleanup(func() {
		defer closeDatabase(admin)
		require.NoError(t, admin.Exec("DROP DATABASE "+name+" WITH (FORCE)").Error)
	})
	dsn := fmt.Sprintf(`host=%s port=%d user=postgres password=postgres dbname=%s sslmode=disable search_path='"%s"'`, host, port, name, areaName)
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	t.Cleanup(func() { closeDatabase(db) })
	return db.WithContext(t.Context()), func(ctx context.Context, migrations []*gormigrate.Migration) error {
		return migrateSome(ctx, areaName, migrations, host, port, "postgres", "postgres", name)
	}
}

type writerSample struct {
	at              time.Time
	PID             int `gorm:"column:pid"`
	Event, Blockers string
}

// Use one autocommit snapshot per tick. Keep a single row per writer even
// when several backends block it, including sessions ahead in the lock queue.
const writerActivity = `SELECT w.pid, coalesce(w.wait_event_type || '/' || w.wait_event, w.state) AS event,
 coalesce((SELECT string_agg(format('%s [%s] %s', p.pid, b.wait_event, b.query), ', ' ORDER BY p.pid)
 FROM unnest(pg_blocking_pids(w.pid)) p(pid)
 LEFT JOIN pg_stat_activity b ON b.pid = p.pid), '') AS blockers
 FROM pg_stat_activity w WHERE w.pid IN ? AND w.state <> 'disabled'`

// samplingGap is a stretch of wall clock in which no sample of the old writers
// could be taken, from the start of the last good sample to the end of the
// first one after it.
type samplingGap struct{ from, to time.Time }

func (g samplingGap) overlaps(w oldWrite) bool { return w.start.Before(g.to) && w.end.After(g.from) }

// sampleOldWriters returns what it saw and every stretch it could not see. A
// gap does not fail the run by itself: a write's blocked time never exceeds
// its elapsed time, so a gap matters only to a write of one second or longer.
func sampleOldWriters(t *testing.T, observer *gorm.DB, pids []int, stop <-chan struct{}, last time.Time) (map[int][]writerSample, []samplingGap) {
	const interval = 25 * time.Millisecond
	var gaps []samplingGap
	tick := time.NewTicker(interval)
	defer tick.Stop()
	history := make(map[int][]writerSample)
	for {
		start := time.Now()
		var rows []writerSample
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		err := observer.WithContext(ctx).Raw(writerActivity, pids).Scan(&rows).Error
		cancel()
		end := time.Now()
		if err != nil || len(rows) != len(pids) {
			// A failed or partial sample is a gap, not a verdict.
			gaps = append(gaps, samplingGap{last, end})
			select {
			case <-stop:
				return history, gaps
			case <-tick.C:
			}
			continue
		}
		// From the previous query's start to this one's end is the longest
		// stretch a write could have gone unobserved.
		if end.Sub(last) > 5*interval {
			gaps = append(gaps, samplingGap{last, end})
		}
		last = start
		for _, row := range rows {
			if row.PID == 0 || row.Event == "" {
				t.Errorf("inconclusive: missing writer PID or activity in %+v", row)
				return nil, gaps
			}
			row.at = start.Add(end.Sub(start) / 2)
			history[row.PID] = append(history[row.PID], row)
		}
		select {
		case <-stop:
			if now := time.Now(); now.Sub(last) > 5*interval {
				gaps = append(gaps, samplingGap{last, now})
			}
			return history, gaps
		case <-tick.C:
		}
	}
}

// Allow about twice the longest observed CI write (5 s) for non-lock
// delays, but never let one write consume the 30 s migration deadline.
const oldWriteCap = 10 * time.Second
const oldWriterMigrationTimeout = 30 * time.Second

type oldWrite struct{ start, end time.Time }

func (w oldWrite) check(t *testing.T, pid int, samples []writerSample, gaps []samplingGap) time.Duration {
	elapsed := w.end.Sub(w.start)
	if elapsed >= time.Second {
		for _, gap := range gaps {
			if gap.overlaps(w) {
				t.Errorf("inconclusive: old writer pid=%d took %s and sampling had a gap of %s inside it", pid, elapsed, gap.to.Sub(gap.from))
				return 0
			}
		}
	}
	var blocked time.Duration
	var history strings.Builder
	var previous string
	for i, s := range samples {
		if s.at.After(w.end) {
			break
		}
		if s.at.Before(w.start) {
			continue
		}
		// Split the actual interval between adjacent samples at its
		// midpoint. Never charge another write on the same session.
		event := s.Event
		if s.Blockers != "" {
			event += " blocked by " + s.Blockers
			offset := s.at.Sub(w.start)
			from, to := time.Duration(0), elapsed
			if i > 0 {
				from = max(from, offset-s.at.Sub(samples[i-1].at)/2)
			}
			if i+1 < len(samples) {
				to = min(to, offset+samples[i+1].at.Sub(s.at)/2)
			}
			blocked += to - from
		}
		if elapsed >= time.Second && event != previous {
			fmt.Fprintf(&history, " +%s %s", s.at.Sub(w.start).Round(time.Millisecond), event)
			previous = event
		}
	}
	if elapsed >= time.Second {
		t.Logf("old writer pid=%d BEGIN through COMMIT %s, blocked %s, wait_event:%s", pid, elapsed, blocked, history.String())
	}
	if blocked >= time.Second || elapsed >= oldWriteCap {
		t.Errorf("old writer pid=%d blocked %s (limit 1s), elapsed %s (cap %s)", pid, blocked, elapsed, oldWriteCap)
	}
	return blocked
}

func longestGap(gaps []samplingGap) time.Duration {
	var longest time.Duration
	for _, g := range gaps {
		longest = max(longest, g.to.Sub(g.from))
	}
	return longest
}

// Three independent old sessions keep committing until the migration
// returns. Keep sampling through the last in-flight commit.
func underOldWrites(t *testing.T, db *gorm.DB, write string, run func()) {
	t.Helper()
	pool, err := db.DB()
	require.NoError(t, err)
	pin := func() *gorm.DB {
		conn, err := pool.Conn(t.Context())
		require.NoError(t, err)
		t.Cleanup(func() { conn.Close() })
		session := db.WithContext(t.Context())
		session.Statement.ConnPool = conn
		return session
	}
	observer := pin()
	writers := []*gorm.DB{pin(), pin(), pin()}
	pids := make([]int, len(writers))
	for i, writer := range writers {
		require.NoError(t, writer.Raw("SELECT pg_backend_pid()").Row().Scan(&pids[i]))
	}
	finished := make(chan struct{})
	type sampling struct {
		history map[int][]writerSample
		gaps    []samplingGap
	}
	sampled := make(chan sampling, 1)
	started := time.Now()
	go func() {
		history, gaps := sampleOldWriters(t, observer, pids, finished, started)
		sampled <- sampling{history, gaps}
	}()

	type result struct {
		count  int
		writes []oldWrite
		err    error
	}
	results := make([]result, len(writers))
	stop := make(chan struct{})
	ready := make(chan struct{}, len(writers))
	var done sync.WaitGroup
	for i, writer := range writers {
		done.Go(func() {
			r := &results[i]
			for {
				// Leave room to observe an over-cap COMMIT before canceling
				// the connection, which would lose the backend's activity.
				ctx, cancel := context.WithTimeout(t.Context(), oldWriterMigrationTimeout)
				start := time.Now()
				r.err = writer.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
					if err := tx.Exec(write, i+1).Error; err != nil {
						return err
					}
					// Hold compatible writes across each other's commits. There
					// should be no need for the migration to find a quiet gap.
					time.Sleep(20 * time.Millisecond)
					return nil
				})
				r.writes = append(r.writes, oldWrite{start, time.Now()})
				cancel()
				if r.count == 0 {
					ready <- struct{}{}
				}
				if r.err != nil {
					return
				}
				r.count++
				select {
				case <-stop:
					return
				default:
				}
			}
		})
	}
	defer func() {
		close(stop)
		done.Wait()
		close(finished)
		seen := <-sampled
		history := seen.history
		if len(seen.gaps) > 0 {
			t.Logf("%d sampling gaps over 125ms (longest %s); they matter only to a write of 1s or longer", len(seen.gaps), longestGap(seen.gaps))
		}
		for i, r := range results {
			if history != nil {
				var worst time.Duration
				for _, w := range r.writes {
					worst = max(worst, w.check(t, pids[i], history[pids[i]], seen.gaps))
				}
				t.Logf("pid=%d committed %d old writes, most time blocked per write %s", pids[i], r.count, worst)
			}
			if r.err != nil || r.count < 15 {
				t.Errorf("old writer committed %d writes (want at least 15), error: %v", r.count, r.err)
			}
		}
	}()
	for range writers {
		<-ready
	}
	run()
}

const oldSwap = `INSERT INTO device_replacements
 (tenant_id,device_id,occurred_time,retired_credential_tokens,new_credential_token,new_credential_type)
 VALUES ('old',?,now(),'[]','minted','SECRET')`

const oldCredentialEdit = `UPDATE device_credentials SET updated_at=clock_timestamp() WHERE tenant_id='old' AND id=?`

func TestUpgradeUnderOldWriters(t *testing.T) {
	// A transaction outliving ALL the old attempts, plus a stream of other
	// writers compatible with that transaction (but not the DDL).
	const requestWrite = `INSERT INTO iam_control_activation_requests
 (tenant_id,incarnation,placement_group,placement_epoch,epoch,revision,request_id,target,
 expected_revision,expected_effective_revision,request_hash,actor,reason,phase,proof_round,
 lease_generation,created_at,updated_at)
 VALUES ('live'||?::int,1,0,0,1,2,'request','SHADOW',0,1,sha256(''), 'a','r','PREPARE',1,0,now(),now())
 ON CONFLICT (tenant_id,incarnation,request_id) DO UPDATE SET updated_at=clock_timestamp()`
	const holdWrite = `INSERT INTO control_delivery_holds (tenant_id,incarnation,epoch,binding_hash)
 VALUES ('live'||?::int,1,1,sha256('')) ON CONFLICT (tenant_id) DO UPDATE SET binding_hash=excluded.binding_hash`
	const purgeHolds = `DELETE FROM control_delivery_holds WHERE tenant_id='gone'||?::int`
	for _, tc := range []struct {
		name, area, id, seed, holder, write string
		replay                              bool
	}{
		{"inventory", "device-management", "20270406000002",
			`INSERT INTO devices(id,tenant_id,token) SELECT i,'old','dev'||i FROM generate_series(1,4) i`,
			oldSwap, oldSwap, false},
		{"veto", "device-management", "20270412000033",
			`INSERT INTO devices(id,tenant_id,token) SELECT i,'old','dev'||i FROM generate_series(1,4) i`,
			oldSwap, `DELETE FROM device_replacements WHERE tenant_id='gone'||?::int`, false},
		{"prior-renewals", "device-management", "20270407000001",
			`INSERT INTO devices(id,tenant_id,token) VALUES (1,'old','dev');
    INSERT INTO device_credentials(id,tenant_id,device_id,token,credential_type,credential_id)
    SELECT i,'old',1,'c'||i,'SECRET','id'||i FROM generate_series(1,3) i`,
			`DELETE FROM device_certificate_renewals WHERE tenant_id='gone'||?::int`, `DELETE FROM device_certificate_renewals WHERE tenant_id='gone'||?::int`, false},
		{"generation", "device-management", "20270414000201",
			`INSERT INTO devices(id,tenant_id,token) VALUES (1,'old','dev');
 INSERT INTO device_credentials(id,tenant_id,device_id,token,credential_type,credential_id)
 SELECT i,'old',1,'c'||i,'SECRET','id'||i FROM generate_series(1,4) i`,
			oldCredentialEdit, oldCredentialEdit, false},
		{"prior-credentials", "device-management", "20270407000001",
			`INSERT INTO devices(id,tenant_id,token) VALUES (1,'old','dev');
    INSERT INTO device_credentials(id,tenant_id,device_id,token,credential_type,credential_id)
    SELECT i,'old',1,'c'||i,'SECRET','id'||i FROM generate_series(1,4) i`,
			oldCredentialEdit, oldCredentialEdit, false},
		{"prior-replacements", "device-management", "20270407000001",
			`INSERT INTO devices(id,tenant_id,token) SELECT i,'old','dev'||i FROM generate_series(1,4) i`, oldSwap, oldSwap, false},
		{"fleet", "device-management", "20270411000001",
			`INSERT INTO fleet_operation_lines(id,tenant_id,operation_id,ordinal,posting)
   SELECT i,'old',1,i,'PLANNED' FROM generate_series(1,4) i`,
			`UPDATE fleet_operation_lines SET attempts=attempts+1 WHERE id=?`, `UPDATE fleet_operation_lines SET attempts=attempts+1 WHERE id=?`, false},
		{"promotion", "automation", "20270405000121",
			`INSERT INTO intents(id,tenant_id,token,name,owner,lifecycle) SELECT i,'old','i'||i,'draft','author','DRAFT' FROM generate_series(1,4) i`,
			`UPDATE intents SET draft_digest='edit' WHERE id=?`, `UPDATE intents SET draft_digest=clock_timestamp()::text WHERE id=?`, false},
		// v1.18 has no boot writer. Its direct-column sweep still DELETEs here.
		{"publisher", "command-delivery", "20270414000001", "",
			`DELETE FROM command_shadow_boots WHERE tenant_id='gone'||?::int`, `DELETE FROM command_shadow_boots WHERE tenant_id='gone'||?::int`, false},
		// The v1.18 sweep can see requests as soon as the preceding ID commits.
		// A lost marker also exposes the child and both owners' recovery tables.
		{"requests", "user-management", "20270405000102", "",
			`DELETE FROM iam_control_activation_requests WHERE tenant_id='gone'||?::int`, requestWrite, false},
		{"receipts-replay", "user-management", "20270405000102", "",
			`DELETE FROM iam_control_activation_receipts WHERE tenant_id='gone'||?::int`, requestWrite, true},
		{"device-replay", "device-management", "20270410000031", "", purgeHolds, holdWrite, true},
		{"command-replay", "command-delivery", "20270410000032", "", purgeHolds, holdWrite, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, m := upgradeStep(t, tc.area, tc.id)
			if tc.name == "publisher" {
				// Observe the CREATE itself, independent of disk or runner speed.
				require.NoError(t, db.Exec(`CREATE FUNCTION check_publisher_create_lock() RETURNS event_trigger LANGUAGE plpgsql AS $$
BEGIN
 IF EXISTS (SELECT FROM pg_locks WHERE pid=pg_backend_pid() AND granted
 AND relation='"command-delivery".command_shadow_boots'::regclass
 AND mode IN ('ShareLock','ShareRowExclusiveLock','ExclusiveLock','AccessExclusiveLock')) THEN
   RAISE EXCEPTION 'publisher CREATE holds a writer-blocking lock on command_shadow_boots';
 END IF;
END $$;
CREATE EVENT TRIGGER check_publisher_create_lock ON ddl_command_end
 WHEN TAG IN ('CREATE TABLE') EXECUTE FUNCTION check_publisher_create_lock()`).Error)
			}
			if tc.replay {
				// Commit the DDL without gormigrate recording the ID.
				require.NoError(t, m.Migrate(db))
			}
			if tc.seed != "" {
				require.NoError(t, db.Exec(tc.seed).Error)
			}
			held := db.Begin()
			defer held.Rollback()
			require.NoError(t, held.Exec(tc.holder, 4).Error)
			underOldWrites(t, db, tc.write, func() {
				ctx, cancel := context.WithTimeout(t.Context(), oldWriterMigrationTimeout)
				defer cancel()
				done := make(chan error, 1)
				go func() { done <- m.Migrate(db.WithContext(ctx)) }()
				select {
				case err := <-done:
					t.Fatalf("migration ended while blocked: %v", err)
				case <-time.After(4500 * time.Millisecond):
				}
				require.NoError(t, held.Commit().Error)
				require.NoError(t, <-done)
			})
		})
	}
}

// Lose the answer AFTER Postgres commits, including the separately committed
// automation table creations. No hook in a production migration is needed.
var errAfterCommit = errors.New("interrupted after commit")

type interruptPool struct {
	*sql.DB
	remaining int
	guarded   int
	staging   bool
}
type interruptTx struct {
	*sql.Tx
	pool *interruptPool
}

func (p *interruptPool) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	tx, err := p.DB.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &interruptTx{tx, p}, nil
}

func (p *interruptPool) ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error) {
	r, err := p.DB.ExecContext(ctx, q, args...)
	if err == nil && strings.HasPrefix(q, "CREATE TABLE") {
		if !p.staging {
			err = errAfterCommit
		}
		p.staging = false
	}
	return r, err
}

func (tx interruptTx) Commit() error {
	if tx.pool.staging {
		tx.pool.staging = false
		return tx.Tx.Commit()
	}
	// A replayable DDL commit must have drained vacuum and acquired
	// the requested mode. Only the backfill commits without DDL locks.
	var locks int
	if err := tx.QueryRow(`SELECT count(DISTINCT a.relation) FROM pg_locks a JOIN pg_locks b USING (pid,relation)
 WHERE a.pid=pg_backend_pid() AND a.mode='ShareUpdateExclusiveLock'
 AND b.mode IN ('ShareRowExclusiveLock','AccessExclusiveLock') AND a.granted AND b.granted`).Scan(&locks); err != nil {
		return err
	}
	if locks != tx.pool.guarded {
		_ = tx.Tx.Rollback()
		return fmt.Errorf("guarded %d tables at commit, want %d", locks, tx.pool.guarded)
	}
	tx.pool.guarded = 0
	if err := tx.Tx.Commit(); err != nil {
		return err
	}
	tx.pool.remaining--
	if tx.pool.remaining == 0 {
		return errAfterCommit
	}
	return nil
}

func interruptCommit(t *testing.T, db *gorm.DB, m *gormigrate.Migration, nth int) error {
	pool, err := db.DB()
	if err != nil {
		return err
	}
	interrupted := db.WithContext(t.Context())
	guarded := 1
	if m.ID == "20270407000001" {
		guarded = 3
	}
	if m.ID == "20270414000001" {
		guarded = 2
	}
	staging := m.ID == "20270406000002" || m.ID == "20270412000033" || m.ID == "20270414000001"
	interrupted.Statement.ConnPool = &interruptPool{pool, nth, guarded, staging}
	return m.Migrate(interrupted)
}

func TestUpgradeLostStorageCommit(t *testing.T) {
	for _, tc := range []struct{ area, id, table string }{
		{"command-delivery", "20270405000110", "command_dispatch_gates"},
		{"command-delivery", "20270414000001", "command_shadow_publishers"},
		{"device-management", "20270406000002", "device_esim"},
		{"device-management", "20270412000033", "unit_replacements"},
		{"user-management", "20270410000011", "iam_control_policy_epoch_version"},
		{"user-management", "20270410000041", "iam_control_placement_intervals"},
	} {
		t.Run(tc.table, func(t *testing.T) {
			db, m := upgradeStep(t, tc.area, tc.id)
			pool, err := db.DB()
			require.NoError(t, err)
			interrupted := db.WithContext(t.Context())
			interrupted.Statement.ConnPool = &interruptPool{DB: pool, remaining: 1}
			require.ErrorIs(t, m.Migrate(interrupted), errAfterCommit)
			require.True(t, db.Migrator().HasTable(tc.table))
			require.NoError(t, m.Migrate(db))
		})
	}
}

func TestUpgradeLostCommit(t *testing.T) {
	for _, tc := range []struct {
		area, id, check string
		commits         int
	}{
		{"device-management", "20270414000201", `SELECT EXISTS(SELECT FROM pg_attribute WHERE attrelid='device_credentials'::regclass AND attname='replacement_generation')`, 1},
		{"device-management", "20270406000002", `SELECT EXISTS(SELECT FROM pg_trigger WHERE tgname='clear_esim_after_replacement')`, 1},
		{"device-management", "20270411000001", `SELECT count(*)=2 FROM pg_attribute WHERE attrelid='fleet_operation_lines'::regclass AND attname IN ('last_error_at','last_error_attempt')`, 1},
		{"device-management", "20270412000033", `SELECT EXISTS(SELECT FROM pg_trigger WHERE tgname='block_unprepared_replacement' AND tgenabled='A')`, 1},
		{"automation", "20270405000121", `SELECT EXISTS(SELECT FROM pg_trigger WHERE tgname='intent_draft_authors')`, 4},
		{"command-delivery", "20270414000001", `SELECT EXISTS(SELECT FROM pg_trigger WHERE tgname='dc_protect_publisher')`, 1},
	} {
		t.Run(tc.id, func(t *testing.T) {
			db, m := upgradeStep(t, tc.area, tc.id)
			for i := range tc.commits {
				require.ErrorIs(t, interruptCommit(t, db, m, 1), errAfterCommit, "commit %d", i+1)
				writeAfterUpgradeCommit(t, db, tc.id, i)
			}
			var ok bool
			require.NoError(t, db.Raw(tc.check).Row().Scan(&ok))
			require.True(t, ok, "final DDL did not commit")
			require.NoError(t, m.Migrate(db))
		})
	}
}

// Each old operation and its new counterpart commits on the interrupted
// catalog. Before promotion grants, both versions can still edit drafts.
func writeAfterUpgradeCommit(t *testing.T, db *gorm.DB, id string, cut int) {
	t.Helper()
	switch id {
	case "20270406000002", "20270412000033":
		require.NoError(t, db.Exec(`INSERT INTO devices(id,tenant_id,token) VALUES (1,'old','dev')`).Error)
		if id == "20270406000002" {
			require.NoError(t, db.Exec(`INSERT INTO device_esim (tenant_id,device_id,source,observed_at) VALUES ('old',1,'api',now())`).Error)
			require.NoError(t, db.Exec(oldSwap, 1).Error)
			var left int
			require.NoError(t, db.Raw("SELECT count(*) FROM device_esim").Row().Scan(&left))
			require.Zero(t, left)
		} else {
			require.Equal(t, "23514", rdb.SQLState(db.Exec(oldSwap, 1).Error))
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				if err := tx.Exec(`SET LOCAL devicechain.replacement_operation='op';
 INSERT INTO unit_replacements(tenant_id,operation,device_id,expected,actor,prepared_at,commands_closed,updates_closed,qualified_xid)
 VALUES ('old','op',1,0,'actor',now(),now(),now(),pg_current_xact_id()::text)`).Error; err != nil {
					return err
				}
				return tx.Exec(oldSwap, 1).Error
			}))
		}
	case "20270414000201":
		require.NoError(t, db.Exec(`INSERT INTO devices(id,tenant_id,token) VALUES (1,'old','dev');
 INSERT INTO device_credentials(tenant_id,device_id,token,credential_type,credential_id) VALUES ('old',1,'a','SECRET','a');
 INSERT INTO device_credentials(tenant_id,device_id,token,credential_type,credential_id,replacement_generation) VALUES ('old',1,'b','SECRET','b',1)`).Error)
	case "20270411000001":
		require.NoError(t, db.Exec(`INSERT INTO fleet_operation_lines(tenant_id,operation_id,ordinal,posting) VALUES ('old',1,1,'PLANNED');
 UPDATE fleet_operation_lines SET attempts=1,last_error_at=now(),last_error_attempt=1 WHERE tenant_id='old'`).Error)
	case "20270405000121":
		if cut == 0 {
			require.NoError(t, db.Exec(`INSERT INTO intents(id,tenant_id,token,name,owner,lifecycle) VALUES (1,'old','i','draft','author','DRAFT')`).Error)
		}
		require.NoError(t, db.Exec(`UPDATE intents SET draft_digest='edit' WHERE id=1;
 INSERT INTO intent_actuation_policies(tenant_id,enabled,generation,installation,changed_at,changed_by)
 VALUES ('old',false,1,'demo',now(),'author') ON CONFLICT(tenant_id) DO UPDATE SET generation=intent_actuation_policies.generation+1`).Error)
	case "20270414000001":
		require.NoError(t, db.Exec(`INSERT INTO command_shadow_boots VALUES ('b','p','uid','n','rel','b',now(),NULL);
 INSERT INTO command_shadow_publishers VALUES ('b','uid','node','container',now(),now(),NULL);
 DELETE FROM command_shadow_boots WHERE boot_id='b'`).Error)
	}
}

// Frozen copies of the two original updates, run over an independent
// before-image with the same intervening v1.18 disable.
const originalPriorUpdates = `UPDATE ref_credentials c SET prior_unit = true
  FROM (SELECT DISTINCT ON (device_id) tenant_id, device_id, occurred_time, new_credential_token
          FROM ref_replacements ORDER BY device_id, id DESC) r
  LEFT JOIN ref_credentials minted
    ON minted.tenant_id = r.tenant_id AND minted.device_id = r.device_id AND minted.token = r.new_credential_token
 WHERE c.tenant_id = r.tenant_id AND c.device_id = r.device_id AND NOT c.prior_unit
   AND c.token <> r.new_credential_token
   AND CASE WHEN minted.id IS NULL THEN c.created_at < r.occurred_time ELSE c.id < minted.id END;
 UPDATE ref_replacements r SET prior_unit_enabled = true
 WHERE NOT r.prior_unit_enabled
   AND r.id = (SELECT max(id) FROM ref_replacements l WHERE l.device_id = r.device_id)
   AND EXISTS (SELECT 1 FROM ref_credentials c
                WHERE c.tenant_id = r.tenant_id AND c.device_id = r.device_id AND c.prior_unit AND c.enabled
                  AND c.deleted_at IS NULL)`

func TestUpgradePriorUnitEveryCommit(t *testing.T) {
	db, m := upgradeStep(t, "device-management", "20270407000001")
	require.NoError(t, db.Exec(`
 INSERT INTO devices(id,tenant_id,token) SELECT i,'old','dev'||i FROM generate_series(1,5) i;
 INSERT INTO device_credentials(id,tenant_id,device_id,token,credential_type,credential_id,created_at,enabled,deleted_at)
 SELECT i,'old',case when i<=300 then 1 when i<=510 then 2 when i<=512 then 3 when i<=514 then 4 else 5 end,
 'c'||i,'SECRET','id'||i,'2023-01-01',i<>513,case when i=509 then now() end FROM generate_series(1,515) i;
 INSERT INTO device_replacements(tenant_id,device_id,occurred_time,retired_credential_tokens,new_credential_token,new_credential_type)
 VALUES ('old',1,'2024-01-01','[]','c5','SECRET'), ('old',1,'2025-01-01','[]','c299','SECRET'),
 ('old',2,'2025-01-01','[]','deleted','SECRET'), ('old',3,'2025-01-01','[]','c512','SECRET'),
 ('old',4,'2025-01-01','[]','c514','SECRET');
 UPDATE device_credentials SET created_at='2026-01-01' WHERE id=510;`).Error)
	// The first commit must leave all six triggers usable at once.
	require.ErrorIs(t, interruptCommit(t, db, m, 1), errAfterCommit)
	var n int
	require.NoError(t, db.Raw(`SELECT count(*) FROM pg_trigger WHERE tgname IN
 ('move_prior_unit_credential','release_prior_unit','release_deleted_prior_unit',
 'flag_prior_unit_enabled','inherit_prior_unit','mark_prior_unit_credentials')`).Row().Scan(&n))
	require.Equal(t, 6, n)
	require.NoError(t, db.Exec(`
 UPDATE device_replacements SET prior_unit_released_at='2024-12-31' WHERE id=1;
 INSERT INTO device_credentials(id,tenant_id,device_id,token,credential_type,credential_id,prior_unit)
 VALUES (516,'old',5,'new','SECRET','new',false);
 CREATE FUNCTION pause_marks() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN PERFORM pg_advisory_xact_lock(725411); RETURN NULL; END; $$;
 CREATE TRIGGER pause_marks BEFORE UPDATE OF prior_unit ON device_credentials FOR EACH STATEMENT EXECUTE FUNCTION pause_marks();
 CREATE TABLE ref_credentials AS SELECT * FROM device_credentials;
 CREATE TABLE ref_replacements AS SELECT * FROM device_replacements;`).Error)
	// Disable device 3's only historical credential after the first UPDATE
	// took its snapshot, before it locks that row. The release time stays NULL.
	held := db.Begin()
	defer held.Rollback()
	require.NoError(t, held.Exec("SELECT pg_advisory_xact_lock(725411)").Error)
	done := make(chan error, 1)
	go func() { done <- interruptCommit(t, db, m, 2) }()
	waitForBackfill(t, held, 5*time.Second)
	require.NoError(t, held.Exec(`UPDATE device_credentials SET enabled=false WHERE id=511;
 UPDATE ref_credentials SET enabled=false WHERE id=511;`+originalPriorUpdates).Error)
	require.NoError(t, held.Commit().Error)
	// A kill after the backfill but before the marker repeats both transactions.
	require.ErrorIs(t, <-done, errAfterCommit)
	for range 2 {
		var same bool
		require.NoError(t, db.Raw(`SELECT NOT EXISTS (
 SELECT FROM ref_credentials a FULL JOIN device_credentials b USING(id)
 WHERE a.prior_unit IS DISTINCT FROM b.prior_unit OR a.id IS NULL OR b.id IS NULL)
 AND NOT EXISTS (
 SELECT FROM ref_replacements a FULL JOIN device_replacements b USING(id)
 WHERE a.prior_unit_enabled IS DISTINCT FROM b.prior_unit_enabled
 OR a.prior_unit_released_at IS DISTINCT FROM b.prior_unit_released_at
 OR a.id IS NULL OR b.id IS NULL)`).Row().Scan(&same))
		require.True(t, same, "marks, flags or release times differ from the original")
		require.NoError(t, db.Exec(oldCredentialEdit, 1).Error)
		require.NoError(t, db.Exec(`UPDATE device_credentials SET prior_unit=false WHERE id=516`).Error)
		require.NoError(t, m.Migrate(db))
	}
}

// Stop the second UPDATE after both devices' credentials have been marked,
// while the first UPDATE's row locks are still held. The sequence counts
// actual attempts even when the transaction rolls back.
func TestUpgradePriorUnitBackfill(t *testing.T) {
	for _, schedule := range []string{"disable", "deadlock", "row-timeout", "kill"} {
		t.Run(schedule, func(t *testing.T) {
			db, m := upgradeStep(t, "device-management", "20270407000001")
			require.NoError(t, db.Exec(`INSERT INTO devices(id,tenant_id,token) VALUES (1,'old','a'),(2,'old','b');
 INSERT INTO device_credentials(id,tenant_id,device_id,token,credential_type,credential_id,created_at)
 SELECT i,'old',(i+1)/2,'c'||i,'SECRET','id'||i,'2023-01-01' FROM generate_series(1,4) i;
 INSERT INTO device_replacements(tenant_id,device_id,occurred_time,retired_credential_tokens,new_credential_token,new_credential_type)
 VALUES ('old',1,'2025-01-01','[]','c2','SECRET'), ('old',2,'2025-01-01','[]','c4','SECRET');
 CREATE SEQUENCE attempts;
 CREATE FUNCTION pause_flag() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN
   -- Ignore the nested release trigger fired by the old writer.
   IF pg_trigger_depth()>1 THEN RETURN NULL; END IF;
   IF nextval('attempts')=1 THEN PERFORM pg_advisory_xact_lock(725411); END IF;
   RETURN NULL;
 END; $$;
 CREATE TRIGGER pause_flag BEFORE UPDATE ON device_replacements FOR EACH STATEMENT EXECUTE FUNCTION pause_flag()`).Error)
			held := db.Begin()
			defer held.Rollback()
			require.NoError(t, held.Exec("SET LOCAL deadlock_timeout='10s'; SELECT pg_advisory_xact_lock(725411)").Error)
			ctx := rdb.WithMigrationLockBudget(t.Context(), 500*time.Millisecond)
			done := make(chan error, 1)
			go func() { done <- m.Migrate(db.WithContext(ctx)) }()
			pid := waitForBackfill(t, held, 5*time.Second)
			wantAttempts, wantFlags := 2, 2
			switch schedule {
			case "disable":
				// A v1.18 edit of A must wait until B is flagged too. Only
				// then can the same writer disable B's last prior credential.
				wantAttempts, wantFlags = 1, 1
				writer := make(chan error, 1)
				go func() {
					if err := db.Exec(oldCredentialEdit, 1).Error; err != nil {
						writer <- err
						return
					}
					writer <- db.Exec("UPDATE device_credentials SET enabled=false WHERE id=3").Error
				}()
				require.Eventually(t, func() bool {
					var blocked bool
					return db.Raw("SELECT EXISTS(SELECT FROM pg_locks WHERE NOT granted AND ?=ANY(pg_blocking_pids(pid)))", pid).Row().Scan(&blocked) == nil && blocked
				}, 2*time.Second, 10*time.Millisecond)
				// Outlast the entire lock budget while backfill is running.
				require.NoError(t, held.Exec("SELECT pg_sleep(0.7)").Error)
				var earliest time.Time
				require.NoError(t, held.Raw("SELECT clock_timestamp()").Row().Scan(&earliest))
				require.NoError(t, held.Commit().Error)
				require.NoError(t, <-writer)
				var released bool
				require.NoError(t, db.Raw(`SELECT (NOT prior_unit_enabled AND prior_unit_released_at BETWEEN ? AND clock_timestamp()) IS TRUE
 FROM device_replacements WHERE device_id=2`, earliest).Row().Scan(&released))
				require.True(t, released)
			case "deadlock":
				// The migrator waits for our advisory lock. Its shorter
				// deadlock_timeout makes it detect the cycle and roll back.
				require.NoError(t, held.Exec(oldCredentialEdit, 1).Error)
				require.NoError(t, held.Commit().Error)
			case "row-timeout":
				row := db.Begin()
				defer row.Rollback()
				require.NoError(t, row.Exec("SELECT 1 FROM device_replacements WHERE device_id=1 FOR UPDATE").Error)
				require.NoError(t, held.Commit().Error)
				require.Eventually(t, func() bool {
					var attempts int
					return row.Raw("SELECT last_value FROM attempts").Row().Scan(&attempts) == nil && attempts == 2
				}, 9*time.Second, 20*time.Millisecond)
				require.NoError(t, row.Commit().Error)
			case "kill":
				require.NoError(t, held.Exec("SELECT pg_terminate_backend(?)", pid).Error)
				require.Error(t, <-done)
				require.NoError(t, held.Commit().Error)
				var marked int
				require.NoError(t, db.Raw("SELECT count(*) FROM device_credentials WHERE prior_unit").Row().Scan(&marked))
				require.Zero(t, marked)
				done <- m.Migrate(db)
			}
			require.NoError(t, <-done)
			var attempts, marks, flags int
			require.NoError(t, db.Raw(`SELECT last_value,
 (SELECT count(*) FROM device_credentials WHERE prior_unit AND id IN (1,3)),
 (SELECT count(*) FROM device_replacements WHERE prior_unit_enabled) FROM attempts`).Row().Scan(&attempts, &marks, &flags))
			require.Equal(t, wantAttempts, attempts)
			require.Equal(t, 2, marks)
			require.Equal(t, wantFlags, flags)
		})
	}
}

// Start fresh readers faster than the gentle queue can drain them.
// Both independent shape changes must eventually queue behind readers.
func TestUpgradeCredentialReaders(t *testing.T) {
	for _, id := range []string{"20270407000001", "20270414000201"} {
		t.Run(id, func(t *testing.T) {
			db, m := upgradeStep(t, "device-management", id)
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			var readers sync.WaitGroup
			stop := make(chan struct{})
			var failed error
			var once sync.Once
			readers.Go(func() {
				tick := time.NewTicker(250 * time.Millisecond)
				defer tick.Stop()
				for {
					readers.Go(func() {
						err := db.Transaction(func(tx *gorm.DB) error {
							if err := tx.Exec("SELECT id FROM device_credentials LIMIT 1").Error; err != nil {
								return err
							}
							return tx.Exec("SELECT pg_sleep(1.8)").Error
						})
						if err != nil {
							once.Do(func() { failed = err })
						}
					})
					select {
					case <-tick.C:
					case <-stop:
						return
					}
				}
			})
			defer func() { close(stop); readers.Wait(); require.NoError(t, failed) }()
			require.Eventually(t, func() bool {
				var n int
				return db.Raw(`SELECT count(*) FROM pg_locks WHERE relation='device_credentials'::regclass
 AND mode='AccessShareLock' AND granted AND database=(SELECT oid FROM pg_database WHERE datname=current_database())`).Row().Scan(&n) == nil && n >= 5
			}, 5*time.Second, 20*time.Millisecond)
			done := startBlockedMigration(t, db, "device-management", "device_credentials", "AccessExclusiveLock", func() error {
				return m.Migrate(db.WithContext(ctx))
			})
			require.NoError(t, <-done)
		})
	}
}

func waitForBackfill(t *testing.T, held *gorm.DB, timeout time.Duration) int {
	t.Helper()
	var pid int
	require.Eventually(t, func() bool {
		return held.Raw(`SELECT pid FROM pg_locks WHERE locktype='advisory' AND objid=725411
 AND NOT granted AND database=(SELECT oid FROM pg_database WHERE datname=current_database())`).Row().Scan(&pid) == nil
	}, timeout, 10*time.Millisecond)
	return pid
}
