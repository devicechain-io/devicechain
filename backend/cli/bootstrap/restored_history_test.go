// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// Scheduled by migration-diff's instance_logins stage.
func TestInstanceDatabaseRestoredHistory(t *testing.T) {
	var output bytes.Buffer
	ctx := withRun(t.Context(), &installRun{con: console{out: &output}})
	p, base := withProvisioner(t, "history-a", "history-b")
	q := pgxSession{p}
	dbs := map[string]*pgx.Conn{}
	for _, name := range []string{"history-a", "history-b"} {
		require.NoError(t, ensureInstanceDatabase(ctx, q, name, "pw", testAdmission))
		cfg, err := pgx.ParseConfig(base.String())
		require.NoError(t, err)
		cfg.Database = name
		db, err := pgx.ConnectConfig(ctx, cfg)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close(context.Background()) })
		dbs[name] = db
	}
	a, b := dbs["history-a"], dbs["history-b"]
	exec := func(db *pgx.Conn, sql string) {
		t.Helper()
		_, err := db.Exec(ctx, sql)
		require.NoError(t, err)
	}
	const table = `"command-delivery".control_external_route_history`
	const schema = `CREATE SCHEMA "command-delivery";`
	const create = `CREATE TABLE ` + table + `(tenant_id text, erasure_epoch bigint, state text, generation bigint);
		INSERT INTO ` + table + ` VALUES ('a',5,'CLEAN',1),('b',0,'EXPOSED',4),('c',0,'UNKNOWN',5),('d',0,'CLEAN',9)`
	check := func(t *testing.T, db *pgx.Conn, want string) {
		t.Helper()
		var got string
		require.NoError(t, db.QueryRow(ctx, `SELECT string_agg(state || generation, ',' ORDER BY tenant_id) FROM `+table).Scan(&got))
		require.Equal(t, want, got)
	}
	const original = "CLEAN1,EXPOSED4,UNKNOWN5,CLEAN9"
	const reset = "UNKNOWN2,EXPOSED4,UNKNOWN5,UNKNOWN10"
	exec(b, `SET ROLE "history-b";`+schema+create+`; RESET ROLE`)
	claim := &Claim{lastHeld: time.Now()}
	run := func(t *testing.T, warn bool, wantCalls int) error {
		t.Helper()
		output.Reset()
		var deadline time.Time
		var firstErr error
		calls := 0
		rec := InstallRecord{PendingRDBRestore: &historyReset{Archive: "test"}}
		rec.resetRestoredHistory(ctx, claim, q, func(ctx context.Context, db, sql string) error {
			calls++
			end, ok := ctx.Deadline()
			assert.True(t, ok)
			assert.LessOrEqual(t, time.Until(end), 3*time.Second)
			if calls == 1 {
				deadline = end
			}
			assert.Equal(t, deadline, end)
			_, err := dbs[db].Exec(ctx, sql)
			if calls == 1 {
				firstErr = err
			}
			return err
		})
		require.Equal(t, wantCalls, calls)
		require.Equal(t, warn, rec.PendingRDBRestore != nil)
		if warn && calls == 2 {
			require.Equal(t, []string{"history-a"}, rec.PendingRDBRestore.Remaining)
		}
		if warn {
			require.Equal(t, 1, strings.Count(output.String(), "warning:"))
			require.Contains(t, output.String(), "run this")
			require.Contains(t, output.String(), resetCleanSQL)
		} else {
			require.Empty(t, output.String())
		}
		return firstErr
	}

	t.Run("missingArea", func(t *testing.T) {
		run(t, true, 2)
		check(t, b, reset)
	})
	exec(a, `SET ROLE "history-a";`+schema+`RESET ROLE`)
	t.Run("missingTable", func(t *testing.T) {
		require.Equal(t, "42P01", pgErrorCode(run(t, true, 2)))
		check(t, b, reset)
	})
	exec(a, `SET ROLE "history-a";`+create+`; RESET ROLE`)
	t.Run("busy", func(t *testing.T) {
		locker, err := connectAs(t, base, "history-a", "pw", "history-a")
		require.NoError(t, err)
		defer locker.Close(context.Background())
		_, err = locker.Exec(ctx, "BEGIN; LOCK TABLE "+table)
		require.NoError(t, err)
		err = run(t, true, 2)
		require.Equal(t, "55P03", pgErrorCode(err), "lock timeout should fire before the statement deadline")
		check(t, b, reset)

		exec(a, `REVOKE "history-a" FROM `+testProvisioner+` CASCADE`)
		defer exec(a, `GRANT "history-a" TO `+testProvisioner+` WITH ADMIN TRUE, SET TRUE, INHERIT FALSE`)
		output.Reset()
		rec := InstallRecord{PendingRDBRestore: &historyReset{Archive: "test", Remaining: []string{"history-a"}}}
		rec.resetRestoredHistory(ctx, claim, q, func(context.Context, string, string) error {
			t.Error("attempted a reset after membership was revoked")
			return nil
		})
		require.Contains(t, output.String(), "warning:")
		require.NotNil(t, rec.PendingRDBRestore)
		require.Equal(t, []string{"history-a"}, rec.PendingRDBRestore.Remaining)
	})
	t.Run("bothDatabases", func(t *testing.T) {
		check(t, a, original)
		run(t, false, 2)
		check(t, a, reset)
		check(t, b, reset)
	})
	t.Run("idempotent", func(t *testing.T) {
		run(t, false, 2)
		run(t, false, 2)
		check(t, a, reset)
		check(t, b, reset)
	})
	// An archive taken above the writer floor: the guard reads session_user, and admits no superuser.
	t.Run("raisedWriterFloor", func(t *testing.T) {
		const owner, login = `"history-b_cd-migrate"`, `"history-b_cd-serve"`
		exec(b, `CREATE ROLE `+owner+` NOLOGIN; CREATE ROLE `+login+` LOGIN NOINHERIT; GRANT `+owner+` TO `+login+` WITH SET TRUE, INHERIT FALSE;
			UPDATE `+table+` SET state='CLEAN' WHERE tenant_id='d';
			ALTER SCHEMA "command-delivery" OWNER TO `+owner+`; ALTER TABLE `+table+` OWNER TO `+owner+`;
			CREATE FUNCTION "command-delivery".admit() RETURNS trigger LANGUAGE plpgsql AS $f$ BEGIN
			 IF session_user <> 'history-b_cd-serve' THEN RAISE EXCEPTION 'below the floor' USING ERRCODE = 'DCA01'; END IF; RETURN NULL; END $f$;
			CREATE TRIGGER admit BEFORE UPDATE ON `+table+` FOR EACH STATEMENT EXECUTE FUNCTION "command-delivery".admit()`)
		t.Cleanup(func() {
			_, _ = b.Exec(context.Background(), `DROP OWNED BY `+owner+` CASCADE; DROP ROLE `+login+`; DROP ROLE `+owner)
		})
		_, err := b.Exec(ctx, `UPDATE `+table+` SET generation=generation+1`)
		require.Equal(t, "DCA01", pgErrorCode(err), "control: the superuser alone is refused")
		run(t, false, 2)
		check(t, b, "UNKNOWN2,EXPOSED4,UNKNOWN5,UNKNOWN11")
		_, err = b.Exec(ctx, `UPDATE `+table+` SET generation=generation+1`)
		require.Equal(t, "DCA01", pgErrorCode(err), "the login must not outlive the reset")
	})
	t.Run("unready", func(t *testing.T) {
		require.NoError(t, p.Close(ctx))
		run(t, true, 0)
	})
}

func applyHistoryInstall(t *testing.T, c *fake.Clientset, plan RestorePlan, store clusterArchiveState) InstallRecord {
	t.Helper()
	st := &State{ClusterUID: testClusterUID, Values: map[string]string{}, Restore: plan}
	settleRdbArchivePath(st, store, installClock())
	rec, err := markInstallApplying(t.Context(), c, st, store, installClock)
	require.NoError(t, err)
	return rec
}

// Stop after the successful install that warned. The next install has
// only the cluster record, no restore flags or in-memory progress.
func TestInstanceDatabaseRestoredHistoryRetry(t *testing.T) {
	fakeHome(t)
	var output bytes.Buffer
	ctx := withRun(t.Context(), &installRun{con: console{out: &output}})
	c := fake.NewSimpleClientset(cnpgPods("dc-system", "dc-rdb", 3)...)
	dyn := fakeDyn(aCluster("dc-system", "dc-rdb", 3, 3, healthyClusterPhase))
	live := clusterArchiveState{Exists: true, Path: RestoredArchivePath("dc-rdb", installClock())}
	discovered := []string{"history-a", "history-b"}
	busy := true
	install := func(rec InstallRecord, warn bool, want ...string) *historyReset {
		t.Helper()
		output.Reset()
		db := &scriptedDB{reads: func(sql string) (scriptedRow, bool) {
			if sql == instanceDatabaseOwnerSQL {
				return scriptedRow{vals: []any{"history-a"}}, true
			}
			return scriptedRow{vals: []any{discovered}}, true
		}}
		var calls []string
		rec.resetRestoredHistory(ctx, testClaim(c, testClaimNS, "owner"), db, func(_ context.Context, name, _ string) error {
			calls = append(calls, name)
			if busy && name == "history-a" {
				return &pgconn.PgError{Code: "55P03"}
			}
			return nil
		})
		require.Equal(t, want, calls)
		rec.Settings, rec.Outputs = aCompleteInstall().Settings, aCompleteInstall().Outputs
		require.NoError(t, finishInstall(ctx, &State{}, "kind", c, dyn, rec, time.Second, testWaitPoll))
		require.Contains(t, output.String(), "prerequisites installed")
		assert.Equal(t, warn, strings.Contains(output.String(), "warning:"))
		got, err := readInstallRecord(ctx, c, testClusterUID)
		require.NoError(t, err)
		return got.PendingRDBRestore
	}
	pending := install(applyHistoryInstall(t, c, RestorePlan{RdbFrom: "dc-rdb"}, clusterArchiveState{}), true, "history-a", "history-b")
	require.NotNil(t, pending)
	require.Equal(t, []string{"history-a"}, pending.Remaining)
	applyHistoryInstall(t, c, RestorePlan{}, live) // cut the retry during apply
	// The provisioner lost its membership, but history-a still exists.
	busy = false
	discovered = []string{"history-b"}
	require.Equal(t, pending, install(applyHistoryInstall(t, c, RestorePlan{}, live), true))
	discovered = []string{"history-a", "history-b"}
	require.Nil(t, install(applyHistoryInstall(t, c, RestorePlan{}, live), false, "history-a"))
	require.Nil(t, install(applyHistoryInstall(t, c, RestorePlan{}, live), false))
}

func TestRestoredHistoryConfirmedRemoval(t *testing.T) {
	var output bytes.Buffer
	ctx := withRun(t.Context(), &installRun{con: console{out: &output}})
	claim := testClaim(fake.NewSimpleClientset(), testClaimNS, "owner")
	rec := InstallRecord{PendingRDBRestore: &historyReset{Archive: "test", Remaining: []string{"history-a"}}}
	lookupErr := context.DeadlineExceeded
	db := &scriptedDB{reads: func(sql string) (scriptedRow, bool) {
		if sql == instanceDatabaseOwnerSQL {
			return scriptedRow{err: lookupErr}, true
		}
		return scriptedRow{vals: []any{[]string{}}}, true
	}}
	rec.resetRestoredHistory(ctx, claim, db, nil)
	require.NotNil(t, rec.PendingRDBRestore)
	require.Equal(t, []string{"history-a"}, rec.PendingRDBRestore.Remaining)
	require.Contains(t, output.String(), "warning:")

	output.Reset()
	lookupErr = pgx.ErrNoRows
	rec.resetRestoredHistory(ctx, claim, db, nil)
	require.Nil(t, rec.PendingRDBRestore)
	require.Empty(t, output.String())
}

func TestInstanceDatabaseRestoredHistoryInstall(t *testing.T) {
	for _, tc := range []struct {
		name                                string
		installed, interrupted, warn, reset bool
	}{
		{name: "ordinary", installed: true},
		{name: "missing", warn: true},
		{name: "malformed", warn: true},
		{name: "badPhase", warn: true},
		{name: "otherArchive", interrupted: true, warn: true},
		{name: "completed", interrupted: true},
		{name: "ordinaryRetry", installed: true},
		{name: "retry", interrupted: true, reset: true},
		{name: "retryAfterInstall", installed: true, interrupted: true, reset: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var output bytes.Buffer
			ctx := withRun(t.Context(), &installRun{con: console{out: &output}})
			c := fake.NewSimpleClientset()
			if tc.installed {
				require.NoError(t, writeInstalled(ctx, c, aCompleteInstall(), installClock))
			}
			if tc.name == "malformed" {
				require.NoError(t, writeInstalled(ctx, c, aCompleteInstall(), installClock))
				cm, err := getInstallRecordMap(ctx, c)
				require.NoError(t, err)
				cm.Data[installRecordKey] = "{"
				_, err = c.CoreV1().ConfigMaps(infraNamespace).Update(ctx, cm, metav1.UpdateOptions{})
				require.NoError(t, err)
			}
			if tc.name == "badPhase" {
				require.NoError(t, putInstallRecord(ctx, c, InstallRecord{Schema: installRecordSchema, ClusterUID: testClusterUID, Phase: "invalid", UpdatedAt: installClock()}))
			}
			live := clusterArchiveState{Exists: true, Path: RestoredArchivePath("dc-rdb", installClock())}
			if tc.interrupted {
				first := applyHistoryInstall(t, c, RestorePlan{RdbFrom: "dc-rdb"}, clusterArchiveState{})
				require.NotNil(t, first.PendingRDBRestore)
				require.Equal(t, first.PendingRDBRestore, applyHistoryInstall(t, c, RestorePlan{}, live).PendingRDBRestore)
			}
			switch tc.name {
			case "missing", "malformed":
				// Stop just after the applying write, before the warning.
				applyHistoryInstall(t, c, RestorePlan{}, live)
				require.Equal(t, installPhaseApplying, storedInstallRecord(t, c).Phase)
			case "otherArchive":
				live.Path = RestoredArchivePath("other", installClock())
			case "completed":
				require.NoError(t, writeInstalled(ctx, c, aCompleteInstall(), installClock))
			case "ordinaryRetry":
				require.Nil(t, applyHistoryInstall(t, c, RestorePlan{RdbFrom: "dc-rdb"}, live).PendingRDBRestore)
			}
			rec := applyHistoryInstall(t, c, RestorePlan{}, live)
			claim := testClaim(c, testClaimNS, "owner")
			db := &scriptedDB{reads: func(string) (scriptedRow, bool) {
				return scriptedRow{vals: []any{[]string{"history-a"}}}, true
			}}
			c.ClearActions()
			var writes int
			rec.resetRestoredHistory(ctx, claim, db, func(context.Context, string, string) error {
				writes++
				return nil
			})
			require.Nil(t, rec.PendingRDBRestore)
			require.Empty(t, c.Actions())
			require.False(t, claim.Lost())
			require.Equal(t, tc.reset, len(db.stmts) > 0)
			require.Equal(t, len(db.stmts), writes)
			if tc.warn {
				require.Equal(t, 1, strings.Count(output.String(), "warning:"))
				require.Contains(t, output.String(), resetCleanSQL)
			} else {
				require.Empty(t, output.String())
			}
		})
	}
}

func TestRestoredHistoryClaim(t *testing.T) {
	for name, claim := range map[string]*Claim{
		"absent":   nil,
		"unknown":  {},
		"lost":     {lastHeld: time.Now(), lost: ErrClaimLost},
		"expiring": {lastHeld: time.Now().Add(time.Second - claimLeaseDuration)},
	} {
		t.Run(name, func(t *testing.T) {
			var output bytes.Buffer
			ctx := withRun(t.Context(), &installRun{con: console{out: &output}})
			db := &scriptedDB{reads: func(string) (scriptedRow, bool) { return scriptedRow{}, false }}
			rec := InstallRecord{PendingRDBRestore: &historyReset{Archive: "test"}}
			rec.resetRestoredHistory(ctx, claim, db, nil)
			require.Empty(t, db.stmts)
			require.Equal(t, 1, strings.Count(output.String(), "warning:"))
			require.Contains(t, output.String(), resetCleanSQL)
		})
	}
}

func TestRestoredHistoryLossDuringDiscovery(t *testing.T) {
	var output bytes.Buffer
	ctx := withRun(t.Context(), &installRun{con: console{out: &output}})
	claim := testClaim(fake.NewSimpleClientset(), testClaimNS, "owner")
	db := &scriptedDB{reads: func(string) (scriptedRow, bool) {
		claim.setLost(ErrClaimLost)
		return scriptedRow{vals: []any{[]string{"history-a"}}}, true
	}}
	rec := InstallRecord{PendingRDBRestore: &historyReset{Archive: "test"}}
	rec.resetRestoredHistory(ctx, claim, db, func(context.Context, string, string) error {
		t.Error("wrote after loss")
		return nil
	})
	require.Equal(t, 1, strings.Count(output.String(), "warning:"))
	require.Contains(t, output.String(), resetCleanSQL)
}

func TestRestoredHistoryBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var output bytes.Buffer
		ctx := withRun(t.Context(), &installRun{con: console{out: &output}})
		start := time.Now()
		claim := testClaim(fake.NewSimpleClientset(), testClaimNS, "owner")
		db := &scriptedDB{reads: func(string) (scriptedRow, bool) {
			time.Sleep(time.Second)
			return scriptedRow{vals: []any{[]string{"history-a", "history-b", "history-c"}}}, true
		}}
		calls := 0
		release := make(chan struct{})
		defer func() {
			close(release)
			synctest.Wait()
		}()
		rec := InstallRecord{PendingRDBRestore: &historyReset{Archive: "test"}}
		rec.resetRestoredHistory(ctx, claim, db, func(ctx context.Context, db, sql string) error {
			calls++
			if calls == 1 {
				time.Sleep(time.Second)
				return context.DeadlineExceeded
			}
			// Simulate transport setup that ignores cancellation.
			select {
			case <-release:
			case <-time.After(5 * time.Second):
			}
			return ctx.Err()
		})
		require.Equal(t, 3*time.Second, time.Since(start))
		synctest.Wait()
		require.Equal(t, 2, calls)
		require.Equal(t, []string{"history-a", "history-b", "history-c"}, rec.PendingRDBRestore.Remaining)
		require.Equal(t, 1, strings.Count(output.String(), "warning:"))
		require.Contains(t, output.String(), resetCleanSQL)
		require.False(t, claim.Lost())
		require.NoError(t, ctx.Err())
	})
}
