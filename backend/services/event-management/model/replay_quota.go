// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/rand"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/readingquota"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The replay quota is one durable token bucket per tenant shared by fresh live readings and
// dead-letter replay. Its row holds the free tokens F and the outstanding live reservations E.
// Every change happens under that row's lock:
//
//   - Refill adds R per second of store-clock time to F, capped at B − E. Only refill creates
//     tokens.
//   - Issuing a live reservation checks the database epoch and moves tokens from F to E.
//     The holder spends them locally until its lease expires.
//   - Closing a reservation reduces E and burns whatever the holder did not spend. Nothing is
//     ever returned to F. A reservation closes only when its holder says it has irreversibly
//     stopped spending it, or when the holder's publishing identity has been fenced. An
//     expired timer, a crashed holder or an ambiguous acknowledgement alone never closes one.
//   - Replay debits F in the same transaction as its event write and its claim settlement.
//
// Within an epoch, F plus everything a holder can still spend is at most B. A database epoch
// change fences prior reservations in the ledger and starts with F = E = 0. Local leases
// may still be in use, including leases whose debits were lost in promotion. Refill starts
// after those leases are guaranteed to expire, preserving B + R × elapsed across the change.

const (
	ReplayQuotaOpen   = "OPEN"
	ReplayQuotaClosed = "CLOSED"

	// ReplayQuotaReleased closes a reservation its holder stopped spending.
	ReplayQuotaReleased = "RELEASED"
	// ReplayQuotaFenced closes a reservation whose holder's publishing identity was fenced.
	ReplayQuotaFenced = "FENCED"
	// ReplayQuotaEpochEnded closes a reservation from a previous database epoch.
	ReplayQuotaEpochEnded = "EPOCH_ENDED"

	// ReplayLiveReserveFraction of the burst is held back from replay for live demand.
	ReplayLiveReserveFraction = 0.1

	// replayQuotaLeaseTTL bounds local spending and sets the minimum hold after promotion.
	replayQuotaLeaseTTL = readingquota.LeaseTTL

	// ReplayQuotaReservationRetention is the minimum age for pruning after close.
	// The request binding also remains until its holder is fenced.
	ReplayQuotaReservationRetention = 24 * time.Hour
	ReplayQuotaPruneBatch           = 10_000
)

var (
	ErrReplayQuotaExhausted       = errors.New("tenant has no free reading quota")
	ErrReplayQuotaNoCeiling       = errors.New("tenant has no resolved reading ceiling")
	ErrReplayQuotaOversize        = errors.New("replay event exceeds the reading burst")
	ErrReplayQuotaRequestConflict = errors.New("reservation request ID was already used by another holder or scope")
	ErrReplayQuotaNotOwner        = errors.New("reservation belongs to another holder")
	ErrReplayQuotaNotFound        = errors.New("reservation does not exist")
	ErrReplayQuotaHolderFenced    = errors.New("holder has been fenced and may not reserve quota")
	ErrReplayQuotaGeneration      = errors.New("reservation quota generation is stale")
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

	resolveCurrent func(context.Context) ReplayQuotaCeiling
}

// WithAuthority supplies the tier authority read used to recover an account after an epoch
// change. The read must return the tenant's current authority-versioned ceiling, using a
// fresh authoritative read for the tenant in ctx. It returns a zero ceiling if unavailable.
func (c ReplayQuotaCeiling) WithAuthority(resolve func(context.Context) ReplayQuotaCeiling) ReplayQuotaCeiling {
	c.resolveCurrent = resolve
	return c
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
	Epoch          string    `gorm:"not null;default:''"`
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

// ReplayQuotaReservation leases tokens to one process incarnation, tenant, source scope and
// quota generation. An expired lease remains accounted for until closed.
type ReplayQuotaReservation struct {
	TenantId    string `gorm:"primaryKey;size:128"`
	ID          string `gorm:"primaryKey;size:32"`
	RequestID   string `gorm:"not null;size:128"`
	Holder      string `gorm:"not null;size:200"`
	Scope       string `gorm:"not null;size:64"`
	Generation  int64  `gorm:"not null"`
	Epoch       string `gorm:"not null;default:''"`
	Tokens      int64  `gorm:"not null"`
	State       string `gorm:"not null"`
	Spent       *int64
	CloseReason *string
	CreatedAt   time.Time `gorm:"not null"`
	ClosedAt    *time.Time
	Burst       int `gorm:"-"`
}

func (ReplayQuotaReservation) AuditExempt() bool { return true }

// Holder fences belong to the instance. Store them in the existing replay_cutoffs
// table that v1.12 purge already classifies. The reserved generation separates them
// from stream cutoffs, whose generation is a broker stream creation timestamp.
// Within this generation route is the holder and last_sequence is its fence time
// in Unix nanoseconds.
const replayQuotaFenceGeneration int64 = -1

func replayQuotaHolderFences(db *gorm.DB) *gorm.DB {
	return db.Model(&ReplayCutoff{}).Where("generation = ?", replayQuotaFenceGeneration)
}

func replayQuotaHolderFenced(db *gorm.DB, holder string) (bool, error) {
	var fence ReplayCutoff
	result := replayQuotaHolderFences(db).Where("route = ?", holder).Limit(1).Find(&fence)
	return result.RowsAffected == 1, result.Error
}

// replayQuotaClock reads the store's clock. A refill ignores backward steps within an epoch.
var replayQuotaClock = func(db *gorm.DB) (time.Time, error) {
	if db.Dialector.Name() != "postgres" {
		return time.Now().UTC(), nil
	}
	var clock struct{ Now time.Time }
	err := db.Raw("SELECT clock_timestamp() AS now").Scan(&clock).Error
	return clock.Now, err
}

const replayQuotaInitialTimeline = "00000001/"
const replayQuotaTestEpoch = replayQuotaInitialTimeline + "sqlite"

// pg_walfile_name uses the live WAL insertion timeline, which changes when recovery
// ends on promotion. Its first eight hex digits identify that timeline. These read-only
// functions are available to ordinary roles and refuse a server still in recovery.
// The postmaster start time also distinguishes different postmasters on divergent
// branches. A restart conservatively fences outstanding credits.
// https://www.postgresql.org/docs/17/functions-admin.html#FUNCTIONS-ADMIN-BACKUP
// https://www.postgresql.org/docs/17/continuous-archiving.html#BACKUP-TIMELINES
// https://github.com/postgres/postgres/blob/REL_17_STABLE/src/backend/access/transam/xlogfuncs.c
var replayQuotaEpoch = func(db *gorm.DB) (string, error) {
	if db.Dialector.Name() != "postgres" {
		return replayQuotaTestEpoch, nil
	}
	var epoch string
	err := db.Raw(`SELECT left(pg_catalog.pg_walfile_name(pg_catalog.pg_current_wal_insert_lsn()), 8)
		|| '/' || extract(epoch FROM pg_catalog.pg_postmaster_start_time())::text`).Scan(&epoch).Error
	if err == nil && epoch == "" {
		return "", errors.New("database did not return a replay quota epoch")
	}
	return epoch, err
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
		// PostgreSQL provides wall-clock time here. With slewed time synchronization,
		// debits obey B + R × elapsed. A hard forward step within an epoch can add at
		// most one burst B, since refill still caps the free balance at B − E.
		elapsed := now.Sub(a.RefillAt)
		a.Free = math.Min(room, a.Free+elapsed.Seconds()*rate)
	}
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

// lockReplayQuota locks the tenant's account before any replay writes or claim settlement.
// Purge takes the account first as well. The caller saves the updated account.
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
	// Read the epoch and clock on the locked transaction's connection.
	epoch, err := replayQuotaEpoch(db)
	if err != nil {
		return nil, time.Time{}, err
	}
	now, err := replayQuotaClock(db)
	if err != nil {
		return nil, time.Time{}, err
	}
	if account.Generation == 0 && strings.HasPrefix(epoch, replayQuotaInitialTimeline) && ceiling.valid() {
		// A promoted primary may have lost the account along with the first debit
		// or grant. Only an initial timeline can safely seed an unobserved burst.
		account.Generation, account.RatePerSecond, account.Burst = 1, ceiling.RatePerSecond, float64(ceiling.Burst)
		account.CeilingVersion = ceiling.Version
		account.Epoch, account.RefillAt = epoch, now
		account.Free = account.Burst
	} else if account.Epoch != epoch {
		if err := db.Model(&ReplayQuotaReservation{}).
			Where("tenant_id = ? AND state = ?", tenant, ReplayQuotaOpen).
			Updates(map[string]any{"state": ReplayQuotaClosed, "close_reason": ReplayQuotaEpochEnded, "closed_at": now}).Error; err != nil {
			return nil, time.Time{}, err
		}
		account.Generation++
		// Persist the end of the hold as the refill origin. Both issuance and replay
		// have zero free credits until after that time, even across retries or replicas.
		account.Epoch, account.RefillAt = epoch, now.Add(replayQuotaLeaseTTL)
		account.Free, account.Reserved = 0, 0
		// Promotion can lose a committed decrease. Discard every cached ceiling until
		// a read from the tier authority establishes the policy for this epoch.
		account.CeilingVersion, account.RatePerSecond, account.Burst = 0, 0, 0
		account.PendingRate, account.PendingBurst = nil, nil
	}
	if account.CeilingVersion > 0 {
		account.refill(now)
		if ceiling.valid() {
			account.apply(ceiling)
		}
	} else if ceiling.resolveCurrent != nil {
		current := ceiling.resolveCurrent(ctx)
		if current.valid() && current.Version >= ceiling.Version {
			// Begin earning credits from this resolution attempt, preserving any hold
			// still in effect.
			if now.After(account.RefillAt) {
				account.RefillAt = now
			}
			account.apply(current)
		}
	}
	if err := account.activate(db); err != nil {
		return nil, time.Time{}, err
	}
	return &account, now, nil
}

func saveReplayQuota(ctx context.Context, tx *gorm.DB, a *ReplayQuotaAccount) error {
	return tx.WithContext(ctx).Model(&ReplayQuotaAccount{}).Where("tenant_id = ?", a.TenantId).Updates(map[string]any{
		"generation": a.Generation, "epoch": a.Epoch, "ceiling_version": a.CeilingVersion, "rate_per_second": a.RatePerSecond, "burst": a.Burst,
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
	MinTokens int64
	// Registered requires the live control path's registered holder incarnation.
	Registered bool
	// Internal ledger callers can pin a generation explicitly.
	Generation int64
}

// IssueReplayQuota grants up to Tokens from F, when at least MinTokens can be
// granted. An omitted minimum allows a partial grant for internal ledger callers.
func (api *Api) IssueReplayQuota(ctx context.Context, ceiling ReplayQuotaCeiling, req ReplayQuotaIssue) (ReplayQuotaReservation, error) {
	var granted ReplayQuotaReservation
	var refusal error
	if req.RequestID == "" || req.Holder == "" || req.Scope == "" || req.Tokens < 1 || req.MinTokens < 0 || req.MinTokens > req.Tokens {
		return granted, errors.New("a reservation needs a request ID, a holder, a scope and a positive size")
	}
	err := api.PersistInTx(ctx, func(tx *gorm.DB) error {
		db := tx.WithContext(ctx)
		if err := lockReplayQuotaHolder(db, req.Holder); err != nil {
			return err
		}
		if req.Registered {
			if err := requireReplayQuotaRegistration(db, req.Holder, req.Scope); err != nil {
				return err
			}
		}
		fenced, err := replayQuotaHolderFenced(db, req.Holder)
		if err != nil {
			return err
		}
		if fenced {
			return ErrReplayQuotaHolderFenced
		}
		account, now, err := lockReplayQuota(ctx, tx, ceiling)
		if err != nil {
			return err
		}
		if req.Generation != 0 && account.Generation != req.Generation {
			refusal = ErrReplayQuotaGeneration
			return saveReplayQuota(ctx, tx, account)
		}
		_, burst := account.effective()
		var prior ReplayQuotaReservation
		found := db.Where("tenant_id = ? AND request_id = ?", account.TenantId, req.RequestID).Limit(1).Find(&prior)
		if found.Error != nil {
			return found.Error
		}
		if found.RowsAffected != 0 {
			if prior.Holder != req.Holder || prior.Scope != req.Scope {
				return ErrReplayQuotaRequestConflict
			}
			if (req.Registered && prior.Generation != account.Generation) ||
				(req.Generation != 0 && prior.Generation != req.Generation) {
				refusal = ErrReplayQuotaGeneration
				return saveReplayQuota(ctx, tx, account)
			}
			granted = prior
			granted.Burst = int(burst)
			return saveReplayQuota(ctx, tx, account)
		}
		if req.MinTokens > 0 && account.CeilingVersion > 0 && req.MinTokens > int64(burst) {
			refusal = ErrReplayQuotaOversize
			return saveReplayQuota(ctx, tx, account)
		}
		tokens := min(req.Tokens, int64(math.Floor(account.Free)))
		if rate, _ := account.effective(); account.CeilingVersion == 0 || rate == 0 {
			tokens = 0
		}
		if tokens < max(1, req.MinTokens) {
			// Commit the refill and any ceiling change: refusals must not hold a raised
			// ceiling back.
			refusal = ErrReplayQuotaExhausted
			return saveReplayQuota(ctx, tx, account)
		}
		granted = ReplayQuotaReservation{
			ID: rand.Text(), RequestID: req.RequestID, Holder: req.Holder, Scope: req.Scope,
			Generation: account.Generation, Epoch: account.Epoch, Tokens: tokens, State: ReplayQuotaOpen, CreatedAt: now, Burst: int(burst),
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
	return granted, refusal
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

// CloseSourceReplayQuota verifies the registered incarnation and the grant's
// generation. A grant from an older generation can still settle during a drain.
func (api *Api) CloseSourceReplayQuota(ctx context.Context, source readingquota.Source, req readingquota.Close) error {
	return api.closeReplayQuota(ctx, ReplayQuotaCeiling{}, req.ID, func(_ *gorm.DB, r ReplayQuotaReservation) (string, *int64, error) {
		if source.Incarnation == "" || r.Holder != source.ReservationHolder() || r.Scope != source.Scope {
			return "", nil, ErrReplayQuotaNotOwner
		}
		if r.Generation != int64(req.Generation) {
			return "", nil, ErrReplayQuotaGeneration
		}
		if req.Spent < 0 || req.Spent > r.Tokens || (r.Spent != nil && *r.Spent != req.Spent) {
			return "", nil, ErrReplayQuotaRequestConflict
		}
		return ReplayQuotaReleased, &req.Spent, nil
	})
}

// CloseFencedReplayQuota closes a reservation whose holder is fenced. It refuses every other
// reservation, however old: age is not evidence that the holder stopped spending.
func (api *Api) CloseFencedReplayQuota(ctx context.Context, ceiling ReplayQuotaCeiling, id string) error {
	return api.closeReplayQuota(ctx, ceiling, id, func(tx *gorm.DB, r ReplayQuotaReservation) (string, *int64, error) {
		fenced, err := replayQuotaHolderFenced(tx, r.Holder)
		if err != nil {
			return "", nil, err
		}
		if !fenced {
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

// closeReservationLocked shrinks E for one reservation within the current epoch.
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
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&ReplayCutoff{
			Route: holder, Generation: replayQuotaFenceGeneration, LastSequence: uint64(time.Now().UnixNano()),
		}).Error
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
	if account.CeilingVersion == 0 || rate == 0 || burst == 0 || (replay && account.Draining()) {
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

// PruneReplayQuotaReservations removes old closed reservations after their holder is fenced.
func (api *Api) PruneReplayQuotaReservations(ctx context.Context, now time.Time) (int64, error) {
	// The fence prevents the holder from reissuing its original request after the
	// reservation row that bound the request ID is gone.
	db := api.RDB.DB(core.WithSystemContext(ctx))
	fenced := replayQuotaHolderFences(db).Select("route")
	expired := db.Model(&ReplayQuotaReservation{}).Select("tenant_id", "id").
		Where("state = ? AND closed_at < ?", ReplayQuotaClosed, now.Add(-ReplayQuotaReservationRetention)).
		Where("holder IN (?)", fenced).
		Order("closed_at").Limit(ReplayQuotaPruneBatch)
	result := db.Where("(tenant_id, id) IN (?)", expired).Delete(&ReplayQuotaReservation{})
	return result.RowsAffected, result.Error
}
