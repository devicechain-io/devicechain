// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// minimalManifest is the smallest manifest validateManifest accepts for area.
func minimalManifest(area string) []Grant {
	return []Grant{
		{Table: MigrationTableName(area), Privs: []Priv{PrivSelect}},
		{Table: auditEventsTable, Privs: []Priv{PrivInsert, PrivSelect}, Sequences: true},
		{Table: FenceTable, Privs: []Priv{PrivSelect}},
	}
}

func TestVerifyOnlySearchPathIsTheSchemaAlone(t *testing.T) {
	mgr := rdbFixture(t, nil)
	mgr.Mode = ModeVerifyOnly
	got, err := mgr.computePostgresDsn(basePg("prefer"))
	require.NoError(t, err)
	assert.Equal(t, "device-management", parse(t, got).RuntimeParams["search_path"],
		"a role that can create nothing must not resolve names in public")

	mgr.Mode = ModeOwner
	got, err = mgr.computePostgresDsn(basePg("prefer"))
	require.NoError(t, err)
	assert.Equal(t, "device-management,public", parse(t, got).RuntimeParams["search_path"],
		"owner mode keeps public for extension functions")
}

// verifyOnlyManager is a verify-only manager pointed at a port nothing listens on, so any
// attempt to connect fails slowly (retried) rather than passing.
func verifyOnlyManager(extra map[string]interface{}) *RdbManager {
	cfg := map[string]interface{}{
		"hostname": "127.0.0.1", "port": 1, "username": "u", "password": "p", "sslMode": "disable",
	}
	for k, v := range extra {
		cfg[k] = v
	}
	return &RdbManager{
		Microservice: &core.Microservice{InstanceId: "inst", FunctionalArea: "fx-area"},
		Migrations: []*gormigrate.Migration{{ID: "20261128000000",
			Migrate: func(*gorm.DB) error { return nil }}},
		InstanceConfig: config.DatastoreConfiguration{Type: "postgres", Configuration: cfg},
		Mode:           ModeVerifyOnly,
		RuntimeGrants:  minimalManifest("fx-area"),
	}
}

func TestMigrationPoolMinimumBeforeConnecting(t *testing.T) {
	// An invalid SSL mode marks the next startup step without needing a server.
	for _, tc := range []struct {
		name string
		mode Mode
		open int
	}{
		{"owner with one connection", ModeOwner, 1},
		{"owner at minimum", ModeOwner, 2},
		{"owner with default", ModeOwner, 0},
		{"verify only takes no migration lock", ModeVerifyOnly, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mgr := verifyOnlyManager(map[string]interface{}{"sslMode": "invalid"})
			mgr.Mode = tc.mode
			mgr.MicroserviceConfig.MaxOpenConnections = tc.open
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			err := mgr.ExecuteInitialize(ctx)
			require.Nil(t, mgr.Database)
			if tc.mode == ModeOwner && tc.open == 1 {
				require.ErrorContains(t, err, "maxOpenConnections")
				require.ErrorContains(t, err, "at least 2")
				require.ErrorContains(t, err, "migration")
				return
			}
			require.ErrorContains(t, err, "invalid sslMode")
		})
	}
}

func TestVerifyOnlyRefusesShardsBeforeConnecting(t *testing.T) {
	mgr := verifyOnlyManager(map[string]interface{}{"shards": []map[string]interface{}{{
		"group": 1, "hostname": "127.0.0.2", "port": 1, "username": "u", "password": "p", "sslMode": "disable",
	}}})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	err := mgr.ExecuteInitialize(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sharded verify-only is not implemented")
	assert.Less(t, time.Since(start), time.Second, "the refusal must come before any connection attempt")
}

func TestVerifyOnlyRefusesAMissingOrIncompleteManifestBeforeConnecting(t *testing.T) {
	for name, manifest := range map[string][]Grant{
		"none":               nil,
		"no migration table": minimalManifest("fx-area")[1:],
		"audit without seqs": {minimalManifest("fx-area")[0], {Table: auditEventsTable, Privs: []Priv{PrivInsert}}, minimalManifest("fx-area")[2]},
		"no fence":           minimalManifest("fx-area")[:2],
		"references":         append(minimalManifest("fx-area"), Grant{Table: "t", Privs: []Priv{Priv(5)}}),
		"zero priv":          append(minimalManifest("fx-area"), Grant{Table: "t", Privs: []Priv{Priv(0)}}),
		"column delete":      append(minimalManifest("fx-area"), Grant{Table: "t", Columns: map[Priv][]string{PrivDelete: {"a"}}}),
		"column and table":   append(minimalManifest("fx-area"), Grant{Table: "t", Privs: []Priv{PrivUpdate}, Columns: map[Priv][]string{PrivUpdate: {"a"}}}),
		"duplicate table":    append(minimalManifest("fx-area"), minimalManifest("fx-area")[0]),
		"empty table":        append(minimalManifest("fx-area"), Grant{Privs: []Priv{PrivSelect}}),
		"no privilege":       append(minimalManifest("fx-area"), Grant{Table: "t"}),
		"empty column list":  append(minimalManifest("fx-area"), Grant{Table: "t", Columns: map[Priv][]string{PrivUpdate: {}}}),
		"blank column":       append(minimalManifest("fx-area"), Grant{Table: "t", Columns: map[Priv][]string{PrivUpdate: {" "}}}),
	} {
		t.Run(name, func(t *testing.T) {
			mgr := verifyOnlyManager(nil)
			mgr.RuntimeGrants = manifest
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			start := time.Now()
			require.Error(t, mgr.ExecuteInitialize(ctx))
			assert.Less(t, time.Since(start), time.Second)

			mgr = verifyOnlyManager(nil)
			mgr.RuntimeGrants = manifest
			require.Error(t, mgr.RunMigrate(ctx), "the migration job refuses the same manifest")
		})
	}
	require.NoError(t, validateManifest("fx-area", minimalManifest("fx-area")),
		"control: the minimal manifest itself is accepted")
}

func TestAnUnknownModeIsRefused(t *testing.T) {
	mgr := verifyOnlyManager(nil)
	mgr.Mode = Mode(7)
	err := mgr.ExecuteInitialize(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown relational mode")
}

func TestManifestDigestIsOrderInsensitiveAndSensitiveToEveryGrant(t *testing.T) {
	a := []Grant{
		{Table: "w", Privs: []Priv{PrivSelect, PrivInsert}, Columns: map[Priv][]string{PrivUpdate: {"a", "b"}}, Sequences: true},
		{Table: "v", Privs: []Priv{PrivSelect}},
	}
	b := []Grant{
		{Table: "v", Privs: []Priv{PrivSelect}},
		{Table: "w", Privs: []Priv{PrivInsert, PrivSelect}, Columns: map[Priv][]string{PrivUpdate: {"b", "a"}}, Sequences: true},
	}
	assert.Equal(t, ManifestDigest(a), ManifestDigest(b))

	for name, c := range map[string][]Grant{
		"privilege": {{Table: "w", Privs: []Priv{PrivSelect}, Columns: map[Priv][]string{PrivUpdate: {"a", "b"}}, Sequences: true}, a[1]},
		"column":    {{Table: "w", Privs: []Priv{PrivSelect, PrivInsert}, Columns: map[Priv][]string{PrivUpdate: {"a"}}, Sequences: true}, a[1]},
		"sequences": {{Table: "w", Privs: []Priv{PrivSelect, PrivInsert}, Columns: map[Priv][]string{PrivUpdate: {"a", "b"}}}, a[1]},
		"table":     {a[0]},
	} {
		assert.NotEqual(t, ManifestDigest(a), ManifestDigest(c), name)
	}
}

func TestOnlyRowPrivilegesAreRowLevel(t *testing.T) {
	for _, k := range []string{
		tableKey("t", "SELECT"), tableKey("t", "INSERT"), tableKey("t", "UPDATE"), tableKey("t", "DELETE"),
		columnKey("t", "c", "SELECT"), columnKey("t", "c", "INSERT"), columnKey("t", "c", "UPDATE"),
		sequenceKey("s", "USAGE"),
	} {
		assert.True(t, rowLevel(k), k)
	}
	for _, k := range []string{
		tableKey("t", "TRUNCATE"), tableKey("t", "REFERENCES"), tableKey("t", "TRIGGER"),
		columnKey("t", "c", "REFERENCES"), sequenceKey("s", "UPDATE"), sequenceKey("s", "SELECT"),
		"table t", "",
	} {
		assert.False(t, rowLevel(k), k)
	}
}

func TestProvisioningStatementsQuoteAndCarryNoPassword(t *testing.T) {
	got := ProvisioningStatements("a-b", "x-y")
	assert.Contains(t, got, `CREATE ROLE "a-b_x-y" LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT NOREPLICATION NOBYPASSRLS`)
	assert.Contains(t, got, `GRANT CONNECT ON DATABASE "a-b" TO "a-b_x-y"`)
	assert.Contains(t, got, `'<scram-sha-256 verifier>'`)
	assert.Equal(t, "a-b_x-y", AreaRoleName("a-b", "x-y"))
	// At the longest instance name dcctl accepts (50), the automation login fits Postgres's
	// 63-byte identifier limit, so it is never silently truncated into another name.
	assert.LessOrEqual(t, len(AreaRoleName(strings.Repeat("a", 50), "automation")), 63)
}

// The login a serving pod is given (config.ApplyAreaDatabaseLogin checks it by this name) is the
// login the migration Job grants to (AreaRoleName): the two are spelled in two packages, because rdb
// imports config, and must never disagree.
func TestTheConfigSpellingOfTheAreaLoginIsRdbs(t *testing.T) {
	for _, c := range [][2]string{{"acme", "automation"}, {"a-b", "x-y"}, {strings.Repeat("a", 50), "automation"}} {
		assert.Equal(t, AreaRoleName(c[0], c[1]), config.AreaDatabaseRoleName(c[0], c[1]))
	}
}

func TestChainNotAppliedIsMatchable(t *testing.T) {
	err := error(&ChainNotAppliedError{Area: "fx-area", Missing: "migration 20261128000001"})
	assert.ErrorIs(t, err, ErrChainNotApplied)
	assert.Contains(t, err.Error(), "migration 20261128000001")
}

// An unstamped schema — no comment, or a comment that is not a job's stamp — is one no
// migration job has granted on; only a stamp in the job's own form says otherwise.
func TestGrantsApplied(t *testing.T) {
	if grantsApplied("") {
		t.Fatal("no comment is no stamp")
	}
	if grantsApplied("an operator's note about this schema") {
		t.Fatal("a foreign comment is no stamp")
	}
	if !grantsApplied(grantStamp(nil)) {
		t.Fatal("the job's stamp must read as applied")
	}
}

// The timing rules of the verify-only wait, against a clock the test controls. Each poll
// below is a fake database read; time moves only when every goroutine is blocked.

func TestWaitPollsOnceMoreAtTheDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var polls []time.Duration
		err := waitUntilApplied(t.Context(), "fx-area", 7*time.Second, func(context.Context) (string, bool, error) {
			polls = append(polls, time.Since(start))
			return "migration 20261128000001", false, nil
		})
		// A budget that is not a multiple of the interval still gets its last poll at the deadline.
		require.ErrorIs(t, err, ErrChainNotApplied)
		require.EqualError(t, err, "fx-area: migration 20261128000001 is missing; the area's migration job has not applied this "+
			"build's chain (run the job, `fx-area migrate`, as the instance role; a serving pod never migrates)")
		require.Equal(t, []time.Duration{0, 5 * time.Second, 7 * time.Second}, polls)
		require.Equal(t, 7*time.Second, time.Since(start))
	})
}

func TestWaitAnswersAGrantThatLandedWhileASlowPollWasRunning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const landed = 5500 * time.Millisecond
		start := time.Now()
		var polls []time.Duration
		err := waitUntilApplied(t.Context(), "fx-area", 7*time.Second, func(context.Context) (string, bool, error) {
			at := time.Since(start)
			polls = append(polls, at)
			if at >= landed {
				return "", false, nil
			}
			if at == 5*time.Second {
				// Read before the grants landed, answered after the budget.
				time.Sleep(2125 * time.Millisecond)
			}
			return "the job's runtime grants", true, nil
		})
		require.NoError(t, err, "the poll that saw the old state began inside the budget: take a fresh one")
		require.Equal(t, []time.Duration{0, 5 * time.Second, 7125 * time.Millisecond}, polls)
	})
}

func TestWaitConcludesOnlyFromAPollThatBeganAtTheDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var polls []time.Duration
		err := waitUntilApplied(t.Context(), "fx-area", 7*time.Second, func(context.Context) (string, bool, error) {
			at := time.Since(start)
			polls = append(polls, at)
			if at == 5*time.Second {
				time.Sleep(2125 * time.Millisecond)
			}
			return "a migration id", false, nil
		})
		require.ErrorIs(t, err, ErrChainNotApplied)
		require.Equal(t, []time.Duration{0, 5 * time.Second, 7125 * time.Millisecond}, polls,
			"the poll that began before the deadline is followed by one that began after it")
	})
}

func TestWaitEndsWithinTheGraceWhileAQueryIsBlocked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		err := waitUntilApplied(t.Context(), "fx-area", 3*time.Second, func(ctx context.Context) (string, bool, error) {
			if time.Since(start) == 0 {
				return "the job's runtime grants of this build (SELECT on widgets)", true, nil
			}
			<-ctx.Done() // a lock the query never gets
			return "", false, fmt.Errorf("reading the %q migration table: %w", "fx-area", ctx.Err())
		})
		require.ErrorIs(t, err, ErrChainNotApplied)
		require.ErrorContains(t, err, `fx-area: database schema verification timed out (reading the "fx-area" migration table: context deadline exceeded)`)
		require.ErrorContains(t, err, "A lock or a busy database is likely")
		require.ErrorContains(t, err, "Kubernetes restarts the pod to retry")
		require.ErrorContains(t, err, "pg_stat_activity")
		require.ErrorContains(t, err, "pg_blocking_pids(pid)")
		require.NotContains(t, err.Error(), "SELECT on widgets")
		require.NotContains(t, err.Error(), "is missing")
		require.NotContains(t, err.Error(), "run the job")
		require.Equal(t, 3*time.Second+chainQueryGrace, time.Since(start))
	})
}
