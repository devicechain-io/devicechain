// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package writeradmission

import (
	"slices"
	"testing"

	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// schemaInventory is every column, constraint, index, trigger and routine of the area.
const schemaInventory = `SELECT string_agg(v, E'\n' ORDER BY v COLLATE "C") FROM (
 SELECT concat_ws('|','column',c.relname,a.attnum,a.attname,format_type(a.atttypid,a.atttypmod),a.attnotnull,a.attisdropped) v
  FROM pg_class c JOIN pg_attribute a ON a.attrelid=c.oid WHERE c.relnamespace=current_schema()::regnamespace AND c.relkind='r' AND a.attnum>0
 UNION ALL SELECT concat_ws('|','constraint',conrelid::regclass,conname,pg_get_constraintdef(oid)) FROM pg_constraint WHERE connamespace=current_schema()::regnamespace
 UNION ALL SELECT concat_ws('|','index',indexname,indexdef) FROM pg_indexes WHERE schemaname=current_schema()
 UNION ALL SELECT concat_ws('|','trigger',t.tgenabled,pg_get_triggerdef(t.oid)) FROM pg_trigger t JOIN pg_class c ON c.oid=t.tgrelid
  WHERE c.relnamespace=current_schema()::regnamespace AND NOT t.tgisinternal
 UNION ALL SELECT concat_ws('|','routine',proname,md5(prosrc),prosecdef,proacl::text) FROM pg_proc WHERE pronamespace=current_schema()::regnamespace
) facts`

// HistoricalReplay loses the marker of every migration from first up to the
// interlock, one at a time, with the interlock installed. That is the state in which
// a pod restarts after an upgrade. Each must run again and change nothing.
//
// superseded names a migration whose routine a later one replaced, with the statement
// that restores it. It refuses today's catalog with or without the interlock, so it
// replays against the restored routine, in a transaction that is rolled back.
//
// The control weakens one guard and requires a replay to notice.
func HistoricalReplay(t *testing.T, db *gorm.DB, chain []*gormigrate.Migration, first, interlock, markers string,
	superseded map[string]string, reopen func(), check func(*gorm.DB) error,
) {
	checkMajor(t, db)
	require.NoError(t, check(db))
	var before string
	require.NoError(t, db.Raw(schemaInventory).Scan(&before).Error)
	require.Contains(t, before, "dc_admit_control_writer")
	at := func(id string) int {
		return slices.IndexFunc(chain, func(m *gormigrate.Migration) bool { return m.ID == id })
	}
	require.Positive(t, at(first))
	require.Less(t, at(first), at(interlock))
	for _, m := range chain[at(first):at(interlock)] {
		t.Run(m.ID, func(t *testing.T) {
			if restore, ok := superseded[m.ID]; ok {
				require.Error(t, m.Migrate(db), "no longer superseded: replay it like the others")
				tx := db.Begin()
				require.NoError(t, tx.Error)
				defer tx.Rollback()
				require.NoError(t, tx.Exec(restore).Error)
				require.NoError(t, m.Migrate(tx))
				return
			}
			lost := db.Exec("DELETE FROM "+markers+" WHERE id=?", m.ID)
			require.NoError(t, lost.Error)
			require.EqualValues(t, 1, lost.RowsAffected)
			reopen()
			var back int
			require.NoError(t, db.Raw("SELECT count(*) FROM "+markers+" WHERE id=?", m.ID).Scan(&back).Error)
			require.Equal(t, 1, back, "the migration did not run again")
			var after string
			require.NoError(t, db.Raw(schemaInventory).Scan(&after).Error)
			require.Equal(t, before, after)
			require.NoError(t, check(db))
		})
	}
	require.NoError(t, db.Exec("ALTER TABLE control_activation_identities ENABLE TRIGGER dc_admit_control_writer").Error)
	require.ErrorContains(t, chain[at(first)].Migrate(db), "catalog", "control: a replay accepted a weakened guard")
}
