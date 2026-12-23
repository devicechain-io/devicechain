// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The ADR-077 deletion record.
//
// A tenant's purge starts by marking its row (BeginTenantPurge) and ends by REMOVING
// that row, because the row's unique index on the token is what reserves the token and
// the reservation is meant to last exactly as long as the purge. So the row cannot be
// where the outcome is recorded — the outcome outlives it. These two entities are where
// it lives instead, and together they are the answer to "was this tenant's data actually
// erased, and what was left?".

// TenantPurge is the record of one purge of one tenant token.
//
// Identity is (Token, Epoch), not Token. Before deleted tokens were retired for good, one token
// could be purged more than once, and those records remain, so a record keyed by the token alone
// would be overwritten by the successor's purge and destroy the evidence that the
// predecessor was erased.
//
// 🔴 It deliberately does not carry the tenant's display name. A deletion record has to
// name what was deleted and the token is unavoidable for that — it is the identity every
// other area stored. The name is avoidable, so it is not kept: a record that retained
// "Acme Manufacturing GmbH" would leave the erasure's own evidence as the last place the
// customer's details still lived.
//
// No gorm.Model: soft deletion on a record whose entire purpose is to be durable would
// let a DELETE leave the row in place reporting success.
type TenantPurge struct {
	ID        uint `gorm:"primarykey"`
	CreatedAt time.Time
	UpdatedAt time.Time

	Token string    `gorm:"not null;size:128;uniqueIndex:idx_tenant_purges_token_epoch,priority:1"`
	Epoch time.Time `gorm:"not null;uniqueIndex:idx_tenant_purges_token_epoch,priority:2"`

	// CompletedAt is nil until every store has reported complete. It is set in the same
	// transaction that removes the tenant row, so "the token was released" and "the
	// erasure was recorded complete" cannot come apart.
	CompletedAt *time.Time `gorm:"index"`
	// ErasedAt is the standing claim "every storage system has reported clean and has stayed
	// clean for the settle window": the moment the tenant's data is established as gone, as
	// opposed to the moment its token is released (CompletedAt, at least the token hold later).
	//
	// 🔴 IT IS A CLAIM, NOT A LOG ENTRY, AND IT CAN BE WITHDRAWN. The coordinator keeps
	// sweeping through the token hold, and a store that reports data again then (a straggler
	// write that landed behind the settle window) clears it, because "erased" must never
	// outlive the evidence for it. Partial is not erased: it is set only when every store in
	// the ledger is clean, and the settle window has elapsed.
	ErasedAt *time.Time
	// ErasedVerifiedAt is the last pass that re-confirmed the claim (every store clean and
	// settled as of that pass). Null whenever ErasedAt is. It is what lets a reader judge how
	// fresh the claim is: the claim is final only at CompletedAt, and until then it stands
	// exactly as long as the passes keep confirming it.
	ErasedVerifiedAt *time.Time
	// Rows is the total erased across every store, at completion.
	Rows int64 `gorm:"not null;default:0"`
}

func (TenantPurge) TableName() string { return "iam_tenant_purges" }

// TenantPurgeStore is one store's line in a purge's ledger: what the relational
// database, the event store, the broker or the object store reported on the latest pass.
//
// One row per (purge, store), REWRITTEN each pass rather than appended. The coordinator
// needs the current state of each store, not a history of attempts, and every pass
// re-runs every store — the erasures are idempotent and a repeat costs a delete that
// matches nothing. So a row is a standing claim that gets re-established, not a log entry
// that could quietly go stale while the coordinator kept reading it.
type TenantPurgeStore struct {
	ID        uint `gorm:"primarykey"`
	CreatedAt time.Time
	UpdatedAt time.Time

	TenantPurgeID uint   `gorm:"not null;uniqueIndex:idx_tenant_purge_stores_purge_store,priority:1"`
	Store         string `gorm:"not null;size:32;uniqueIndex:idx_tenant_purge_stores_purge_store,priority:2"`

	// Complete is the only field completion consults. Rows and Deferred explain it.
	Complete bool  `gorm:"not null;default:false"`
	Rows     int64 `gorm:"not null;default:0"`
	// Deferred names what this store still holds and did not erase — the reason
	// Complete is false, in words. It is written for someone deciding whether an
	// erasure claim can be made, so it names the DATA left behind, not the work item.
	Deferred string
	// Failure is the last error, empty on success. Kept apart from Deferred because
	// the two mean opposite things about the future: a failure is expected to clear on
	// the next pass, a deferral is not going to clear until someone builds something.
	Failure string
	// Note qualifies a line without blocking it: what this store decided not to look at,
	// or the ground on which it reported clean while erasing nothing. It is the third
	// member of a set whose distinctions are the whole point — Deferred blocks completion
	// and names data still here, Failure is expected to clear on the next pass, and a Note
	// clears neither and blocks nothing. A reader who merges any two of them gets a
	// different answer to "can I claim this data was erased?".
	//
	// 🔴 Rendered to an operator it must read as a QUALIFIER on "clean", never as a
	// problem to act on. A store carrying a note is working as designed; a store carrying
	// a deferral is not.
	Note        string
	AttemptedAt time.Time
	// CleanSince is when this store FIRST reported complete and has reported complete on
	// every pass since; cleared the moment it reports anything else.
	//
	// It is the difference between "the delete returned no error" and "nothing came
	// back", and only the second supports an erasure record. A residual scan run right
	// after the sweep can only see writes that were already in flight — a straggler
	// admitted just before the ingest fence noticed the deletion lands after it. Holding
	// a store clean across a settle window turns a single observation into a sustained
	// one, and it is the coordinator's answer to the deleter grading its own work.
	CleanSince *time.Time

	TenantPurge *TenantPurge `gorm:"foreignKey:TenantPurgeID;constraint:OnDelete:CASCADE"`
}

func (TenantPurgeStore) TableName() string { return "iam_tenant_purge_stores" }

// TenantsPurging returns every tenant whose purge has begun, oldest cut first, which is
// the coordinator's work queue.
//
// Ordered by epoch so a backlog drains in the order the deletions were asked for: a
// tenant deleted an hour ago should not wait behind one deleted a minute ago just
// because its token sorts later.
func (s *Store) TenantsPurging(ctx context.Context) ([]Tenant, error) {
	var out []Tenant
	err := s.sys(ctx).Where("purge_state = ?", PurgePurging).Order("purge_epoch, id").Find(&out).Error
	return out, err
}

// PurgeRecordFor reads the record for (token, epoch), or gorm.ErrRecordNotFound.
func (s *Store) PurgeRecordFor(ctx context.Context, token string, epoch time.Time) (*TenantPurge, error) {
	var out TenantPurge
	if err := s.sys(ctx).Where("token = ? AND epoch = ?", token, epoch).First(&out).Error; err != nil {
		return nil, err
	}
	return &out, nil
}

// EnsurePurgeRecord returns the record for (token, epoch), creating it on first sight.
//
// It reads before it writes, and that ordering is the whole design of this function. The
// coordinator calls it on EVERY pass for the whole life of a purge, which on a purge that
// cannot yet complete is forever — so an unconditional insert-on-conflict-do-nothing would
// be a speculative write per tenant per minute, each conflict leaving a dead tuple behind.
// The steady state here is one indexed read and no write at all.
//
// The insert is still an upsert that does nothing on the unique (token, epoch) index,
// because the read-then-create is not atomic: two coordinator replicas racing on the same
// tenant can both miss, and both must converge on one record rather than one failing.
func (s *Store) EnsurePurgeRecord(ctx context.Context, token string, epoch time.Time) (*TenantPurge, error) {
	if token == "" {
		return nil, fmt.Errorf("refusing to open a purge record with no token")
	}
	switch existing, err := s.PurgeRecordFor(ctx, token, epoch); {
	case err == nil:
		return existing, nil
	case !errors.Is(err, gorm.ErrRecordNotFound):
		return nil, err
	}
	rec := TenantPurge{Token: token, Epoch: epoch}
	if err := s.sys(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&rec).Error; err != nil {
		return nil, err
	}
	return s.PurgeRecordFor(ctx, token, epoch)
}

// ConfirmPurgeErased makes the erasure claim stand as of `at`, and says whether THIS call made
// it (true) or found it already standing (false).
//
// The decision is the database's, not the caller's memory: the first UPDATE matches only a row
// whose erased_at is still null, so of two replicas that both read the record before either
// wrote, exactly one gets RowsAffected 1. The other re-reads, adopts the stored claim and only
// refreshes the verification time. Counters and logs are driven from the return value.
//
// A completed record is never touched: CompleteTenantPurge owns that row's final shape.
func (s *Store) ConfirmPurgeErased(ctx context.Context, rec *TenantPurge, at time.Time) (bool, error) {
	if rec == nil || rec.ID == 0 {
		return false, fmt.Errorf("refusing to change the erasure claim of a purge with no record")
	}
	if rec.CompletedAt != nil {
		return false, nil
	}
	db := s.sys(ctx)
	set := db.Model(rec).Where("id = ? AND erased_at IS NULL AND completed_at IS NULL", rec.ID).
		Updates(map[string]any{"erased_at": at, "erased_verified_at": at})
	if set.Error != nil {
		return false, set.Error
	}
	if set.RowsAffected > 0 {
		rec.ErasedAt, rec.ErasedVerifiedAt = &at, &at
		return true, nil
	}
	// Someone else made the claim, or the record completed under us. Refresh the
	// verification only on a claim that stands, then adopt the stored state.
	if err := db.Model(rec).Where("id = ? AND erased_at IS NOT NULL AND completed_at IS NULL", rec.ID).
		Update("erased_verified_at", at).Error; err != nil {
		return false, err
	}
	var fresh TenantPurge
	if err := db.First(&fresh, rec.ID).Error; err != nil {
		return false, err
	}
	rec.ErasedAt, rec.ErasedVerifiedAt, rec.CompletedAt = fresh.ErasedAt, fresh.ErasedVerifiedAt, fresh.CompletedAt
	return false, nil
}

// WithdrawPurgeErased withdraws a standing erasure claim and says whether THIS call did it.
// It is withdraw-only: it can never make a claim, so it is safe to call from any early or
// error exit of a pass. Like ConfirmPurgeErased the answer comes from RowsAffected, so two
// replicas withdrawing the same claim report it once.
func (s *Store) WithdrawPurgeErased(ctx context.Context, rec *TenantPurge) (bool, error) {
	if rec == nil || rec.ID == 0 {
		return false, fmt.Errorf("refusing to change the erasure claim of a purge with no record")
	}
	if rec.CompletedAt != nil {
		return false, nil
	}
	out := s.sys(ctx).Model(rec).Where("id = ? AND erased_at IS NOT NULL AND completed_at IS NULL", rec.ID).
		Updates(map[string]any{"erased_at": nil, "erased_verified_at": nil})
	if out.Error != nil {
		return false, out.Error
	}
	rec.ErasedAt, rec.ErasedVerifiedAt = nil, nil
	return out.RowsAffected > 0, nil
}

// LockOpenPurge holds the deletion record through one store operation. Completion
// must update this same row before releasing the token, including on older pods.
// Use inside InTransaction. Locking the tenant itself would block the object
// store clearing its references.
func (s *Store) LockOpenPurge(ctx context.Context, rec *TenantPurge) error {
	var current TenantPurge
	return s.sys(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ? AND token = ? AND epoch = ? AND completed_at IS NULL", rec.ID, rec.Token, rec.Epoch).
		First(&current).Error
}

// RecordPurgeStore writes one store's line of the ledger, replacing whatever the previous
// pass recorded for that store.
//
// Upsert on (purge, store) rather than insert: passes repeat, and a second row for the
// same store would make "is every store complete?" ambiguous — a stale incomplete line
// alongside a fresh complete one has no defined answer.
func (s *Store) RecordPurgeStore(ctx context.Context, line *TenantPurgeStore) error {
	if line.TenantPurgeID == 0 || line.Store == "" {
		return fmt.Errorf("refusing to record a ledger line with no purge (%d) or no store (%q)",
			line.TenantPurgeID, line.Store)
	}
	return s.sys(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "tenant_purge_id"}, {Name: "store"}},
		DoUpdates: clause.AssignmentColumns([]string{
			// Every writable column, and it has to STAY every writable column: a line is
			// rewritten on each pass rather than appended, so a column missing here keeps
			// the value the FIRST pass wrote forever, silently, while every other field
			// updates around it. TestRecordPurgeStoreReplacesTheLine is the guard.
			"complete", "rows", "deferred", "failure", "note", "attempted_at", "clean_since", "updated_at",
		}),
	}).Create(line).Error
}

// DefaultOrder implements rdb.Sortable: newest cut first, and TOTAL.
//
// Newest first because this is read by a human asking "what happened recently", which is the
// opposite order from the coordinator's work queue (TenantsPurging, oldest first, so a backlog
// drains in the order the deletions were asked for). The two orderings are deliberate and
// neither is the other's mistake.
//
// 🔴 THE ID IS NOT DECORATION. The epoch is `time.Now().UTC()` at the cut with no truncation,
// but a scripted teardown cuts several tenants from one loop and nothing stops two epochs
// landing on the same instant. Ordering by epoch alone would leave the rows inside a tie group
// free to move between pages — and the unique index is (token, epoch), so the database has no
// tiebreak of its own to fall back on.
func (TenantPurge) DefaultOrder() string {
	return "iam_tenant_purges.epoch DESC, iam_tenant_purges.id DESC"
}

// PurgeSearchCriteria is one page of the deletion history.
type PurgeSearchCriteria struct {
	rdb.Pagination
	// Completed filters to finished (true) or in-flight (false) deletions; nil is both.
	Completed *bool
}

// PurgeSearchResults is one page of deletion records with the span it was taken from.
type PurgeSearchResults struct {
	Results    []TenantPurge
	Pagination rdb.SearchResultsPagination
}

// PurgeRecords returns one page of deletion records, newest cut first, optionally filtered by
// whether they have completed.
//
// It is instance-wide and cross-tenant by construction: a record OUTLIVES its tenant, so there
// is no tenant to scope it to, and scoping it to one would hide exactly the records an auditor
// is looking for.
//
// 🔴 IT GOES THROUGH ListOf RATHER THAN APPLYING ITS OWN LIMIT, and that is the whole point of
// the shape. The earlier form took a bare `limit int` and read `if limit > 0`, so the one value
// a caller could omit — and the one the GraphQL argument defaulted to when absent — asked for
// EVERY record with no LIMIT at all. It looked paginated and was not. ListOf is where the
// never-unlimited rule lives (ADR-029): the page size is defaulted below 1 and clamped above
// MaxPageSize, so no criteria this function is handed can reach the database unbounded.
//
// The envelope is not incidental either. A caller could always ask for 50 records; what it
// could not do was find out whether there were 51, so the console's history page showed its
// first page forever with no way to know it was truncating. TotalRecords is that missing half.
//
// 🔑 THIS FUNCTION USED TO OPEN BY FORCING AN Unbounded FLAG OFF, and the argument for that
// line is why the flag no longer exists. rdb.Pagination carried one, the criteria above embed
// rdb.Pagination, and so the promise in the paragraph above held only at the GraphQL boundary
// — which builds its Pagination from two int32s — while this store would still have honoured
// the flag for any internal caller that came along later and read the promise rather than the
// field list. A claim about what a layer guarantees has to be enforced by that layer, and two
// other stores were enforcing the same one the same way. The enforcement now lives in the
// type: Pagination can no longer express a full scan at all, and a read that genuinely needs
// every row calls rdb.ListAllOf by name.
func (s *Store) PurgeRecords(ctx context.Context, criteria PurgeSearchCriteria) (*PurgeSearchResults, error) {
	if InSnapshot(ctx) {
		return nil, fmt.Errorf("PurgeRecords: %w", ErrOutsideSnapshot)
	}
	results := make([]TenantPurge, 0)
	db, pag := s.db.ListOf(core.WithSystemContext(ctx), &TenantPurge{}, func(q *gorm.DB) *gorm.DB {
		if criteria.Completed != nil {
			if *criteria.Completed {
				return q.Where("completed_at IS NOT NULL")
			}
			return q.Where("completed_at IS NULL")
		}
		return q
	}, criteria.Pagination)
	db.Find(&results)
	if db.Error != nil {
		return nil, db.Error
	}
	return &PurgeSearchResults{Results: results, Pagination: pag}, nil
}

// PurgeRecordForToken reads the IN-FLIGHT record for a token — the one whose purge has not
// completed.
//
// 🔴 IT DELIBERATELY REFUSES TO GUESS WHEN THERE IS MORE THAN ONE THING A TOKEN COULD MEAN.
// Tokens were reusable before they were retired for good, so one token can carry several
// records, and only the identity PAIR (token, epoch) names a deletion. Returning "the
// latest record at this token" would silently attribute a predecessor's erasure evidence to
// whatever tenant now holds that name — the same cross-tenant confusion the epoch exists to
// prevent, re-entering through the surface built to audit it. At most one record per token can
// be in flight at a time, so asking for THAT one is unambiguous; anything historical must name
// its epoch.
func (s *Store) PurgeRecordForToken(ctx context.Context, token string) (*TenantPurge, error) {
	var out TenantPurge
	err := s.sys(ctx).Where("token = ? AND completed_at IS NULL", token).
		Order("epoch DESC").First(&out).Error
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// PurgeStore reads one ledger line under the caller's open purge lock.
// A store not yet swept has no prior rows or clean window.
func (s *Store) PurgeStore(ctx context.Context, purgeID uint, name string) (TenantPurgeStore, error) {
	var line TenantPurgeStore
	err := s.sys(ctx).Where("tenant_purge_id = ? AND store = ?", purgeID, name).Find(&line).Error
	return line, err
}

// PurgeStores returns a purge's ledger lines, ordered by store name for a stable report.
func (s *Store) PurgeStores(ctx context.Context, purgeID uint) ([]TenantPurgeStore, error) {
	var out []TenantPurgeStore
	err := s.sys(ctx).Where("tenant_purge_id = ?", purgeID).Order("store").Find(&out).Error
	return out, err
}

// PurgeStoresFor reads the ledger lines for a whole PAGE of purges in one query, grouped by
// purge id and ordered by store name within each, matching PurgeStores.
//
// 🔴 IT EXISTS SO THE HISTORY LIST IS NOT N+1, and the bound is what makes the old shape
// indefensible rather than merely untidy: the list resolver read each record's lines
// individually, and the list had no LIMIT, so one admin page was one query per deletion the
// instance had ever performed. Even with the page now clamped that is up to rdb.MaxPageSize
// round trips for a page a human reads once.
//
// A purge has one line per store — single digits — so a page's lines are a small set however
// the page is filled, which is what makes a single IN query the right trade at every size.
//
// A purge with no lines is ABSENT from the map rather than present-and-empty, and callers
// should rely on that: a record whose first pass has not run yet genuinely has no ledger, and
// a nil slice ranges and lens exactly like an empty one.
func (s *Store) PurgeStoresFor(ctx context.Context, purgeIDs []uint) (map[uint][]TenantPurgeStore, error) {
	out := make(map[uint][]TenantPurgeStore, len(purgeIDs))
	if len(purgeIDs) == 0 {
		// Not a safety guard — the spelled-out `IN ?` form renders a match-nothing
		// predicate on an empty slice, unlike the bare-value form that returns the whole
		// table (hack/check-inline-id-conditions.sh has the measurements). This just
		// declines to make the round trip for a page that is past the end of the set.
		return out, nil
	}
	var lines []TenantPurgeStore
	err := s.sys(ctx).Where("tenant_purge_id IN ?", purgeIDs).
		Order("tenant_purge_id, store").Find(&lines).Error
	if err != nil {
		return nil, err
	}
	for _, line := range lines {
		out[line.TenantPurgeID] = append(out[line.TenantPurgeID], line)
	}
	return out, nil
}

// CompleteTenantPurge closes a purge: it stamps the record complete and REMOVES the
// tenant row. The token stays retired: guard_tenant_token refuses the delete unless the
// record is complete, and refuses the token to any later tenant. Both in one transaction,
// because a missing row whose record does not say the data is gone is exactly the
// state ADR-077 exists to prevent.
//
// 🔴 THIS IS THE HARD DELETE THAT ADR-077 REMOVED, AND IT IS SAFE ONLY HERE. iam.Store
// has no DeleteTenant any more — hard-deleting a tenant freed its token while every
// other area still held rows keyed by it, so the next tenant created at that token
// inherited its predecessor's devices, telemetry and secrets. The defect was never the
// delete; it was the delete BEFORE reclamation. This method is the delete AFTER it, and
// three things keep it from becoming a general-purpose one again:
//
//   - it takes the purge RECORD, so there is no way to call it for a tenant that never
//     entered the lifecycle;
//   - the DELETE carries `purge_state = 'purging'` in its own WHERE clause and the row
//     count is checked, so a caller that reached here with an active tenant removes
//     nothing and gets an error rather than a silent success;
//   - it is Unscoped. Tenant embeds gorm.Model, so an ordinary Delete would SET
//     deleted_at and leave the row — and the unique index on token counts soft-deleted
//     rows, so the token would stay reserved forever while the code reported it
//     released. A soft delete here does not do a weaker version of the job, it does the
//     opposite of it.
//
// The caller is responsible for having established that every store reported complete;
// that judgement belongs to the coordinator, which is the only thing that knows the
// store set.
func (s *Store) CompleteTenantPurge(ctx context.Context, t *Tenant, rec *TenantPurge, rows int64, at time.Time) error {
	if rec == nil || rec.ID == 0 {
		return fmt.Errorf("refusing to complete a purge with no record")
	}
	if rec.Token != t.Token {
		return fmt.Errorf("purge record is for token %q but the tenant row is %q", rec.Token, t.Token)
	}
	// The token alone does not identify a purge. A token released by an earlier purge can
	// be taken again, so a PREDECESSOR's record carries the same token as this tenant and
	// would pass the check above — stamping the wrong purge complete and, worse, filing
	// this tenant's erasure under the earlier one's evidence.
	if t.PurgeEpoch == nil || !rec.Epoch.Equal(*t.PurgeEpoch) {
		return fmt.Errorf("purge record for %q is stamped at a different epoch (%v) from the tenant "+
			"row (%v) — a token can be purged more than once, so the epoch is what says WHICH purge",
			t.Token, rec.Epoch, t.PurgeEpoch)
	}
	// Refuse to rewrite a completion that already happened. This cannot arise from the
	// coordinator — completion removes the row in the same transaction — so a row still
	// present above a completed record means something restored or hand-inserted one, and
	// overwriting the original timestamp would destroy the evidence rather than repair it.
	if rec.CompletedAt != nil {
		return fmt.Errorf("purge record for %q at %v is already stamped complete (%v) while its "+
			"tenant row still exists — refusing to overwrite the original erasure record",
			t.Token, rec.Epoch, *rec.CompletedAt)
	}
	return s.sys(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(rec).Updates(map[string]any{
			"completed_at": at,
			// Completion implies erasure: a record that says the token was released must
			// never say the data was not established gone. The claim, when the coordinator
			// already stood it, keeps its earlier moment.
			"erased_at":          gorm.Expr("COALESCE(erased_at, ?)", at),
			"erased_verified_at": at,
			"rows":               rows,
		}).Error; err != nil {
			return err
		}
		out := tx.Unscoped().Where("id = ? AND purge_state = ?", t.ID, PurgePurging).Delete(&Tenant{})
		if out.Error != nil {
			return out.Error
		}
		if out.RowsAffected != 1 {
			return fmt.Errorf("refusing to complete: removing tenant %q at id %d affected %d rows, "+
				"expected 1 — the row is not in %s", t.Token, t.ID, out.RowsAffected, PurgePurging)
		}
		// The placement pin is retained through the purge (the sweep finds the tenant's stores
		// through it) and cleared here, with the token. A pin that outlived the release would be
		// inherited by whoever next takes the token.
		//
		// 🔴 LOCK ORDER IS TENANT ROW (deleted above), THEN THE CONFIG ROW, THEN THE PIN: the same
		// order as SetTenantOverride and ClearTenantOverride (changePlacement), which take the
		// config row first and only then insert or delete the pin. The pin DELETE is a row lock
		// like any other, so deleting it before the config row is locked is the inverse order and
		// deadlocks against a concurrent ClearTenantOverride (it holds config and waits for the
		// pin; this holds the pin and waits for config). The config row is therefore locked
		// whether or not a pin exists: whether one does is only known after the delete.
		var cfg PartitionConfig
		cfgErr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&cfg, partitionConfigID).Error
		if cfgErr != nil && !errors.Is(cfgErr, gorm.ErrRecordNotFound) {
			return cfgErr
		}
		pins := tx.Where("tenant_token = ?", t.Token).Delete(&TenantVPartitionOverride{})
		if pins.Error != nil {
			return pins.Error
		}
		if pins.RowsAffected == 0 {
			return nil
		}
		if cfgErr != nil {
			// A pin with no placement config cannot be: refuse rather than bump nothing.
			return cfgErr
		}
		return tx.Model(&PartitionConfig{}).Where("id = ?", partitionConfigID).
			UpdateColumn("generation", gorm.Expr("generation + 1")).Error
	})
}
