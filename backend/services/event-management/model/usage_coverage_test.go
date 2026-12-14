// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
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

	// A receipt arriving for the sealed hour proves the seal wrong: it is refused
	// and the refusal withdraws the hour, and with it the day.
	require.ErrorIs(t, api.AdmitUsageReceipt(ctx, key, "http", "unseen", received), ErrUsageCoverage)
	after, err = api.ReadUsageCertificate(ctx, day)
	require.NoError(t, err)
	require.Nil(t, after, "a receipt refused after the seal left the day certified")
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
	// (A nonzero loss is recorded and withdraws the hour for good; those cases
	// run on fixtures of their own in TestADayWithAnyReceiptLossIsNotComplete.)
	for _, reason := range usagereceipt.LossReasons() {
		unreported := good
		unreported.ReceiptsLost = noReceiptLoss()
		delete(unreported.ReceiptsLost, reason)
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
	inSkew := lift.Add(usagereceipt.ErasureSkew / 2)
	require.ErrorIs(t, api.StartUsageCoverage(ctx, successor, []string{"http"}, usageCuts(inSkew, "http"), inSkew), ErrUsageCoverage,
		"a cutover inside the clock-skew margin of the erasure's completion")
	began := lift.Add(usagereceipt.ErasureSkew + time.Second)
	require.NoError(t, api.StartUsageCoverage(ctx, successor, []string{"http"}, usageCuts(began, "http"), began))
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
	inventory, err := json.Marshal(usageCuts(day, "http"))
	require.NoError(t, err)
	mock.ExpectQuery(`FROM "tenant_usage_coverage_generations".*"tenant_id" =`).
		WillReturnRows(sqlmock.NewRows([]string{"generation", "sources"}).AddRow("current", string(inventory)))
	rows := sqlmock.NewRows([]string{"hour", "sources"})
	for i := range 24 {
		h := day.Add(time.Duration(i) * time.Hour)
		proof, err := json.Marshal(map[string]UsageSourceHour{"http": usageProof(h)})
		require.NoError(t, err)
		rows.AddRow(h, string(proof))
	}
	mock.ExpectQuery(`SELECT "hour","sources" FROM "tenant_usage_coverage_hours".*"tenant_id" =`).WillReturnRows(rows)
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

			// The loss was recorded: a retry whose counters were reset (a restarted
			// writer reports zero) cannot seal over it.
			require.ErrorIs(t, api.SealUsageHour(ctx, key, last, map[string]UsageSourceHour{"http": usageProof(last)}, closed), ErrUsageCoverage)
			certificate, err = api.ReadUsageCertificate(ctx, day)
			require.NoError(t, err)
			require.Nil(t, certificate, "a clean retry sealed over a recorded loss")

			clean, cctx, ckey, cday := usageFixture(t)
			require.NoError(t, clean.StartUsageCoverage(cctx, ckey, []string{"http"}, usageCuts(cut, "http"), cut))
			sealUsageDay(t, clean, cctx, ckey, cday, "http")
			certificate, err = clean.ReadUsageCertificate(cctx, cday)
			require.NoError(t, err)
			require.NotNil(t, certificate, "the control: the same day with no loss is certified")
		})
	}
}

func sealUsageDay(t *testing.T, api *Api, ctx context.Context, key UsageCoverageKey, day time.Time, sources ...string) {
	t.Helper()
	for i := range 24 {
		h := day.Add(time.Duration(i) * time.Hour)
		marks := map[string]UsageSourceHour{}
		for _, source := range sources {
			marks[source] = usageProof(h)
		}
		require.NoError(t, api.SealUsageHour(ctx, key, h, marks, h.Add(time.Hour)))
	}
}

func TestPartialWatermarkLossWithdrawsSealedDay(t *testing.T) {
	api, ctx, key, day := usageFixture(t)
	cut := day.Add(-time.Minute)
	require.NoError(t, api.StartUsageCoverage(ctx, key, []string{"http", "mqtt"}, usageCuts(cut, "http", "mqtt"), cut))
	sealUsageDay(t, api, ctx, key, day, "http", "mqtt")
	read, err := api.ReadUsageCertificate(ctx, day)
	require.NoError(t, err)
	require.NotNil(t, read)

	hour := day.Add(5 * time.Hour)
	lossy := usageProof(hour)
	lossy.ReceiptsLost[usagereceipt.LostWriteFailed] = 1
	require.ErrorIs(t, api.SealUsageHour(ctx, key, hour, map[string]UsageSourceHour{"http": lossy}, hour.Add(time.Hour)), ErrUsageCoverage)
	read, err = api.ReadUsageCertificate(ctx, day)
	require.NoError(t, err)
	require.Nil(t, read, "loss from one source must withdraw the day even if the other watermark is missing")

	clean := map[string]UsageSourceHour{"http": usageProof(hour), "mqtt": usageProof(hour)}
	require.ErrorIs(t, api.SealUsageHour(ctx, key, hour, clean, hour.Add(time.Hour)), ErrUsageCoverage)
}

func TestPendingReceiptInSupersededGenerationBlocksDay(t *testing.T) {
	api, ctx, old, day := usageFixture(t)
	cut := day.Add(-2 * time.Hour)
	require.NoError(t, api.StartUsageCoverage(ctx, old, []string{"http"}, usageCuts(cut, "http"), cut))
	successor := old
	successor.Generation = "successor"
	handoff := day.Add(-time.Second) // Its first full hour starts at midnight.
	require.NoError(t, api.StartUsageCoverage(ctx, successor, []string{"http", "mqtt"}, usageCuts(handoff, "http", "mqtt"), handoff))
	sealUsageDay(t, api, ctx, successor, day, "http", "mqtt")
	read, err := api.ReadUsageCertificate(ctx, day)
	require.NoError(t, err)
	require.NotNil(t, read)
	require.Equal(t, successor, read.Key)

	// Admission alone leaves a receipt row with no seal or loss hour in the old generation.
	require.NoError(t, api.AdmitUsageReceipt(ctx, old, "http", "pending", day.Add(7*time.Hour)))
	read, err = api.ReadUsageCertificate(ctx, day)
	require.NoError(t, err)
	require.Nil(t, read, "the successor's seals masked a pending receipt outside its inventory")
}

// TestALossLearnedLaterWithdrawsTheDay pins that a seal is not the last word on
// loss: a loss reported after the hour was sealed, a loss reported before it was
// sealed, and a seal that never reported a loss reason this build knows each keep
// the day from being certified.
func TestALossLearnedLaterWithdrawsTheDay(t *testing.T) {
	t.Run("after the seal", func(t *testing.T) {
		api, ctx, key, day := usageFixture(t)
		cut := day.Add(-time.Minute)
		require.NoError(t, api.StartUsageCoverage(ctx, key, []string{"http"}, usageCuts(cut, "http"), cut))
		sealUsageDay(t, api, ctx, key, day, "http")
		read, err := api.ReadUsageCertificate(ctx, day)
		require.NoError(t, err)
		require.NotNil(t, read, "the control: the clean day is certified")
		hour := day.Add(5 * time.Hour)
		require.NoError(t, api.ReportUsageReceiptLoss(ctx, key, hour, "http", usagereceipt.LostWriteFailed, 1))
		read, err = api.ReadUsageCertificate(ctx, day)
		require.NoError(t, err)
		require.Nil(t, read, "a loss reported after the seal left the day certified")
		require.ErrorIs(t, api.SealUsageHour(ctx, key, hour, map[string]UsageSourceHour{"http": usageProof(hour)}, hour.Add(time.Hour)), ErrUsageCoverage)
		read, err = api.ReadUsageCertificate(ctx, day)
		require.NoError(t, err)
		require.Nil(t, read, "a clean re-seal must not clear a recorded loss")
	})
	t.Run("before the seal", func(t *testing.T) {
		api, ctx, key, day := usageFixture(t)
		cut := day.Add(-time.Minute)
		require.NoError(t, api.StartUsageCoverage(ctx, key, []string{"http"}, usageCuts(cut, "http"), cut))
		require.NoError(t, api.ReportUsageReceiptLoss(ctx, key, day.Add(2*time.Hour), "http", usagereceipt.LostTenantPurged, 3))
		for i := range 24 {
			h := day.Add(time.Duration(i) * time.Hour)
			_ = api.SealUsageHour(ctx, key, h, map[string]UsageSourceHour{"http": usageProof(h)}, h.Add(time.Hour))
		}
		read, err := api.ReadUsageCertificate(ctx, day)
		require.NoError(t, err)
		require.Nil(t, read, "a loss reported before the seal was sealed over")
	})
	t.Run("a seal missing a loss reason", func(t *testing.T) {
		api, ctx, key, day := usageFixture(t)
		cut := day.Add(-time.Minute)
		require.NoError(t, api.StartUsageCoverage(ctx, key, []string{"http"}, usageCuts(cut, "http"), cut))
		sealUsageDay(t, api, ctx, key, day, "http")
		// A seal written when the loss vocabulary was smaller: it reported every
		// reason it knew of, but not tenant_purged.
		old := usageProof(day)
		delete(old.ReceiptsLost, usagereceipt.LostTenantPurged)
		proof, err := json.Marshal(map[string]UsageSourceHour{"http": old})
		require.NoError(t, err)
		require.NoError(t, api.RDB.DB(ctx).Model(&tenantUsageCoverageHour{}).Where("hour = ?", day).
			Update("sources", string(proof)).Error)
		read, err := api.ReadUsageCertificate(ctx, day)
		require.NoError(t, err)
		require.Nil(t, read, "a seal that never reported a known loss reason was trusted")
	})
}

// TestASuccessorCannotStartCoverageBeforeItsIncarnation pins that a reused
// token's successor cannot open coverage with a cutover from before the erasure
// that released the token completed, so it cannot certify its predecessor's hours.
func TestASuccessorCannotStartCoverageBeforeItsIncarnation(t *testing.T) {
	api, ctx, key, day := usageFixture(t)
	epoch := day.Add(-48 * time.Hour)
	completed := day.Add(-24 * time.Hour)
	sys := api.RDB.DB(core.WithSystemContext(t.Context()))
	require.NoError(t, sys.Create(&rdb.PurgedTenant{Token: key.Tenant, Epoch: epoch, PlantedAt: epoch, CompletedAt: &completed}).Error)
	successor := key
	successor.Epoch = epoch
	early := completed.Add(-time.Hour)
	require.ErrorIs(t, api.StartUsageCoverage(ctx, successor, []string{"http"}, usageCuts(early, "http"), early), ErrUsageCoverage)
	require.ErrorIs(t, api.StartUsageCoverage(ctx, successor, []string{"http"}, usageCuts(early, "http"), completed.Add(time.Hour)),
		ErrUsageCoverage, "a source fenced before the incarnation")
	late := completed.Add(time.Minute)
	require.NoError(t, api.StartUsageCoverage(ctx, successor, []string{"http"}, usageCuts(late, "http"), late))
}

// TestANewGenerationKeepsEarlierCertificates pins that changing the source
// inventory starts a second generation without losing the first one's days.
func TestANewGenerationKeepsEarlierCertificates(t *testing.T) {
	api, ctx, first, day := usageFixture(t)
	cut := day.Add(-time.Minute)
	require.NoError(t, api.StartUsageCoverage(ctx, first, []string{"http"}, usageCuts(cut, "http"), cut))
	sealUsageDay(t, api, ctx, first, day, "http")
	second := first
	second.Generation = "with-mqtt"
	next := day.AddDate(0, 0, 1)
	require.NoError(t, api.StartUsageCoverage(ctx, second, []string{"http", "mqtt"}, usageCuts(next.Add(-time.Minute), "http", "mqtt"), next.Add(-time.Minute)))
	sealUsageDay(t, api, ctx, second, next, "http", "mqtt")
	for _, d := range []time.Time{day, next} {
		read, err := api.ReadUsageCertificate(ctx, d)
		require.NoError(t, err)
		require.NotNil(t, read, "day %s lost its certificate", d)
	}
}

// TestALossInAnOverlappingGenerationWithdrawsTheDay pins that a day sealed whole
// by one generation is still withdrawn when another generation covering the same
// hours records a loss for one of them.
func TestALossInAnOverlappingGenerationWithdrawsTheDay(t *testing.T) {
	api, ctx, first, day := usageFixture(t)
	cut := day.Add(-time.Minute)
	require.NoError(t, api.StartUsageCoverage(ctx, first, []string{"http"}, usageCuts(cut, "http"), cut))
	sealUsageDay(t, api, ctx, first, day, "http")
	read, err := api.ReadUsageCertificate(ctx, day)
	require.NoError(t, err)
	require.NotNil(t, read, "the control: the first generation certifies the day")
	// A later generation records a loss against an hour of the day.
	second := first
	second.Generation = "zz-with-mqtt"
	next := day.AddDate(0, 0, 1).Add(-time.Minute)
	require.NoError(t, api.StartUsageCoverage(ctx, second, []string{"http", "mqtt"}, usageCuts(next, "http", "mqtt"), next))
	require.NoError(t, api.ReportUsageReceiptLoss(ctx, second, day.Add(7*time.Hour), "mqtt", usagereceipt.LostQueueFull, 1))
	read, err = api.ReadUsageCertificate(ctx, day)
	require.NoError(t, err)
	require.Nil(t, read, "a loss in another generation was masked")
}

// TestAGenerationStartingMidDayLeavesTheDayUncertified is the superseding case:
// a second inventory that begins inside a day (and holds an unsettled receipt,
// so it cannot seal) must not let the older inventory certify that day alone,
// whose sources it never covered after the change.
func TestAGenerationStartingMidDayLeavesTheDayUncertified(t *testing.T) {
	api, ctx, first, day := usageFixture(t)
	cut := day.Add(-time.Minute)
	require.NoError(t, api.StartUsageCoverage(ctx, first, []string{"http"}, usageCuts(cut, "http"), cut))
	sealUsageDay(t, api, ctx, first, day, "http")
	second := first
	second.Generation = "b-http-mqtt"
	mid := day.Add(9*time.Hour + 30*time.Minute)
	require.NoError(t, api.StartUsageCoverage(ctx, second, []string{"http", "mqtt"}, usageCuts(mid, "http", "mqtt"), mid))
	read, err := api.ReadUsageCertificate(ctx, day)
	require.NoError(t, err)
	require.Nil(t, read, "a quiet superseding inventory still ends the older one's coverage mid-day")
	require.NoError(t, api.AdmitUsageReceipt(ctx, second, "mqtt", "queued", day.Add(10*time.Hour)))
	read, err = api.ReadUsageCertificate(ctx, day)
	require.NoError(t, err)
	require.Nil(t, read, "the superseded inventory certified a day it stopped covering")
	_, err = api.ReadUsageCertificate(ctx, day.Add(time.Hour))
	require.ErrorIs(t, err, ErrUsageCoverage, "a day is named by its UTC midnight")
}
