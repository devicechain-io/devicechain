// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package schema

import (
	"fmt"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/devicechain-io/dc-microservice/rdb"
)

func promotionPG(t *testing.T) (*gorm.DB, *gorm.DB) {
	t.Helper()
	host, port := "127.0.0.1", 5432
	if h := os.Getenv("DC_IT_PGHOST"); h != "" {
		host = h
	}
	if p := os.Getenv("DC_IT_PGPORT"); p != "" {
		n, err := strconv.Atoi(p)
		require.NoError(t, err)
		port = n
	}
	open := func(database string) *gorm.DB {
		dsn := fmt.Sprintf("host=%s port=%d user=postgres password=postgres dbname=%s sslmode=disable connect_timeout=10", host, port, database)
		db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
		require.NoError(t, err)
		sqldb, err := db.DB()
		require.NoError(t, err)
		sqldb.SetMaxOpenConns(4)
		t.Cleanup(func() { _ = sqldb.Close() })
		return db
	}
	name := fmt.Sprintf("it_promo_%d", time.Now().UnixNano())
	admin := open("postgres")
	require.NoError(t, admin.Exec(`CREATE DATABASE `+name).Error)
	t.Cleanup(func() { _ = admin.Exec(`DROP DATABASE IF EXISTS ` + name + ` WITH (FORCE)`).Error })
	return open(name), open(name)
}

func promotionDDLPresent(t *testing.T, db *gorm.DB) (columns, triggers int64) {
	t.Helper()
	require.NoError(t, db.Raw(`SELECT count(*) FROM information_schema.columns WHERE
		(table_name = 'intents' AND column_name = 'draft_authors') OR (table_name = 'intent_versions' AND column_name = 'authors')`).Scan(&columns).Error)
	require.NoError(t, db.Raw(`SELECT count(*) FROM pg_trigger WHERE tgname = 'intent_draft_authors' AND NOT tgisinternal`).Scan(&triggers).Error)
	return columns, triggers
}

// v1.18 warms both SELECT * plans on one physical connection. Reuse the plans
// and the old edit under its runtime grants while the other pool changes DDL and grants.
func TestPromotionKeepsWarmReadsOnPostgres(t *testing.T) {
	db, old := promotionPG(t)
	require.NoError(t, gormigrate.New(db, &gormigrate.Options{UseTransaction: false}, Migrations[:len(Migrations)-1]).Migrate())
	require.NoError(t, db.Exec(`INSERT INTO intents (tenant_id, token, name, owner, lifecycle)
		VALUES ('acme', 'old', 'old', 'author', 'SHADOW')`).Error)
	require.NoError(t, db.Exec(`INSERT INTO intent_versions
		(tenant_id, intent_id, version, spec, spec_digest, spec_schema, compiler_build,
		group_token, group_version, point_key, class, published_by)
		VALUES ('acme', 1, 1, '{}', 'old-draft', 1, 'build', 'group', 1, 'key', 'SCHEDULE', 'old-pod')`).Error)
	role := rdb.QuoteIdentifier(fmt.Sprintf("it_promo_runtime_%d", time.Now().UnixNano()))
	require.NoError(t, db.Exec("CREATE ROLE "+role).Error)
	t.Cleanup(func() {
		require.NoError(t, db.Exec("DROP OWNED BY "+role).Error)
		require.NoError(t, db.Exec("DROP ROLE "+role).Error)
	})
	require.NoError(t, db.Exec("GRANT USAGE ON SCHEMA public TO "+role).Error)
	require.NoError(t, db.Exec("GRANT SELECT, INSERT, UPDATE ON intents TO "+role).Error)
	require.NoError(t, db.Exec("GRANT SELECT, INSERT ON intent_versions TO "+role).Error)
	require.NoError(t, db.Exec("GRANT USAGE ON ALL SEQUENCES IN SCHEMA public TO "+role).Error)
	// An operator's own default privilege gives every new table a grant for somebody else.
	reader := rdb.QuoteIdentifier(fmt.Sprintf("it_promo_reader_%d", time.Now().UnixNano()))
	require.NoError(t, db.Exec("CREATE ROLE "+reader).Error)
	t.Cleanup(func() {
		require.NoError(t, db.Exec("DROP OWNED BY "+reader).Error)
		require.NoError(t, db.Exec("DROP ROLE "+reader).Error)
	})
	require.NoError(t, db.Exec("ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT SELECT ON TABLES TO "+reader).Error)
	require.NoError(t, old.WithContext(t.Context()).Connection(func(conn *gorm.DB) error {
		conn = conn.Session(&gorm.Session{}) // an expected error must not stick to the next statement
		require.NoError(t, conn.Exec("SET ROLE "+role).Error)
		defer func() { require.NoError(t, conn.Exec("RESET ROLE").Error) }()
		read := func() {
			var intents []intentSnapshot
			var versions []intentVersionSnapshot
			require.NoError(t, conn.Where("tenant_id = ? AND token = ?", "acme", "old").Limit(1).Find(&intents).Error)
			require.NoError(t, conn.Where("tenant_id = ? AND intent_id = ? AND version = ?", "acme", 1, 1).Limit(1).Find(&versions).Error)
			require.Len(t, intents, 1)
			require.Len(t, versions, 1)
			require.Equal(t, "old-draft", versions[0].SpecDigest)
		}
		edit := func(digest string) {
			res := conn.Exec(`UPDATE intents SET draft_spec = '{}', draft_digest = ?, updated_at = now()
				WHERE tenant_id = 'acme' AND id = 1`, digest)
			require.NoError(t, res.Error)
			require.EqualValues(t, 1, res.RowsAffected)
		}
		create := func(token string) {
			require.NoError(t, conn.Exec(`INSERT INTO intents (tenant_id, token, name, owner, lifecycle, draft_spec, draft_digest)
				VALUES ('acme', ?, 'old', 'author', 'DRAFT', '{}', 'first')`, token).Error)
			require.NoError(t, conn.Exec(`INSERT INTO intent_versions
				(tenant_id, intent_id, version, spec, spec_digest, spec_schema, compiler_build,
				group_token, group_version, point_key, class, published_by)
				SELECT tenant_id, id, 1, '{}', 'first', 1, 'build', 'group', 1, 'key', 'SCHEDULE', 'old-pod'
				FROM intents WHERE token = ?`, token).Error)
		}
		read()
		require.NoError(t, NewIntentPromotionSchema().Migrate(db))
		read()
		create("window")
		edit("during-migration") // attribution exists but the runtime grants are still pending

		require.NoError(t, db.Exec("GRANT SELECT, INSERT ON intent_authorship TO "+role).Error)
		require.NoError(t, db.Exec("GRANT UPDATE (draft_authors) ON intent_authorship TO "+role).Error)
		require.NoError(t, db.Exec("REVOKE EXECUTE ON FUNCTION invalidate_intent_draft_authors() FROM PUBLIC").Error)
		require.NoError(t, db.Exec(`INSERT INTO intent_authorship (tenant_id, intent_id, version, draft_authors)
			VALUES ('acme', 1, 0, 'during-migration binding')`).Error)
		edit("after-grants")
		edit("during-migration")
		var draft intentAuthorshipSnapshot
		require.NoError(t, db.Where("tenant_id = ? AND intent_id = ? AND version = 0", "acme", 1).Take(&draft).Error)
		require.False(t, draft.DraftAuthors.Valid)
		create("granted")
		read()

		// A grant that is only partly there must fail the edit. Skipping would keep a stale binding.
		require.NoError(t, db.Exec("REVOKE SELECT ON intent_authorship FROM "+role).Error)
		require.ErrorContains(t, conn.Exec(`UPDATE intents SET draft_digest = 'unseen' WHERE tenant_id = 'acme' AND id = 1`).Error,
			"permission denied for table intent_authorship")
		return nil
	}))
}

// A table lock held by live traffic must end this migration's DDL in a bounded lock timeout
// and a retry, never a queue behind which every reader and writer of the table waits. After
// the lock is released a replay finishes, and a second replay changes nothing.
func TestPromotionMigrationBoundsItsLockWaitsAndReplaysOnPostgres(t *testing.T) {
	db, holder := promotionPG(t)
	last := Migrations[len(Migrations)-1]
	require.Equal(t, NewIntentPromotionSchema().ID, last.ID)
	require.NoError(t, gormigrate.New(db, &gormigrate.Options{UseTransaction: false}, Migrations[:len(Migrations)-1]).Migrate())

	oldLock, oldAttempts := promotionLockTimeout, promotionDDLAttempts
	t.Cleanup(func() { promotionLockTimeout, promotionDDLAttempts = oldLock, oldAttempts })
	promotionLockTimeout, promotionDDLAttempts = "100ms", 2

	// Hold a writer lock that conflicts with CREATE TRIGGER in an open transaction.
	tx := holder.Begin()
	require.NoError(t, tx.Error)
	require.NoError(t, tx.Exec(`LOCK TABLE intents IN ROW EXCLUSIVE MODE`).Error)
	released := false
	var once sync.Once
	release := func() { once.Do(func() { released = true; _ = tx.Rollback().Error }) }
	t.Cleanup(release)

	done := make(chan error, 1)
	go func() { done <- NewIntentPromotionSchema().Migrate(db) }()
	var err error
	select {
	case err = <-done:
	case <-time.After(8 * time.Second):
		release()
		<-done
		t.Fatal("the DDL waited on the held lock instead of timing out")
	}
	require.Error(t, err)
	require.True(t, rdb.IsLockNotAvailable(err), "want a lock timeout, got %v", err)
	// While the DDL waited, a reader of the table was never queued behind it.
	var n int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM intents`).Scan(&n).Error)
	columns, triggers := promotionDDLPresent(t, db)
	require.EqualValues(t, 0, columns)
	require.EqualValues(t, 0, triggers)

	// The lock is released while a retry is pending: the migration completes by itself.
	promotionDDLAttempts = 20
	go func() { time.Sleep(600 * time.Millisecond); release() }()
	require.NoError(t, NewIntentPromotionSchema().Migrate(db))
	require.True(t, released)
	columns, triggers = promotionDDLPresent(t, db)
	require.EqualValues(t, 0, columns)
	require.EqualValues(t, 1, triggers)

	// Replay after an interruption at any step is a no-op.
	require.NoError(t, NewIntentPromotionSchema().Migrate(db))
	columns, triggers = promotionDDLPresent(t, db)
	require.EqualValues(t, 0, columns)
	require.EqualValues(t, 1, triggers)
}
