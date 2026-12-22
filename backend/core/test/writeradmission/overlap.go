// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package writeradmission

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/attrprotocol"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Overlap is a live transaction that the installer catches half way.
type Overlap struct {
	Name string
	// Before has run when the installer starts. After runs while it is blocked.
	Before, After []string
	// Waiting is an install order that waits for a table of Before while it holds
	// one of After.
	Waiting []string
}

// overlapResult is what one overlap left behind.
type overlapResult struct {
	held              int // guarded tables the installer had locked while it waited
	writer, installer error
}

// InstallOverlaps runs the real migration against each half-done transaction. The
// installer must hold no guarded table against writers while it waits, so the transaction finishes
// at once, and then the installation succeeds. The control takes the same locks one
// by one, waiting for each, and must deadlock. fresh returns a database without the
// interlock and its migration.
func InstallOverlaps(t *testing.T, fresh func(*testing.T) (db *gorm.DB, migrate func(*gorm.DB) error), guarded []string,
	check func(*gorm.DB) error, overlaps func(*testing.T, *gorm.DB) []Overlap,
) {
	db, migrate := fresh(t)
	checkMajor(t, db)
	cases := overlaps(t, db)
	t.Run("cut short", func(t *testing.T) { installResumes(t, db, migrate, guarded[len(guarded)-1], check) })
	for i, o := range cases {
		t.Run(o.Name, func(t *testing.T) {
			db, migrate := fresh(t)
			got := overlap(t, db, guarded, overlaps(t, db)[i], func() error { return migrate(db) })
			require.Zero(t, got.held, "the installer waited while it held guarded tables")
			require.NoError(t, got.writer)
			require.NoError(t, got.installer)
			require.NoError(t, check(db))
		})
		t.Run("control: waiting locks, "+o.Name, func(t *testing.T) {
			db, _ := fresh(t)
			o := overlaps(t, db)[i]
			require.Subset(t, guarded, o.Waiting)
			got := overlap(t, db, guarded, o, func() error {
				return db.Transaction(func(tx *gorm.DB) error {
					if err := tx.Exec("SET LOCAL lock_timeout='10s'").Error; err != nil {
						return err
					}
					for _, table := range o.Waiting {
						if err := tx.Exec("LOCK TABLE " + table + " IN SHARE ROW EXCLUSIVE MODE").Error; err != nil {
							return err
						}
					}
					return nil
				})
			})
			require.Positive(t, got.held, "control: the installer held nothing while it waited")
			require.True(t, rdb.IsDeadlock(got.writer) || rdb.IsDeadlock(got.installer),
				"control: no deadlock: writer=%v installer=%v", got.writer, got.installer)
		})
	}
}

// installResumes cuts an installation short at its last table. The guards it has
// attached admit everyone, the floor cannot be raised, and the next run finishes.
func installResumes(t *testing.T, db *gorm.DB, migrate func(*gorm.DB) error, last string, check func(*gorm.DB) error) {
	t.Helper()
	live := db.Begin()
	require.NoError(t, live.Error)
	defer live.Rollback()
	require.NoError(t, live.Exec("LOCK TABLE "+last+" IN ROW EXCLUSIVE MODE").Error)
	ctx, cancel := context.WithTimeout(db.Statement.Context, 2*time.Second)
	defer cancel()
	require.ErrorContains(t, migrate(db.WithContext(ctx)), last)
	require.ErrorContains(t, check(db), "catalog")
	require.NoError(t, db.Exec(legacyUpsert).Error, "a writer meets a half-installed interlock")
	require.Equal(t, "DCA02", rdb.SQLState(tryRaise(t, db)), "raised a half-installed interlock")
	require.NoError(t, live.Rollback().Error)
	require.NoError(t, migrate(db))
	require.NoError(t, check(db))
	require.NoError(t, tryRaise(t, db))
}

func overlap(t *testing.T, db *gorm.DB, guarded []string, o Overlap, migrate func() error) overlapResult {
	t.Helper()
	require.NotEmpty(t, o.After)
	live := db.Begin()
	require.NoError(t, live.Error)
	defer live.Rollback()
	var pid int
	require.NoError(t, live.Raw("SELECT pg_backend_pid()").Row().Scan(&pid))
	for _, stmt := range o.Before {
		require.NoError(t, live.Exec(stmt).Error, stmt)
	}
	installed := make(chan error, 1)
	go func() { installed <- migrate() }()

	// The installer is the session blocked by the live transaction. Read its own
	// locks in the statement that finds it waiting.
	var got overlapResult
	require.Eventually(t, func() bool {
		var held []int
		err := db.Raw(`SELECT (SELECT count(*) FROM pg_locks l JOIN pg_class c ON c.oid=l.relation
  WHERE l.pid=a.pid AND l.granted AND l.mode='ShareRowExclusiveLock'
  AND c.relnamespace=current_schema()::regnamespace AND c.relname IN ?)
 FROM pg_stat_activity a WHERE a.datname=current_database() AND ? = ANY(pg_blocking_pids(a.pid))`, guarded, pid).Scan(&held).Error
		if err != nil || len(held) != 1 {
			return false
		}
		got.held = held[0]
		return true
	}, 10*time.Second, 2*time.Millisecond, "the installer never waited for the live transaction")

	for _, stmt := range append([]string{"SET LOCAL lock_timeout='5s'"}, o.After...) {
		if got.writer = live.Exec(stmt).Error; got.writer != nil {
			break
		}
	}
	if got.writer == nil {
		got.writer = live.Commit().Error
	} else {
		live.Rollback()
	}
	select {
	case got.installer = <-installed:
	case <-time.After(40 * time.Second):
		t.Fatal("the installer is still blocked")
	}
	return got
}

// PurgeOverlap is a tenant purge that has deleted up to and including table and has
// the rest to do, in the order the purge planner gives for this database.
func PurgeOverlap(t *testing.T, db *gorm.DB, area, table string, waiting []string) Overlap {
	t.Helper()
	plan, err := tenantpurge.Classify(db.Statement.Context, db)
	require.NoError(t, err)
	attrprotocol.RegisterPurge(plan)
	o := Overlap{Name: "tenant purge", Waiting: waiting}
	var order []string
	for _, e := range plan.Actionable() {
		if e.Table.Schema != area || e.Class != tenantpurge.ClassDirect {
			continue
		}
		stmt := `DELETE FROM "` + e.Table.Name + `" WHERE "` + e.Column + `"='victim'`
		if slices.Contains(order, table) {
			o.After = append(o.After, stmt)
		} else {
			o.Before = append(o.Before, stmt)
		}
		order = append(order, e.Table.Name)
	}
	require.Contains(t, order, table)
	require.Less(t, slices.Index(order, table), slices.Index(order, waiting[0]),
		"the purge no longer reaches %s before %s: %s", table, waiting[0], strings.Join(order, " "))
	return o
}
