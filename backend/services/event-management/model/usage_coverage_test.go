// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/usagereceipt"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func usageProof(hour time.Time, ids ...string) UsageSourceHour {
	slices.Sort(ids)
	digest := sha256.New()
	for _, id := range ids {
		writeField(digest, []byte(id))
	}
	n := int64(len(ids))
	return UsageSourceHour{ClosedThrough: hour.Add(time.Hour), Accepted: &n,
		ReceiptDigest: [sha256.Size]byte(digest.Sum(nil)), ReceiptsLost: noReceiptLoss()}
}

// noReceiptLoss reports every receipts-lost reason at zero.
func noReceiptLoss() map[string]int64 {
	lost := map[string]int64{}
	for _, reason := range usagereceipt.LossReasons() {
		lost[reason] = 0
	}
	return lost
}

func usageFixture(t *testing.T) (*Api, context.Context, UsageCoverageKey, time.Time) {
	t.Helper()
	api := newPersistenceTestApi(t)
	db := api.RDB.Database
	require.NoError(t, db.AutoMigrate(&rdb.PurgedTenant{}, &tenantUsageCoverageGeneration{},
		&tenantUsageCoverageReceipt{}, &tenantUsageCoverageHour{}))
	key := UsageCoverageKey{Tenant: "acme", Generation: "current"}
	return api, core.WithTenant(t.Context(), key.Tenant), key, utc(2026, 12, 1, 0)
}

func usageCuts(at time.Time, sources ...string) map[string]UsageSourceCutover {
	zero := UsageSourcePosition{Generation: "previous"}
	cuts := make(map[string]UsageSourceCutover, len(sources))
	for _, source := range sources {
		cuts[source] = UsageSourceCutover{FencedAt: at, AcceptedThrough: &zero, SettledThrough: &zero}
	}
	return cuts
}

func usageResult(outcome UsageReceiptOutcome, token string) func(*gorm.DB) (UsageReceiptOutcome, string, error) {
	return func(*gorm.DB) (UsageReceiptOutcome, string, error) { return outcome, token, nil }
}

func TestUsageCoverageLatePersistReplayAndRetention(t *testing.T) {
	api, ctx, key, day := usageFixture(t)
	cut := day.Add(-time.Minute)
	require.NoError(t, api.StartUsageCoverage(ctx, key, []string{"http", "mqtt"}, usageCuts(cut, "http", "mqtt"), cut))
	midnight := day.AddDate(0, 0, 1)
	hour := midnight.Add(-time.Hour)
	received := midnight.Add(-time.Nanosecond)
	closed := midnight.Add(2 * time.Hour)
	write := func(tx *gorm.DB, id byte, processed time.Time, token string, failure error) (UsageReceiptOutcome, string, error) {
		event := &Event{DeviceToken: token, EventType: eventtype.Measurement, OccurredTime: day.AddDate(0, 0, -7),
			ProcessedTime: processed, Source: "test", EventId: []byte{id}}
		if err := tx.Create(event).Error; err != nil {
			return "", "", err
		}
		return UsageStored, token, failure
	}
	marks := map[string]UsageSourceHour{"http": usageProof(hour, "late", "other"), "mqtt": usageProof(hour, "duplicate", "failed")}
	require.NoError(t, api.AdmitUsageReceipt(ctx, key, "http", "late", received))
	require.NoError(t, api.AdmitUsageReceipt(ctx, key, "http", "late", received), "broker redelivery")
	require.NoError(t, api.AdmitUsageReceipt(ctx, key, "http", "other", hour))
	require.NoError(t, api.AdmitUsageReceipt(ctx, key, "mqtt", "duplicate", hour))
	require.NoError(t, api.AdmitUsageReceipt(ctx, key, "mqtt", "failed", hour))
	require.NoError(t, api.SettleUsageReceipt(ctx, key, "http", "other", func(tx *gorm.DB) (UsageReceiptOutcome, string, error) {
		return write(tx, 2, hour, "dev-b", nil)
	}))
	require.NoError(t, api.SettleUsageReceipt(ctx, key, "mqtt", "duplicate", usageResult(UsageDuplicate, "")))
	require.NoError(t, api.SettleUsageReceipt(ctx, key, "mqtt", "failed", usageResult(UsageTerminal, "")))
	for h := day; h.Before(hour); h = h.Add(time.Hour) {
		if h.Equal(day) {
			require.NoError(t, api.AdmitUsageReceipt(ctx, key, "http", "early", h))
			require.NoError(t, api.SettleUsageReceipt(ctx, key, "http", "early", func(tx *gorm.DB) (UsageReceiptOutcome, string, error) {
				return write(tx, 3, h, "dev-a", nil)
			}))
			require.NoError(t, api.SealUsageHour(ctx, key, h, map[string]UsageSourceHour{"http": usageProof(h, "early"), "mqtt": usageProof(h)}, closed))
		} else {
			require.NoError(t, api.SealUsageHour(ctx, key, h, map[string]UsageSourceHour{"http": usageProof(h), "mqtt": usageProof(h)}, closed))
		}
	}
	require.ErrorIs(t, api.SealUsageHour(ctx, key, hour, marks, closed), ErrUsageCoverage)
	certificate, err := api.ReadUsageCertificate(ctx, day)
	require.NoError(t, err)
	require.Nil(t, certificate, "23 sealed hours and a replayable admission")

	replayErr := errors.New("replay transaction failed")
	require.ErrorIs(t, api.SettleUsageReceipt(ctx, key, "http", "late", func(tx *gorm.DB) (UsageReceiptOutcome, string, error) {
		return write(tx, 1, received, "dev-a", replayErr)
	}), replayErr)
	require.ErrorIs(t, api.SealUsageHour(ctx, key, hour, marks, closed), ErrUsageCoverage)
	require.NoError(t, api.SettleUsageReceipt(ctx, key, "http", "late", func(tx *gorm.DB) (UsageReceiptOutcome, string, error) {
		return write(tx, 1, received, "dev-a", nil)
	}))
	require.NoError(t, api.SealUsageHour(ctx, key, hour, marks, closed))
	require.NoError(t, api.SealUsageHour(ctx, key, hour, marks, closed), "retry the committed seal")
	require.NoError(t, api.AdmitUsageReceipt(ctx, key, "http", "late", received))
	require.ErrorIs(t, api.AdmitUsageReceipt(ctx, key, "http", "late", midnight), ErrUsageCoverage)
	require.ErrorIs(t, api.AdmitUsageReceipt(ctx, key, "http", "unseen", received), ErrUsageCoverage)
	require.NoError(t, api.SettleUsageReceipt(ctx, key, "http", "late", func(*gorm.DB) (UsageReceiptOutcome, string, error) {
		t.Fatal("durable outcome retried the effect")
		return "", "", nil
	}))
	require.NoError(t, api.AdmitUsageReceipt(ctx, key, "http", "next-day", midnight))
	require.NoError(t, api.SettleUsageReceipt(ctx, key, "http", "next-day", usageResult(UsageStored, "dev-c")))
	certificate, err = api.ReadUsageCertificate(ctx, day)
	require.NoError(t, err)
	require.Equal(t, &UsageCertificate{Key: key, Day: day, EventsIngested: 3,
		DevicesActive: 2, DevicesPeak: 2, DeviceHours: 3}, certificate)

	// Expiry uses event time and can remove the stored rows immediately.
	result := api.RDB.DB(ctx).Where("occurred_time < ?", day).Delete(&Event{})
	require.NoError(t, result.Error)
	require.EqualValues(t, 3, result.RowsAffected)
	after, err := api.ReadUsageCertificate(ctx, day)
	require.NoError(t, err)
	require.Equal(t, certificate, after)
}

func TestUsageCoverageRejectsUnknownEvidenceAndLoss(t *testing.T) {
	api, ctx, key, day := usageFixture(t)
	cut := day.Add(-time.Minute)
	require.ErrorIs(t, api.StartUsageCoverage(ctx, key, []string{"http", "mqtt"}, usageCuts(cut, "http"), cut), ErrUsageCoverage)
	require.NoError(t, api.StartUsageCoverage(ctx, key, []string{"http", "mqtt"}, usageCuts(cut, "http", "mqtt"), cut))
	require.NoError(t, api.AdmitUsageReceipt(ctx, key, "http", "known", day))
	require.NoError(t, api.SettleUsageReceipt(ctx, key, "http", "known", usageResult(UsageTerminal, "")))
	good := usageProof(day, "known")
	zero := int64(0)
	wrongCount := good
	wrongCount.Accepted = &zero
	unknownLoss := good
	unknownLoss.ReceiptsLost = nil
	cases := map[string]map[string]UsageSourceHour{
		"missing source":    {"http": good},
		"substitute source": {"http": good, "other": usageProof(day)},
		"same count":        {"http": usageProof(day, "different"), "mqtt": usageProof(day)},
		"wrong count":       {"http": wrongCount, "mqtt": usageProof(day)},
		"unseen receipt":    {"http": usageProof(day, "known", "unseen"), "mqtt": usageProof(day)},
		"unknown loss":      {"http": unknownLoss, "mqtt": usageProof(day)},
		"stale watermark":   {"http": good, "mqtt": usageProof(day.Add(-time.Hour))},
	}
	// Every receipts-lost reason is consulted: one lost receipt under any of them,
	// or a reason that was never reported, keeps the hour (and so the day) open.
	for _, reason := range usagereceipt.LossReasons() {
		lost, unreported := good, good
		lost.ReceiptsLost = noReceiptLoss()
		lost.ReceiptsLost[reason] = 1
		unreported.ReceiptsLost = noReceiptLoss()
		delete(unreported.ReceiptsLost, reason)
		cases["lost as "+reason] = map[string]UsageSourceHour{"http": lost, "mqtt": usageProof(day)}
		cases["unreported "+reason] = map[string]UsageSourceHour{"http": unreported, "mqtt": usageProof(day)}
	}
	unknownReason := good
	unknownReason.ReceiptsLost = noReceiptLoss()
	unknownReason.ReceiptsLost["not_a_reason"] = 0
	cases["unknown loss reason"] = map[string]UsageSourceHour{"http": unknownReason, "mqtt": usageProof(day)}
	for name, marks := range cases {
		t.Run(name, func(t *testing.T) {
			require.ErrorIs(t, api.SealUsageHour(ctx, key, day, marks, day.Add(time.Hour)), ErrUsageCoverage)
		})
	}
	marks := map[string]UsageSourceHour{"http": good, "mqtt": usageProof(day)}
	require.ErrorIs(t, api.SealUsageHour(ctx, key, day, marks, day.Add(time.Hour-time.Nanosecond)), ErrUsageCoverage)
	require.NoError(t, api.SealUsageHour(ctx, key, day, marks, day.Add(time.Hour)))
}

func TestUsageCoverageFencesLegacyBacklog(t *testing.T) {
	api, ctx, key, day := usageFixture(t)
	cut := day.Add(15 * time.Minute)
	accepted := UsageSourcePosition{Generation: "legacy-capture", Offset: 18}
	settled := UsageSourcePosition{Generation: "legacy-capture", Offset: 17}
	backlog := map[string]UsageSourceCutover{"mqtt": {FencedAt: cut, AcceptedThrough: &accepted, SettledThrough: &settled}}
	// A v1.15 writer has taken an event off the consumer but is paused before
	// its old, evidence-unaware SQL write.
	resume, done := make(chan struct{}), make(chan error, 1)
	go func() {
		select {
		case <-t.Context().Done():
			return
		case <-resume:
		}
		done <- api.RDB.DB(ctx).Create(&Event{DeviceToken: "legacy", EventType: eventtype.Measurement,
			OccurredTime: day, ProcessedTime: cut, Source: "legacy", EventId: []byte{18}}).Error
	}()
	require.ErrorIs(t, api.StartUsageCoverage(ctx, key, []string{"mqtt"}, backlog, cut), ErrUsageCoverage, "old writer paused on receipt 18")
	first := day.Add(time.Hour)
	require.ErrorIs(t, api.SealUsageHour(ctx, key, first, map[string]UsageSourceHour{"mqtt": usageProof(first)},
		day.Add(3*time.Hour)), ErrUsageCoverage)
	close(resume)
	require.NoError(t, <-done)
	settled = UsageSourcePosition{Generation: "recreated-capture", Offset: accepted.Offset}
	require.ErrorIs(t, api.StartUsageCoverage(ctx, key, []string{"mqtt"}, backlog, cut), ErrUsageCoverage)
	settled = accepted // Receipt 18 now has a durable outcome at the original source position.
	require.NoError(t, api.StartUsageCoverage(ctx, key, []string{"mqtt"}, backlog, cut.Add(time.Minute)))
	require.ErrorIs(t, api.SealUsageHour(ctx, key, day, map[string]UsageSourceHour{"mqtt": usageProof(day)},
		day.Add(time.Hour)), ErrUsageCoverage, "the hour containing cutover stays uncertified")
	stale := key
	stale.Generation = "old"
	require.ErrorIs(t, api.AdmitUsageReceipt(ctx, stale, "mqtt", "paused", day.Add(time.Hour)), ErrUsageCoverage)
	require.NoError(t, api.SealUsageHour(ctx, key, first, map[string]UsageSourceHour{"mqtt": usageProof(first)},
		day.Add(2*time.Hour)))
}

func TestUsageCoveragePurgeAndTokenReuse(t *testing.T) {
	api, ctx, old, day := usageFixture(t)
	cut := day.Add(-time.Minute)
	require.NoError(t, api.StartUsageCoverage(ctx, old, []string{"http"}, usageCuts(cut, "http"), cut))
	for i := range 24 {
		h := day.Add(time.Duration(i) * time.Hour)
		require.NoError(t, api.SealUsageHour(ctx, old, h, map[string]UsageSourceHour{"http": usageProof(h)}, h.Add(time.Hour)))
	}
	bystander := core.WithSystemContext(core.WithTenant(t.Context(), "other"))
	read, err := api.ReadUsageCertificate(bystander, day)
	require.NoError(t, err)
	require.Nil(t, read, "a system-marked caller still reads one tenant")
	wrongTenant := old
	wrongTenant.Tenant = "other"
	// Use an unsealed hour so another tenant's seal cannot mask an unscoped write.
	require.ErrorIs(t, api.AdmitUsageReceipt(bystander, wrongTenant, "http", "unregistered", day.AddDate(0, 0, 1)), ErrUsageCoverage)

	epoch := day.AddDate(0, 0, 1)
	fence := &rdb.PurgedTenant{Token: old.Tenant, Epoch: epoch, PlantedAt: epoch}
	sys := api.RDB.DB(core.WithSystemContext(t.Context()))
	require.NoError(t, sys.Create(fence).Error)
	_, err = api.ReadUsageCertificate(ctx, day)
	require.ErrorIs(t, err, rdb.ErrTenantPurged)
	require.ErrorIs(t, api.AdmitUsageReceipt(ctx, old, "http", "pending", epoch), rdb.ErrTenantPurged)
	lift := epoch.Add(time.Minute)
	require.NoError(t, sys.Model(fence).Update("completed_at", lift).Error)
	read, err = api.ReadUsageCertificate(ctx, day)
	require.NoError(t, err)
	require.Nil(t, read, "even purge residue from the old incarnation is ineligible")
	require.ErrorIs(t, api.AdmitUsageReceipt(ctx, old, "http", "pending", epoch), ErrUsageCoverage)
	require.ErrorIs(t, api.StartUsageCoverage(ctx, old, []string{"http"}, usageCuts(lift, "http"), lift), ErrUsageCoverage)
	require.NoError(t, api.RDB.DB(ctx).Where("generation = ?", old.Generation).Delete(&tenantUsageCoverageGeneration{}).Error)
	successor := old
	successor.Epoch = epoch
	require.NoError(t, api.StartUsageCoverage(ctx, successor, []string{"http"}, usageCuts(lift, "http"), lift))
	read, err = api.ReadUsageCertificate(ctx, day)
	require.NoError(t, err)
	require.Nil(t, read, "matching generation names cannot resurrect old seals")
	require.ErrorIs(t, api.AdmitUsageReceipt(bystander, successor, "http", "wrong-tenant", epoch), ErrUsageCoverage)
}

func TestReadUsageCertificateSnapshot(t *testing.T) {
	sqldb, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqldb.Close() })
	pool := &usageSnapshotPool{DB: sqldb}
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{DisableAutomaticPing: true})
	require.NoError(t, err)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	api := NewApi(&rdb.RdbManager{Database: db})
	day := utc(2026, 12, 1, 0)

	mock.ExpectBegin()
	mock.ExpectQuery(`FROM "purged_tenants".*token IN`).
		WillReturnRows(sqlmock.NewRows([]string{"token"}))
	mock.ExpectQuery(`FROM "tenant_usage_coverage_generations".*"tenant_id" =`).
		WillReturnRows(sqlmock.NewRows([]string{"generation"}).AddRow("current"))
	rows := sqlmock.NewRows([]string{"hour"})
	for i := range 24 {
		rows.AddRow(day.Add(time.Duration(i) * time.Hour))
	}
	mock.ExpectQuery(`SELECT "hour" FROM "tenant_usage_coverage_hours".*"tenant_id" =`).WillReturnRows(rows)
	mock.ExpectQuery(`SELECT COUNT\(DISTINCT\("device_token"\)\) FROM "tenant_usage_coverage_receipts".*"tenant_id" =`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery(`SELECT count\(\*\) AS events, count\(DISTINCT device_token\) AS devices FROM "tenant_usage_coverage_receipts".*"tenant_id" =`).
		WillReturnRows(sqlmock.NewRows([]string{"events", "devices"}).AddRow(2, 1))
	mock.ExpectCommit()

	got, err := api.ReadUsageCertificate(core.WithTenant(t.Context(), "acme"), day)
	require.NoError(t, err)
	require.EqualValues(t, 2, got.EventsIngested)
	require.Equal(t, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}, pool.options)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageCoverageWriteLocksBeforeReadingEpoch(t *testing.T) {
	sqldb, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqldb.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqldb}), &gorm.Config{DisableAutomaticPing: true})
	require.NoError(t, err)
	api := NewApi(&rdb.RdbManager{Database: db})
	key := UsageCoverageKey{Tenant: "acme", Generation: "current"}
	ctx := core.WithTenant(t.Context(), key.Tenant)
	lockErr := errors.New("purge holds the coverage table")
	mock.ExpectBegin()
	mock.ExpectExec(`LOCK TABLE "event-management"\.tenant_usage_coverage_generations IN SHARE ROW EXCLUSIVE MODE NOWAIT`).
		WillReturnError(lockErr)
	mock.ExpectRollback()
	now := time.Now().UTC()
	require.ErrorIs(t, api.StartUsageCoverage(ctx, key, []string{"mqtt"}, usageCuts(now, "mqtt"), now), lockErr)

	mock.ExpectBegin()
	mock.ExpectQuery(`FROM "tenant_usage_coverage_generations".*FOR UPDATE`).WillReturnError(lockErr)
	mock.ExpectRollback()
	require.ErrorIs(t, api.AdmitUsageReceipt(ctx, key, "mqtt", "receipt", now), lockErr)
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestADayWithAnyReceiptLossIsNotComplete pins the day-level contract: a day
// whose hours are otherwise fully proved is not certified while any hour reports
// a lost receipt, under any reason, and is certified once that hour's counters
// are reported at zero.
func TestADayWithAnyReceiptLossIsNotComplete(t *testing.T) {
	for _, reason := range usagereceipt.LossReasons() {
		t.Run(reason, func(t *testing.T) {
			api, ctx, key, day := usageFixture(t)
			cut := day.Add(-time.Minute)
			require.NoError(t, api.StartUsageCoverage(ctx, key, []string{"http"}, usageCuts(cut, "http"), cut))
			closed := day.AddDate(0, 0, 1).Add(time.Hour)
			last := day.Add(23 * time.Hour)
			for h := day; h.Before(last); h = h.Add(time.Hour) {
				require.NoError(t, api.SealUsageHour(ctx, key, h, map[string]UsageSourceHour{"http": usageProof(h)}, closed))
			}
			lossy := usageProof(last)
			lossy.ReceiptsLost[reason] = 1
			require.ErrorIs(t, api.SealUsageHour(ctx, key, last, map[string]UsageSourceHour{"http": lossy}, closed), ErrUsageCoverage)
			certificate, err := api.ReadUsageCertificate(ctx, day)
			require.NoError(t, err)
			require.Nil(t, certificate, "a day with a receipt lost as %s was certified complete", reason)

			require.NoError(t, api.SealUsageHour(ctx, key, last, map[string]UsageSourceHour{"http": usageProof(last)}, closed))
			certificate, err = api.ReadUsageCertificate(ctx, day)
			require.NoError(t, err)
			require.NotNil(t, certificate, "the control: the same day with no loss is certified")
		})
	}
}
