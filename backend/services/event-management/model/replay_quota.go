// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/rand"
	"errors"
	"math"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The replay quota is one durable token bucket per tenant shared by fresh live readings and
// dead-letter replay. Its row holds the free tokens F and the outstanding live reservations E.
// Every change happens under that row's lock:
//
//   - Refill adds R per second of store-clock time to F, capped at B − E. Only refill creates
//     tokens.
//   - Issuing a live reservation moves tokens from F to E. The holder spends them locally
//     (LocalCredits) with no further call to the store.
//   - Closing a reservation reduces E and burns whatever the holder did not spend. Nothing is
//     ever returned to F. A reservation closes only when its holder says it has irreversibly
//     stopped spending it, or when the holder's publishing identity has been fenced. An
//     expired timer, a crashed holder or an ambiguous acknowledgement alone never closes one.
//   - Replay debits F in the same transaction as its event write and its claim settlement.
//
// Within a generation, F plus everything a holder can still spend is at most B. With a stable
// clock this bounds admissions by B + R × elapsed. A forward clock jump can add at most
// R × replayQuotaMaxRefillStep, once per observed jump.

const (
	ReplayQuotaOpen   = "OPEN"
	ReplayQuotaClosed = "CLOSED"

	// ReplayQuotaReleased closes a reservation its holder stopped spending.
	ReplayQuotaReleased = "RELEASED"
	// ReplayQuotaFenced closes a reservation whose holder's publishing identity was fenced.
	ReplayQuotaFenced = "FENCED"

	// ReplayLiveReserveFraction of the burst is held back from replay for live demand.
	ReplayLiveReserveFraction = 0.1

	// ReplayQuotaReservationRetention keeps closed reservations long enough for a retried
	// issue with the same request ID to see the original answer.
	ReplayQuotaReservationRetention = 24 * time.Hour
	ReplayQuotaPruneBatch           = 10_000

	// Discard longer gaps, including idle time, so promotion to a primary whose clock
	// is ahead cannot refill a second burst from the clock jump.
	replayQuotaMaxRefillStep = 250 * time.Millisecond
)

var (
	ErrReplayQuotaExhausted       = errors.New("tenant has no free reading quota")
	ErrReplayQuotaNoCeiling       = errors.New("tenant has no resolved reading ceiling")
	ErrReplayQuotaOversize        = errors.New("replay event exceeds the reading burst")
	ErrReplayQuotaRequestConflict = errors.New("reservation request ID was already used by another holder or scope")
	ErrReplayQuotaNotOwner        = errors.New("reservation belongs to another holder")
	ErrReplayQuotaNotFound        = errors.New("reservation does not exist")
	ErrReplayQuotaHolderFenced    = errors.New("holder has been fenced and may not reserve quota")
	ErrReplayQuotaNotFenced       = errors.New("reservation holder has not been fenced")
	ErrReplayQuotaDraining        = errors.New("tenant's lower reading ceiling is waiting for outstanding reservations")
)

// ReplayQuotaCeiling is the governed rate R and burst B for one tenant.
type ReplayQuotaCeiling struct {
	// Version comes from the ceiling authority and increases with its policy changes.
	// A replica's fetch time or cache age cannot serve as a version.
	Version       int64
	RatePerSecond float64
	Burst         int
}

func (c ReplayQuotaCeiling) valid() bool {
	return c.Version > 0 && c.RatePerSecond >= 0 && c.Burst >= 0 && !math.IsInf(c.RatePerSecond, 0)
}

// ReplayQuotaAccount is the tenant's bucket. While a lower ceiling is pending the account keeps
// counting against the lower of the two ceilings, and the pending one becomes active only when
// every reservation issued before it has closed.
type ReplayQuotaAccount struct {
	TenantId       string    `gorm:"primaryKey;size:128"`
	Generation     int64     `gorm:"not null"`
	CeilingVersion int64     `gorm:"not null;default:0"`
	RatePerSecond  float64   `gorm:"not null"`
	Burst          float64   `gorm:"not null"`
	Free           float64   `gorm:"not null"`
	Reserved       int64     `gorm:"not null"`
	RefillAt       time.Time `gorm:"not null"`
	PendingRate    *float64
	PendingBurst   *float64
}

func (ReplayQuotaAccount) AuditExempt() bool { return true }

// ReplayQuotaReservation binds tokens to one process incarnation, tenant, source scope and
// quota generation.
type ReplayQuotaReservation struct {
	TenantId    string `gorm:"primaryKey;size:128"`
	ID          string `gorm:"primaryKey;size:32"`
	RequestID   string `gorm:"not null;size:128"`
	Holder      string `gorm:"not null;size:200"`
	Scope       string `gorm:"not null;size:64"`
	Generation  int64  `gorm:"not null"`
	Tokens      int64  `gorm:"not null"`
	State       string `gorm:"not null"`
	Spent       *int64
	CloseReason *string
	CreatedAt   time.Time `gorm:"not null"`
	ClosedAt    *time.Time
}

func (ReplayQuotaReservation) AuditExempt() bool { return true }

// ReplayQuotaHolderFence records that a process incarnation's publishing identity can no
// longer publish and its in-flight sends have drained. It is instance-wide: a process holds
// reservations for many tenants.
type ReplayQuotaHolderFence struct {
	Holder   string    `gorm:"primaryKey;size:200"`
	FencedAt time.Time `gorm:"not null"`

	// See ReplayCutoff: the NULL marker keeps the row out of every tenant's scope.
	TenantID *string `gorm:"->;check:replay_quota_holder_fences_instance_scope,tenant_id IS NULL"`
}

func (ReplayQuotaHolderFence) AuditExempt() bool { return true }

// replayQuotaClock reads the store's clock. A refill never moves the account's clock backwards,
// so a failover to a primary whose clock is behind cannot refill the same interval twice.
var replayQuotaClock = func(db *gorm.DB) (time.Time, error) {
	if db.Dialector.Name() != "postgres" {
		return time.Now().UTC(), nil
	}
	var clock struct{ Now time.Time }
	err := db.Raw("SELECT clock_timestamp() AS now").Scan(&clock).Error
	return clock.Now, err
}

func (a *ReplayQuotaAccount) effective() (rate, burst float64) {
	rate, burst = a.RatePerSecond, a.Burst
	if a.PendingRate != nil {
		rate = math.Min(rate, *a.PendingRate)
	}
	if a.PendingBurst != nil {
		burst = math.Min(burst, *a.PendingBurst)
	}
	return rate, burst
}

// Draining reports whether a lower ceiling is waiting for older reservations to close.
func (a ReplayQuotaAccount) Draining() bool { return a.PendingRate != nil }

func (a *ReplayQuotaAccount) refill(now time.Time) {
	if !now.After(a.RefillAt) {
		return
	}
	rate, burst := a.effective()
	if room := burst - float64(a.Reserved); a.Free < room {
		elapsed := min(now.Sub(a.RefillAt), replayQuotaMaxRefillStep)
		a.Free = math.Min(room, a.Free+elapsed.Seconds()*rate)
	}
	// Advance to the observation, so another transaction cannot credit the skipped gap.
	a.RefillAt = now
}

// apply moves the account to the governed ceiling. A ceiling that is no lower in either term
// applies at once, since every outstanding token still fits. A lower one opens a new
// generation, burns free tokens down to the lower burst and becomes active only after every
// older reservation has closed.
func (a *ReplayQuotaAccount) apply(c ReplayQuotaCeiling) {
	if c.Version <= a.CeilingVersion {
		return
	}
	a.CeilingVersion = c.Version
	rate, burst := c.RatePerSecond, float64(c.Burst)
	if rate >= a.RatePerSecond && burst >= a.Burst {
		a.RatePerSecond, a.Burst, a.PendingRate, a.PendingBurst = rate, burst, nil, nil
		return
	}
	previousRate, previousBurst := a.effective()
	if rate < previousRate || burst < previousBurst {
		a.Generation++
	}
	a.PendingRate, a.PendingBurst = &rate, &burst
	_, cap := a.effective()
	a.Free = math.Max(0, math.Min(a.Free, cap-float64(a.Reserved)))
}

func (a *ReplayQuotaAccount) activate(db *gorm.DB) error {
	if !a.Draining() {
		return nil
	}
	if a.Reserved != 0 {
		var older ReplayQuotaReservation
		found := db.Select("id").Where("tenant_id = ? AND state = ? AND generation < ?", a.TenantId, ReplayQuotaOpen, a.Generation).
			Limit(1).Find(&older)
		if found.Error != nil || found.RowsAffected != 0 {
			return found.Error
		}
	}
	a.RatePerSecond, a.Burst = *a.PendingRate, *a.PendingBurst
	a.PendingRate, a.PendingBurst = nil, nil
	a.Free = math.Min(a.Free, a.Burst)
	return nil
}

// lockReplayQuota locks the tenant's account and brings it up to date: it refills at the
// ceiling in force, then applies the governed ceiling. The caller saves it.
func lockReplayQuota(ctx context.Context, tx *gorm.DB, ceiling ReplayQuotaCeiling) (*ReplayQuotaAccount, time.Time, error) {
	if !ceiling.valid() {
		return nil, time.Time{}, ErrReplayQuotaNoCeiling
	}
	return updateReplayQuotaLocked(ctx, tx, ceiling, true)
}

// Close can lock and update an existing account even without a current ceiling.
func updateReplayQuotaLocked(ctx context.Context, tx *gorm.DB, ceiling ReplayQuotaCeiling, create bool) (*ReplayQuotaAccount, time.Time, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return nil, time.Time{}, core.ErrNoTenant
	}
	db := tx.WithContext(ctx)
	if create {
		if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&ReplayQuotaAccount{}).Error; err != nil {
			return nil, time.Time{}, err
		}
	}
	var account ReplayQuotaAccount
	if err := db.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id = ?", tenant).Take(&account).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, time.Time{}, ErrReplayQuotaNotFound
		}
		return nil, time.Time{}, err
	}
	// Read the clock after the lock so the order of refills follows the order of the lock.
	now, err := replayQuotaClock(db)
	if err != nil {
		return nil, time.Time{}, err
	}
	if account.Generation == 0 {
		account.Generation, account.RatePerSecond, account.Burst = 1, ceiling.RatePerSecond, float64(ceiling.Burst)
		account.Free, account.RefillAt = account.Burst, now
	}
	account.refill(now)
	if ceiling.valid() {
		account.apply(ceiling)
	}
	if err := account.activate(db); err != nil {
		return nil, time.Time{}, err
	}
	return &account, now, nil
}

func saveReplayQuota(ctx context.Context, tx *gorm.DB, a *ReplayQuotaAccount) error {
	return tx.WithContext(ctx).Model(&ReplayQuotaAccount{}).Where("tenant_id = ?", a.TenantId).Updates(map[string]any{
		"generation": a.Generation, "ceiling_version": a.CeilingVersion, "rate_per_second": a.RatePerSecond, "burst": a.Burst,
		"free": a.Free, "reserved": a.Reserved, "refill_at": a.RefillAt,
		"pending_rate": a.PendingRate, "pending_burst": a.PendingBurst,
	}).Error
}

// ReplayQuotaIssue asks for a live reservation. RequestID makes the request idempotent: a
// retry after an ambiguous reply gets the same reservation, and only from the same holder.
type ReplayQuotaIssue struct {
	RequestID string
	Holder    string
	Scope     string
	Tokens    int64
}

// IssueReplayQuota grants at most the requested tokens from F. It grants fewer when F holds
// fewer, and refuses with ErrReplayQuotaExhausted when F holds less than one.
func (api *Api) IssueReplayQuota(ctx context.Context, ceiling ReplayQuotaCeiling, req ReplayQuotaIssue) (ReplayQuotaReservation, error) {
	var granted ReplayQuotaReservation
	exhausted := false
	if req.RequestID == "" || req.Holder == "" || req.Scope == "" || req.Tokens < 1 {
		return granted, errors.New("a reservation needs a request ID, a holder, a scope and a positive size")
	}
	err := api.PersistInTx(ctx, func(tx *gorm.DB) error {
		db := tx.WithContext(ctx)
		if err := lockReplayQuotaHolder(db, req.Holder); err != nil {
			return err
		}
		var fence ReplayQuotaHolderFence
		fenced := db.Where("holder = ?", req.Holder).Limit(1).Find(&fence)
		if fenced.Error != nil {
			return fenced.Error
		}
		if fenced.RowsAffected != 0 {
			return ErrReplayQuotaHolderFenced
		}
		account, now, err := lockReplayQuota(ctx, tx, ceiling)
		if err != nil {
			return err
		}
		var prior ReplayQuotaReservation
		found := db.Where("tenant_id = ? AND request_id = ?", account.TenantId, req.RequestID).Limit(1).Find(&prior)
		if found.Error != nil {
			return found.Error
		}
		if found.RowsAffected != 0 {
			if prior.Holder != req.Holder || prior.Scope != req.Scope {
				return ErrReplayQuotaRequestConflict
			}
			granted = prior
			return saveReplayQuota(ctx, tx, account)
		}
		tokens := min(req.Tokens, int64(math.Floor(account.Free)))
		if rate, _ := account.effective(); rate == 0 {
			tokens = 0
		}
		if tokens < 1 {
			// Commit the refill and any ceiling change: refusals must not hold a raised
			// ceiling back.
			exhausted = true
			return saveReplayQuota(ctx, tx, account)
		}
		granted = ReplayQuotaReservation{
			ID: rand.Text(), RequestID: req.RequestID, Holder: req.Holder, Scope: req.Scope,
			Generation: account.Generation, Tokens: tokens, State: ReplayQuotaOpen, CreatedAt: now,
		}
		if err := db.Create(&granted).Error; err != nil {
			return err
		}
		account.Free -= float64(tokens)
		account.Reserved += tokens
		return saveReplayQuota(ctx, tx, account)
	})
	if err != nil {
		return ReplayQuotaReservation{}, err
	}
	if exhausted {
		return ReplayQuotaReservation{}, ErrReplayQuotaExhausted
	}
	return granted, nil
}

// CloseReplayQuota closes the holder's own reservation. The holder calls it only after it has
// irreversibly stopped spending (LocalCredits.Stop). The unspent balance is burned. A retried
// close after an ambiguous reply is answered without a second change.
func (api *Api) CloseReplayQuota(ctx context.Context, ceiling ReplayQuotaCeiling, holder, id string, spent int64) error {
	return api.closeReplayQuota(ctx, ceiling, id, func(tx *gorm.DB, r ReplayQuotaReservation) (string, *int64, error) {
		if r.Holder != holder {
			return "", nil, ErrReplayQuotaNotOwner
		}
		return ReplayQuotaReleased, &spent, nil
	})
}

// CloseFencedReplayQuota closes a reservation whose holder is fenced. It refuses every other
// reservation, however old: age is not evidence that the holder stopped spending.
func (api *Api) CloseFencedReplayQuota(ctx context.Context, ceiling ReplayQuotaCeiling, id string) error {
	return api.closeReplayQuota(ctx, ceiling, id, func(tx *gorm.DB, r ReplayQuotaReservation) (string, *int64, error) {
		var fence ReplayQuotaHolderFence
		res := tx.Where("holder = ?", r.Holder).Limit(1).Find(&fence)
		if res.Error != nil {
			return "", nil, res.Error
		}
		if res.RowsAffected == 0 {
			return "", nil, ErrReplayQuotaNotFenced
		}
		return ReplayQuotaFenced, nil, nil
	})
}

type replayQuotaCloser func(*gorm.DB, ReplayQuotaReservation) (string, *int64, error)

func (api *Api) closeReplayQuota(ctx context.Context, ceiling ReplayQuotaCeiling, id string, check replayQuotaCloser) error {
	return api.PersistInTx(ctx, func(tx *gorm.DB) error {
		account, now, err := updateReplayQuotaLocked(ctx, tx, ceiling, false)
		if err != nil {
			return err
		}
		db := tx.WithContext(ctx)
		var r ReplayQuotaReservation
		res := db.Where("tenant_id = ? AND id = ?", account.TenantId, id).Limit(1).Find(&r)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrReplayQuotaNotFound
		}
		reason, spent, err := check(db, r)
		if err != nil {
			return err
		}
		if r.State == ReplayQuotaClosed {
			return saveReplayQuota(ctx, tx, account)
		}
		return closeReservationLocked(ctx, tx, account, r, reason, spent, now)
	})
}

// closeReservationLocked is the only place E shrinks.
func closeReservationLocked(ctx context.Context, tx *gorm.DB, account *ReplayQuotaAccount, r ReplayQuotaReservation, reason string, spent *int64, now time.Time) error {
	if err := tx.WithContext(ctx).Model(&ReplayQuotaReservation{}).
		Where("tenant_id = ? AND id = ? AND state = ?", r.TenantId, r.ID, ReplayQuotaOpen).
		Updates(map[string]any{"state": ReplayQuotaClosed, "close_reason": reason, "spent": spent, "closed_at": now}).Error; err != nil {
		return err
	}
	account.Reserved -= r.Tokens
	if err := account.activate(tx.WithContext(ctx)); err != nil {
		return err
	}
	return saveReplayQuota(ctx, tx, account)
}

// Both issue and fence hold this lock through commit. Holding it by process
// incarnation covers all its tenants and also serializes the first fence insert.
func lockReplayQuotaHolder(tx *gorm.DB, holder string) error {
	if tx.Dialector.Name() != "postgres" {
		return nil
	}
	return tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "replay-quota-holder:"+holder).Error
}

// FenceReplayQuotaHolder records that the holder's publishing identity can no longer publish
// and that its in-flight sends have drained. The caller owns that proof; the record only
// makes the holder's reservations closable and refuses it new ones.
func (api *Api) FenceReplayQuotaHolder(ctx context.Context, holder string) error {
	return api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockReplayQuotaHolder(tx, holder); err != nil {
			return err
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).
			Create(&ReplayQuotaHolderFence{Holder: holder, FencedAt: time.Now().UTC()}).Error
	})
}

// OpenReplayQuotaReservations lists a holder's open reservations for the current tenant.
func (api *Api) OpenReplayQuotaReservations(ctx context.Context, holder string) ([]ReplayQuotaReservation, error) {
	var open []ReplayQuotaReservation
	err := api.RDB.DB(ctx).Where("holder = ? AND state = ?", holder, ReplayQuotaOpen).Order("created_at, id").Find(&open).Error
	return open, err
}

// ReplayQuota reads the tenant's account without changing it.
func (api *Api) ReplayQuota(ctx context.Context) (*ReplayQuotaAccount, error) {
	var account ReplayQuotaAccount
	res := api.RDB.DB(ctx).Limit(1).Find(&account)
	if res.Error != nil || res.RowsAffected == 0 {
		return nil, res.Error
	}
	return &account, nil
}

// DebitLiveQuota spends n free tokens for live readings admitted one event at a time. It is the
// interim live path until ingest processes hold reservations; it shares F with replay.
func DebitLiveQuota(ctx context.Context, tx *gorm.DB, ceiling ReplayQuotaCeiling, n int) (bool, error) {
	return debitReplayQuota(ctx, tx, ceiling, n, false)
}

// DebitReplayQuota spends n free tokens for one replayed event. The caller runs it in the
// transaction that writes the event and settles the claim, so a lost settlement rolls the
// debit back. Replay keeps a live reserve untouched and waits while a lower ceiling drains.
func DebitReplayQuota(ctx context.Context, tx *gorm.DB, ceiling ReplayQuotaCeiling, n int) (bool, error) {
	return debitReplayQuota(ctx, tx, ceiling, n, true)
}

// ReplayLiveReserve is the part of the burst replay leaves for live demand.
func ReplayLiveReserve(burst int) int {
	return int(math.Floor(float64(burst) * ReplayLiveReserveFraction))
}

func debitReplayQuota(ctx context.Context, tx *gorm.DB, ceiling ReplayQuotaCeiling, n int, replay bool) (bool, error) {
	if n < 0 {
		return false, errors.New("a debit cannot be negative")
	}
	account, _, err := lockReplayQuota(ctx, tx, ceiling)
	if errors.Is(err, ErrReplayQuotaNoCeiling) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	rate, burst := account.effective()
	if rate == 0 || burst == 0 || (replay && account.Draining()) {
		return false, saveReplayQuota(ctx, tx, account)
	}
	floor := 0.0
	if replay {
		floor = float64(ReplayLiveReserve(int(burst)))
		if float64(n) > burst-floor {
			if err := saveReplayQuota(ctx, tx, account); err != nil {
				return false, err
			}
			return false, ErrReplayQuotaOversize
		}
	}
	if account.Free-float64(n) < floor {
		return false, saveReplayQuota(ctx, tx, account)
	}
	account.Free -= float64(n)
	return true, saveReplayQuota(ctx, tx, account)
}

// PruneReplayQuotaReservations removes closed reservations past their idempotency window.
func (api *Api) PruneReplayQuotaReservations(ctx context.Context, now time.Time) (int64, error) {
	// The bounded prune covers all tenants and only deletes closed reservations whose
	// idempotency window has expired.
	db := api.RDB.DB(core.WithSystemContext(ctx))
	expired := db.Model(&ReplayQuotaReservation{}).Select("tenant_id", "id").
		Where("state = ? AND closed_at < ?", ReplayQuotaClosed, now.Add(-ReplayQuotaReservationRetention)).
		Order("closed_at").Limit(ReplayQuotaPruneBatch)
	result := db.Where("(tenant_id, id) IN (?)", expired).Delete(&ReplayQuotaReservation{})
	return result.RowsAffected, result.Error
}
