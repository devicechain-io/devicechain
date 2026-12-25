// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package purge

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/partition"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func newPurgeDatabase(t *testing.T) (*core.Microservice, config.DatastoreConfiguration) {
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
	ctx := context.Background()
	instance := fmt.Sprintf("umpurge%d", time.Now().UnixNano())
	require.NoError(t, rdbtest.EnsureDatabase(ctx, host, port, "postgres", "postgres", instance, ""))
	ms := &core.Microservice{InstanceId: instance, FunctionalArea: "user-management"}
	return ms, config.DatastoreConfiguration{Type: "postgres", Configuration: map[string]interface{}{
		"hostname": host, "port": port, "username": "postgres", "password": "postgres", "sslMode": "disable",
	}}
}

// newPostgresHarness runs the full user-management chain on its own database.
func newPostgresHarness(t *testing.T, stores ...Store) *harness {
	t.Helper()
	ctx := t.Context()
	service, cfg := newPurgeDatabase(t)
	mgr := &rdb.RdbManager{
		Microservice: service, Migrations: schema.Migrations, InstanceConfig: cfg,
		MicroserviceConfig: config.MicroserviceDatastoreConfiguration{MaxOpenConnections: 2},
	}
	require.NoError(t, mgr.ExecuteInitialize(ctx))
	pool, err := mgr.Database.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	store := iam.NewStore(mgr)
	h := &harness{t: t, iam: store, clock: time.Now().UTC().Truncate(time.Microsecond)}
	ms := &core.Microservice{FunctionalArea: "user-management"}
	h.reg = prometheus.NewRegistry()
	ms.UseMetricsRegistry(h.reg)
	h.coord = NewCoordinator(ms, store, mgr, stores, time.Minute, settleWindow, tokenHoldWindow, core.NewNoOpLifecycleCallbacks())
	h.coord.now = func() time.Time { return h.clock }
	return h
}

// strict sets the database default and drops the pooled connections, so every later
// transaction that names no isolation of its own starts at it.
func (h *harness) strict(level string) {
	h.t.Helper()
	db := h.coord.db.Database
	require.NoError(h.t, db.Exec(fmt.Sprintf("ALTER DATABASE %q SET default_transaction_isolation = '%s'", h.coord.db.Microservice.InstanceId, level)).Error)
	pool, err := db.DB()
	require.NoError(h.t, err)
	pool.SetMaxIdleConns(0)
	pool.SetMaxIdleConns(10)
	var got string
	require.NoError(h.t, db.Raw("SHOW default_transaction_isolation").Scan(&got).Error)
	require.Equal(h.t, level, got)
}

// A pinned tenant's purge completes even where the database defaults to a stricter isolation
// than READ COMMITTED. Completion removes the pin, and the placement guard refuses a pin change
// from a stricter transaction, so the coordinator runs its open-purge transactions at READ
// COMMITTED. The planted control runs the same purge at the inherited default and shows it
// would retry forever.
func TestAPinnedPurgeCompletesUnderAStrictDefaultIsolation(t *testing.T) {
	for _, level := range []string{"repeatable read", "serializable"} {
		for _, planted := range []bool{false, true} {
			name := level
			if planted {
				name += "/planted: inherited isolation"
			}
			t.Run(name, func(t *testing.T) {
				h := newPostgresHarness(t, &fakeStore{name: "rdb", rows: 3})
				ctx := context.Background()
				tier := &iam.TenantTier{Token: "purge-tier"}
				require.NoError(t, h.iam.CreateTenantTier(ctx, tier))
				tenant := &iam.Tenant{Token: "acme", TierID: tier.ID}
				require.NoError(t, h.iam.CreateTenant(ctx, tenant))
				table, err := h.iam.EnsurePlacement(ctx, partition.DefaultP)
				require.NoError(t, err)
				vp := (table.VPartition(h.coord.db.Microservice.InstanceId, "acme") + 1) % partition.DefaultP
				require.NoError(t, h.iam.SetTenantOverride(ctx, "acme", vp))
				require.NoError(t, h.iam.BeginTenantPurge(ctx, tenant, h.clock))
				h.strict(level)
				if planted {
					openPurgeIsolation = sql.LevelDefault
					t.Cleanup(func() { openPurgeIsolation = sql.LevelReadCommitted })
				}
				h.pass()
				h.clock = h.clock.Add(settleWindow + time.Second)
				err = h.passResult()
				if planted {
					require.ErrorContains(t, err, "READ COMMITTED")
					require.True(t, h.exists("acme"), "the inherited isolation leaves the purge open")
					return
				}
				require.NoError(t, err)
				require.False(t, h.exists("acme"), "the purge completed")
				var pins int64
				require.NoError(t, h.coord.db.Database.Model(&iam.TenantVPartitionOverride{}).Where("tenant_token = ?", "acme").Count(&pins).Error)
				require.Zero(t, pins, "the pin went with the token")
			})
		}
	}
}

func purgeGuest(t *testing.T, service *core.Microservice, cfg config.DatastoreConfiguration) *rdb.Guest {
	t.Helper()
	guest := rdb.NewGuest(service, "tsdb", cfg, config.MicroserviceDatastoreConfiguration{MaxOpenConnections: 1})
	require.NoError(t, guest.Initialize(t.Context()))
	t.Cleanup(func() { require.NoError(t, guest.Close()) })
	require.NoError(t, guest.Connect(t.Context()))
	return guest
}

func twoSlotPurge(t *testing.T) *harness {
	t.Helper()
	h := newPostgresHarness(t)
	mgr := h.coord.db
	pool, err := mgr.Database.DB()
	require.NoError(t, err)
	require.Equal(t, 2, pool.Stats().MaxOpenConnections)
	ctx := t.Context()
	tier := &iam.TenantTier{Token: "purge-tier"}
	require.NoError(t, h.iam.CreateTenantTier(ctx, tier))
	tenant := &iam.Tenant{Token: "acme", TierID: tier.ID, BrandingLogo: ptr("blob://filesystem/inst/acme/branding-logo/abc.png")}
	require.NoError(t, h.iam.CreateTenant(ctx, tenant))
	require.NoError(t, mgr.Database.Exec(`CREATE TABLE "user-management".purge_probe (tenant_id varchar)`).Error)
	require.NoError(t, mgr.Database.Exec(`INSERT INTO "user-management".purge_probe VALUES ('acme'), ('other')`).Error)
	require.NoError(t, h.iam.BeginTenantPurge(ctx, tenant, h.clock))
	return h
}

func TestPurgeTwoSlotsCompletes(t *testing.T) {
	h := twoSlotPurge(t)
	mgr := h.coord.db
	db := mgr.Database
	require.NoError(t, db.Exec(`CREATE SCHEMA "event-processing"`).Error)
	require.NoError(t, db.Exec(`CREATE TABLE "event-processing".detect_snapshots (partition_id varchar)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO "event-processing".detect_snapshots VALUES ('singleton')`).Error)

	// The guest must still classify, sweep and lift in the telemetry database.
	service, cfg := newPurgeDatabase(t)
	guest := purgeGuest(t, service, cfg)
	ts := guest.DB(t.Context())
	for _, stmt := range []string{
		`CREATE SCHEMA "event-management"`,
		`CREATE TABLE "event-management".event_management_migrations (id text)`,
		`CREATE TABLE "event-management".purged_tenants (token varchar, epoch timestamptz,
			planted_at timestamptz, completed_at timestamptz, PRIMARY KEY (token, epoch))`,
		`CREATE TABLE "event-management".readings (tenant_id varchar)`,
		`INSERT INTO "event-management".readings VALUES ('acme')`,
	} {
		require.NoError(t, ts.Exec(stmt).Error)
	}
	nc := kvRig(t)
	engine := runEngine(t, nc, answersWith(messaging.DetectPurgeReply{PartitionId: "singleton"}))
	blobs := &stubBlobs{}
	h.coord.stores = DefaultStores(mgr, guest, kvConn{nc}, detectInstance, blobs, h.iam, nil)

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	epoch := h.clock
	require.NoError(t, h.coord.RunOnce(ctx))
	lines := h.ledger("acme", epoch)
	for _, store := range h.coord.stores {
		line := lines[store.Name()]
		require.True(t, line.Complete, "%s: %+v", store.Name(), line)
	}
	var remaining []string
	require.NoError(t, db.Raw(`SELECT tenant_id FROM "user-management".purge_probe`).Scan(&remaining).Error)
	require.Equal(t, []string{"other"}, remaining)
	row, err := h.iam.TenantByToken(ctx, "acme")
	require.NoError(t, err)
	require.Nil(t, row.BrandingLogo)
	require.Len(t, blobs.deleted, 1)
	require.Equal(t, int64(1), lines[StoreObject].Rows)
	require.Positive(t, lines[StoreRelational].Rows)
	require.Equal(t, int64(1), lines[StoreTelemetry].Rows)
	var readings int
	require.NoError(t, ts.Raw(`SELECT count(*) FROM "event-management".readings`).Scan(&readings).Error)
	require.Zero(t, readings)

	h.clock = epoch.Add(settleWindow + time.Second)
	require.NoError(t, h.coord.RunOnce(ctx))
	require.False(t, h.exists("acme"))
	rec := erasureRecord(t, h, "acme", epoch)
	require.NotNil(t, rec.CompletedAt)
	require.Equal(t, lines[StoreRelational].Rows+2, rec.Rows)
	require.Equal(t, []string{"acme", "acme"}, engine.tenants())
	var fence rdb.PurgedTenant
	require.NoError(t, db.Where("token = ? AND epoch = ?", "acme", epoch).Take(&fence).Error)
	// Completion leaves the fences standing: the token is retired for good, in both databases.
	require.Nil(t, fence.CompletedAt)
	var standing int
	require.NoError(t, ts.Raw(`SELECT count(*) FROM "event-management".purged_tenants
		WHERE token = 'acme' AND completed_at IS NULL`).Scan(&standing).Error)
	require.Equal(t, 1, standing)
}

func TestPurgeTwoSlotsCancellationAndLegacyPeer(t *testing.T) {
	h := twoSlotPurge(t)
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	mgr := h.coord.db
	h.coord.stores = []Store{NewRelational(StoreRelational, mgr, StillPurging)}
	// Use a separate pool so a peer can try the old key while both slots are busy.
	guest := purgeGuest(t, mgr.Microservice, mgr.InstanceConfig)
	peer := &rdb.RdbManager{Database: guest.DB(ctx)}
	const oldKey int64 = 8988596906808030371
	tryPeer := func() (bool, error) {
		return peer.TryAdvisoryLock(ctx, oldKey, func() error { return nil })
	}

	// A synchronous barrier after PostgreSQL ran the DELETE, before Sweep
	// can commit. The ledger must still be locked and the fence already visible.
	pass, cancel := context.WithCancel(ctx)
	defer cancel()
	db := h.coord.db.Database
	deleted := false
	require.NoError(t, db.Callback().Raw().After("gorm:raw").Register("test:cancel_sweep", func(tx *gorm.DB) {
		if !strings.Contains(tx.Statement.SQL.String(), `DELETE FROM "user-management"."purge_probe"`) {
			return
		}
		require.NoError(t, tx.Error)
		require.Equal(t, int64(1), tx.RowsAffected)
		deleted = true
		ran, err := tryPeer()
		require.NoError(t, err)
		require.False(t, ran, "the previous release must skip this pass")
		err = peer.DB(ctx).Exec(`SELECT id FROM "user-management".iam_tenant_purges WHERE token = 'acme' FOR UPDATE NOWAIT`).Error
		require.True(t, rdb.IsLockNotAvailable(err), "open ledger row was not locked: %v", err)
		var fences int
		require.NoError(t, peer.DB(ctx).Raw(`SELECT count(*) FROM "user-management".purged_tenants
			WHERE token = 'acme' AND completed_at IS NULL`).Scan(&fences).Error)
		require.Equal(t, 1, fences)
		cancel()
	}))
	require.Error(t, h.coord.RunOnce(pass))
	require.True(t, deleted, "never reached the uncommitted delete")
	require.ErrorIs(t, pass.Err(), context.Canceled)
	// Cancellation may discard the connection. Allow PostgreSQL to finish
	// closing that backend before judging the lock leaked.
	require.Eventually(t, func() bool {
		ran, err := tryPeer()
		return err == nil && ran
	}, 3*time.Second, 20*time.Millisecond, "cancellation leaked the advisory lock")
	var rows int
	require.NoError(t, db.Raw(`SELECT count(*) FROM "user-management".purge_probe WHERE tenant_id = 'acme'`).Scan(&rows).Error)
	require.Equal(t, 1, rows, "the cancelled sweep must roll back")
	require.True(t, h.exists("acme"))
	rec := erasureRecord(t, h, "acme", h.clock)
	require.Nil(t, rec.ErasedAt)
	require.Nil(t, rec.CompletedAt)
	require.Empty(t, h.ledger("acme", h.clock))
}

func TestPostgresPurgeDownloadHoldSurvivesWorkerReplacement(t *testing.T) {
	h := twoSlotPurge(t)
	ctx, mgr := t.Context(), h.coord.db
	db := mgr.Database
	for _, stmt := range []string{
		`CREATE SCHEMA "update-management"`,
		`CREATE TABLE "update-management".update_management_migrations (id text)`,
		`CREATE TABLE "update-management".purged_tenants (token varchar, epoch timestamptz,
			planted_at timestamptz, completed_at timestamptz, PRIMARY KEY (token, epoch))`,
		`CREATE TABLE "update-management".control_issuer_work (tenant_id varchar, work_id varchar,
			PRIMARY KEY (tenant_id, work_id))`,
	} {
		require.NoError(t, db.Exec(stmt).Error)
	}
	require.NoError(t, db.Exec(`INSERT INTO "update-management".control_issuer_work
		VALUES ('acme', ?), ('other', ?), ('acme', 'publish'), ('plain', 'publish')`, cj.DownloadWorkPrefix+"dead", cj.DownloadWorkPrefix+"live").Error)
	plain, err := NewRelational(StoreRelational, mgr, nil).Erase(ctx, "plain", h.clock)
	require.NoError(t, err)
	require.True(t, plain.Clean(), "an ordinary publish ticket alone must not hold the purge")
	require.EqualValues(t, 1, plain.Rows)
	relational := NewRelational(StoreRelational, mgr, StillPurging)
	relational.witnessDownloadFence = true
	h.coord.stores = []Store{relational}
	epoch := h.clock
	waiting := func() {
		t.Helper()
		line := h.ledger("acme", epoch)[StoreRelational]
		require.False(t, line.Complete)
		require.Empty(t, line.Failure)
		require.Contains(t, line.Deferred, "waiting for open firmware downloads")
		require.Nil(t, line.CleanSince)
	}
	h.pass()
	waiting()
	var first, again time.Time
	const stamp = `SELECT planted_at FROM "update-management".purged_tenants WHERE token = 'acme' AND epoch = ?`
	require.NoError(t, db.Raw(stamp, epoch).Scan(&first).Error)
	require.False(t, first.IsZero(), "the window has a durable post-commit timestamp")
	replacement := func() *Coordinator {
		ms := &core.Microservice{FunctionalArea: "user-management"}
		ms.UseMetricsRegistry(prometheus.NewRegistry())
		c := NewCoordinator(ms, iam.NewStore(mgr), mgr, h.coord.stores, time.Minute, settleWindow, tokenHoldWindow, core.NewNoOpLifecycleCallbacks())
		// Purge-worker wall time is intentionally past the window.
		c.now = func() time.Time { return epoch.Add(time.Hour) }
		return c
	}
	worker, peer := replacement(), replacement()
	done := make(chan error, 2)
	go func() { done <- worker.RunOnce(ctx) }()
	go func() { done <- peer.RunOnce(ctx) }()
	firstPass, secondPass := <-done, <-done
	require.True(t, firstPass == nil || secondPass == nil, "at least one replica must run a pass")
	for _, err := range []error{firstPass, secondPass} {
		if !errors.Is(err, core.ErrPassSkipped) {
			require.NoError(t, err)
		}
	}
	require.NoError(t, peer.RunOnce(ctx))
	waiting()
	require.NoError(t, db.Raw(stamp, epoch).Scan(&again).Error)
	require.Equal(t, first, again)
	readWork := func() []string {
		t.Helper()
		var work []string
		require.NoError(t, db.Raw(`SELECT tenant_id || ':' || work_id
			FROM "update-management".control_issuer_work ORDER BY tenant_id, work_id`).Scan(&work).Error)
		return work
	}
	require.Equal(t, []string{"acme:download:dead", "acme:publish", "other:download:live"}, readWork())
	require.NoError(t, db.Exec(`UPDATE "update-management".purged_tenants SET planted_at = ?
		WHERE token = 'acme' AND epoch = ?`, time.Time{}, epoch).Error)
	plan, err := tenantpurge.Classify(ctx, db)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(ctx, db, plan, "acme", epoch, StillPurging("acme"))
	require.ErrorAs(t, err, new(*tenantpurge.SweepHold), "a committed fence can still be awaiting its clock stamp")
	require.NoError(t, worker.RunOnce(ctx))
	waiting()
	require.NoError(t, db.Raw(stamp, epoch).Scan(&again).Error)
	require.False(t, again.IsZero(), "the replacement repairs a missed post-commit stamp")
	require.NoError(t, db.Exec(`UPDATE "update-management".purged_tenants
		SET planted_at = clock_timestamp() - interval '1 hour' WHERE token = 'acme' AND epoch = ?`, epoch).Error)
	require.NoError(t, worker.RunOnce(ctx))
	require.True(t, h.ledger("acme", epoch)[StoreRelational].Complete)
	require.Equal(t, []string{"other:download:live"}, readWork())
}
