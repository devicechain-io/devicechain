// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package controljournal

import (
	"context"
	"net"
	"net/url"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func journalPostgres(t *testing.T) (*gorm.DB, string) {
	t.Helper()
	env := func(key, fallback string) string {
		if value := os.Getenv(key); value != "" {
			return value
		}
		return fallback
	}
	dsn := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(env("DC_IT_PGUSER", "postgres"), env("DC_IT_PGPASSWORD", "postgres")),
		Host:     net.JoinHostPort(env("DC_IT_PGHOST", "127.0.0.1"), env("DC_IT_PGPORT", "5432")),
		Path:     "/postgres",
		RawQuery: "sslmode=disable&connect_timeout=5",
	}
	db, err := gorm.Open(postgres.Open(dsn.String()), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })

	schema := "journal_" + strconv.FormatInt(time.Now().UnixNano(), 36)
	require.NoError(t, db.Exec("CREATE SCHEMA "+schema).Error)
	t.Cleanup(func() { require.NoError(t, db.Exec("DROP SCHEMA "+schema+" CASCADE").Error) })
	return db, schema
}

func TestReadReadinessUsesReadOnlyTransaction(t *testing.T) {
	// Install an invoker-security dormant guard in a private schema. The journal
	// reads the actual PostgreSQL catalogs before calling the owner.
	db, schema := journalPostgres(t)
	const source = "BEGIN RETURN NEW; END;"
	const stamps = "prepared_epoch bigint NOT NULL, prepared_revision bigint NOT NULL"
	const positive = "CONSTRAINT control_prepared_stamp CHECK (prepared_epoch > 0 AND prepared_revision > 0)"
	const stage = "CREATE TABLE control_activation_stages (tenant_id varchar(128) PRIMARY KEY, " + stamps + ", " + positive + ")"
	require.NoError(t, db.Connection(func(conn *gorm.DB) error {
		require.NoError(t, conn.Exec("SET search_path TO "+schema).Error)
		defer func() { require.NoError(t, conn.Exec("RESET search_path").Error) }()
		for _, ddl := range []string{
			`CREATE TABLE control_admission_policies (
				tenant_id varchar(128) PRIMARY KEY,
				requested varchar(16) NOT NULL CHECK (requested IN ('INHERIT', 'SHADOW')),
				effective varchar(16) NOT NULL CHECK (effective = 'SHADOW'),
				revision bigint NOT NULL, synced_at timestamptz)`,
			"ALTER TABLE control_admission_policies ADD COLUMN activation_epoch bigint",
			"ALTER TABLE control_admission_policies ADD CONSTRAINT control_guard_shadow_only CHECK (activation_epoch IS NULL)",
			stage,
			"CREATE TABLE guarded_effect (tenant_id varchar(128) NOT NULL)",
			"CREATE FUNCTION require_guard() RETURNS trigger LANGUAGE plpgsql AS $$" + source + "$$",
			"CREATE TRIGGER guard_effect BEFORE UPDATE ON guarded_effect FOR EACH ROW EXECUTE FUNCTION require_guard()",
			"ALTER TABLE guarded_effect DISABLE TRIGGER guard_effect",
		} {
			require.NoError(t, conn.Exec(ddl).Error)
		}
		j := &Journal{db: &rdb.RdbManager{Database: conn}}
		ctx := core.WithTenant(t.Context(), "acme")
		guard := GuardContract{Schema: schema, Function: "require_guard", DormantSource: source,
			Triggers: []GuardTrigger{{Table: "guarded_effect", Trigger: "guard_effect", EventMask: 19}}}
		var readOnly string
		evidence, err := j.ReadReadiness(ctx, "acme", guard, func(tx *gorm.DB, _ time.Time, _ *ReadinessEvidence) error {
			return tx.Raw("SHOW transaction_read_only").Row().Scan(&readOnly)
		})
		require.NoError(t, err)
		require.Equal(t, GuardDormant, evidence.Guard)
		require.Equal(t, "on", readOnly)

		// An idle tenant's policy copy goes stale with no journal traffic to renew it. The
		// read renews it, also while PREPARE holds the stage, but there only for the same revision.
		require.NoError(t, conn.Migrator().CreateTable(&rdb.PurgedTenant{}))
		for _, tc := range []struct {
			name   string
			staged bool
			answer int64
			want   string
		}{{"idle", false, 3, "3"}, {"staged", true, 3, "3"}, {"staged and moved", true, 4, ""}} {
			require.NoError(t, conn.Exec(`INSERT INTO control_admission_policies (tenant_id, requested, effective, revision, synced_at)
				VALUES ('acme', 'SHADOW', 'SHADOW', 3, now() - interval '5 minutes')`).Error)
			if tc.staged {
				require.NoError(t, conn.Exec("INSERT INTO "+controlActivationStages+" (tenant_id, prepared_epoch, prepared_revision) VALUES ('acme', 1, 4)").Error)
			}
			idle := &Journal{live: &rdb.RdbManager{Microservice: &core.Microservice{FunctionalArea: DeviceManagement}},
				stores: map[int]*gorm.DB{0: conn}, source: func(context.Context, string) (Policy, error) {
					return Policy{TenantId: "acme", Requested: control.ModeShadow, Effective: control.ModeShadow, Revision: tc.answer}, nil
				}}
			evidence, err := idle.ReadReadiness(ctx, "acme", guard, func(*gorm.DB, time.Time, *ReadinessEvidence) error { return nil })
			require.NoError(t, err)
			require.Equal(t, tc.want, evidence.PolicyRevision, tc.name)
			require.NoError(t, conn.Exec("DELETE FROM control_admission_policies").Error)
			require.NoError(t, conn.Exec("DELETE FROM "+controlActivationStages).Error)
		}

		// The prepared-stamp verdict comes from the real catalog: each departure from the
		// owning migration's table is named, and the correct table reads dormant again. Each
		// read uses a fresh journal, since one journal spaces its evidence reads apart.
		guardOf := func() string {
			t.Helper()
			fresh := &Journal{db: &rdb.RdbManager{Database: conn}}
			evidence, err := fresh.ReadReadiness(ctx, "acme", guard, func(*gorm.DB, time.Time, *ReadinessEvidence) error { return nil })
			require.NoError(t, err)
			return evidence.Guard
		}
		for _, tc := range []struct{ name, want, alter string }{
			{"unlogged stage", GuardIncorrect, "SET UNLOGGED"},
			{"missing revision", GuardMissing, "DROP COLUMN prepared_revision"},
			{"integer epoch", GuardIncorrect, "ALTER COLUMN prepared_epoch TYPE integer"},
			{"nullable revision", GuardIncorrect, "ALTER COLUMN prepared_revision DROP NOT NULL"},
			{"defaulted epoch", GuardIncorrect, "ALTER COLUMN prepared_epoch SET DEFAULT 1"},
			{"identity epoch", GuardIncorrect, "ALTER COLUMN prepared_epoch ADD GENERATED BY DEFAULT AS IDENTITY"},
			{"identity revision", GuardIncorrect, "ALTER COLUMN prepared_revision ADD GENERATED ALWAYS AS IDENTITY"},
			{"missing tenant", GuardIncorrect, "DROP COLUMN tenant_id"},
			{"wrong tenant type", GuardIncorrect, "ALTER COLUMN tenant_id TYPE text"},
			{"short tenant", GuardIncorrect, "ALTER COLUMN tenant_id TYPE varchar(64)"},
			{"missing key", GuardIncorrect, "DROP CONSTRAINT control_activation_stages_pkey"},
			{"composite key", GuardIncorrect, "DROP CONSTRAINT control_activation_stages_pkey, ADD PRIMARY KEY (tenant_id, prepared_epoch)"},
			{"missing check", GuardIncorrect, "DROP CONSTRAINT control_prepared_stamp"},
			{"weak check", GuardIncorrect, "DROP CONSTRAINT control_prepared_stamp, ADD CONSTRAINT control_prepared_stamp CHECK (prepared_epoch > 0)"},
			{"unvalidated check", GuardIncorrect, "DROP CONSTRAINT control_prepared_stamp, ADD " + positive + " NOT VALID"},
		} {
			require.NoError(t, conn.Exec("ALTER TABLE "+controlActivationStages+" "+tc.alter).Error)
			require.Equal(t, tc.want, guardOf(), tc.name)
			require.NoError(t, conn.Exec("DROP TABLE "+controlActivationStages).Error)
			require.NoError(t, conn.Exec(stage).Error)
		}
		require.Equal(t, GuardDormant, guardOf())

		// The guard reads the EFFECTIVE marker, so a value this connection
		// inherits (a startup option, the server file, or a session SET, which
		// is what a startup option becomes) is a default too, not only a
		// role or database setting.
		for _, marker := range []string{"devicechain.control_write", "devicechain.attr_purge_tenant"} {
			require.NoError(t, conn.Exec("SELECT set_config(?, '1:1:acme', false)", marker).Error)
			require.Equal(t, GuardIncorrect, guardOf(), marker+" inherited by the session")
			require.NoError(t, conn.Exec("SELECT set_config(?, '', false)", marker).Error)
			require.Equal(t, GuardDormant, guardOf(), marker+" cleared")
		}

		// A companion object outside the contract makes a matching catalog INCORRECT.
		plain := guard
		guard.Companion = func(*gorm.DB) (bool, error) { return false, nil }
		require.Equal(t, GuardIncorrect, guardOf(), "a failed companion")
		guard.Companion = func(*gorm.DB) (bool, error) { return true, nil }
		require.Equal(t, GuardDormant, guardOf(), "a passing companion")
		guard = plain

		require.NoError(t, conn.Exec("DROP TABLE "+controlActivationStages).Error)
		require.Equal(t, GuardMissing, guardOf())
		return nil
	}))
}

func TestBudgetRechecksObservationAfterPostgresLockWait(t *testing.T) {
	db, schema := journalPostgres(t)
	enableBudgetEnforcement(t)
	require.NoError(t, db.Exec("CREATE TABLE "+schema+`.control_budget_scopes (
		tenant_id varchar(128), scope varchar(128), leases text NOT NULL, PRIMARY KEY (tenant_id, scope)
	)`).Error)
	require.NoError(t, db.Exec("INSERT INTO "+schema+".control_budget_scopes VALUES ('a', 'site', '{}')").Error)

	for _, age := range []time.Duration{time.Second, time.Minute} {
		t.Run(age.String(), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(core.WithTenant(t.Context(), "a"), 10*time.Second)
			defer cancel()
			begin := func() *gorm.DB {
				tx := db.WithContext(ctx).Begin()
				require.NoError(t, tx.Error)
				require.NoError(t, tx.Exec("SET LOCAL search_path TO "+schema).Error)
				return tx
			}
			holder := begin()
			key := Reservation{tenant: "a", scope: "site"}
			require.NoError(t, holder.Exec("SELECT 1 FROM control_budget_scopes WHERE tenant_id = ? AND scope = ? FOR UPDATE", key.tenant, key.scope).Error)

			waiter := begin()
			defer waiter.Rollback()
			var pid int
			var observed time.Time
			require.NoError(t, waiter.Raw("SELECT pg_backend_pid(), clock_timestamp()").Row().Scan(&pid, &observed))
			var row Row
			var slot *Reservation
			done := make(chan struct{})
			go func() {
				defer close(done)
				row, slot = checkObservedBudget(waiter, observed, age)
			}()
			defer func() {
				cancel()
				<-done
			}()

			// Prove the initial check passed and keep the row locked for a
			// full second on the database clock, even for the fresh control.
			require.Eventually(t, func() bool {
				var ready bool
				err := holder.Raw("SELECT pg_backend_pid() = ANY(pg_blocking_pids(?)) AND clock_timestamp() >= ?",
					pid, observed.Add(time.Second)).Row().Scan(&ready)
				return err == nil && ready
			}, 5*time.Second, 10*time.Millisecond)
			require.NoError(t, holder.Commit().Error)
			<-done
			require.NoError(t, waiter.Commit().Error)

			reader := begin()
			defer reader.Rollback()
			leases, err := loadBudget(reader, key, false)
			require.NoError(t, err)
			require.False(t, row.CapturedAt.Before(observed.Add(time.Second)))
			checkBudgetResult(t, age, row, slot, leases)
		})
	}
}

// The refresher reads the stages after it waits for the owner lock. On a
// connection whose default is REPEATABLE READ its snapshot would be taken by
// the lock statement, before the owner committed, and miss the stage the owner
// inserted while the refresher waited, advancing the projection past a
// prepared transition. The refresh pins READ COMMITTED, so it sees the stage.
func TestPolicyRefreshSeesStageCommittedDuringOwnerLockWait(t *testing.T) {
	for area, exclusive := range map[string]string{
		DeviceManagement: "SELECT pg_advisory_xact_lock(hashtextextended('dm:control:' || ?, 0))",
		CommandDelivery:  "SELECT pg_advisory_xact_lock(hashtextextended(?, 20270405000106))",
	} {
		t.Run(area, func(t *testing.T) {
			db, schema := journalPostgres(t)
			ctx, cancel := context.WithTimeout(core.WithTenant(t.Context(), "a"), 10*time.Second)
			defer cancel()
			require.NoError(t, db.Connection(func(conn *gorm.DB) error {
				conn = conn.Session(&gorm.Session{NewDB: true, SkipDefaultTransaction: true})
				require.NoError(t, conn.Exec("SET search_path TO "+schema).Error)
				require.NoError(t, conn.Migrator().CreateTable(&ActivationStage{}, &Policy{}))
				require.NoError(t, conn.Exec("SET SESSION CHARACTERISTICS AS TRANSACTION ISOLATION LEVEL REPEATABLE READ").Error)
				defer func() {
					require.NoError(t, conn.Exec("SET SESSION CHARACTERISTICS AS TRANSACTION ISOLATION LEVEL READ COMMITTED").Error)
				}()
				var pid int
				require.NoError(t, conn.Raw("SELECT pg_backend_pid()").Row().Scan(&pid))
				j := &Journal{
					live:   &rdb.RdbManager{Microservice: &core.Microservice{FunctionalArea: area}},
					stores: map[int]*gorm.DB{0: conn},
					source: func(context.Context, string) (Policy, error) {
						return Policy{TenantId: "a", Requested: control.ModeShadow, Effective: control.ModeShadow, Revision: 7}, nil
					},
				}

				owner := db.WithContext(ctx).Begin()
				require.NoError(t, owner.Error)
				defer owner.Rollback()
				require.NoError(t, owner.Exec("SET LOCAL search_path TO "+schema).Error)
				require.NoError(t, owner.Exec(exclusive, "a").Error)

				// The refresh has its own one-second database budget, which covers
				// the wait below and the owner's commit: a deadline error here means
				// the runner was too slow, not that the stage was missed.
				refreshed := make(chan error, 1)
				go func() { refreshed <- j.refreshPolicy(ctx, "a") }()
				// The refresher is blocked by the owner's lock before the stage exists.
				require.Eventually(t, func() bool {
					var waiting bool
					err := owner.Raw("SELECT pg_backend_pid() = ANY(pg_blocking_pids(?))", pid).Row().Scan(&waiting)
					return err == nil && waiting
				}, 5*time.Second, 10*time.Millisecond)
				require.NoError(t, owner.Create(&ActivationStage{TenantId: "a", PreparedEpoch: 2, PreparedRevision: 7}).Error)
				require.NoError(t, owner.Commit().Error)
				require.NoError(t, <-refreshed)

				var count int64
				require.NoError(t, conn.Model(&Policy{}).Count(&count).Error)
				require.Zero(t, count, "the refresh advanced the projection past a stage committed while it waited")
				return nil
			}))
		})
	}
}

func TestPolicyRefreshUsesOwnerLockOnPostgres(t *testing.T) {
	for area, exclusive := range map[string]string{
		DeviceManagement: "SELECT pg_advisory_xact_lock(hashtextextended('dm:control:' || ?, 0))",
		CommandDelivery:  "SELECT pg_advisory_xact_lock(hashtextextended(?, 20270405000106))",
	} {
		t.Run(area, func(t *testing.T) {
			db, schema := journalPostgres(t)
			ctx := core.WithTenant(t.Context(), "a")
			require.NoError(t, db.Connection(func(conn *gorm.DB) error {
				conn = conn.Session(&gorm.Session{NewDB: true, SkipDefaultTransaction: true})
				require.NoError(t, conn.Exec("SET search_path TO "+schema).Error)
				require.NoError(t, conn.Exec("SET lock_timeout = '50ms'").Error)
				require.NoError(t, conn.Migrator().CreateTable(&ActivationStage{}, &Policy{}))
				j := &Journal{
					live:   &rdb.RdbManager{Microservice: &core.Microservice{FunctionalArea: area}},
					stores: map[int]*gorm.DB{0: conn},
					source: func(context.Context, string) (Policy, error) {
						return Policy{TenantId: "a", Requested: control.ModeShadow, Effective: control.ModeShadow, Revision: 7}, nil
					},
				}
				holder := db.Begin()
				defer holder.Rollback()
				require.NoError(t, holder.Exec(exclusive, "a").Error)
				require.Equal(t, "55P03", rdb.SQLState(j.refreshPolicy(ctx, "a")))
				require.NoError(t, holder.Rollback().Error)
				stage := ActivationStage{TenantId: "a", PreparedEpoch: 2, PreparedRevision: 7}
				require.NoError(t, conn.Create(&stage).Error)
				require.NoError(t, j.refreshPolicy(ctx, "a"))
				var count int64
				require.NoError(t, conn.Model(&Policy{}).Count(&count).Error)
				require.Zero(t, count)
				require.NoError(t, conn.Delete(&stage).Error)
				require.NoError(t, j.refreshPolicy(ctx, "a"))
				var projection Policy
				require.NoError(t, conn.Take(&projection).Error)
				require.EqualValues(t, 7, projection.Revision)
				return nil
			}))
		})
	}
}

// The refresher reads the stage after its wait on the owner lock. Under a REPEATABLE READ default
// a snapshot taken before that wait would miss a stage the owner committed meanwhile, and copy
// user-management's policy over the projection the stage is fencing.
func TestPolicyRefreshReadsTheStageAfterItsLockWait(t *testing.T) {
	for area, exclusive := range map[string]string{
		DeviceManagement: "SELECT pg_advisory_xact_lock(hashtextextended('dm:control:' || ?, 0))",
		CommandDelivery:  "SELECT pg_advisory_xact_lock(hashtextextended(?, 20270405000106))",
	} {
		t.Run(area, func(t *testing.T) {
			db, schema := journalPostgres(t)
			ctx := core.WithTenant(t.Context(), "a")
			synced := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
			require.NoError(t, db.Connection(func(conn *gorm.DB) error {
				conn = conn.Session(&gorm.Session{NewDB: true, SkipDefaultTransaction: true})
				require.NoError(t, conn.Exec("SET search_path TO "+schema).Error)
				require.NoError(t, conn.Exec("SET default_transaction_isolation = 'repeatable read'").Error)
				defer func() { require.NoError(t, conn.Exec("RESET default_transaction_isolation").Error) }()
				require.NoError(t, conn.Migrator().CreateTable(&ActivationStage{}, &Policy{}))
				require.NoError(t, conn.Create(&Policy{TenantId: "a", Requested: control.ModeShadow, Effective: control.ModeShadow, Revision: 6, SyncedAt: synced}).Error)
				var pid int
				require.NoError(t, conn.Raw("SELECT pg_backend_pid()").Scan(&pid).Error)
				j := &Journal{
					live:   &rdb.RdbManager{Microservice: &core.Microservice{FunctionalArea: area}},
					stores: map[int]*gorm.DB{0: conn},
					source: func(context.Context, string) (Policy, error) {
						return Policy{TenantId: "a", Requested: control.ModeShadow, Effective: control.ModeShadow, Revision: 7}, nil
					},
				}
				owner := db.Begin()
				defer owner.Rollback()
				require.NoError(t, owner.Exec("SET LOCAL search_path TO "+schema).Error)
				require.NoError(t, owner.Exec(exclusive, "a").Error)
				done := make(chan error, 1)
				go func() { done <- j.refreshPolicy(ctx, "a") }()
				require.Eventually(t, func() bool {
					var blocked bool
					return owner.Raw("SELECT pg_backend_pid() = ANY(pg_blocking_pids(?))", pid).Scan(&blocked).Error == nil && blocked
				}, 10*time.Second, 10*time.Millisecond, "the refresher must wait on the owner lock")
				require.NoError(t, owner.Create(&ActivationStage{TenantId: "a", PreparedEpoch: 2, PreparedRevision: 7}).Error)
				require.NoError(t, owner.Commit().Error)
				require.NoError(t, <-done)
				var projection Policy
				require.NoError(t, conn.Take(&projection).Error)
				require.EqualValues(t, 6, projection.Revision, "the stage fenced the refresh")
				require.True(t, projection.SyncedAt.Equal(synced), "not even the timestamp moved")
				return nil
			}))
		})
	}
}
