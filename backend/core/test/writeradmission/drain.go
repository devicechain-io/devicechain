// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package writeradmission

import (
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const raiseRefused = "DCA03"

// tryRaise raises the floor in a transaction of its own and rolls it back. before
// runs first in that transaction.
func tryRaise(t *testing.T, db *gorm.DB, before ...string) error {
	t.Helper()
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, tx.Exec("SET LOCAL lock_timeout='500ms'").Error)
	for _, stmt := range before {
		require.NoError(t, tx.Exec(stmt).Error, stmt)
	}
	return tx.Exec(raise).Error
}

// awaitDrain waits until the first raise is allowed. Transactions of parallel tests
// in other databases of the server can hold it back for a moment.
func awaitDrain(t *testing.T, db *gorm.DB) {
	t.Helper()
	deadline := time.After(30 * time.Second)
	for {
		err := tryRaise(t, db)
		if err == nil {
			return
		}
		select {
		case <-deadline:
			require.NoError(t, err, "the first raise is still refused")
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// restricted makes the raising transaction a plain role that may only change the
// floor. It cannot read what other sessions run.
var restricted = []string{
	"CREATE ROLE dc_wa_raiser NOLOGIN",
	`DO $$BEGIN EXECUTE format('GRANT USAGE ON SCHEMA %I TO dc_wa_raiser', current_schema()); END$$`,
	"GRANT SELECT, UPDATE ON control_writer_admission TO dc_wa_raiser",
	"SET LOCAL ROLE dc_wa_raiser",
}

// FirstRaiseDrains opens strict snapshots, installs the interlock and raises the
// floor. The raise must be refused until the last of them has ended, whether or not
// it has an xid, whoever asks, and also once it has written through the guard's
// pre-install branch. fresh returns a database without the interlock, and the step
// that installs it. The control removes the drain and shows the write that then
// lands under a raised floor.
func FirstRaiseDrains(t *testing.T, fresh func(*testing.T) (db *gorm.DB, install func())) {
	open := func(t *testing.T, db *gorm.DB, level sql.IsolationLevel) (*gorm.DB, int) {
		tx := db.Begin(&sql.TxOptions{Isolation: level})
		require.NoError(t, tx.Error)
		t.Cleanup(func() { tx.Rollback() })
		var pid int
		require.NoError(t, tx.Raw("SELECT pg_backend_pid() FROM (SELECT count(*) FROM control_admission_policies) seen").Row().Scan(&pid))
		return tx, pid
	}

	t.Run("refused until drained", func(t *testing.T) {
		db, install := fresh(t)
		checkMajor(t, db)
		repeatable, pid := open(t, db, sql.LevelRepeatableRead)
		serializable, _ := open(t, db, sql.LevelSerializable)
		install()

		var ok bool
		require.NoError(t, db.Raw("SELECT backend_xid IS NULL AND backend_xmin IS NOT NULL FROM pg_stat_activity WHERE pid=?", pid).Scan(&ok).Error)
		require.True(t, ok, "the strict snapshot has no xid yet")
		require.Equal(t, raiseRefused, rdb.SQLState(tryRaise(t, db)), "raise passed an idle pre-install snapshot")

		limited := db.Begin()
		require.NoError(t, limited.Error)
		defer limited.Rollback()
		for _, stmt := range restricted {
			require.NoError(t, limited.Exec(stmt).Error, stmt)
		}
		require.NoError(t, limited.Raw("SELECT query = '<insufficient privilege>' FROM pg_stat_activity WHERE pid=?", pid).Scan(&ok).Error)
		require.True(t, ok, "the raising role must not be able to read the session")
		require.Equal(t, raiseRefused, rdb.SQLState(limited.Exec(raise).Error), "raise passed a session its role cannot read")
		require.NoError(t, limited.Rollback().Error)

		// Admitted through the pre-install branch. It still holds the table lock.
		require.NoError(t, repeatable.Exec(legacyUpsert).Error)
		require.True(t, rdb.IsLockNotAvailable(tryRaise(t, db)), "raise passed an open pre-install writer")
		require.NoError(t, repeatable.Commit().Error)
		require.Equal(t, raiseRefused, rdb.SQLState(tryRaise(t, db)), "raise passed the second snapshot")
		require.NoError(t, serializable.Rollback().Error)
		awaitDrain(t, db)
		require.NoError(t, tryRaise(t, db, restricted...), "a role that may only change the floor can raise a drained one")

		preparedHoldsTheRaise(t, db)
		newerSessionsDoNotHoldTheRaise(t, db)
		stampIsMaintained(t, db)

		require.NoError(t, db.Exec(raise).Error)
		require.Equal(t, "DCA01", rdb.SQLState(db.Exec(legacyUpsert).Error))
	})

	t.Run("control: a raise that does not drain", func(t *testing.T) {
		db, install := fresh(t)
		old, _ := open(t, db, sql.LevelRepeatableRead)
		install()
		var floor string
		require.NoError(t, db.Raw("SELECT prosrc FROM pg_proc WHERE proname='dc_preserve_writer_floor' AND pronamespace=current_schema()::regnamespace").Scan(&floor).Error)
		undrained := strings.Replace(floor, "IF OLD.minimum_protocol = 0 THEN", "IF false THEN", 1)
		require.NotEqual(t, floor, undrained)
		require.NoError(t, db.Exec("CREATE OR REPLACE FUNCTION dc_preserve_writer_floor() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog AS $writer$"+undrained+"$writer$").Error)
		require.NoError(t, db.Exec(raise).Error)
		require.NoError(t, old.Exec(legacyUpsert).Error)
		require.NoError(t, old.Commit().Error, "control: the unregistered writer commits under floor 3")
	})
}

// preparedHoldsTheRaise prepares a transaction, which leaves pg_stat_activity, and
// tries the raise. A server with max_prepared_transactions = 0 cannot hold one, and
// then the test asserts that instead. The migration harness runs servers that allow
// them and sets DC_IT_PREPARED_XACTS, which makes the real case mandatory.
func preparedHoldsTheRaise(t *testing.T, db *gorm.DB) {
	t.Helper()
	var slots int
	require.NoError(t, db.Raw("SELECT current_setting('max_prepared_transactions')::int").Scan(&slots).Error)
	if os.Getenv("DC_IT_PREPARED_XACTS") != "" {
		require.Positive(t, slots, "this server must allow prepared transactions")
	}
	require.NoError(t, db.Connection(func(conn *gorm.DB) error {
		// A new statement each time: the refused PREPARE must not stop the ROLLBACK.
		conn = conn.Session(&gorm.Session{NewDB: true})
		require.NoError(t, conn.Exec("BEGIN").Error)
		require.NoError(t, conn.Exec("CREATE TABLE prepared_probe ()").Error)
		err := conn.Exec("PREPARE TRANSACTION 'dc-writer-admission'").Error
		if slots == 0 {
			require.Equal(t, "55000", rdb.SQLState(err))
			return conn.Exec("ROLLBACK").Error
		}
		return err
	}))
	if slots == 0 {
		return
	}
	refusal := tryRaise(t, db)
	require.NoError(t, db.Exec("ROLLBACK PREPARED 'dc-writer-admission'").Error)
	require.Equal(t, raiseRefused, rdb.SQLState(refusal), "raise passed a prepared transaction")
	awaitDrain(t, db)
}

// A session whose xid is newer than the raising one is not an old one.
func newerSessionsDoNotHoldTheRaise(t *testing.T, db *gorm.DB) {
	t.Helper()
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, tx.Exec("SELECT pg_current_xact_id()").Error)
	newer := db.Begin()
	require.NoError(t, newer.Error)
	defer newer.Rollback()
	require.NoError(t, newer.Exec("SELECT pg_current_xact_id()").Error)
	require.NoError(t, tx.Exec(raise).Error, "a newer session held the raise back")
}

// stampIsMaintained checks that a caller cannot move the installation stamp, and
// that one carried over from another server refuses the raise until a floor-0 change
// replaces it with a current one.
func stampIsMaintained(t *testing.T, db *gorm.DB) {
	t.Helper()
	var ok bool
	require.NoError(t, db.Exec("UPDATE control_writer_admission SET installed_xid=1").Error)
	require.NoError(t, db.Raw("SELECT installed_xid > 1 FROM control_writer_admission").Scan(&ok).Error)
	require.True(t, ok, "a caller moved the installation stamp")
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		for _, stmt := range []string{
			"ALTER TABLE control_writer_admission DISABLE TRIGGER dc_preserve_writer_floor",
			"UPDATE control_writer_admission SET installed_xid = installed_xid + 1000000000",
			"ALTER TABLE control_writer_admission ENABLE ALWAYS TRIGGER dc_preserve_writer_floor",
		} {
			if err := tx.Exec(stmt).Error; err != nil {
				return err
			}
		}
		return nil
	}))
	require.Equal(t, raiseRefused, rdb.SQLState(tryRaise(t, db)), "raise trusted a stamp from another server")
	require.NoError(t, db.Exec("UPDATE control_writer_admission SET generation=0").Error)
	awaitDrain(t, db)
}
