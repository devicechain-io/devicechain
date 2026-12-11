// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/usagereceipt"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The admission boundary varies by producer. HTTP /events answers after the
// inbound JetStream PubAck; X-DC-Event-Id names the request. In a capture
// stream, the durable identity is the stream incarnation, sequence and
// envelope member; the downstream PubAck can settle capture while resolution
// and persistence are still outstanding. Direct adapters can return from
// Publish before PubAck, and generated events can enter at the resolved stream.
// A source inventory must account for each of those boundaries, their terminal
// routes, and any in-flight work left by old writers. A successful process
// shutdown or an empty consumer backlog alone proves none of those outcomes.
//
// The live persistence transaction is the success boundary. Failed replay
// settles its claim in the event transaction and carries the original
// ProcessedTime. With evidence enabled in a later slice, replay must settle the
// original receipt in that same transaction, even across midnight. Expired
// archives and unobserved receipts cannot be inferred from today's event store.
// These methods are the evidence store and have no production caller.

var ErrUsageCoverage = errors.New("event usage coverage could not be proved")

// UsageCoverageKey names one fenced set of producers for a tenant incarnation.
// A zero Epoch denotes the first incarnation. Keep the original key on queued
// work across retries, including replay and redelivery.
type UsageCoverageKey struct {
	Tenant     string
	Epoch      time.Time
	Generation string
}

// UsageSourceCutover is observed after revoking the old producer's admission
// authority. Both positions must be from the same durable source incarnation.
// SettledThrough is a contiguous prefix of durable outcomes, including work
// dispatched to any old pod. Nil means unknown. A source with no legacy work
// supplies two observed zeros only after excluding all old writers to that source.
type UsageSourceCutover struct {
	FencedAt        time.Time
	AcceptedThrough *UsageSourcePosition
	SettledThrough  *UsageSourcePosition
}

type UsageSourcePosition struct {
	Generation string
	Offset     int64
}

// UsageSourceHour is a final source watermark for the named generation and
// half-open UTC hour. Accepted counts distinct durable receipt IDs observed at
// admission. A best-effort receipt count alone supplies neither observation.
//
// ReceiptsLost is the hour's receipts-lost counter, by reason: for each reason
// in usagereceipt.LossReasons (queue_full, write_failed, tenant_purged), the sum
// of that reason's counter deltas across all writers of the source during the
// hour. A missing, discontinuous or reset counter is not reported, and a reason
// not reported is unknown. The hour is sealed only when every reason is reported
// and every one is zero, so a day with any receipt loss, or with loss that was
// never observed, is never certified complete.
type UsageSourceHour struct {
	ClosedThrough time.Time // exclusive endpoint of the hour this source fenced
	Accepted      *int64
	// ReceiptDigest is SHA-256 over the distinct receipt IDs in byte order,
	// each prefixed by its big-endian uint64 byte length (see writeField).
	ReceiptDigest [sha256.Size]byte
	ReceiptsLost  map[string]int64
}

type tenantUsageCoverageGeneration struct {
	TenantId   string `gorm:"primaryKey;size:128"`
	Epoch      time.Time
	Generation string
	FirstHour  time.Time
	Sources    string
}

type tenantUsageCoverageReceipt struct {
	TenantId    string    `gorm:"primaryKey;size:128"`
	Epoch       time.Time `gorm:"primaryKey"`
	Generation  string    `gorm:"primaryKey"`
	Source      string    `gorm:"primaryKey"`
	Receipt     string    `gorm:"primaryKey"`
	Hour        time.Time
	Outcome     *UsageReceiptOutcome
	DeviceToken *string
}

type tenantUsageCoverageHour struct {
	TenantId   string    `gorm:"primaryKey;size:128"`
	Epoch      time.Time `gorm:"primaryKey"`
	Generation string    `gorm:"primaryKey"`
	Hour       time.Time `gorm:"primaryKey"`
	Sources    string
}

// Receipts and seals are the usage evidence. Repeating them in the audit
// journal would retain high-volume admission identifiers after tenant purge.
func (tenantUsageCoverageGeneration) AuditExempt() bool { return true }
func (tenantUsageCoverageReceipt) AuditExempt() bool    { return true }
func (tenantUsageCoverageHour) AuditExempt() bool       { return true }

// StartUsageCoverage installs the immutable inventory of all admission routes
// for an incarnation. inventory is the authoritative census, independent of
// the proofs a coordinator managed to collect. Both include routes that
// bypass the ordinary resolver. The legacy stack has no such proof and cannot
// open coverage on its own. now is the coordinator's verified cutover time.
func (a *Api) StartUsageCoverage(ctx context.Context, key UsageCoverageKey, inventory []string, cuts map[string]UsageSourceCutover, now time.Time) error {
	if len(inventory) == 0 || len(inventory) != len(cuts) || now.IsZero() {
		return ErrUsageCoverage
	}
	sources := make(map[string]UsageSourceCutover, len(inventory))
	for _, source := range inventory {
		cut, observed := cuts[source]
		_, repeated := sources[source]
		if !observed || repeated || !usageEvidenceName(source, 128) || cut.FencedAt.IsZero() || cut.FencedAt.After(now) ||
			cut.AcceptedThrough == nil || cut.SettledThrough == nil ||
			!usageEvidenceName(cut.AcceptedThrough.Generation, 128) || cut.AcceptedThrough.Offset < 0 ||
			*cut.AcceptedThrough != *cut.SettledThrough {
			return fmt.Errorf("%w: legacy fence or backlog for source %q", ErrUsageCoverage, source)
		}
		sources[source] = cut
	}
	proof, err := json.Marshal(sources)
	if err != nil {
		return err
	}
	return a.usageCoverageWrite(ctx, key, true, func(tx *gorm.DB, _ tenantUsageCoverageGeneration) error {
		// Even a valid cutover cannot provide evidence for a partial UTC hour.
		row := tenantUsageCoverageGeneration{TenantId: key.Tenant, Epoch: key.Epoch, Generation: key.Generation,
			FirstHour: usageHourStart(now).Add(time.Hour), Sources: string(proof)}
		insert := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
		if insert.Error != nil || insert.RowsAffected == 1 {
			return insert.Error
		}
		current, err := lockedUsageCoverage(tx, key)
		if err == nil && current.Sources != row.Sources {
			return fmt.Errorf("%w: source inventory changed", ErrUsageCoverage)
		}
		return err
	})
}

func usageEvidenceName(value string, maxBytes int) bool { return value != "" && len(value) <= maxBytes }

func usageTenantEpoch(tx *gorm.DB, tenant string) (time.Time, error) {
	ctx, incarnation := rdb.ObserveTenantIncarnation(tx.Statement.Context)
	if err := rdb.CheckTenantFence(ctx, tx, tenant); err != nil {
		return time.Time{}, err
	}
	if !incarnation.Known {
		return time.Time{}, ErrUsageCoverage
	}
	return incarnation.Epoch, nil
}

func (a *Api) usageCoverageWrite(ctx context.Context, key UsageCoverageKey, starting bool,
	write func(*gorm.DB, tenantUsageCoverageGeneration) error) error {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant != key.Tenant || !usageEvidenceName(key.Generation, 128) {
		return ErrUsageCoverage
	}
	return a.RDB.DB(core.WithoutSystemContext(ctx)).Transaction(func(tx *gorm.DB) error {
		// A sweep must delete this generation before releasing the token. Take
		// its row lock before the epoch read, so a paused writer cannot race a
		// sweep to completion. Start may have no row yet and uses a table lock
		// on the same table. The runtime has only SELECT on purged_tenants.
		var current tenantUsageCoverageGeneration
		var lockErr error
		if starting {
			if tx.Dialector.Name() == "postgres" {
				lockErr = tx.Exec(`LOCK TABLE "event-management".tenant_usage_coverage_generations IN SHARE ROW EXCLUSIVE MODE NOWAIT`).Error
			}
		} else {
			current, lockErr = lockedUsageCoverage(tx, key)
		}
		if lockErr != nil && !errors.Is(lockErr, ErrUsageCoverage) {
			return lockErr
		}
		epoch, err := usageTenantEpoch(tx, tenant)
		if err != nil {
			return err
		}
		if !epoch.Equal(key.Epoch) {
			return fmt.Errorf("%w: stale tenant incarnation", ErrUsageCoverage)
		}
		if lockErr != nil {
			return lockErr
		}
		return write(tx, current)
	})
}

func lockedUsageCoverage(tx *gorm.DB, key UsageCoverageKey) (tenantUsageCoverageGeneration, error) {
	var row tenantUsageCoverageGeneration
	result := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("epoch = ? AND generation = ?", key.Epoch, key.Generation).
		Limit(1).Find(&row)
	if result.Error != nil {
		return row, result.Error
	}
	if result.RowsAffected != 1 {
		return row, fmt.Errorf("%w: no current coverage generation", ErrUsageCoverage)
	}
	return row, nil
}

func coverageRows(tx *gorm.DB, key UsageCoverageKey) *gorm.DB {
	return tx.Where("epoch = ? AND generation = ?", key.Epoch, key.Generation)
}

func usageReceipt(tx *gorm.DB, key UsageCoverageKey, source, receipt string) (tenantUsageCoverageReceipt, error) {
	var row tenantUsageCoverageReceipt
	err := coverageRows(tx, key).Where("source = ? AND receipt = ?", source, receipt).Limit(1).Find(&row).Error
	return row, err
}

// AdmitUsageReceipt records a stable receipt before work can be acknowledged.
// receivedAt is the original admission instant, including for replay. This
// ledger accepts retries of the same receipt even after the hour is sealed.
func (a *Api) AdmitUsageReceipt(ctx context.Context, key UsageCoverageKey, source, receipt string, receivedAt time.Time) error {
	if !usageEvidenceName(receipt, 256) || receivedAt.IsZero() {
		return ErrUsageCoverage
	}
	hour := usageHourStart(receivedAt)
	return a.usageCoverageWrite(ctx, key, false, func(tx *gorm.DB, current tenantUsageCoverageGeneration) error {
		var sources map[string]UsageSourceCutover
		if err := json.Unmarshal([]byte(current.Sources), &sources); err != nil {
			return err
		}
		if _, enrolled := sources[source]; !enrolled || hour.Before(current.FirstHour) {
			return fmt.Errorf("%w: admission outside the coverage inventory or time range", ErrUsageCoverage)
		}
		prior, err := usageReceipt(tx, key, source, receipt)
		if err != nil {
			return err
		}
		if prior.Receipt != "" {
			if !prior.Hour.Equal(hour) {
				return fmt.Errorf("%w: receipt changed hours", ErrUsageCoverage)
			}
			return nil
		}
		var sealed int64
		if err := coverageRows(tx, key).Model(&tenantUsageCoverageHour{}).Where("hour = ?", hour).Count(&sealed).Error; err != nil {
			return err
		}
		if sealed != 0 {
			return fmt.Errorf("%w: new admission after seal", ErrUsageCoverage)
		}
		return tx.Create(&tenantUsageCoverageReceipt{TenantId: key.Tenant, Epoch: key.Epoch, Generation: key.Generation,
			Source: source, Receipt: receipt, Hour: hour}).Error
	})
}

type UsageReceiptOutcome string

const (
	UsageStored    UsageReceiptOutcome = "stored"
	UsageDuplicate UsageReceiptOutcome = "duplicate"
	UsageTerminal  UsageReceiptOutcome = "terminal"
)

// SettleUsageReceipt commits the durable outcome and its evidence together.
// write must use tx for the outcome and return UsageStored with the device
// token only for a newly stored event. A replayable failure stays pending
// until replay, a verified duplicate, or a durable decision to abandon it.
func (a *Api) SettleUsageReceipt(ctx context.Context, key UsageCoverageKey, source, receipt string,
	write func(tx *gorm.DB) (UsageReceiptOutcome, string, error)) error {
	return a.usageCoverageWrite(ctx, key, false, func(tx *gorm.DB, _ tenantUsageCoverageGeneration) error {
		row, err := usageReceipt(tx, key, source, receipt)
		if err != nil {
			return err
		}
		if row.Receipt == "" || write == nil {
			return ErrUsageCoverage
		}
		if row.Outcome != nil {
			return nil
		}
		outcome, token, err := write(tx)
		if err != nil {
			return err
		}
		var device *string
		switch outcome {
		case UsageStored:
			if !usageEvidenceName(token, 128) {
				return ErrUsageCoverage
			}
			device = &token
		case UsageDuplicate, UsageTerminal:
			if token != "" {
				return ErrUsageCoverage
			}
		default:
			return ErrUsageCoverage
		}
		update := tx.Model(&row).Updates(map[string]any{"outcome": outcome, "device_token": device})
		if update.Error == nil && update.RowsAffected != 1 {
			return ErrUsageCoverage
		}
		return update.Error
	})
}

// SealUsageHour reconciles every enrolled source's final watermark with the
// durable receipts. Missing proof, an outstanding outcome or a loss prevents
// the seal. The caller supplies watermarks taken after fencing further
// acceptance into hour. This also works for a quiet hour with explicit zeros.
func (a *Api) SealUsageHour(ctx context.Context, key UsageCoverageKey, hour time.Time, watermarks map[string]UsageSourceHour, now time.Time) error {
	if !hour.Equal(usageHourStart(hour)) || hour.IsZero() || now.Before(hour.Add(time.Hour)) {
		return fmt.Errorf("%w: hour is open or invalid", ErrUsageCoverage)
	}
	return a.usageCoverageWrite(ctx, key, false, func(tx *gorm.DB, current tenantUsageCoverageGeneration) error {
		var sources map[string]UsageSourceCutover
		if err := json.Unmarshal([]byte(current.Sources), &sources); err != nil {
			return err
		}
		if hour.Before(current.FirstHour) || len(sources) != len(watermarks) || len(sources) == 0 {
			return fmt.Errorf("%w: hour or source inventory is not covered", ErrUsageCoverage)
		}
		for source := range sources {
			if err := checkUsageSourceHour(tx, key, hour.UTC(), source, watermarks[source]); err != nil {
				return fmt.Errorf("certifying source %q: %w", source, err)
			}
		}
		proof, err := json.Marshal(watermarks)
		if err != nil {
			return err
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&tenantUsageCoverageHour{TenantId: key.Tenant,
			Epoch: key.Epoch, Generation: key.Generation, Hour: hour.UTC(), Sources: string(proof)}).Error
	})
}

func checkUsageSourceHour(tx *gorm.DB, key UsageCoverageKey, hour time.Time, source string, mark UsageSourceHour) error {
	if !mark.ClosedThrough.Equal(hour.Add(time.Hour)) || mark.Accepted == nil {
		return ErrUsageCoverage
	}
	if err := checkUsageReceiptLoss(mark.ReceiptsLost); err != nil {
		return err
	}
	rows, err := coverageRows(tx, key).Model(&tenantUsageCoverageReceipt{}).
		Where("hour = ? AND source = ?", hour, source).Select("receipt, outcome").Order("receipt").Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	digest := sha256.New()
	var count int64
	for rows.Next() {
		var receipt string
		var outcome sql.NullString
		if err := rows.Scan(&receipt, &outcome); err != nil {
			return err
		}
		if !outcome.Valid {
			return ErrUsageCoverage
		}
		count++
		writeField(digest, []byte(receipt))
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if count != *mark.Accepted || !bytes.Equal(digest.Sum(nil), mark.ReceiptDigest[:]) {
		return ErrUsageCoverage
	}
	return nil
}

// checkUsageReceiptLoss refuses an hour unless every receipts-lost reason was
// reported at zero. A reason outside the known set is refused too: it is a loss
// counter this build cannot interpret, so it cannot be ruled out.
func checkUsageReceiptLoss(lost map[string]int64) error {
	known := usagereceipt.LossReasons()
	for _, reason := range known {
		n, reported := lost[reason]
		if !reported {
			return fmt.Errorf("%w: receipts lost as %q were not reported", ErrUsageCoverage, reason)
		}
		if n != 0 {
			return fmt.Errorf("%w: %d receipts lost as %q", ErrUsageCoverage, n, reason)
		}
	}
	for reason := range lost {
		if !slices.Contains(known, reason) {
			return fmt.Errorf("%w: unknown receipt loss reason %q", ErrUsageCoverage, reason)
		}
	}
	return nil
}

// UsageCertificate is a dormant daily certificate and its evidence-derived
// totals. The existing TenantEventUsageDay still describes the legacy rollup.
type UsageCertificate struct {
	Key            UsageCoverageKey
	Day            time.Time
	EventsIngested int64
	DevicesActive  int64
	DevicesPeak    int64
	DeviceHours    int64
}

// ReadUsageCertificate returns nil until all 24 UTC hours are certified for
// the tenant's current incarnation. Seals and totals share a read snapshot.
func (a *Api) ReadUsageCertificate(ctx context.Context, day time.Time) (*UsageCertificate, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return nil, core.ErrNoTenant
	}
	day = usageDayStart(day)
	end := day.AddDate(0, 0, 1)
	var certificate *UsageCertificate
	err := a.RDB.DB(core.WithoutSystemContext(ctx)).Transaction(func(tx *gorm.DB) error {
		epoch, err := usageTenantEpoch(tx, tenant)
		if err != nil {
			return err
		}
		var current tenantUsageCoverageGeneration
		if err := tx.Where("epoch = ?", epoch).Limit(1).Find(&current).Error; err != nil {
			return err
		}
		if current.Generation == "" {
			return nil
		}
		key := UsageCoverageKey{Tenant: tenant, Epoch: epoch, Generation: current.Generation}
		var hours []tenantUsageCoverageHour
		if err := coverageRows(tx, key).Where("hour >= ? AND hour < ?", day, end).
			Select("hour").Order("hour").Find(&hours).Error; err != nil {
			return err
		}
		if len(hours) != 24 {
			return nil
		}
		for i, hour := range hours {
			if !hour.Hour.Equal(day.Add(time.Duration(i) * time.Hour)) {
				return ErrUsageCoverage
			}
		}
		stored := coverageRows(tx, key).Model(&tenantUsageCoverageReceipt{}).
			Where("hour >= ? AND hour < ? AND outcome = ?", day, end, UsageStored)
		got := &UsageCertificate{Key: key, Day: day}
		if err := stored.Session(&gorm.Session{}).Distinct("device_token").Count(&got.DevicesActive).Error; err != nil {
			return err
		}
		var totals []struct{ Events, Devices int64 }
		if err := stored.Select("count(*) AS events, count(DISTINCT device_token) AS devices").
			Group("hour").Find(&totals).Error; err != nil {
			return err
		}
		for _, hour := range totals {
			got.EventsIngested += hour.Events
			got.DeviceHours += hour.Devices
			got.DevicesPeak = max(got.DevicesPeak, hour.Devices)
		}
		certificate = got
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	return certificate, nil
}
