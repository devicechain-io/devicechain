// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"math"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/streams"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const MaxReplayItems = 100

const (
	ReplayPending       = "PENDING"
	ReplayWouldReplay   = "WOULD_REPLAY"
	ReplayUnavailable   = "UNAVAILABLE"
	ReplayReplayed      = "REPLAYED"
	ReplayDuplicate     = "DUPLICATE"
	ReplayNotReplayable = "NOT_REPLAYABLE"
	ReplayStillFailing  = "STILL_FAILING"
	ReplayPayloadGone   = "PAYLOAD_GONE"
)

var (
	ErrReplayRequestConflict  = errors.New("requestId was already used with different selectors")
	ErrReplayQueueFull        = errors.New("tenant has too many outstanding replay items")
	ErrReplayAdmissionLimited = errors.New("tenant's failed-event replay admission limit was reached")
)

// ReplayJob and ReplayItem form the audit journal. They carry selectors and outcomes but no
// archived payloads, internal locators, or processing errors.
type ReplayJob struct {
	rdb.TenantScoped
	ID        string `gorm:"primaryKey;size:32"`
	RequestID string `gorm:"not null;size:128"`
	Selectors string `gorm:"not null"`
	Actor     string `gorm:"not null"`
	Truncated bool
	CreatedAt time.Time
}

type ReplayItem struct {
	rdb.TenantScoped
	JobID             string `gorm:"primaryKey;size:32"`
	Position          int    `gorm:"primaryKey;autoIncrement:false"`
	FailureID         string
	Status            string
	DetailCode        string
	OriginalReason    *int32
	NewReason         *int32
	Generation        int64
	ClaimUntil        time.Time
	DeviceIncarnation *uint64
	EventID           []byte
	EventOccurredTime *time.Time
}

// ReplayCutoff records the broker head observed when tracking was switched on. A source at
// or below that head may already have run without a receipt.
//
// The activation itself is a row of the same table, under replayActivationRoute: Generation is
// the activation number dcctl issued and LastSequence is replayActivationOpen or
// replayActivationClosed.
type ReplayCutoff struct {
	Route        string `gorm:"primaryKey"`
	Generation   int64  `gorm:"primaryKey;autoIncrement:false"`
	LastSequence uint64

	// The catalog sees the tenant marker, but the database requires it to be NULL.
	// TenantID keeps GORM's tenant scope from stamping an owner on this row.
	TenantID *string `gorm:"->;check:replay_cutoffs_instance_scope,tenant_id IS NULL"`
}

func (ReplayCutoff) AuditExempt() bool { return true }

const (
	replayActivationRoute         = "activation"
	replayActivationOpen   uint64 = 0
	replayActivationClosed uint64 = 1
)

// ErrReplayActivationClosed says a pod ran with replay off since this activation was issued, so
// events may have been stored without a receipt. Only a new activation can cover later events.
var ErrReplayActivationClosed = errors.New("failed-event replay was off after it was switched on; switch it off and on again with dcctl upgrade")

// ActivateReplay records the source heads of an activation. The first call for a number moves
// every cutoff up to its head, in the transaction that inserts the activation. A later call
// (another replica, a restart, the periodic refresh) only adds the heads of streams the
// activation has not seen, so an existing cutoff never moves while the activation is open.
func (api *Api) ActivateReplay(ctx context.Context, activation int64, heads []ReplayCutoff) error {
	if activation <= 0 {
		return errors.New("failed-event replay has no activation number")
	}
	return api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		// A concurrent first call waits here for this transaction to end.
		first := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&ReplayCutoff{
			Route: replayActivationRoute, Generation: activation, LastSequence: replayActivationOpen})
		if first.Error != nil {
			return first.Error
		}
		if first.RowsAffected == 0 {
			open, err := replayActivationIsOpen(tx, activation)
			if err != nil {
				return err
			}
			if !open {
				return ErrReplayActivationClosed
			}
		}
		for _, head := range heads {
			if head.Route == replayActivationRoute {
				return errors.New("a replay cutoff cannot name the activation row")
			}
			onHeld := clause.OnConflict{DoNothing: true}
			if first.RowsAffected == 1 {
				onHeld = clause.OnConflict{Columns: []clause.Column{{Name: "route"}, {Name: "generation"}},
					DoUpdates: clause.AssignmentColumns([]string{"last_sequence"})}
			}
			if err := tx.Clauses(onHeld).Create(&head).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// CloseReplayActivations is the mark a pod leaves when it starts with replay off, before it
// stores anything. A closed activation is never opened again.
func (api *Api) CloseReplayActivations(ctx context.Context) error {
	return api.RDB.DB(ctx).Model(&ReplayCutoff{}).
		Where("route = ? AND last_sequence = ?", replayActivationRoute, replayActivationOpen).
		Update("last_sequence", replayActivationClosed).Error
}

// replayActivationIsOpen holds the row against CloseReplayActivations until db's transaction ends.
func replayActivationIsOpen(db *gorm.DB, activation int64) (bool, error) {
	var row ReplayCutoff
	res := db.Clauses(clause.Locking{Strength: "SHARE"}).
		Where("route = ? AND generation = ?", replayActivationRoute, activation).Limit(1).Find(&row)
	return res.RowsAffected == 1 && row.LastSequence == replayActivationOpen, res.Error
}

// ReplaySourceCovered reports whether every store of this source since the activation claimed a
// receipt. Inside a transaction the answer holds until it ends.
func ReplaySourceCovered(ctx context.Context, db *gorm.DB, activation int64, route string, generation int64, sequence uint64) (bool, error) {
	db = db.WithContext(ctx)
	open, err := replayActivationIsOpen(db, activation)
	if err != nil || !open || route == replayActivationRoute {
		return false, err
	}
	var cutoff ReplayCutoff
	res := db.Where("route = ? AND generation = ?", route, generation).Limit(1).Find(&cutoff)
	return res.RowsAffected == 1 && sequence > cutoff.LastSequence, res.Error
}

type ReplayReceipt struct {
	TenantId    string `gorm:"primaryKey;size:128"`
	Incarnation uint64 `gorm:"primaryKey;autoIncrement:false"`
	Source      string `gorm:"primaryKey;size:128"`
	// Always stamped by the claimer: the column-array insert refuses a column gorm would stamp.
	CreatedAt time.Time `gorm:"autoCreateTime:false"`
}

func (ReplayReceipt) AuditExempt() bool { return true }

// ClaimReplayReceipt participates in the caller's event write transaction. The source key is
// independent of the output of the decoder and survives the broker's deduplication window.
func ClaimReplayReceipt(ctx context.Context, tx *gorm.DB, incarnation uint64, source string, at time.Time) (bool, error) {
	won, err := ClaimReplayReceipts(ctx, tx, []*ReplayReceipt{{Incarnation: incarnation, Source: source, CreatedAt: at}})
	return won == 1, err
}

// ClaimReplayReceipts claims one tenant's sources in one statement and returns how many it
// won. Fewer than were asked for means some were already claimed, without saying which
// (ReplayReceiptsHeld reads that). Under rdb.WithPlainInsert a held source is a unique
// violation instead, on Postgres.
func ClaimReplayReceipts(ctx context.Context, tx *gorm.DB, receipts []*ReplayReceipt) (int64, error) {
	return replayReceiptColumns.Insert(tx.WithContext(ctx), receipts)
}

// ReplayReceiptKey is what a receipt claims within its tenant.
type ReplayReceiptKey struct {
	Incarnation uint64
	Source      string
}

func (r *ReplayReceipt) Key() ReplayReceiptKey {
	return ReplayReceiptKey{Incarnation: r.Incarnation, Source: r.Source}
}

// ReplayReceiptsHeld returns which of receipts are already claimed for the tenant in ctx.
func ReplayReceiptsHeld(ctx context.Context, tx *gorm.DB, receipts []*ReplayReceipt) (map[ReplayReceiptKey]bool, error) {
	held := make(map[ReplayReceiptKey]bool)
	if len(receipts) == 0 {
		return held, nil
	}
	pairs := make([][]any, len(receipts))
	for i, r := range receipts {
		pairs[i] = []any{r.Incarnation, r.Source}
	}
	var found []*ReplayReceipt
	if err := tx.WithContext(ctx).Select("incarnation", "source").
		Where("(incarnation, source) IN ?", pairs).Find(&found).Error; err != nil {
		return nil, err
	}
	for _, r := range found {
		held[r.Key()] = true
	}
	return held, nil
}

// lockReplayWrites holds the tenant's replay lock until tx ends: shared for a live write that is
// about to look at the receipts, exclusive for a replay that is about to look at the store. An
// advisory lock exists before the tenant's first replay does, which a row would not. The erasure
// fence is read first by both, so a deletion waiting for one of them never stands between them.
//
// Not a row lock: PostgreSQL lets new FOR SHARE holders join while a FOR UPDATE waits, so live
// batches that overlap all the time would hold a replay off for ever. An advisory lock queues them
// behind the waiting replay.
func lockReplayWrites(ctx context.Context, tx *gorm.DB, exclusive bool) error {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return core.ErrNoTenant
	}
	if tx.Dialector.Name() != "postgres" {
		return nil
	}
	if err := rdb.ReadFenceIfEnforced(ctx, tx, tenant); err != nil {
		return err
	}
	key := rdb.AdvisoryLockKey("event-management/failed-replay/tenant/" + tenant)
	db := tx.WithContext(ctx)
	if !exclusive {
		return db.Exec("SELECT pg_advisory_xact_lock_shared(?)", key).Error
	}
	// The tenant's later live batches wait behind this one, so its own wait is bounded.
	if err := db.Exec("SET LOCAL lock_timeout = '" + replayLockWait + "'").Error; err != nil {
		return err
	}
	if err := db.Exec("SELECT pg_advisory_xact_lock(?)", key).Error; err != nil {
		return err
	}
	return db.Exec("SET LOCAL lock_timeout TO DEFAULT").Error
}

// replayLockWait bounds how long a replay waits for the tenant's open live batches.
const replayLockWait = "2s"

// ReplayedSources returns which of a live batch's sources a replay has already written, for the
// tenant in ctx. A replay writes under LockReplayWrites, and this holds the same lock shared until
// tx ends, so a live write and a replay of one source are never both undecided.
func ReplayedSources(ctx context.Context, tx *gorm.DB, receipts []*ReplayReceipt) (map[ReplayReceiptKey]bool, error) {
	if err := lockReplayWrites(ctx, tx, false); err != nil {
		return nil, err
	}
	return ReplayReceiptsHeld(ctx, tx, receipts)
}

// LockReplayWrites waits for the tenant's live batches that looked at the receipts, and holds
// back later ones, until tx ends. It gives up after replayLockWait (rdb.IsLockNotAvailable).
func LockReplayWrites(ctx context.Context, tx *gorm.DB) error {
	return lockReplayWrites(ctx, tx, true)
}

// ReplayReceiptRetention keeps source receipts through the latest broker retry
// plus the full archive replay window and an in-flight transaction margin.
const ReplayReceiptRetention = streams.ReplaySourceMaxResidence + MaxFailedEventSummarySpan + time.Hour

const ReplayReceiptPruneBatch = 10_000

func (api *Api) PruneReplayReceipts(ctx context.Context, now time.Time) (int64, error) {
	// One bounded sweep expires receipt keys across tenants without reading event data.
	db := api.RDB.DB(core.WithSystemContext(ctx))
	expired := db.Model(&ReplayReceipt{}).Select("tenant_id", "incarnation", "source").
		Where("created_at < ?", now.Add(-ReplayReceiptRetention)).
		Order("created_at").Limit(ReplayReceiptPruneBatch)
	result := db.Where("(tenant_id, incarnation, source) IN (?)", expired).Delete(&ReplayReceipt{})
	return result.RowsAffected, result.Error
}

func HasReplayReceipt(ctx context.Context, db *gorm.DB, incarnation uint64, source string) (bool, error) {
	var found ReplayReceipt
	res := db.WithContext(ctx).Where("incarnation = ? AND source = ?", incarnation, source).Limit(1).Find(&found)
	return res.RowsAffected == 1, res.Error
}

// ReplayBudget is locked by every admission and item claim for the same tenant. A replayed
// reading is not charged to the tenant again: it was counted when it arrived. The row's
// reading_* columns are no longer read or written. Dry runs have their own allowance so that previews, however many replicas
// serve them, never spend the submission allowance or each other's.
type ReplayBudget struct {
	TenantId  string       `gorm:"primaryKey;size:128"`
	Admission ReplayBucket `gorm:"embedded;embeddedPrefix:admission_"`
	Attempt   ReplayBucket `gorm:"embedded;embeddedPrefix:attempt_"`
	DryRun    ReplayBucket `gorm:"embedded;embeddedPrefix:dry_run_"`
}

func (ReplayBudget) AuditExempt() bool { return true }

type ReplayBucket struct {
	At     time.Time
	Tokens float64
}

func (b *ReplayBucket) Debit(now time.Time, rate, burst, cost float64) bool {
	if rate <= 0 || burst <= 0 || cost > burst {
		return false
	}
	if b.At.IsZero() {
		b.At, b.Tokens = now, burst
	}
	if now.After(b.At) {
		b.Tokens += now.Sub(b.At).Seconds() * rate
		b.At = now
	}
	b.Tokens = math.Min(b.Tokens, burst)
	if b.Tokens < cost {
		return false
	}
	b.Tokens -= cost
	return true
}

func (api *Api) SelectReplayFailures(ctx context.Context, criteria FailedEventSearchCriteria, source *string, ids []string, limit int) ([]FailedEventRecord, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return nil, core.ErrNoTenant
	}
	// Keep the tenant predicate local as well as applying the ORM's default scope.
	return selectReplayFailures(api.RDB.DB(ctx), tenant, criteria, source, ids, limit)
}

func selectReplayFailures(db *gorm.DB, tenant string, criteria FailedEventSearchCriteria, source *string, ids []string, limit int) ([]FailedEventRecord, error) {
	db = failedEventFilters(criteria)(db).Where("failed_event_records.tenant_id = ?", tenant).
		Where("device_token <> ?", OverflowDeviceToken)
	if source != nil {
		db = db.Where("source_area = ?", *source)
	}
	if len(ids) != 0 {
		db = db.Where("row_id IN ?", ids)
	}
	var rows []FailedEventRecord
	err := db.Order((FailedEventRecord{}).DefaultOrder()).Limit(limit).Find(&rows).Error
	return rows, err
}

func (api *Api) ReplayStatus(ctx context.Context, id string) (*ReplayJob, []ReplayItem, error) {
	var job ReplayJob
	db := api.RDB.DB(ctx)
	res := db.Where("id = ?", id).Limit(1).Find(&job)
	if res.Error != nil || res.RowsAffected == 0 {
		return nil, nil, res.Error
	}
	items := make([]ReplayItem, 0)
	err := db.Where("job_id = ?", job.ID).Order("position").Find(&items).Error
	return &job, items, err
}

// ReplayStatusCount is how many of one job's items are in one status.
type ReplayStatusCount struct {
	JobID  string
	Status string
	Items  int32
}

// RecentReplays returns the tenant's newest jobs, newest first, with their items counted by status.
func (api *Api) RecentReplays(ctx context.Context, limit int) ([]ReplayJob, []ReplayStatusCount, error) {
	db := api.RDB.DB(ctx)
	var jobs []ReplayJob
	if err := db.Select("id", "actor", "created_at").Order("created_at DESC, id").Limit(limit).
		Find(&jobs).Error; err != nil || len(jobs) == 0 {
		return nil, nil, err
	}
	ids := make([]string, len(jobs))
	for i, job := range jobs {
		ids[i] = job.ID
	}
	var counts []ReplayStatusCount
	err := db.Model(&ReplayItem{}).Select("job_id, status, count(*) AS items").
		Where("job_id IN ?", ids).Group("job_id, status").Scan(&counts).Error
	return jobs, counts, err
}

// ReplayStatusByRequest checks the existing idempotency key before new work.
func (api *Api) ReplayStatusByRequest(ctx context.Context, requestID, selectors string) (*ReplayJob, []ReplayItem, error) {
	var prior ReplayJob
	res := api.RDB.DB(ctx).Where("request_id = ?", requestID).Limit(1).Find(&prior)
	if res.Error != nil || res.RowsAffected == 0 {
		return nil, nil, res.Error
	}
	if prior.Selectors != selectors {
		return nil, nil, ErrReplayRequestConflict
	}
	return api.ReplayStatus(ctx, prior.ID)
}

// SubmitReplay serializes new admissions with each other. Request retries always return the
// first selection, including when the index has moved or when the queue is now full.
func (api *Api) SubmitReplay(ctx context.Context, job ReplayJob, items []ReplayItem) (string, error) {
	err := api.PersistInTx(ctx, func(tx *gorm.DB) error {
		if _, _, err := lockReplayBudget(ctx, tx); err != nil {
			return err
		}
		var prior ReplayJob
		exists := tx.Where("request_id = ?", job.RequestID).Limit(1).Find(&prior)
		if exists.Error != nil {
			return exists.Error
		}
		if exists.RowsAffected != 0 {
			if prior.Selectors != job.Selectors {
				return ErrReplayRequestConflict
			}
			job.ID = prior.ID
			return nil
		}
		var newPending int64
		for _, item := range items {
			if item.Status == ReplayPending {
				newPending++
			}
		}
		if newPending != 0 {
			var pending int64
			if err := tx.Model(&ReplayItem{}).Where("status = ?", ReplayPending).Count(&pending).Error; err != nil {
				return err
			}
			if pending+newPending > MaxReplayItems {
				return ErrReplayQueueFull
			}
		}
		job.ID = rand.Text()
		if err := tx.Create(&job).Error; err != nil {
			return err
		}
		for i := range items {
			items[i].JobID, items[i].Position = job.ID, i
		}
		if len(items) == 0 {
			return nil
		}
		return tx.Create(&items).Error
	})
	return job.ID, err
}

func lockReplayBudget(ctx context.Context, tx *gorm.DB) (ReplayBudget, time.Time, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return ReplayBudget{}, time.Time{}, core.ErrNoTenant
	}
	var budget ReplayBudget
	db := tx.WithContext(ctx)
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&ReplayBudget{}).Error; err != nil {
		return budget, time.Time{}, err
	}
	if err := db.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id = ?", tenant).Take(&budget).Error; err != nil {
		return budget, time.Time{}, err
	}
	// Use the store's clock after obtaining its row lock, regardless of replica clock skew.
	now := time.Now().UTC()
	if db.Dialector.Name() == "postgres" {
		var clock struct{ Now time.Time }
		if err := db.Raw("SELECT clock_timestamp() AS now").Scan(&clock).Error; err != nil {
			return budget, time.Time{}, err
		}
		now = clock.Now
	}
	return budget, now, nil
}

func (api *Api) PendingReplayTenants(ctx context.Context, after string) ([]string, error) {
	// The dispatcher reads only tenant IDs. Every claim opens a tenant-scoped transaction.
	var tenants []string
	err := api.RDB.DB(core.WithSystemContext(ctx)).Model(&ReplayItem{}).
		Where("status = ? AND tenant_id > ? AND claim_until <= CURRENT_TIMESTAMP", ReplayPending, after).
		Distinct().Order("tenant_id").Limit(MaxReplayItems).Pluck("tenant_id", &tenants).Error
	return tenants, err
}

func (api *Api) ClaimReplayItem(ctx context.Context) (*ReplayItem, string, error) {
	var claimed *ReplayItem
	var actor string
	err := api.PersistInTx(ctx, func(tx *gorm.DB) error {
		budget, now, err := lockReplayBudget(ctx, tx)
		if err != nil || !budget.Attempt.Debit(now, 10, 10, 1) {
			return err
		}
		var item ReplayItem
		res := tx.Where("status = ? AND claim_until <= ?", ReplayPending, now).
			Order("claim_until, job_id, position").Limit(1).Find(&item)
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error
		}
		var job ReplayJob
		if err := tx.Where("id = ?", item.JobID).Take(&job).Error; err != nil {
			return err
		}
		item.Generation++
		item.ClaimUntil = now.Add(30 * time.Second)
		claimCtx := ReplayWorkerContext(ctx, item.JobID)
		// Settlement can win after the read above. Recheck the pending generation in
		// the update so an expired claim cannot take an item that has just settled.
		updated := tx.WithContext(claimCtx).Model(&ReplayItem{}).
			Where("job_id = ? AND position = ? AND generation = ? AND status = ?", item.JobID, item.Position, item.Generation-1, ReplayPending).
			Updates(map[string]any{"generation": item.Generation, "claim_until": item.ClaimUntil})
		if updated.Error != nil || updated.RowsAffected == 0 {
			return updated.Error
		}
		if err := tx.Model(&ReplayBudget{}).Where("tenant_id = ?", budget.TenantId).Updates(map[string]any{
			"attempt_at": budget.Attempt.At, "attempt_tokens": budget.Attempt.Tokens,
		}).Error; err != nil {
			return err
		}
		claimed, actor = &item, job.Actor
		return nil
	})
	return claimed, actor, err
}

// DebitReplayAdmission bounds archive queries and journal admissions across replicas.
func (api *Api) DebitReplayAdmission(ctx context.Context) error {
	return api.PersistInTx(ctx, func(tx *gorm.DB) error {
		budget, now, err := lockReplayBudget(ctx, tx)
		if err != nil {
			return err
		}
		if !budget.Admission.Debit(now, 1, 10, 1) {
			return ErrReplayAdmissionLimited
		}
		return tx.Model(&ReplayBudget{}).Where("tenant_id = ?", budget.TenantId).Updates(map[string]any{
			"admission_at": budget.Admission.At, "admission_tokens": budget.Admission.Tokens,
		}).Error
	})
}

// DebitReplayDryRun bounds dry runs across replicas with an allowance of their own.
func (api *Api) DebitReplayDryRun(ctx context.Context) error {
	return api.PersistInTx(ctx, func(tx *gorm.DB) error {
		budget, now, err := lockReplayBudget(ctx, tx)
		if err != nil {
			return err
		}
		if !budget.DryRun.Debit(now, 1, 10, 1) {
			return ErrReplayAdmissionLimited
		}
		return tx.Model(&ReplayBudget{}).Where("tenant_id = ?", budget.TenantId).Updates(map[string]any{
			"dry_run_at": budget.DryRun.At, "dry_run_tokens": budget.DryRun.Tokens,
		}).Error
	})
}

// ReplayWorkerContext attributes worker state transitions to the durable job.
func ReplayWorkerContext(ctx context.Context, jobID string) context.Context {
	return rdb.WithAuditActor(ctx, "failed-event-replay:"+jobID)
}

// SettleReplayItem compares the claim generation so a slow worker cannot settle another
// worker's attempt. The caller rolls back all event writes when the compare-and-set loses.
func SettleReplayItem(ctx context.Context, tx *gorm.DB, item ReplayItem) (bool, error) {
	res := tx.WithContext(ctx).Model(&ReplayItem{}).
		Where("job_id = ? AND position = ? AND generation = ? AND status = ?", item.JobID, item.Position, item.Generation, ReplayPending).
		Updates(map[string]any{
			"status": item.Status, "new_reason": item.NewReason, "detail_code": item.DetailCode,
			"device_incarnation": item.DeviceIncarnation, "event_id": item.EventID,
			"event_occurred_time": item.EventOccurredTime,
		})
	return res.RowsAffected == 1, res.Error
}

func (api *Api) HasRecoveredFailure(ctx context.Context, id string) (bool, error) {
	var item ReplayItem
	res := api.RDB.DB(ctx).Where("failure_id = ? AND status IN ?", id, []string{ReplayReplayed, ReplayDuplicate}).
		Limit(1).Find(&item)
	return res.RowsAffected == 1, res.Error
}

// ReplayEventExists reports whether the message parent was made from is stored. A changed profile
// can give the same message another event ID, so it is also recognised by the time the platform
// received it: every delivery of a message carries the same one. The pieces of one long device
// report carry the same one too, so readings are only stored when one of them is.
func (api *Api) ReplayEventExists(ctx context.Context, tx *gorm.DB, parent *Event, readings []*MeasurementEvent, altID *string) (bool, error) {
	var found []Event
	res := tx.WithContext(ctx).Select("event_id").
		Where("(occurred_time = ? AND (event_id = ? OR (device_token = ? AND processed_time = ? AND event_type = ?)))",
			parent.OccurredTime, parent.EventId, parent.DeviceToken, parent.ProcessedTime, parent.EventType).
		Find(&found)
	if res.Error != nil {
		return false, res.Error
	}
	if len(found) > 0 {
		stored, err := replayReadingsStored(ctx, tx, parent, readings, found)
		if stored || err != nil {
			return stored, err
		}
	}
	if altID == nil {
		return false, nil
	}
	return api.EventExistsByAltId(ctx, tx, parent.DeviceToken, *altID, parent.OccurredTime)
}

// replayReadingsStored reports whether the found events hold parent or one of its readings.
func replayReadingsStored(ctx context.Context, tx *gorm.DB, parent *Event, readings []*MeasurementEvent, found []Event) (bool, error) {
	ids := make([][]byte, len(found))
	for i := range found {
		if ids[i] = found[i].EventId; bytes.Equal(ids[i], parent.EventId) {
			return true, nil
		}
	}
	if len(readings) == 0 {
		return parent.EventType != eventtype.Measurement, nil
	}
	type reading struct {
		name string
		at   int64
	}
	own := make(map[reading]bool, len(readings))
	from, to := readings[0].OccurredTime, readings[0].OccurredTime
	for _, r := range readings {
		own[reading{r.Name, r.OccurredTime.UnixMicro()}] = true
		if r.OccurredTime.Before(from) {
			from = r.OccurredTime
		}
		if r.OccurredTime.After(to) {
			to = r.OccurredTime
		}
	}
	var stored []MeasurementEvent
	// The found events are the pieces of one message, so the list is short.
	if err := tx.WithContext(ctx).Select("name", "occurred_time").
		Where("device_token = ? AND event_id IN ? AND occurred_time BETWEEN ? AND ?", parent.DeviceToken, ids, from, to).
		Find(&stored).Error; err != nil {
		return false, err
	}
	for _, r := range stored {
		if own[reading{r.Name, r.OccurredTime.UnixMicro()}] {
			return true, nil
		}
	}
	return false, nil
}
