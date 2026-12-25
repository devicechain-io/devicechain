// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/attrprotocol"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func esimPostgresDevices(t *testing.T, api *Api, ctx context.Context) (*Device, *Device) {
	t.Helper()
	_, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "modem"})
	require.NoError(t, err)
	a, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "modem-a", DeviceTypeToken: "modem"})
	require.NoError(t, err)
	b, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "modem-b", DeviceTypeToken: "modem"})
	require.NoError(t, err)
	return a, b
}

func TestESIMConcurrentDuplicateIsRefusedPostgres(t *testing.T) {
	api := NewApi(newPostgresRdbManager(t))
	for name, in := range map[string]ESIMInventory{
		"eid":   {EID: strp("89049032123451234512345678901235")},
		"iccid": {ICCID: strp("8947010000123456784")},
	} {
		t.Run(name, func(t *testing.T) {
			tenant := fmt.Sprintf("esim-race-%d", time.Now().UnixNano())
			ctx, cancel := context.WithTimeout(core.WithTenant(t.Context(), tenant), 30*time.Second)
			defer cancel()
			a, b := esimPostgresDevices(t, api, ctx)
			at := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
			in.Source, in.ObservedAt = ESIMDeviceReport, &at

			// Hold the claim lock so both writers try their first INSERT.
			tx := api.RDB.DB(ctx).Begin()
			require.NoError(t, tx.Error)
			defer tx.Rollback()
			require.NoError(t, tx.Exec(`SELECT pg_advisory_xact_lock(?)`, rdb.AdvisoryLockKey(tenant+"\x00esim-claim\x00")).Error)
			type result struct {
				id      uint
				changed bool
				err     error
			}
			done := make(chan result, 2)
			for _, id := range []uint{a.ID, b.ID} {
				go func() {
					obs := in
					if id == b.ID && in.ICCID != nil {
						obs.ICCID = strp(*in.ICCID + "F")
					}
					changed, err := api.RecordESIMObservation(ctx, id, obs)
					done <- result{id, changed, err}
				}()
			}
			require.Eventually(t, func() bool {
				var waiters int
				err := tx.Raw(`SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted
					AND pg_backend_pid() = ANY(pg_blocking_pids(pid))`).Scan(&waiters).Error
				return err == nil && waiters == 2
			}, 10*time.Second, 10*time.Millisecond)
			require.NoError(t, tx.Commit().Error)
			one, two := <-done, <-done
			if two.changed {
				one, two = two, one
			}
			require.NoError(t, one.err)
			require.True(t, one.changed)
			require.False(t, two.changed)
			require.ErrorIs(t, two.err, ErrESIMIdentifierInUse)
			require.Empty(t, storedESIM(t, api, ctx, two.id))
			// An out-of-band duplicate is also refused by the unique index.
			err := api.RDB.DB(ctx).Create(&DeviceESIM{ID: two.id, ESIMInventory: in}).Error
			require.True(t, rdb.IsUniqueViolation(err))
			require.NotContains(t, two.err.Error(), "89049032123451234512345678901235")
			require.NotContains(t, two.err.Error(), "8947010000123456784")

			// The winner can release just the contested identifier with a newer
			// snapshot. The original loser can then claim it without a delete.
			later := at.Add(time.Second)
			next := ESIMInventory{Source: ESIMDeviceReport, ObservedAt: &later}
			if in.EID != nil {
				next.ICCID = strp("8947010000123456792")
			} else {
				next.EID = strp("89049032000000000000000000001230")
			}
			changed, err := api.RecordESIMObservation(ctx, one.id, next)
			require.NoError(t, err)
			require.True(t, changed)
			require.Equal(t, next.EID, storedESIM(t, api, ctx, one.id).EID)
			require.Equal(t, next.ICCID, storedESIM(t, api, ctx, one.id).ICCID)
			changed, err = api.RecordESIMObservation(ctx, two.id, in)
			require.NoError(t, err)
			require.True(t, changed)
		})
	}
}

func TestESIMOldDeleteAndRecreatePostgres(t *testing.T) {
	api := NewApi(newPostgresRdbManager(t))
	for _, hard := range []bool{false, true} {
		t.Run(fmt.Sprintf("hard=%t", hard), func(t *testing.T) {
			ctx := core.WithTenant(t.Context(), fmt.Sprintf("esim-delete-%d", time.Now().UnixNano()))
			ctx = auth.WithClaims(ctx, &auth.Claims{Authorities: []string{string(auth.DeviceESIMIdentifiersRead)}})
			a, b := esimPostgresDevices(t, api, ctx)
			at := time.Now().Add(-time.Minute)
			in := ESIMInventory{EID: strp("89049032123451234512345678901235"), ICCID: strp("8947010000123456784"), Source: ESIMDeviceReport, ObservedAt: &at}
			changed, err := api.RecordESIMObservation(ctx, a.ID, in)
			require.NoError(t, err)
			require.True(t, changed)
			db := api.RDB.DB(ctx)
			if hard {
				db = db.Unscoped()
			}
			require.NoError(t, db.Delete(&Device{}, a.ID).Error)
			require.Equal(t, in.EID, storedESIM(t, api, ctx, a.ID).EID)
			recreated := recreateDeviceAfterTokenQuarantine(t, api, ctx, &DeviceCreateRequest{Token: a.Token, DeviceTypeToken: "modem"})
			require.NotEqual(t, a.ID, recreated.ID)
			found, err := api.DevicesByToken(ctx, []string{a.Token})
			require.NoError(t, err)
			require.Len(t, found, 1)
			require.Empty(t, found[0].ESIM)
			no, yes := false, true
			absent, err := api.Devices(ctx, DeviceSearchCriteria{HasESIM: &no, Pagination: rdb.Pagination{PageSize: 1}})
			require.NoError(t, err)
			require.EqualValues(t, 2, absent.Pagination.TotalRecords)
			require.Len(t, absent.Results, 1)
			require.Empty(t, absent.Results[0].ESIM)
			for _, filter := range []DeviceSearchCriteria{{EID: in.EID}, {ICCID: in.ICCID}, {HasESIM: &yes}} {
				page, err := api.Devices(ctx, filter)
				require.NoError(t, err)
				require.Empty(t, page.Results)
				require.Zero(t, page.Pagination.TotalRecords)
			}
			changed, err = api.RecordESIMObservation(ctx, b.ID, in)
			require.NoError(t, err)
			require.True(t, changed)
			require.Empty(t, storedESIM(t, api, ctx, a.ID))
			page, err := api.Devices(ctx, DeviceSearchCriteria{EID: in.EID, ICCID: in.ICCID})
			require.NoError(t, err)
			require.EqualValues(t, 1, page.Pagination.TotalRecords)
			require.Len(t, page.Results, 1)
			require.Equal(t, b.ID, page.Results[0].ID)
			require.Equal(t, in.ICCID, page.Results[0].ESIM.ICCID)
			deleted, err := api.DeleteDevice(ctx, b.Token)
			require.NoError(t, err)
			require.True(t, deleted)
			require.Empty(t, storedESIM(t, api, ctx, b.ID))
		})
	}
}

func TestESIMTenantIsolationAndPurgePostgres(t *testing.T) {
	mgr := postgresRdbManagerWithMigrations(t, fmt.Sprintf("dcesimpurge%d", time.Now().UnixNano()), schema.Migrations)
	api := NewApi(mgr)
	at := time.Now().Add(-time.Minute)
	in := ESIMInventory{EID: strp("89049032123451234512345678901235"), ICCID: strp("8947010000123456784"), Source: ESIMDeviceReport, ObservedAt: &at}
	holders := make(map[string]uint)
	for _, tenant := range []string{"victim", "other"} {
		ctx := core.WithTenant(t.Context(), tenant)
		ctx = auth.WithClaims(ctx, &auth.Claims{Authorities: []string{string(auth.DeviceESIMIdentifiersRead)}})
		a, _ := esimPostgresDevices(t, api, ctx)
		changed, err := api.RecordESIMObservation(ctx, a.ID, in)
		require.NoError(t, err)
		require.True(t, changed)
		holders[tenant] = a.ID
	}
	for tenant, id := range holders {
		ctx := auth.WithClaims(core.WithTenant(t.Context(), tenant), &auth.Claims{Authorities: []string{string(auth.DeviceESIMIdentifiersRead)}})
		for _, criteria := range []DeviceSearchCriteria{{EID: in.EID}, {ICCID: in.ICCID}} {
			page, err := api.Devices(ctx, criteria)
			require.NoError(t, err)
			require.EqualValues(t, 1, page.Pagination.TotalRecords)
			require.Len(t, page.Results, 1)
			require.Equal(t, id, page.Results[0].ID)
			require.Equal(t, in.EID, page.Results[0].ESIM.EID)
			require.Equal(t, in.ICCID, page.Results[0].ESIM.ICCID)
		}
	}
	sys := core.WithSystemContext(t.Context())
	plan, err := tenantpurge.Classify(sys, mgr.Database)
	require.NoError(t, err)
	var tenantColumn string
	for _, entry := range plan.OfClass(tenantpurge.ClassDirect) {
		if entry.Table.String() == "device-management.device_esim" {
			tenantColumn = entry.Column
		}
	}
	require.Equal(t, "tenant_id", tenantColumn)
	attrprotocol.RegisterPurge(plan)
	_, err = tenantpurge.Sweep(sys, mgr.Database, plan, "victim", time.Now(), nil)
	require.NoError(t, err)
	var rows []DeviceESIM
	require.NoError(t, mgr.Database.WithContext(sys).Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, "other", rows[0].TenantId)
}

func TestESIMMigrationReplayPostgres(t *testing.T) {
	instance := fmt.Sprintf("dcesimreplay%d", time.Now().UnixNano())
	// Exercise the historical legacy writer before the pre-roll veto.
	chain := schema.Migrations
	for i, m := range chain {
		if m.ID == schema.NewUnitReplacementSchema().ID {
			chain = chain[:i]
			break
		}
	}
	mgr := postgresRdbManagerWithMigrations(t, instance, chain)
	ctx := core.WithTenant(t.Context(), "esim-replay")
	api := NewApi(mgr)
	oldDevice, otherDevice := esimPostgresDevices(t, api, ctx)
	db := mgr.Database.WithContext(core.WithSystemContext(t.Context()))
	at := time.Now().Add(-time.Minute)
	inventory := ESIMInventory{ICCID: strp("8947010000123456784"), Source: ESIMDeviceReport, ObservedAt: &at}
	changed, err := api.RecordESIMObservation(ctx, oldDevice.ID, inventory)
	require.NoError(t, err)
	require.True(t, changed)
	require.NoError(t, db.Exec(`DROP INDEX "device-management".uix_device_esim_eid`).Error)
	for range 2 {
		require.NoError(t, schema.NewDeviceESIMSchema().Migrate(db))
		for _, name := range []string{"uix_device_esim_eid", "uix_device_esim_iccid"} {
			require.True(t, db.Migrator().HasIndex(&DeviceESIM{}, name))
		}
		require.Equal(t, inventory.ICCID, storedESIM(t, api, ctx, oldDevice.ID).ICCID)
	}
	conn := mgr.DB(ctx)
	require.NoError(t, conn.Exec(`UPDATE "device-management".devices SET name = ? WHERE tenant_id = ? AND id = ?`,
		"legacy update", oldDevice.TenantId, oldDevice.ID).Error)
	require.Equal(t, inventory.ICCID, storedESIM(t, api, ctx, oldDevice.ID).ICCID)
	// Old pods journal a replacement but never issue inventory DML. The
	// trigger must keep the claim until the old transaction actually commits.
	replacedAt := at.Add(time.Second).Truncate(time.Microsecond)
	const oldReplacement = `INSERT INTO "device-management".device_replacements
		(tenant_id, device_id, occurred_time, retired_credential_tokens, new_credential_token, new_credential_type)
		VALUES (?, ?, ?, '[]', 'new-unit', 'ACCESS_TOKEN')`
	tx := conn.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, tx.Exec(oldReplacement, oldDevice.TenantId, oldDevice.ID, replacedAt).Error)
	require.Equal(t, inventory.ICCID, storedESIM(t, api, ctx, oldDevice.ID).ICCID)
	require.NoError(t, tx.Rollback().Error)
	require.Equal(t, inventory.ICCID, storedESIM(t, api, ctx, oldDevice.ID).ICCID)
	require.NoError(t, conn.Exec(oldReplacement, oldDevice.TenantId, oldDevice.ID, replacedAt).Error)
	require.Empty(t, storedESIM(t, api, ctx, oldDevice.ID))
	// Even if the session survives a legacy swap and sends after commit,
	// the old subject can never repopulate the row.
	late := WithDeviceReportAppendTime(ctx, time.Now().Add(time.Minute))
	require.Equal(t, ReportRejectedReplacedUnit, refusalReason(api.ApplyDeviceESIMReport(late, oldDevice.Token, inventory)))
	require.Empty(t, storedESIM(t, api, ctx, oldDevice.ID))
	// A queued report from the outgoing unit is refused, never restored.
	_, err = api.RecordESIMObservation(ctx, oldDevice.ID, inventory)
	require.Equal(t, ReportRejectedReplacedUnit, refusalReason(err))
	require.Empty(t, storedESIM(t, api, ctx, oldDevice.ID))
	after := replacedAt.Add(time.Second)
	inventory.ObservedAt = &after
	changed, err = api.RecordESIMObservation(ctx, otherDevice.ID, inventory)
	require.NoError(t, err)
	require.True(t, changed, "the incoming claim could not reuse the released identifier")
	var swap DeviceReplacement
	require.NoError(t, conn.Where("device_id = ?", oldDevice.ID).Take(&swap).Error)
	early := WithDeviceReportAppendTime(ctx, at)
	legacy := ESIMInventory{ICCID: strp("8947010000123456792")}
	require.NoError(t, api.ApplyDeviceESIMReport(early, fmt.Sprintf("%s~%d", oldDevice.Token, swap.ID), legacy))
	require.Equal(t, legacy.ICCID, storedESIM(t, api, ctx, oldDevice.ID).ICCID)
}

// Block credential retirement after ReplaceDevice has locked the device.
// The consumer must wait on that lock and then see the committed journal.
func TestESIMReplacementIntervalPostgres(t *testing.T) {
	api := NewApi(newPostgresRdbManager(t))
	api.DeviceSecretKey = testSecretKey
	api.Replacement = testBoundary{}
	ctx, cancel := context.WithTimeout(core.WithTenant(t.Context(), fmt.Sprintf("swap-%d", time.Now().UnixNano())), 30*time.Second)
	defer cancel()
	a, _ := esimPostgresDevices(t, api, ctx)
	seedCredential(t, api, ctx, a.Token, "old", "old-credential-0123456789abcdefghij", true, nil)
	db := api.RDB.DB(ctx)
	// Stopped inside the swap's own transaction, with the device and its credentials held.
	held, release := parkDeleteRace(t, api, ctx, "query", "swap", func(tx *gorm.DB) bool {
		_, locked := tx.Statement.Clauses["FOR"]
		return locked && tx.Statement.Table == "device_credentials"
	})
	defer release()
	start, err := rdb.WallNow(db, time.Now)
	require.NoError(t, err)
	type result struct {
		swap *DeviceReplaceResult
		err  error
	}
	done := make(chan result, 1)
	go func() {
		swap, err := api.ReplaceDevice(context.WithValue(ctx, deleteRaceRole{}, "swap"), &DeviceReplaceRequest{DeviceToken: a.Token}, "operator", start)
		done <- result{swap, err}
	}()
	writer := deleteRacePID(t, ctx, held)
	during, err := rdb.WallNow(db, time.Now)
	require.NoError(t, err)
	require.True(t, during.After(start))
	report := ESIMInventory{ICCID: strp("8947010000123456784")}
	apply := func(subject string, stamp time.Time) error {
		return api.ApplyDeviceESIMReport(WithDeviceReportAppendTime(ctx, stamp), subject, report)
	}
	reportDone := make(chan error, 1)
	go func() { reportDone <- apply(a.Token, during) }()
	require.Eventually(t, func() bool { return deleteRaceWaiter(db, writer, "%devices%") != 0 }, 10*time.Second, 10*time.Millisecond, "the report must wait for the swap")
	release()
	res := <-done
	require.NoError(t, res.err)
	require.Equal(t, ReportRejectedReplacedUnit, refusalReason(<-reportDone))
	require.Empty(t, storedESIM(t, api, ctx, a.ID))
	end, err := rdb.WallNow(api.RDB.DB(ctx), time.Now)
	require.NoError(t, err)
	require.True(t, res.swap.Replacement.OccurredTime.After(during))
	require.False(t, res.swap.Replacement.OccurredTime.After(end))
	// Delayed redelivery and a fresh publish after commit on a surviving session.
	for _, stamp := range []time.Time{during, end.Add(time.Minute)} {
		require.Equal(t, ReportRejectedReplacedUnit, refusalReason(apply(a.Token, stamp)))
	}
	require.Empty(t, storedESIM(t, api, ctx, a.ID))
	incoming, err := api.AuthenticateDeviceConnect(ctx, accessToken(res.swap.NewCredential.IssuedCredentialId), time.Now())
	require.NoError(t, err)
	require.Equal(t, res.swap.Replacement.ID, api.ConnectReplacement(ctx, incoming))
	// Entered straight after the swap, under the clock that stamped it.
	seeded, err := api.SeedDeviceESIM(ctx, a.Token, ESIMInventory{ICCID: strp("8947010000123456792")})
	require.NoError(t, err)
	require.True(t, seeded)
	require.NoError(t, apply(fmt.Sprintf("%s~%d", a.Token, api.ConnectReplacement(ctx, incoming)), during.Add(-time.Minute)))
	require.Equal(t, report.ICCID, storedESIM(t, api, ctx, a.ID).ICCID)
}

func TestESIMRefusesUnredactedSQLLoggingPostgres(t *testing.T) {
	api := NewApi(newPostgresRdbManager(t))
	ctx := core.WithTenant(t.Context(), fmt.Sprintf("esim-log-%d", time.Now().UnixNano()))
	ctx = auth.WithClaims(ctx, &auth.Claims{Authorities: []string{string(auth.DeviceESIMIdentifiersRead)}})
	device, _ := esimPostgresDevices(t, api, ctx)
	db := api.RDB.Database
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	defer pool.SetMaxOpenConns(0)
	require.NoError(t, db.Exec(`SET log_min_duration_statement = 0`).Error)
	require.NoError(t, db.Exec(`SET log_parameter_max_length = -1`).Error)
	t.Cleanup(func() {
		_ = db.Exec(`RESET log_min_duration_statement`).Error
		_ = db.Exec(`RESET log_parameter_max_length`).Error
	})
	at := time.Now().Add(-time.Minute)
	input := ESIMInventory{ICCID: strp("8947010000123456784"), Source: ESIMDeviceReport, ObservedAt: &at}
	changed, err := api.RecordESIMObservation(ctx, device.ID, input)
	require.ErrorIs(t, err, errESIMSQLLogging)
	require.False(t, changed)
	page, err := api.Devices(ctx, DeviceSearchCriteria{ICCID: input.ICCID})
	require.ErrorIs(t, err, errESIMSQLLogging)
	require.Nil(t, page)
	require.NoError(t, db.Exec(`SET log_parameter_max_length = 0`).Error)
	changed, err = api.RecordESIMObservation(ctx, device.ID, input)
	require.NoError(t, err)
	require.True(t, changed)
	page, err = api.Devices(ctx, DeviceSearchCriteria{ICCID: input.ICCID})
	require.NoError(t, err)
	require.Len(t, page.Results, 1)
}

// holdDeviceRow takes the device row lock the writers queue on, in a transaction of its own, and
// returns it with a function that waits until a session is blocked behind it.
func holdDeviceRow(t *testing.T, api *Api, ctx context.Context, id uint) (*gorm.DB, func()) {
	t.Helper()
	tx := api.RDB.DB(ctx).Begin()
	require.NoError(t, tx.Error)
	t.Cleanup(func() { tx.Rollback() })
	require.NoError(t, tx.Exec(`SELECT 1 FROM "device-management".devices WHERE id = ? FOR UPDATE`, id).Error)
	return tx, func() {
		t.Helper()
		require.Eventually(t, func() bool {
			var waiting int
			err := tx.Raw(`SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND datname = current_database()`).Scan(&waiting).Error
			return err == nil && waiting > 0
		}, 10*time.Second, 10*time.Millisecond)
	}
}

// 🔴 A seed never overwrites a device report, whichever reaches the device first.
//
// Each order is run on its own, with the seed stamped later than the report when the report goes
// first so that only the seed-only guard (not the observation time) can refuse the seed. Then both
// writers are released together from behind the device row lock, over several rounds, so the lock
// is what orders them.
func TestESIMSeedAndReportRacePostgres(t *testing.T) {
	api := NewApi(newPostgresRdbManager(t))
	report := ESIMInventory{ICCID: strp("8947010000123456784"), ActiveProfile: strp("from-report")}
	seed := ESIMInventory{ICCID: strp("8947010000123456792"), ActiveProfile: strp("from-seed")}
	newDevice := func(t *testing.T) (context.Context, *Device) {
		ctx, cancel := context.WithTimeout(core.WithTenant(t.Context(), fmt.Sprintf("esim-seed-%d", time.Now().UnixNano())), 60*time.Second)
		t.Cleanup(cancel)
		a, _ := esimPostgresDevices(t, api, ctx)
		return ctx, a
	}
	apply := func(ctx context.Context, token string, at time.Time) error {
		return api.ApplyDeviceESIMReport(WithDeviceReportAppendTime(ctx, at), token, report)
	}

	t.Run("report then seed", func(t *testing.T) {
		ctx, a := newDevice(t)
		require.NoError(t, apply(ctx, a.Token, time.Now().Add(-time.Minute)))
		recorded, err := api.SeedDeviceESIM(ctx, a.Token, seed)
		require.NoError(t, err)
		require.False(t, recorded, "a seed that loses answers false")
		require.Equal(t, "from-report", *storedESIM(t, api, ctx, a.ID).ActiveProfile)
	})
	t.Run("seed then report", func(t *testing.T) {
		ctx, a := newDevice(t)
		recorded, err := api.SeedDeviceESIM(ctx, a.Token, seed)
		require.NoError(t, err)
		require.True(t, recorded)
		require.NoError(t, apply(ctx, a.Token, time.Now().Add(time.Minute)))
		stored := storedESIM(t, api, ctx, a.ID)
		require.Equal(t, ESIMDeviceReport, stored.Source)
		require.Equal(t, "from-report", *stored.ActiveProfile)
	})
	t.Run("released together", func(t *testing.T) {
		for round := 0; round < 8; round++ {
			ctx, a := newDevice(t)
			tx, waitBlocked := holdDeviceRow(t, api, ctx, a.ID)
			seedDone, reportDone := make(chan struct {
				ok  bool
				err error
			}, 1), make(chan error, 1)
			go func() {
				ok, err := api.SeedDeviceESIM(ctx, a.Token, seed)
				seedDone <- struct {
					ok  bool
					err error
				}{ok, err}
			}()
			go func() { reportDone <- apply(ctx, a.Token, time.Now().Add(time.Minute)) }()
			waitBlocked()
			time.Sleep(200 * time.Millisecond)
			require.NoError(t, tx.Commit().Error)
			s, rerr := <-seedDone, <-reportDone
			require.NoError(t, rerr)
			require.NoError(t, s.err)
			stored := storedESIM(t, api, ctx, a.ID)
			require.Equal(t, ESIMDeviceReport, stored.Source, "round %d: the report must be what is stored", round)
			require.Equal(t, "from-report", *stored.ActiveProfile)
		}
	})
}

// A disable that commits while a report waits for the device lock must refuse the report: the
// check before the lock saw an enabled device.
func TestESIMDisableRacingAReportPostgres(t *testing.T) {
	api := NewApi(newPostgresRdbManager(t))
	ctx, cancel := context.WithTimeout(core.WithTenant(t.Context(), fmt.Sprintf("esim-disable-%d", time.Now().UnixNano())), 30*time.Second)
	defer cancel()
	a, _ := esimPostgresDevices(t, api, ctx)
	tx, waitBlocked := holdDeviceRow(t, api, ctx, a.ID)
	done := make(chan error, 1)
	go func() {
		done <- api.ApplyDeviceESIMReport(WithDeviceReportAppendTime(ctx, time.Now().Add(-time.Minute)), a.Token,
			ESIMInventory{ICCID: strp("8947010000123456784")})
	}()
	waitBlocked()
	require.NoError(t, tx.Exec(`UPDATE "device-management".devices SET disabled_at = now() WHERE id = ?`, a.ID).Error)
	require.NoError(t, tx.Commit().Error)
	require.Equal(t, ReportRejectedDeviceDisabled, refusalReason(<-done))
	require.Nil(t, storedESIM(t, api, ctx, a.ID).ObservedAt, "a refused report wrote inventory")
}

// Project a historical swap: v1.18 journaled without a unit operation.
// A legacy operator may still enable one of those credentials. Its unit must still never be taken for the one in the field: not by the topic its
// session is granted, and not on the ordinary topic while it is enabled or within a session's
// lifetime of its going. After that the ordinary topic is the incoming unit's again.
func TestESIMReenabledCredentialIsNotTheIncomingUnitPostgres(t *testing.T) {
	api := NewApi(newPostgresRdbManager(t))
	api.DeviceSecretKey = testSecretKey
	api.Replacement = testBoundary{}
	report := ESIMInventory{ICCID: strp("8947010000123456784")}
	enable := &DeviceCredentialUpdateRequest{Enabled: dcgraphql.OptionalBoolOf(true)}
	for name, c := range map[string]struct {
		enabledAtSwap bool
		enable        func(t *testing.T, ctx context.Context, cred *DeviceCredential)
	}{
		"retired by the swap": {true, func(t *testing.T, ctx context.Context, cred *DeviceCredential) {
			_, err := api.UpdateDeviceCredential(ctx, cred.Token, enable)
			require.NoError(t, err)
		}},
		"already disabled at the swap": {false, func(t *testing.T, ctx context.Context, cred *DeviceCredential) {
			_, err := api.UpdateDeviceCredential(ctx, cred.Token, enable)
			require.NoError(t, err)
		}},
		"enabled by an older pod": {true, func(t *testing.T, ctx context.Context, cred *DeviceCredential) {
			require.NoError(t, api.RDB.DB(ctx).Exec(`UPDATE "device-management".device_credentials SET enabled = true WHERE id = ?`, cred.ID).Error)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := core.WithTenant(t.Context(), fmt.Sprintf("reenable-%d", time.Now().UnixNano()))
			a, _ := esimPostgresDevices(t, api, ctx)
			secret := "old-credential-" + a.TenantId
			old := seedCredential(t, api, ctx, a.Token, "old", secret, c.enabledAtSwap, nil)
			res, err := api.ReplaceDevice(ctx, &DeviceReplaceRequest{DeviceToken: a.Token}, "operator", time.Now())
			require.NoError(t, err)
			connect := func(presented string) uint {
				t.Helper()
				d, err := api.AuthenticateDeviceConnect(ctx, accessToken(presented), time.Now())
				require.NoError(t, err)
				return api.ConnectReplacement(ctx, d)
			}
			healed := res.Replacement.OccurredTime.Add(outgoingSessionLimit + time.Minute)
			ordinary := func() error {
				return api.ApplyDeviceESIMReport(WithDeviceReportPublishTime(WithDeviceReportAppendTime(ctx, time.Now()), healed), a.Token, report)
			}
			// The paired positive: without the re-enable this report is recorded.
			require.NoError(t, ordinary())
			require.NoError(t, api.RDB.DB(ctx).Where("device_id = ?", a.ID).Delete(&DeviceESIM{}).Error)

			// The legacy path is judged without the unit record; it is restored before the next swap,
			// which refuses a device that was replaced before unit records were kept.
			var unitRecords []UnitReplacement
			require.NoError(t, api.RDB.DB(ctx).Where("device_id = ?", a.ID).Find(&unitRecords).Error)
			require.NoError(t, api.RDB.DB(ctx).Where("device_id = ?", a.ID).Delete(&UnitReplacement{}).Error)
			c.enable(t, ctx, old)
			require.Zero(t, connect(secret), "the outgoing unit was granted the incoming unit's topic")
			require.Equal(t, res.Replacement.ID, connect(res.NewCredential.IssuedCredentialId))
			require.Equal(t, ReportRejectedReplacedUnit, refusalReason(ordinary()))
			_, err = api.DeleteDeviceCredential(ctx, old.Token)
			require.NoError(t, err)
			var released DeviceReplacement
			require.NoError(t, api.RDB.DB(ctx).Take(&released, res.Replacement.ID).Error)
			require.False(t, released.PriorUnitEnabled)
			require.NotNil(t, released.PriorUnitReleasedAt)
			after := released.PriorUnitReleasedAt.Add(outgoingSessionLimit)
			at := func(published time.Time) error {
				return api.ApplyDeviceESIMReport(WithDeviceReportPublishTime(WithDeviceReportAppendTime(ctx, time.Now()), published), a.Token, report)
			}
			require.Equal(t, ReportRejectedReplacedUnit, refusalReason(at(after.Add(-time.Minute))), "its session can outlive the credential")
			require.NoError(t, at(after.Add(time.Minute)), "a session's lifetime after the credential went, the topic heals")
			require.NoError(t, api.RDB.DB(ctx).Where("device_id = ?", a.ID).Delete(&DeviceESIM{}).Error)
			require.NoError(t, api.ApplyDeviceESIMReport(WithDeviceReportAppendTime(ctx, time.Now()),
				messaging.DeviceReportSegment(a.Token, res.Replacement.ID), report))

			require.NoError(t, api.RDB.DB(ctx).Create(&unitRecords).Error)
			// Another swap starts clean, and a credential made for the unit in the field is its own.
			next, err := api.ReplaceDevice(ctx, &DeviceReplaceRequest{DeviceToken: a.Token}, "operator", time.Now())
			require.NoError(t, err)
			var stored DeviceReplacement
			require.NoError(t, api.RDB.DB(ctx).Take(&stored, next.Replacement.ID).Error)
			require.False(t, stored.PriorUnitEnabled)
			seedCredential(t, api, ctx, a.Token, "rotated", "rotated-"+secret, true, nil)
			require.Equal(t, next.Replacement.ID, connect("rotated-"+secret))
		})
	}
}

// A legacy enable can still commit without locking the device. Once the
// swap has waited for it, the locked snapshot must retire it too.
func TestESIMReenableRacingTheSwapPostgres(t *testing.T) {
	api := NewApi(newPostgresRdbManager(t))
	api.DeviceSecretKey = testSecretKey
	api.Replacement = testBoundary{}
	ctx, cancel := context.WithTimeout(core.WithTenant(t.Context(), fmt.Sprintf("reenable-race-%d", time.Now().UnixNano())), 30*time.Second)
	defer cancel()
	a, _ := esimPostgresDevices(t, api, ctx)
	old := seedCredential(t, api, ctx, a.Token, "old", "old-credential-"+a.TenantId, false, nil)
	tx := api.RDB.DB(ctx).Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, tx.Model(&DeviceCredential{}).Where("id = ?", old.ID).Update("enabled", true).Error)
	refused, resume := parkUnitRefusal(t, api, "device_credentials")
	defer resume()
	type result struct {
		res *DeviceReplaceResult
		err error
	}
	done := make(chan result, 1)
	go func() {
		res, err := api.ReplaceDevice(ctx, &DeviceReplaceRequest{DeviceToken: a.Token}, "operator", time.Now())
		done <- result{res, err}
	}()
	// The enable commits between two attempts; the retry must see the credential as enabled.
	awaitSignal(t, refused, "the swap to yield on the credential")
	require.NoError(t, tx.Commit().Error)
	resume()
	swap := <-done
	require.NoError(t, swap.err)
	_, err := api.AuthenticateDeviceConnect(ctx, accessToken("old-credential-"+a.TenantId), time.Now())
	require.Error(t, err)
	require.Equal(t, []string{old.Token}, swap.res.Replacement.RetiredCredentialTokenList())
	var stored DeviceReplacement
	require.NoError(t, api.RDB.DB(ctx).Take(&stored, swap.res.Replacement.ID).Error)
	require.False(t, stored.PriorUnitEnabled)
}

// The migration marks what earlier releases replaced, a renewal carries the mark over, moving the
// credential to another device drops it, and every step can run again.
// Every way the last enabled credential of earlier hardware stops being usable releases the
// replacement, at the database's time; another one still enabled keeps it held.
func TestESIMPriorUnitReleasePostgres(t *testing.T) {
	api := NewApi(newPostgresRdbManager(t))
	api.DeviceSecretKey = testSecretKey
	api.Replacement = testBoundary{}
	for name, release := range map[string]func(t *testing.T, ctx context.Context, cred *DeviceCredential, other *Device){
		"disabled": func(t *testing.T, ctx context.Context, cred *DeviceCredential, _ *Device) {
			_, err := api.UpdateDeviceCredential(ctx, cred.Token, &DeviceCredentialUpdateRequest{Enabled: dcgraphql.OptionalBoolOf(false)})
			require.NoError(t, err)
		},
		"deleted": func(t *testing.T, ctx context.Context, cred *DeviceCredential, _ *Device) {
			_, err := api.DeleteDeviceCredential(ctx, cred.Token)
			require.NoError(t, err)
		},
		"deleted by hand": func(t *testing.T, ctx context.Context, cred *DeviceCredential, _ *Device) {
			require.NoError(t, api.RDB.DB(ctx).Exec(`DELETE FROM "device-management".device_credentials WHERE id = ?`, cred.ID).Error)
		},
		"moved to another device": func(t *testing.T, ctx context.Context, cred *DeviceCredential, other *Device) {
			_, err := api.UpdateDeviceCredential(ctx, cred.Token, &DeviceCredentialUpdateRequest{DeviceToken: dcgraphql.OptionalStringOf(other.Token)})
			require.NoError(t, err)
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := core.WithTenant(t.Context(), fmt.Sprintf("release-%d", time.Now().UnixNano()))
			a, b := esimPostgresDevices(t, api, ctx)
			first := seedCredential(t, api, ctx, a.Token, "first", "first-credential-"+a.TenantId, true, nil)
			second := seedCredential(t, api, ctx, a.Token, "second", "second-credential-"+a.TenantId, true, nil)
			res, err := api.ReplaceDevice(ctx, &DeviceReplaceRequest{DeviceToken: a.Token}, "operator", time.Now())
			require.NoError(t, err)
			stored := func() DeviceReplacement {
				var r DeviceReplacement
				require.NoError(t, api.RDB.DB(ctx).Take(&r, res.Replacement.ID).Error)
				return r
			}
			require.NoError(t, api.RDB.DB(ctx).Where("device_id = ?", a.ID).Delete(&UnitReplacement{}).Error)
			enable := &DeviceCredentialUpdateRequest{Enabled: dcgraphql.OptionalBoolOf(true)}
			for _, c := range []*DeviceCredential{first, second} {
				_, err := api.UpdateDeviceCredential(ctx, c.Token, enable)
				require.NoError(t, err)
			}
			require.True(t, stored().PriorUnitEnabled)
			release(t, ctx, first, b)
			require.True(t, stored().PriorUnitEnabled, "the other one is still enabled")
			require.Nil(t, stored().PriorUnitReleasedAt)
			before, err := rdb.WallNow(api.RDB.DB(ctx), time.Now)
			require.NoError(t, err)
			release(t, ctx, second, b)
			got := stored()
			require.False(t, got.PriorUnitEnabled)
			require.NotNil(t, got.PriorUnitReleasedAt)
			require.False(t, got.PriorUnitReleasedAt.Before(before))
		})
	}
}

// An enable and a release side by side: the release waits for the enable's lock and then sees it,
// so the replacement is never left released while a credential of earlier hardware is enabled.
func TestESIMPriorUnitEnableRacingAReleasePostgres(t *testing.T) {
	api := NewApi(newPostgresRdbManager(t))
	api.DeviceSecretKey = testSecretKey
	api.Replacement = testBoundary{}
	ctx, cancel := context.WithTimeout(core.WithTenant(t.Context(), fmt.Sprintf("release-race-%d", time.Now().UnixNano())), 30*time.Second)
	defer cancel()
	a, _ := esimPostgresDevices(t, api, ctx)
	held := seedCredential(t, api, ctx, a.Token, "held", "held-credential-"+a.TenantId, true, nil)
	late := seedCredential(t, api, ctx, a.Token, "late", "late-credential-"+a.TenantId, false, nil)
	res, err := api.ReplaceDevice(ctx, &DeviceReplaceRequest{DeviceToken: a.Token}, "operator", time.Now())
	require.NoError(t, err)
	require.NoError(t, api.RDB.DB(ctx).Model(held).Update("enabled", true).Error)
	tx := api.RDB.DB(ctx).Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, tx.Exec(`UPDATE "device-management".device_credentials SET enabled = true WHERE id = ?`, late.ID).Error)
	done := make(chan error, 1)
	go func() {
		done <- api.RDB.DB(ctx).Exec(`UPDATE "device-management".device_credentials SET enabled = false WHERE id = ?`, held.ID).Error
	}()
	require.Eventually(t, func() bool {
		var waiting int
		return tx.Raw("SELECT count(*) FROM pg_locks WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid))").
			Scan(&waiting).Error == nil && waiting != 0
	}, 10*time.Second, 10*time.Millisecond, "the release did not wait for the enable")
	require.NoError(t, tx.Commit().Error)
	require.NoError(t, <-done)
	var stored DeviceReplacement
	require.NoError(t, api.RDB.DB(ctx).Take(&stored, res.Replacement.ID).Error)
	require.True(t, stored.PriorUnitEnabled, "released while a credential of earlier hardware is enabled")
}

func TestESIMPriorUnitMigrationPostgres(t *testing.T) {
	mgr := postgresRdbManagerWithMigrations(t, fmt.Sprintf("dcpriorunit%d", time.Now().UnixNano()), schema.Migrations)
	api := NewApi(mgr)
	api.DeviceSecretKey = testSecretKey
	api.Replacement = testBoundary{}
	ctx := core.WithTenant(t.Context(), "prior-unit")
	a, b := esimPostgresDevices(t, api, ctx)
	db := mgr.Database.WithContext(core.WithSystemContext(t.Context()))
	marks := func() map[string]bool {
		var rows []DeviceCredential
		require.NoError(t, api.RDB.DB(ctx).Find(&rows).Error)
		out := map[string]bool{}
		for _, r := range rows {
			out[r.Token] = r.PriorUnit
		}
		return out
	}
	seedCredential(t, api, ctx, a.Token, "old", "old-credential-0123456789abcdefghij", true, nil)
	seedCredential(t, api, ctx, b.Token, "other", "other-credential-0123456789abcdefghij", true, nil)
	res, err := api.ReplaceDevice(ctx, &DeviceReplaceRequest{DeviceToken: a.Token, CredentialToken: strp("minted")}, "operator", time.Now())
	require.NoError(t, err)
	seedCredential(t, api, ctx, a.Token, "later", "later-credential-0123456789abcdefghij", true, nil)
	want := map[string]bool{"old": true, "minted": false, "later": false, "other": false}
	require.Equal(t, want, marks())

	require.NoError(t, api.RDB.DB(ctx).Where("device_id = ?", a.ID).Delete(&UnitReplacement{}).Error)
	// As v1.18 left it, with the credential enabled again before the upgrade.
	for _, minted := range []string{"kept", "deleted"} {
		if minted == "deleted" {
			_, err := api.DeleteDeviceCredential(ctx, "minted")
			require.NoError(t, err)
			delete(want, "minted")
		}
		for _, q := range []string{
			`DROP TRIGGER flag_prior_unit_enabled ON "device-management".device_credentials`,
			`UPDATE "device-management".device_credentials SET prior_unit = false, enabled = true`,
			`UPDATE "device-management".device_replacements SET prior_unit_enabled = false`,
		} {
			require.NoError(t, db.Exec(q).Error)
		}
		for range 2 {
			require.NoError(t, schema.NewDeviceCredentialPriorUnitSchema().Migrate(db))
			require.Equal(t, want, marks(), minted)
			var stored DeviceReplacement
			require.NoError(t, api.RDB.DB(ctx).Take(&stored, res.Replacement.ID).Error)
			require.True(t, stored.PriorUnitEnabled, minted)
		}
	}

	var old, later DeviceCredential
	require.NoError(t, api.RDB.DB(ctx).Where("token = ?", "old").Take(&old).Error)
	require.NoError(t, api.RDB.DB(ctx).Where("token = ?", "later").Take(&later).Error)
	require.NoError(t, api.RDB.DB(ctx).Create(&DeviceCertificateRenewal{ID: later.ID, DeviceId: a.ID,
		PredecessorCredentialId: old.ID, PredecessorToken: old.Token, ReplacementToken: later.Token,
		PredecessorExpiresAt: time.Now()}).Error)
	require.True(t, marks()["later"], "a renewal of the outgoing unit's certificate is still its own")

	_, err = api.UpdateDeviceCredential(ctx, "old", &DeviceCredentialUpdateRequest{DeviceToken: dcgraphql.OptionalStringOf(b.Token)})
	require.NoError(t, err)
	require.False(t, marks()["old"])
}

// Explain the actual credential lookup against populated history and operation
// tables. A never-replaced device must not scan either one on a miss.
func TestConnectReadsTheReplacementByIndexPostgres(t *testing.T) {
	// Bulk historical journal rows precede the replacement veto.
	chain := schema.Migrations
	for i, m := range chain {
		if m.ID == schema.NewUnitReplacementSchema().ID {
			chain = chain[:i]
			break
		}
	}
	mgr := postgresRdbManagerWithMigrations(t, fmt.Sprintf("dcconnectplan%d", time.Now().UnixNano()), chain)
	api := NewApi(mgr)
	api.DeviceSecretKey = testSecretKey
	ctx := core.WithTenant(t.Context(), "connect-plan")
	a, b := esimPostgresDevices(t, api, ctx)
	// Populate the old shape before the admission and generation migrations.
	never := DeviceCredential{}
	never.DeviceId = b.ID
	never.Token = "never"
	never.CredentialType = string(CredentialAccessToken)
	const bearer = "never-credential-0123456789abcdefghij"
	never.CredentialId = testTokenDigest("connect-plan", bearer)
	never.Enabled = true
	require.NoError(t, api.RDB.DB(ctx).Omit("ReplacementGeneration").Create(&never).Error)
	sys := core.WithSystemContext(t.Context())
	db := mgr.Database.WithContext(sys)
	require.NoError(t, db.Exec(`INSERT INTO "device-management".devices (tenant_id, token, device_type_id, created_at, updated_at)
		SELECT tenant_id, 'bulk-' || n, device_type_id, now(), now() FROM "device-management".devices, generate_series(1, 20000) n WHERE id = ?`, a.ID).Error)
	require.NoError(t, db.Exec(`INSERT INTO "device-management".device_replacements
		(tenant_id, device_id, occurred_time, retired_credential_tokens, new_credential_token, new_credential_type)
		SELECT tenant_id, id, now(), '[]', 'x', 'ACCESS_TOKEN' FROM "device-management".devices WHERE token LIKE 'bulk-%'`).Error)
	oldPool, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, oldPool.Close())
	mgr.Migrations = schema.Migrations
	require.NoError(t, mgr.ExecuteInitialize(t.Context()))
	db = mgr.Database.WithContext(sys)
	require.NoError(t, db.Exec(`INSERT INTO "device-management".unit_replacements
		(tenant_id, operation, device_id, expected, actor, prepared_at, generation)
		SELECT tenant_id, 'op-' || id, device_id, 0, 'operator', now(), id FROM "device-management".device_replacements`).Error)
	require.NoError(t, db.Exec(`INSERT INTO "device-management".device_credentials
		(tenant_id, token, device_id, credential_type, credential_id, enabled)
		SELECT tenant_id, 'cred-' || id, device_id, 'ACCESS_TOKEN', 'id-' || id, true FROM "device-management".device_replacements`).Error)
	require.NoError(t, db.Exec(`ANALYZE`).Error)

	api.Replacement = testBoundary{}
	var statements []string
	record := func(tx *gorm.DB) {
		if tx.DryRun {
			return
		}
		statements = append(statements, tx.Dialector.Explain(tx.Statement.SQL.String(), tx.Statement.Vars...))
	}
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:connect-plan", record))
	require.NoError(t, db.Callback().Row().After("gorm:row").Register("test:report-plan", record))
	d, err := api.AuthenticateDeviceConnect(ctx, accessToken(bearer), time.Now())
	require.NoError(t, err)
	require.Equal(t, b.ID, d.ID)
	require.Zero(t, api.ConnectReplacement(ctx, d))
	require.Len(t, statements, 3)
	var plans []string
	for _, statement := range statements {
		var plan []string
		require.NoError(t, db.Raw("EXPLAIN (ANALYZE, BUFFERS) "+statement).Scan(&plan).Error)
		plans = append(plans, plan...)
	}
	text := strings.Join(plans, "\n")
	t.Log("\n" + text)
	for _, index := range []string{"idx_device_credential_lookup", "idx_device-management_device_replacements_device_id", "uix_unit_expected"} {
		require.Contains(t, text, index)
	}
	require.NotContains(t, text, "device_replacements_pkey")
	require.NotContains(t, text, "Seq Scan")
}
