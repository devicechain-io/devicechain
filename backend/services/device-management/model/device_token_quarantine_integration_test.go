// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Other PostgreSQL fixtures reuse a token to distinguish two incarnations. Settle
// its broker drain and advance the fixture's clock through the retention window.
func recreateDeviceAfterTokenQuarantine(t *testing.T, api *Api, ctx context.Context, request *DeviceCreateRequest) *Device {
	t.Helper()
	broker, clock := api.TokenQuarantine, api.ownershipNow
	defer func() { api.TokenQuarantine, api.ownershipNow = broker, clock }()
	// These fixtures have no session kicker or strict MQTT store.
	require.Nil(t, api.SessionKicker)
	const window = time.Hour
	api.TokenQuarantine = &quarantineTestBroker{window: window}
	tenant, err := ctxTenant(ctx)
	require.NoError(t, err)
	var row DeviceTokenTombstone
	require.NoError(t, api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockDeviceToken(tx, tenant, request.Token); err != nil {
			return err
		}
		if err := tokenTombstone(tx, tenant, request.Token).Take(&row).Error; err != nil {
			return err
		}
		return api.advanceTokenDrain(tx, &row, true)
	}))
	require.NotNil(t, row.DrainedAt)
	expires := row.DrainedAt.Add(window + time.Second)
	api.ownershipNow = func() time.Time { return expires }
	api.tokenPruneTenant, api.tokenPruneToken = tenant, ""
	require.NoError(t, api.PruneDeviceTokenTombstones(ctx))
	device, err := api.CreateDevice(ctx, request)
	require.NoError(t, err)
	return device
}

func TestTokenQuarantinePreservesAWarmPostgresSelectStar(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	instance := fmt.Sprintf("dcquarantine%d", time.Now().UnixNano())
	prefix := len(schema.Migrations) - 1
	for prefix > 0 && schema.Migrations[prefix-1].ID >= schema.NewDeviceTokenTombstonesSchema().ID {
		prefix--
	}
	before := postgresRdbManagerWithMigrations(t, instance, schema.Migrations[:prefix])
	pool, err := before.Database.DB()
	require.NoError(t, err)
	conn, err := pool.Conn(ctx)
	require.NoError(t, err)
	defer conn.Close()
	const statement = "device_columns"
	_, err = conn.ExecContext(ctx, `PREPARE `+statement+` AS SELECT * FROM "device-management".devices WHERE id = 1`)
	require.NoError(t, err)
	columns := func() []string {
		rows, err := conn.QueryContext(ctx, "EXECUTE "+statement)
		require.NoError(t, err)
		defer rows.Close()
		names, err := rows.Columns()
		require.NoError(t, err)
		return names
	}
	beforeColumns := columns()
	postgresRdbManagerWithMigrations(t, instance, schema.Migrations)
	require.Equal(t, beforeColumns, columns())
}

func TestTokenQuarantinePostgresRecoveryGenerationAndAuditAreAtomic(t *testing.T) {
	f := newPgFixture(t)
	f.api.SessionKicker = nil
	f.api.TokenQuarantine = &quarantineTestBroker{window: time.Hour}
	ctx := operatorWithDeviceAuthority(f.ctx, auth.DeviceWrite)
	request := &DeviceCreateRequest{Token: "meter", DeviceTypeToken: "dt-a"}
	first, err := f.api.CreateDevice(ctx, request)
	require.NoError(t, err)
	retire := func() *DeviceTokenTombstone {
		t.Helper()
		deleted, err := f.api.DeleteDevice(ctx, request.Token)
		require.NoError(t, err)
		require.True(t, deleted)
		f.api.tokenPruneTenant = f.tenant
		require.NoError(t, f.api.PruneDeviceTokenTombstones(ctx))
		row, blocked, err := f.api.DeviceTokenQuarantine(ctx, request.Token)
		require.NoError(t, err)
		require.True(t, blocked)
		require.NotNil(t, row)
		return row
	}
	old := retire()
	plainInsert := func() error {
		return f.mgr.Database.WithContext(ctx).Exec(`INSERT INTO "device-management".devices
			(tenant_id, token, device_type_id) VALUES (?, ?, ?)`, f.tenant, first.Token, first.DeviceTypeId).Error
	}
	var state interface{ SQLState() string }
	require.ErrorAs(t, plainInsert(), &state)
	require.Equal(t, "DC001", state.SQLState())

	replacement, err := f.api.CreateDeviceWithTokenOverride(ctx, request, old.Generation)
	require.NoError(t, err)
	require.NotEqual(t, first.ID, replacement.ID)
	// The first post-commit sync must be current, even before any other event
	// has observed the replacement. A pre-recovery report remains stale.
	//
	// The generation opens at the DATABASE's clock (microseconds), so the report is stamped
	// from that clock too. The host's wall clock ticks about every 0.5 ms on Windows and can
	// read earlier than a commit that finished less than a tick ago, which refused this report
	// as stale on a developer machine and never in CI.
	var afterCommit time.Time
	require.NoError(t, f.mgr.Database.WithContext(ctx).Raw(`SELECT clock_timestamp()`).Scan(&afterCommit).Error)
	fresh := WithDeviceReportAppendTime(ctx, afterCommit)
	id, err := f.api.reportingDeviceId(fresh, request.Token)
	require.NoError(t, err)
	require.Equal(t, replacement.ID, id)
	_, err = f.api.reportingDeviceId(WithDeviceReportAppendTime(ctx, old.DeletedAt), request.Token)
	var reportRefusal *ConfigurationReportRefusal
	require.ErrorAs(t, err, &reportRefusal)
	require.Equal(t, ReportRejectedStale, reportRefusal.Reason)
	row := retire()
	require.NotEqual(t, old.Generation, row.Generation)

	fingerprint := strings.Repeat("a", 64)
	_, err = f.api.RecoverDeletedCertificateToken(ctx, request.Token, fingerprint, old.Generation)
	require.ErrorContains(t, err, "deletion generation has changed")
	const callback = "test:refuse-quarantine-audit"
	failedAudit := errors.New("test audit insert failed")
	require.NoError(t, f.mgr.Database.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if entry, ok := tx.Statement.Dest.(*rdb.AuditEvent); ok && strings.HasPrefix(entry.Operation, "device.token-") {
			tx.AddError(failedAudit)
		}
	}))
	t.Cleanup(func() { _ = f.mgr.Database.Callback().Create().Remove(callback) })
	_, err = f.api.CreateDeviceWithTokenOverride(ctx, request, row.Generation)
	require.ErrorIs(t, err, failedAudit)
	require.Zero(t, f.count(&Device{}))
	_, err = f.api.RecoverDeletedCertificateToken(ctx, request.Token, fingerprint, row.Generation)
	require.ErrorIs(t, err, failedAudit)
	got, _, err := f.api.DeviceTokenQuarantine(ctx, request.Token)
	require.NoError(t, err)
	require.Equal(t, row.Generation, got.Generation)
	require.Empty(t, got.RecoveryFingerprint)
	require.ErrorAs(t, plainInsert(), &state)
	require.Equal(t, "DC001", state.SQLState())
}

type pgQuarantineRetentionHold struct {
	quarantineTestBroker
	tenant  string
	reached chan struct{}
	release chan struct{}
}

func (b *pgQuarantineRetentionHold) DownstreamWindow(ctx context.Context, tenant string) (time.Duration, error) {
	if tenant != b.tenant {
		return b.window, nil
	}
	close(b.reached)
	select {
	case <-b.release:
		return b.window, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func TestTokenQuarantinePostgresRecoveryCanCommitDuringPruneRetentionRead(t *testing.T) {
	f := newPgFixture(t)
	broker := &quarantineTestBroker{window: time.Hour}
	f.api.TokenQuarantine, f.api.SessionKicker = broker, nil
	other := NewApi(newPostgresRdbManager(t))
	other.TokenQuarantine = broker
	ctx := operatorWithDeviceAuthority(f.ctx, auth.DeviceWrite)
	request := &DeviceCreateRequest{Token: "prune-meter", DeviceTypeToken: "dt-a"}
	_, err := f.api.CreateDevice(ctx, request)
	require.NoError(t, err)
	removed, err := f.api.DeleteDevice(ctx, request.Token)
	require.NoError(t, err)
	require.True(t, removed)
	// The Postgres deletion trigger writes the tombstone awaiting the session sweep, and a
	// draining tombstone's pass only advances the drain: retention is read once it has drained.
	// With no session kicker one pass records the drain, and the window then runs from it.
	row, _, err := other.DeviceTokenQuarantine(ctx, request.Token)
	require.NoError(t, err)
	require.NotNil(t, row)
	require.True(t, row.draining())
	require.NoError(t, f.api.PruneDeviceTokenTombstones(ctx))
	row, _, err = other.DeviceTokenQuarantine(ctx, request.Token)
	require.NoError(t, err)
	require.NotNil(t, row)
	require.False(t, row.draining())
	require.NotNil(t, row.DrainedAt)

	hold := &pgQuarantineRetentionHold{
		quarantineTestBroker: *broker, tenant: f.tenant, reached: make(chan struct{}), release: make(chan struct{}),
	}
	f.api.TokenQuarantine = hold
	f.api.tokenPruneTenant = f.tenant
	// Even at the cached deadline the prune pass must read live retention before deleting.
	f.api.ownershipNow = func() time.Time { return row.reuseDeadline(broker.window) }
	var released sync.Once
	unblock := func() { released.Do(func() { close(hold.release) }) }
	defer unblock()
	pruned, recovered := make(chan error, 1), make(chan error, 1)
	go func() { pruned <- f.api.PruneDeviceTokenTombstones(ctx) }()
	awaitSignal(t, hold.reached, "pruner to read live retention")
	go func() {
		_, err := other.CreateDeviceWithTokenOverride(ctx, request, row.Generation)
		recovered <- err
	}()
	select {
	case err := <-recovered:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("recovery waited for the broker")
	}
	unblock()
	require.NoError(t, <-pruned)
	require.EqualValues(t, 1, f.count(&Device{}))
}

func TestTokenQuarantineKeepsTheV111DeleteConfirmation(t *testing.T) {
	f := newPgFixture(t)
	device, err := f.api.CreateDevice(f.ctx, &DeviceCreateRequest{Token: "old-device", DeviceTypeToken: "dt-a"})
	require.NoError(t, err)
	kicker := &recordingKicker{err: errors.New("broker unavailable")}
	f.api.SessionKicker = kicker
	// The old binary queues a kick before deleting the row and confirms by
	// draining that origin after the transaction commits.
	require.NoError(t, f.api.RDB.DB(f.ctx).Transaction(func(tx *gorm.DB) error {
		if err := f.api.queueSessionKicksOnTx(tx, f.tenant, kickOriginDeviceDeleted, []string{device.Token}); err != nil {
			return err
		}
		return tx.Unscoped().Delete(device).Error
	}))
	confirm := func() error {
		return f.api.drainSessionKicks(f.ctx, f.tenant, 0, func(db *gorm.DB) *gorm.DB {
			return db.Where("origin = ? AND device_token = ?", kickOriginDeviceDeleted, device.Token)
		})
	}
	require.ErrorIs(t, confirm(), ErrSessionsNotEnded)
	require.Equal(t, []kickCall{{f.tenant, messaging.SessionKickDeviceDeleted, []string{device.Token}}}, kicker.calls)
	kicker.err = nil
	require.NoError(t, confirm())
	require.Zero(t, f.count(&PendingSessionKick{}))
}

func TestTokenQuarantineRejectsOldPostgresWriters(t *testing.T) {
	for _, deletion := range []struct {
		name      string
		statement string
	}{
		{"hard delete", `DELETE FROM "device-management".devices WHERE tenant_id = ? AND id = ?`},
		{"soft delete", `UPDATE "device-management".devices SET deleted_at = clock_timestamp() WHERE tenant_id = ? AND id = ?`},
	} {
		t.Run(deletion.name, func(t *testing.T) {
			f := newPgFixture(t)
			request := &DeviceCreateRequest{Token: "meter", DeviceTypeToken: "dt-a"}
			first, err := f.api.CreateDevice(f.ctx, request)
			require.NoError(t, err)
			db := f.mgr.Database.WithContext(f.ctx)
			result := db.Exec(deletion.statement, f.tenant, first.ID)
			require.NoError(t, result.Error)
			require.EqualValues(t, 1, result.RowsAffected)

			err = db.Exec(`INSERT INTO "device-management".devices (tenant_id, token, device_type_id)
				VALUES (?, ?, ?)`, f.tenant, first.Token, first.DeviceTypeId).Error
			var state interface{ SQLState() string }
			require.ErrorAs(t, err, &state)
			require.Equal(t, "DC001", state.SQLState())

			if deletion.name == "soft delete" {
				err = db.Exec(`UPDATE "device-management".devices SET deleted_at = NULL WHERE tenant_id = ? AND id = ?`,
					f.tenant, first.ID).Error
				require.ErrorAs(t, err, &state)
				require.Equal(t, "DC001", state.SQLState())
			}

			_, err = f.api.CreateDevice(f.ctx, request)
			var refused *TokenQuarantinedError
			require.ErrorAs(t, err, &refused)
			require.Equal(t, first.Token, refused.Token)

			f.api.TokenQuarantine = &quarantineTestBroker{}
			_, err = f.api.CreateDevice(f.ctx, request)
			require.ErrorAs(t, err, &refused)
			require.Equal(t, first.Token, refused.Token)
		})
	}
}

func TestTokenQuarantineRejectsAnOldPostgresSnapshot(t *testing.T) {
	f := newPgFixture(t)
	request := &DeviceCreateRequest{Token: "snapshot-meter", DeviceTypeToken: "dt-a"}
	device, err := f.api.CreateDevice(f.ctx, request)
	require.NoError(t, err)
	pool, err := f.mgr.Database.DB()
	require.NoError(t, err)
	old, err := pool.BeginTx(f.ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	require.NoError(t, err)
	defer old.Rollback()
	var id uint
	require.NoError(t, old.QueryRowContext(f.ctx, `SELECT id FROM "device-management".devices
		WHERE tenant_id = $1 AND token = $2`, f.tenant, request.Token).Scan(&id))
	require.Equal(t, device.ID, id)
	require.NoError(t, f.mgr.Database.WithContext(f.ctx).Exec(`DELETE FROM "device-management".devices
		WHERE tenant_id = ? AND id = ?`, f.tenant, id).Error)
	_, err = old.ExecContext(f.ctx, `INSERT INTO "device-management".devices (tenant_id, token, device_type_id)
		VALUES ($1, $2, $3)`, f.tenant, request.Token, device.DeviceTypeId)
	var state interface{ SQLState() string }
	require.ErrorAs(t, err, &state)
	require.Equal(t, "40001", state.SQLState())
}

// TestDeviceTokenLockBeforeIDAllocation pins the ordering used by command and OTA deletion
// floors. A unique-index wait alone is too late: INSERT has already called nextval by then.
func TestDeviceTokenLockBeforeIDAllocation(t *testing.T) {
	for _, path := range []string{"single", "bulk", "import", "provision"} {
		t.Run(path, func(t *testing.T) {
			f := newPgFixture(t)
			f.api.TokenQuarantine = &quarantineTestBroker{}
			ctx, cancel := context.WithTimeout(f.ctx, 30*time.Second)
			defer cancel()
			f.ctx = ctx
			const external = "SN-floor"
			token := ProvisionedDeviceToken(external)
			if path == "provision" {
				f.profile("floor", ProvisionAllowNew)
			}

			// Keep the production create's transaction open past the insert.
			tx := f.api.RDB.DB(ctx).Begin()
			require.NoError(t, tx.Error)
			defer tx.Rollback()
			first := NewApi(&rdb.RdbManager{Database: tx})
			first.TokenQuarantine = f.api.TokenQuarantine
			req := &DeviceCreateRequest{Token: token, DeviceTypeToken: "dt-a"}
			old, err := first.CreateDevice(ctx, req)
			require.NoError(t, err)

			var seq struct{ Increment, Cache int64 }
			require.NoError(t, tx.Raw(`SELECT seqincrement AS increment, seqcache AS cache
				FROM pg_sequence WHERE seqrelid = pg_get_serial_sequence('"device-management".devices', 'id')::regclass`).Scan(&seq).Error)
			require.EqualValues(t, 1, seq.Increment)
			require.EqualValues(t, 1, seq.Cache)

			done := make(chan error, 1)
			go func() {
				var err error
				switch path {
				case "single":
					_, err = f.api.CreateDevice(ctx, req)
				case "bulk":
					_, err = f.api.CreateDevices(ctx, []*DeviceCreateRequest{req, {Token: "peer", DeviceTypeToken: "dt-a"}})
				case "import":
					_, err = f.api.ImportDevices(ctx, []*DeviceImportRow{{Token: token, DeviceTypeToken: "dt-a"}}, DeviceImportModeNone, false)
				case "provision":
					_, err = f.register("floor", external, material(1))
				}
				done <- err
			}()

			// nextval holds a relation lock on the sequence until transaction end.
			// Inspect just this waiter so unrelated tenants can allocate IDs concurrently.
			var wait struct{ TokenLock, UsedSequence bool }
			for {
				select {
				case err := <-done:
					t.Fatalf("create returned before the token lock was released: %v", err)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				default:
				}
				result := tx.Raw(`SELECT w.locktype = 'advisory' AND w.objsubid = 1
					AND w.classid::bigint = ((key >> 32) & 4294967295)
					AND w.objid::bigint = (key & 4294967295) AS token_lock,
					EXISTS (SELECT 1 FROM pg_locks s WHERE s.pid = w.pid AND s.granted
						AND s.relation = pg_get_serial_sequence('"device-management".devices', 'id')::regclass) AS used_sequence
					FROM pg_locks w CROSS JOIN (SELECT hashtextextended(?, 0) AS key) k
					WHERE NOT w.granted AND pg_backend_pid() = ANY(pg_blocking_pids(w.pid))`,
					"device-token:"+f.tenant+":"+token).Scan(&wait)
				require.NoError(t, result.Error)
				if result.RowsAffected > 0 {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			require.False(t, wait.UsedSequence, "second create allocated a device ID before waiting")
			require.True(t, wait.TokenLock, "second create did not wait on the tenant/token advisory lock")

			// Retire the first incarnation and simulate quarantine expiry in the same
			// transaction so the blocked create can commit instead of losing a unique key race.
			require.NoError(t, tx.Unscoped().Delete(old).Error)
			require.NoError(t, tokenTombstone(tx, f.tenant, token).Delete(&DeviceTokenTombstone{}).Error)
			require.NoError(t, tx.Commit().Error)
			require.NoError(t, <-done)
			live, err := f.api.DevicesByToken(ctx, []string{token})
			require.NoError(t, err)
			require.Len(t, live, 1)
			require.Greater(t, live[0].ID, old.ID)
		})
	}
}

func TestBulkCreatePostgresSerializesReversedUniqueKeys(t *testing.T) {
	for _, field := range []string{"external ID", "alias"} {
		t.Run(field, func(t *testing.T) {
			f := newPgFixture(t)
			other := NewApi(newPostgresRdbManager(t))
			type firstBatchKey struct{}
			reached, release := make(chan struct{}), make(chan struct{})
			var pause, resume sync.Once
			unblock := func() { resume.Do(func() { close(release) }) }
			defer unblock()
			const callback = "test:hold-first-bulk-unique-key"
			require.NoError(t, f.mgr.Database.Callback().Create().After("gorm:create").Register(callback, func(db *gorm.DB) {
				if db.Error != nil || db.Statement.Context.Value(firstBatchKey{}) != true {
					return
				}
				_, device := db.Statement.Dest.(*Device)
				_, alias := db.Statement.Dest.(*DeviceAlias)
				if (field == "external ID" && device) || (field == "alias" && alias) {
					pause.Do(func() { close(reached); <-release })
				}
			}))
			t.Cleanup(func() { _ = f.mgr.Database.Callback().Create().Remove(callback) })
			batch := func(prefix string, values ...string) []*DeviceCreateRequest {
				var requests []*DeviceCreateRequest
				for i, value := range values {
					row := &DeviceCreateRequest{Token: fmt.Sprintf("%s-%d", prefix, i), DeviceTypeToken: "dt-a"}
					if field == "external ID" {
						row.ExternalId = &value
					} else {
						row.Aliases = &[]DeviceAliasInput{{Scheme: "custom.reader", Value: value}}
					}
					requests = append(requests, row)
				}
				return requests
			}
			ctx, cancel := context.WithTimeout(f.ctx, 45*time.Second)
			defer cancel()
			first, second := make(chan error, 1), make(chan error, 1)
			go func() {
				_, err := f.api.CreateDevices(context.WithValue(ctx, firstBatchKey{}, true), batch("first", "a", "z"))
				first <- err
			}()
			awaitSignal(t, reached, "the first unique key to be claimed")
			go func() {
				_, err := other.CreateDevices(ctx, batch("second", "z", "a"))
				second <- err
			}()
			waitForBlockedBackend(t, f.mgr.Database)
			unblock()
			require.NoError(t, <-first)
			secondErr := <-second
			require.True(t, conflict.Is(secondErr), "expected a unique-key conflict, got %v", secondErr)
		})
	}
}
