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
//
// 🔴 PRECONDITIONS FOR WIRING ONTO INGEST, none of which this dormant shape meets:
// admission and settlement must be batch operations that join the persistence
// worker's grouped transaction (persist_batch.go) rather than one transaction
// per receipt; they must not serialize a tenant's ingest on the generation row
// lock, and a seal must not hold that lock while it hashes a whole hour; the
// coverage start must not take a table lock that a concurrent purge of another
// tenant can refuse; and sealers must bound their "now" by the database clock.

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

// A tenant incarnation may hold several generations: a change to the source
// inventory starts a new one, and the certificates of earlier generations stay
// readable because each generation keeps its own seals.
type tenantUsageCoverageGeneration struct {
	TenantId   string    `gorm:"primaryKey;size:128"`
	Epoch      time.Time `gorm:"primaryKey"`
	Generation string    `gorm:"primaryKey"`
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
		// A cutover from before this incarnation began would let a successor at a
		// reused token certify hours its predecessor's producers served.
		began, err := usageIncarnationBegan(tx, key)
		if err != nil {
			return err
		}
		if now.Before(began) {
			return fmt.Errorf("%w: cutover precedes the tenant incarnation", ErrUsageCoverage)
		}
		for source, cut := range sources {
			if cut.FencedAt.Before(began) {
				return fmt.Errorf("%w: source %q was fenced before the tenant incarnation", ErrUsageCoverage, source)
			}
		}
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

// usageIncarnationBegan is when the key's incarnation could first have written:
// the completion of the erasure that released its token, or the zero time for a
// first incarnation. A key whose epoch is not the token's newest completed
// erasure has no incarnation here.
//
// 🔴 PRECONDITION FOR ACTIVATION. This is the area's fence lift, which the purge
// coordinator stamps just BEFORE it releases the token; a crash between the two
// leaves a gap in which no successor exists yet. This area cannot see the
// release, so a caller that wires coverage must take its cutover from the
// successor's own creation (after the release), never from an earlier instant.
func usageIncarnationBegan(tx *gorm.DB, key UsageCoverageKey) (time.Time, error) {
	if key.Epoch.IsZero() {
		return time.Time{}, nil
	}
	var fence rdb.PurgedTenant
	result := tx.Session(&gorm.Session{NewDB: true}).Model(&rdb.PurgedTenant{}).
		Where("token = ? AND epoch = ?", key.Tenant, key.Epoch).Limit(1).Find(&fence)
	if result.Error != nil {
		return time.Time{}, result.Error
	}
	if result.RowsAffected != 1 || fence.CompletedAt == nil {
		return time.Time{}, fmt.Errorf("%w: no completed erasure starts this incarnation", ErrUsageCoverage)
	}
	// The completion is stamped on user-management's clock and the cutover on the
	// caller's, so the same skew margin the receipt erasure check allows applies.
	return fence.CompletedAt.Add(usagereceipt.ErasureSkew), nil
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
	refused := false
	err := a.usageCoverageWrite(ctx, key, false, func(tx *gorm.DB, current tenantUsageCoverageGeneration) error {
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
			// The hour was sealed without this receipt: whatever sealed it was
			// wrong, so the refusal is recorded against the seal and withdraws it.
			refused = true
			return recordUsageLoss(tx, key, hour, source, usageAdmittedAfterSeal, 1)
		}
		return tx.Create(&tenantUsageCoverageReceipt{TenantId: key.Tenant, Epoch: key.Epoch, Generation: key.Generation,
			Source: source, Receipt: receipt, Hour: hour}).Error
	})
	if err == nil && refused {
		return fmt.Errorf("%w: new admission after seal; the hour is withdrawn", ErrUsageCoverage)
	}
	return err
}

// usageAdmittedAfterSeal is the withdrawal recorded when a receipt arrives for an
// hour already sealed. It is deliberately not a usagereceipt loss reason, so a
// seal carrying it never holds.
const usageAdmittedAfterSeal = "admitted_after_seal"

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
	hour = hour.UTC()
	withdrawn := false
	err := a.usageCoverageWrite(ctx, key, false, func(tx *gorm.DB, current tenantUsageCoverageGeneration) error {
		var sources map[string]UsageSourceCutover
		if err := json.Unmarshal([]byte(current.Sources), &sources); err != nil {
			return err
		}
		// A loss observed here is a fact about the hour, not about this attempt:
		// it is recorded so that a retry with reset counters cannot seal over it.
		for source, mark := range watermarks {
			for reason, n := range mark.ReceiptsLost {
				if n > 0 && usageEvidenceName(source, 128) && usageEvidenceName(reason, 128) {
					withdrawn = true
					if err := recordUsageLoss(tx, key, hour, source, reason, n); err != nil {
						return err
					}
				}
			}
		}
		if withdrawn {
			return nil
		}
		var existing tenantUsageCoverageHour
		found := coverageRows(tx, key).Where("hour = ?", hour).Limit(1).Find(&existing)
		if found.Error != nil {
			return found.Error
		}
		if found.RowsAffected == 1 && !usageSealHolds(sources, existing.Sources) {
			withdrawn = true
			return nil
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
			Epoch: key.Epoch, Generation: key.Generation, Hour: hour, Sources: string(proof)}).Error
	})
	if err == nil && withdrawn {
		return fmt.Errorf("%w: the hour is withdrawn by a recorded loss", ErrUsageCoverage)
	}
	return err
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

// ReportUsageReceiptLoss records receipts lost for a source in an hour after the
// fact. A loss can be learned late (a writer's counter scraped after the seal,
// a drain that gave up), and it must withdraw the hour whether or not the hour
// was already sealed: the loss is merged into the seal's stored proof, and an
// unsealed hour gets a seal row holding only the loss, so no later seal can
// certify it. ReadUsageCertificate re-checks every stored proof, so a day with
// any such hour is never complete. The withdrawal is permanent.
func (a *Api) ReportUsageReceiptLoss(ctx context.Context, key UsageCoverageKey, hour time.Time, source, reason string, lost int64) error {
	if !hour.Equal(usageHourStart(hour)) || hour.IsZero() || !usageEvidenceName(source, 128) ||
		!usageEvidenceName(reason, 128) || lost <= 0 {
		return ErrUsageCoverage
	}
	hour = hour.UTC()
	return a.usageCoverageWrite(ctx, key, false, func(tx *gorm.DB, _ tenantUsageCoverageGeneration) error {
		return recordUsageLoss(tx, key, hour, source, reason, lost)
	})
}

// recordUsageLoss merges a loss into the hour's seal row, creating a row that
// holds only the loss when the hour is not sealed. A seal carrying any loss, or a
// reason that is not a receipts-lost reason, never holds again.
func recordUsageLoss(tx *gorm.DB, key UsageCoverageKey, hour time.Time, source, reason string, lost int64) error {
	{
		var seal tenantUsageCoverageHour
		found := coverageRows(tx, key).Clauses(clause.Locking{Strength: "UPDATE"}).Where("hour = ?", hour).Limit(1).Find(&seal)
		if found.Error != nil {
			return found.Error
		}
		marks := map[string]UsageSourceHour{}
		if found.RowsAffected == 1 {
			if err := json.Unmarshal([]byte(seal.Sources), &marks); err != nil {
				return err
			}
		}
		mark := marks[source]
		if mark.ReceiptsLost == nil {
			mark.ReceiptsLost = map[string]int64{}
		}
		if total := mark.ReceiptsLost[reason] + lost; total > mark.ReceiptsLost[reason] {
			mark.ReceiptsLost[reason] = total
		}
		marks[source] = mark
		proof, err := json.Marshal(marks)
		if err != nil {
			return err
		}
		if found.RowsAffected == 1 {
			return coverageRows(tx, key).Model(&tenantUsageCoverageHour{}).Where("hour = ?", hour).
				Update("sources", string(proof)).Error
		}
		return tx.Create(&tenantUsageCoverageHour{TenantId: key.Tenant, Epoch: key.Epoch, Generation: key.Generation,
			Hour: hour, Sources: string(proof)}).Error
	}
}

// usageSealHolds re-checks a stored seal against the generation's inventory
// and today's loss vocabulary: a loss recorded after sealing, or a loss reason
// a later release added that the seal never reported, withdraws it.
func usageSealHolds(inventory map[string]UsageSourceCutover, proof string) bool {
	var marks map[string]UsageSourceHour
	if err := json.Unmarshal([]byte(proof), &marks); err != nil || len(marks) != len(inventory) {
		return false
	}
	for source := range inventory {
		mark, ok := marks[source]
		if !ok || mark.Accepted == nil || checkUsageReceiptLoss(mark.ReceiptsLost) != nil {
			return false
		}
	}
	return true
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
	if day.IsZero() || !day.Equal(usageDayStart(day)) {
		return nil, fmt.Errorf("%w: a day is named by its UTC midnight", ErrUsageCoverage)
	}
	day = day.UTC()
	end := day.AddDate(0, 0, 1)
	var certificate *UsageCertificate
	err := a.RDB.DB(core.WithoutSystemContext(ctx)).Transaction(func(tx *gorm.DB) error {
		epoch, err := usageTenantEpoch(tx, tenant)
		if err != nil {
			return err
		}
		// A newer generation supersedes the older ones from its first hour, so
		// exactly one generation governs a whole day: the latest to start at or
		// before its midnight. A day in which another generation starts is not
		// governed by any one inventory, and a day in which any other generation
		// holds evidence (a seal, a withdrawal or a receipt) has usage outside the
		// governing inventory; neither is certified.
		var generations []tenantUsageCoverageGeneration
		if err := tx.Where("epoch = ?", epoch).Order("generation").Find(&generations).Error; err != nil {
			return err
		}
		var governing *tenantUsageCoverageGeneration
		for i := range generations {
			g := &generations[i]
			if g.FirstHour.After(day) {
				if g.FirstHour.Before(end) {
					return nil // superseded within the day
				}
				continue
			}
			if governing != nil && g.FirstHour.Equal(governing.FirstHour) {
				return nil // two inventories claim the same hours
			}
			if governing == nil || g.FirstHour.After(governing.FirstHour) {
				governing = g
			}
		}
		if governing == nil {
			return nil
		}
		for _, g := range generations {
			if g.Generation == governing.Generation {
				continue
			}
			other := UsageCoverageKey{Tenant: tenant, Epoch: epoch, Generation: g.Generation}
			var evidence int64
			if err := coverageRows(tx, other).Model(&tenantUsageCoverageHour{}).
				Where("hour >= ? AND hour < ?", day, end).Count(&evidence).Error; err != nil {
				return err
			}
			if evidence == 0 {
				if err := coverageRows(tx, other).Model(&tenantUsageCoverageReceipt{}).
					Where("hour >= ? AND hour < ?", day, end).Count(&evidence).Error; err != nil {
					return err
				}
			}
			if evidence != 0 {
				return nil
			}
		}
		var inventory map[string]UsageSourceCutover
		if err := json.Unmarshal([]byte(governing.Sources), &inventory); err != nil {
			return err
		}
		key := UsageCoverageKey{Tenant: tenant, Epoch: epoch, Generation: governing.Generation}
		var hours []tenantUsageCoverageHour
		if err := coverageRows(tx, key).Where("hour >= ? AND hour < ?", day, end).
			Select("hour", "sources").Order("hour").Find(&hours).Error; err != nil {
			return err
		}
		if len(hours) != 24 {
			return nil
		}
		for i, hour := range hours {
			if !hour.Hour.Equal(day.Add(time.Duration(i)*time.Hour)) || !usageSealHolds(inventory, hour.Sources) {
				return nil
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
