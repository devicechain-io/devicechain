// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	rc "github.com/devicechain-io/dc-microservice/replaycoverage"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The replay coverage ledger is the single authority on whether a tenant's coverage is
// current: whether every ingest route that can carry the tenant's readings is proven to charge
// the shared reading budget. It never infers coverage from traffic. The expected set is what
// the route owners declare (replaycoverage.Route), idle routes included; a proof is a separate
// attestation against one route, and only a proof makes a route count.
//
//   - Inventory revision. Every change to a tenant's inventory advances its revision in the
//     same transaction. An attestation names the revision it was prepared against and is
//     refused if the inventory has moved since, so a proof can never describe facts that an
//     invalidation already withdrew. Slice 6 records the revision at enablement and checks it
//     inside the replay commit transaction.
//   - Invalidate BEFORE change. A route owner calls InvalidateReplayCoverageRoute (route,
//     class or credential binding), RetireReplayCoverageRoute or InvalidateReplayCoverageStream
//     before it makes the change; the call drops the affected proofs and advances the
//     revision. A change made without the call is a bypass, and the ledger cannot see it.
//   - Census. An owner restates its complete route set for a tenant at startup. Routes it no
//     longer lists are retired; a route whose class or bypassability changed loses its proof;
//     a bypassable route (one whose owner can change it without the hook, such as mounted
//     configuration replaced by a rollout) loses its proof at EVERY census, so it is proven
//     again against the new process and a fresh stream boundary. Every owner the caller
//     requires must have taken a census, or the tenant is not covered.
//   - Lifetime. A proof expires ReplayCoverageProofLifetime after it was attested, by the
//     database clock. A bypass the census cannot see (a direct database edit) is bounded by it.
//   - Accounting. A proof names the tenant's accounting generation (replay_quota_accounts),
//     and stops counting when the ledger's own generation moves; it needs no owner to report
//     that. The account must exist, carry a resolved ceiling and belong to the current database
//     epoch, and the proof's source must be a registered, unfenced quota holder of the tenant.
//
// Blocked classes (replaycoverage.BlockedClasses) can never be proven: a tenant with one is
// not covered until the route is retired.
//
// Lock order: the tenant's quota account (if it exists), then its inventory row; tenant
// purge takes the account first as well. Nothing here is called yet and replay stays locked
// off; the hooks that call it, and its transport, come in later slices.

// ReplayCoverageProofLifetime bounds how long one attestation counts.
const ReplayCoverageProofLifetime = time.Hour

// Blocker reasons, in the order a reader should fix them.
const (
	ReplayCoverageNoInventory     = "no-inventory"
	ReplayCoverageNoAccounting    = "no-accounting"
	ReplayCoverageNoCensus        = "no-census"
	ReplayCoverageBlockedClass    = "blocked-class"
	ReplayCoverageUnproven        = "unproven"
	ReplayCoverageExpired         = "expired"
	ReplayCoverageAccountingStale = "accounting-stale"
	ReplayCoverageSourceFenced    = "source-fenced"
)

var (
	ErrReplayCoverageInvalid         = errors.New("replay coverage request is malformed")
	ErrReplayCoverageStale           = errors.New("replay coverage inventory changed since the attestation was prepared")
	ErrReplayCoverageUnknownRoute    = errors.New("route is not in the tenant's replay coverage inventory")
	ErrReplayCoverageBlocked         = errors.New("route class can never be proven to charge the reading budget")
	ErrReplayCoverageNoCensus        = errors.New("a bypassable route is proven only after its owner's census")
	ErrReplayCoverageNoAccounting    = errors.New("tenant has no current live accounting")
	ErrReplayCoverageAccountingStale = errors.New("attestation names another accounting generation")
	ErrReplayCoverageSource          = errors.New("source is not a registered, unfenced reading quota holder of the tenant")
	ErrReplayCoverageStreamConflict  = errors.New("stream is already proven at another generation; invalidate it first")
)

// ReplayCoverageInventory is the tenant's inventory revision.
type ReplayCoverageInventory struct {
	TenantId  string    `gorm:"primaryKey;size:128"`
	Revision  int64     `gorm:"not null"`
	UpdatedAt time.Time `gorm:"not null"`
}

func (ReplayCoverageInventory) AuditExempt() bool { return true }

// ReplayCoverageOwner records an owner's latest census of the tenant's routes.
type ReplayCoverageOwner struct {
	TenantId string    `gorm:"primaryKey;size:128"`
	Owner    string    `gorm:"primaryKey;size:64"`
	Revision int64     `gorm:"not null"`
	TakenAt  time.Time `gorm:"not null"`
}

func (ReplayCoverageOwner) AuditExempt() bool { return true }

// ReplayCoverageRoute is one declared route.
type ReplayCoverageRoute struct {
	TenantId   string    `gorm:"primaryKey;size:128"`
	Owner      string    `gorm:"primaryKey;size:64"`
	RouteKey   string    `gorm:"primaryKey;size:200"`
	Class      string    `gorm:"not null;size:64"`
	Bypassable bool      `gorm:"not null"`
	DeclaredAt time.Time `gorm:"not null"`
}

func (ReplayCoverageRoute) AuditExempt() bool { return true }

// ReplayCoverageProof is the current attestation for one route.
type ReplayCoverageProof struct {
	TenantId             string    `gorm:"primaryKey;size:128"`
	Owner                string    `gorm:"primaryKey;size:64"`
	RouteKey             string    `gorm:"primaryKey;size:200"`
	Stream               string    `gorm:"not null;size:200"`
	StreamGeneration     int64     `gorm:"not null"`
	AccountingGeneration int64     `gorm:"not null"`
	SourceHolder         string    `gorm:"not null;size:200"`
	FirstSequence        uint64    `gorm:"not null"`
	Revision             int64     `gorm:"not null"`
	AttestedAt           time.Time `gorm:"not null"`
	ExpiresAt            time.Time `gorm:"not null"`
}

func (ReplayCoverageProof) AuditExempt() bool { return true }

// ReplayCoverageAttestation is a publisher's claim that one route charges the tenant's budget.
type ReplayCoverageAttestation struct {
	Owner    rc.Owner
	RouteKey string
	// Revision is the inventory revision the attestation was prepared against.
	Revision int64
	// Stream and StreamGeneration identify the broker stream the route's readings travel on.
	Stream           string
	StreamGeneration int64
	// AccountingGeneration is the tenant's quota account generation the source accounts in.
	AccountingGeneration int64
	// SourceHolder is the registered quota holder (readingquota.Source.ReservationHolder).
	SourceHolder string
	// FirstSequence is the first stream sequence the proof covers.
	FirstSequence uint64
}

func (a ReplayCoverageAttestation) validate() error {
	route := rc.Route{Owner: a.Owner, Key: a.RouteKey, Class: rc.ClassNoSourceCapability}
	if err := route.Validate(); err != nil {
		return err
	}
	if err := rc.ValidateKey(a.Stream); err != nil {
		return err
	}
	switch {
	case a.Revision <= 0, a.StreamGeneration <= 0, a.AccountingGeneration <= 0, a.SourceHolder == "",
		len(a.SourceHolder) > 200, a.FirstSequence == 0, a.FirstSequence > math.MaxInt64:
		return fmt.Errorf("%w: attestation %+v", ErrReplayCoverageInvalid, a)
	}
	return nil
}

// ReplayCoverageBlocker is one reason a tenant is not covered. Owner and RouteKey are empty
// for a tenant-wide reason.
type ReplayCoverageBlocker struct {
	Owner    string
	RouteKey string
	Class    string
	Reason   string
}

// ReplayCoverage is the ledger's verdict for one tenant.
type ReplayCoverage struct {
	// Revision and AccountingGeneration are what the verdict was computed at.
	Revision             int64
	AccountingGeneration int64
	// Current is true exactly when there are no blockers.
	Current  bool
	Blockers []ReplayCoverageBlocker
}

// lockReplayCoverage takes the tenant's quota account (if any) and then its inventory row,
// creating the row on first use. The account is nil when the tenant has none.
func lockReplayCoverage(ctx context.Context, tx *gorm.DB) (*ReplayCoverageInventory, *ReplayQuotaAccount, time.Time, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return nil, nil, time.Time{}, core.ErrNoTenant
	}
	db := tx.WithContext(ctx)
	var account ReplayQuotaAccount
	found := db.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id = ?", tenant).Limit(1).Find(&account)
	if found.Error != nil {
		return nil, nil, time.Time{}, found.Error
	}
	now, err := replayQuotaClock(db)
	if err != nil {
		return nil, nil, time.Time{}, err
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&ReplayCoverageInventory{UpdatedAt: now}).Error; err != nil {
		return nil, nil, time.Time{}, err
	}
	var inventory ReplayCoverageInventory
	if err := db.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id = ?", tenant).Take(&inventory).Error; err != nil {
		return nil, nil, time.Time{}, err
	}
	if found.RowsAffected == 0 {
		return &inventory, nil, now, nil
	}
	return &inventory, &account, now, nil
}

// changeReplayCoverage runs change under the coverage locks and advances the revision.
func (api *Api) changeReplayCoverage(ctx context.Context, change func(db *gorm.DB, revision int64, now time.Time) error) (int64, error) {
	var revision int64
	err := api.PersistInTx(ctx, func(tx *gorm.DB) error {
		inventory, _, now, err := lockReplayCoverage(ctx, tx)
		if err != nil {
			return err
		}
		revision = inventory.Revision + 1
		db := tx.WithContext(ctx)
		if err := db.Model(&ReplayCoverageInventory{}).Where("tenant_id = ?", inventory.TenantId).
			Updates(map[string]any{"revision": revision, "updated_at": now}).Error; err != nil {
			return err
		}
		return change(db, revision, now)
	})
	if err != nil {
		return 0, err
	}
	return revision, nil
}

func dropRouteProofs(db *gorm.DB, owner rc.Owner, key string) error {
	return db.Where("owner = ? AND route_key = ?", string(owner), key).Delete(&ReplayCoverageProof{}).Error
}

func saveRoute(db *gorm.DB, route rc.Route, now time.Time) error {
	return db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "owner"}, {Name: "route_key"}},
		DoUpdates: clause.AssignmentColumns([]string{"class", "bypassable", "declared_at"}),
	}).Create(&ReplayCoverageRoute{Owner: string(route.Owner), RouteKey: route.Key, Class: string(route.Class),
		Bypassable: route.Bypassable, DeclaredAt: now}).Error
}

// InvalidateReplayCoverageRoute declares route as it will be after a change to the route, its
// class or its credential binding, and drops the route's proof. The owner calls it BEFORE
// making the change and makes the change only if it succeeds. It returns the new revision.
func (api *Api) InvalidateReplayCoverageRoute(ctx context.Context, route rc.Route) (int64, error) {
	if err := route.Validate(); err != nil {
		return 0, err
	}
	return api.changeReplayCoverage(ctx, func(db *gorm.DB, _ int64, now time.Time) error {
		if err := dropRouteProofs(db, route.Owner, route.Key); err != nil {
			return err
		}
		return saveRoute(db, route, now)
	})
}

// RetireReplayCoverageRoute removes a route, and its proof, before the owner removes it.
func (api *Api) RetireReplayCoverageRoute(ctx context.Context, owner rc.Owner, key string) (int64, error) {
	if err := (rc.Route{Owner: owner, Key: key, Class: rc.ClassNoSourceCapability}).Validate(); err != nil {
		return 0, err
	}
	return api.changeReplayCoverage(ctx, func(db *gorm.DB, _ int64, _ time.Time) error {
		if err := dropRouteProofs(db, owner, key); err != nil {
			return err
		}
		return db.Where("owner = ? AND route_key = ?", string(owner), key).Delete(&ReplayCoverageRoute{}).Error
	})
}

// InvalidateReplayCoverageStream drops every proof on stream, whichever owner attested it,
// before the stream is recreated or its generation otherwise changes.
func (api *Api) InvalidateReplayCoverageStream(ctx context.Context, owner rc.Owner, stream string) (int64, error) {
	if !owner.Valid() {
		return 0, fmt.Errorf("%w: unknown owner %q", rc.ErrInvalidRoute, owner)
	}
	if err := rc.ValidateKey(stream); err != nil {
		return 0, err
	}
	return api.changeReplayCoverage(ctx, func(db *gorm.DB, _ int64, _ time.Time) error {
		return db.Where("stream = ?", stream).Delete(&ReplayCoverageProof{}).Error
	})
}

// CensusReplayCoverage replaces owner's complete route set for the tenant. See the census
// rules at the top of this file.
func (api *Api) CensusReplayCoverage(ctx context.Context, owner rc.Owner, routes []rc.Route) (int64, error) {
	if !owner.Valid() {
		return 0, fmt.Errorf("%w: unknown owner %q", ErrReplayCoverageInvalid, owner)
	}
	listed := make(map[string]rc.Route, len(routes))
	for _, route := range routes {
		if route.Owner != owner {
			return 0, fmt.Errorf("%w: %s's census lists a route of %s", ErrReplayCoverageInvalid, owner, route.Owner)
		}
		if err := route.Validate(); err != nil {
			return 0, err
		}
		if _, dup := listed[route.Key]; dup {
			return 0, fmt.Errorf("%w: route %q is listed twice", ErrReplayCoverageInvalid, route.Key)
		}
		listed[route.Key] = route
	}
	return api.changeReplayCoverage(ctx, func(db *gorm.DB, revision int64, now time.Time) error {
		var existing []ReplayCoverageRoute
		if err := db.Where("owner = ?", string(owner)).Find(&existing).Error; err != nil {
			return err
		}
		known := make(map[string]ReplayCoverageRoute, len(existing))
		for _, route := range existing {
			known[route.RouteKey] = route
			if _, still := listed[route.RouteKey]; still {
				continue
			}
			if err := dropRouteProofs(db, owner, route.RouteKey); err != nil {
				return err
			}
			if err := db.Where("owner = ? AND route_key = ?", string(owner), route.RouteKey).
				Delete(&ReplayCoverageRoute{}).Error; err != nil {
				return err
			}
		}
		for _, route := range routes {
			previous, had := known[route.Key]
			if had && !route.Bypassable && previous.Class == string(route.Class) && !previous.Bypassable {
				continue
			}
			if err := dropRouteProofs(db, owner, route.Key); err != nil {
				return err
			}
			if err := saveRoute(db, route, now); err != nil {
				return err
			}
		}
		return db.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "owner"}},
			DoUpdates: clause.AssignmentColumns([]string{"revision", "taken_at"}),
		}).Create(&ReplayCoverageOwner{Owner: string(owner), Revision: revision, TakenAt: now}).Error
	})
}

// currentAccounting reports whether the account is live accounting in the current database
// epoch with a resolved ceiling.
func currentAccounting(db *gorm.DB, account *ReplayQuotaAccount) (bool, error) {
	if account == nil || account.CeilingVersion <= 0 || account.Generation <= 0 {
		return false, nil
	}
	epoch, err := replayQuotaEpoch(db)
	if err != nil {
		return false, err
	}
	return account.Epoch == epoch, nil
}

// replayCoverageSourceBound reports whether holder is registered for the tenant and unfenced.
func replayCoverageSourceBound(db *gorm.DB, holder string) (bool, error) {
	var registration ReplayQuotaRegistration
	found := db.Where("holder = ?", holder).Limit(1).Find(&registration)
	if found.Error != nil || found.RowsAffected == 0 {
		return false, found.Error
	}
	fenced, err := replayQuotaHolderFenced(db, holder)
	return !fenced, err
}

// AttestReplayCoverage records the proof for one route. It is refused unless the inventory is
// still at the attestation's revision, the route is declared and of a provable class, live
// accounting is current at the named generation, the source is bound, and the stream is not
// already proven at another generation.
func (api *Api) AttestReplayCoverage(ctx context.Context, a ReplayCoverageAttestation) error {
	if err := a.validate(); err != nil {
		return err
	}
	return api.PersistInTx(ctx, func(tx *gorm.DB) error {
		inventory, account, now, err := lockReplayCoverage(ctx, tx)
		if err != nil {
			return err
		}
		db := tx.WithContext(ctx)
		if inventory.Revision != a.Revision {
			return ErrReplayCoverageStale
		}
		var route ReplayCoverageRoute
		found := db.Where("owner = ? AND route_key = ?", string(a.Owner), a.RouteKey).Limit(1).Find(&route)
		if found.Error != nil {
			return found.Error
		}
		if found.RowsAffected == 0 {
			return ErrReplayCoverageUnknownRoute
		}
		if !rc.Class(route.Class).Provable() {
			return ErrReplayCoverageBlocked
		}
		if route.Bypassable {
			var census ReplayCoverageOwner
			taken := db.Where("owner = ?", string(a.Owner)).Limit(1).Find(&census)
			if taken.Error != nil {
				return taken.Error
			}
			if taken.RowsAffected == 0 {
				return ErrReplayCoverageNoCensus
			}
		}
		live, err := currentAccounting(db, account)
		if err != nil {
			return err
		}
		if !live {
			return ErrReplayCoverageNoAccounting
		}
		if account.Generation != a.AccountingGeneration {
			return ErrReplayCoverageAccountingStale
		}
		bound, err := replayCoverageSourceBound(db, a.SourceHolder)
		if err != nil {
			return err
		}
		if !bound {
			return ErrReplayCoverageSource
		}
		var conflict ReplayCoverageProof
		clash := db.Where("stream = ? AND stream_generation <> ?", a.Stream, a.StreamGeneration).Limit(1).Find(&conflict)
		if clash.Error != nil {
			return clash.Error
		}
		if clash.RowsAffected != 0 {
			return ErrReplayCoverageStreamConflict
		}
		return db.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "tenant_id"}, {Name: "owner"}, {Name: "route_key"}},
			DoUpdates: clause.AssignmentColumns([]string{"stream", "stream_generation", "accounting_generation",
				"source_holder", "first_sequence", "revision", "attested_at", "expires_at"}),
		}).Create(&ReplayCoverageProof{Owner: string(a.Owner), RouteKey: a.RouteKey, Stream: a.Stream,
			StreamGeneration: a.StreamGeneration, AccountingGeneration: a.AccountingGeneration,
			SourceHolder: a.SourceHolder, FirstSequence: a.FirstSequence, Revision: a.Revision,
			AttestedAt: now, ExpiresAt: now.Add(ReplayCoverageProofLifetime)}).Error
	})
}

func validRequiredOwners(required []rc.Owner) error {
	if len(required) == 0 {
		return fmt.Errorf("%w: a coverage verdict needs the owners whose census it requires", ErrReplayCoverageInvalid)
	}
	seen := map[rc.Owner]bool{}
	for _, owner := range required {
		if !owner.Valid() || seen[owner] {
			return fmt.Errorf("%w: required owner %q is unknown or repeated", ErrReplayCoverageInvalid, owner)
		}
		seen[owner] = true
	}
	return nil
}

// ReplayCoverage computes the tenant's verdict. required names the owners whose census the
// caller requires (the enabled route owners); routes declared by any owner count either way.
// It holds the inventory row in share mode, so no invalidation commits while it reads.
func (api *Api) ReplayCoverage(ctx context.Context, required []rc.Owner) (ReplayCoverage, error) {
	var verdict ReplayCoverage
	if err := validRequiredOwners(required); err != nil {
		return verdict, err
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return verdict, core.ErrNoTenant
	}
	err := api.PersistInTx(ctx, func(tx *gorm.DB) error {
		db := tx.WithContext(ctx)
		block := func(owner, key, class, reason string) {
			verdict.Blockers = append(verdict.Blockers, ReplayCoverageBlocker{Owner: owner, RouteKey: key, Class: class, Reason: reason})
		}
		var inventory ReplayCoverageInventory
		found := db.Clauses(clause.Locking{Strength: "SHARE"}).Where("tenant_id = ?", tenant).Limit(1).Find(&inventory)
		if found.Error != nil {
			return found.Error
		}
		if found.RowsAffected == 0 {
			block("", "", "", ReplayCoverageNoInventory)
		}
		verdict.Revision = inventory.Revision

		var account ReplayQuotaAccount
		accounted := db.Where("tenant_id = ?", tenant).Limit(1).Find(&account)
		if accounted.Error != nil {
			return accounted.Error
		}
		var live bool
		if accounted.RowsAffected != 0 {
			var err error
			if live, err = currentAccounting(db, &account); err != nil {
				return err
			}
			verdict.AccountingGeneration = account.Generation
		}
		if !live {
			block("", "", "", ReplayCoverageNoAccounting)
		}
		now, err := replayQuotaClock(db)
		if err != nil {
			return err
		}

		var censuses []ReplayCoverageOwner
		if err := db.Find(&censuses).Error; err != nil {
			return err
		}
		for _, owner := range required {
			if !slices.ContainsFunc(censuses, func(c ReplayCoverageOwner) bool { return c.Owner == string(owner) }) {
				block(string(owner), "", "", ReplayCoverageNoCensus)
			}
		}

		var routes []ReplayCoverageRoute
		if err := db.Find(&routes).Error; err != nil {
			return err
		}
		var proofs []ReplayCoverageProof
		if err := db.Find(&proofs).Error; err != nil {
			return err
		}
		proven := make(map[[2]string]ReplayCoverageProof, len(proofs))
		for _, p := range proofs {
			proven[[2]string{p.Owner, p.RouteKey}] = p
		}
		bound := map[string]bool{}
		for _, route := range routes {
			if !rc.Class(route.Class).Provable() {
				block(route.Owner, route.RouteKey, route.Class, ReplayCoverageBlockedClass)
				continue
			}
			proof, ok := proven[[2]string{route.Owner, route.RouteKey}]
			switch {
			case !ok:
				block(route.Owner, route.RouteKey, route.Class, ReplayCoverageUnproven)
				continue
			case !now.Before(proof.ExpiresAt):
				block(route.Owner, route.RouteKey, route.Class, ReplayCoverageExpired)
				continue
			case proof.AccountingGeneration != account.Generation:
				block(route.Owner, route.RouteKey, route.Class, ReplayCoverageAccountingStale)
				continue
			}
			ok, seen := bound[proof.SourceHolder]
			if !seen {
				if ok, err = replayCoverageSourceBound(db, proof.SourceHolder); err != nil {
					return err
				}
				bound[proof.SourceHolder] = ok
			}
			if !ok {
				block(route.Owner, route.RouteKey, route.Class, ReplayCoverageSourceFenced)
			}
		}
		return nil
	})
	if err != nil {
		return ReplayCoverage{}, err
	}
	slices.SortFunc(verdict.Blockers, func(a, b ReplayCoverageBlocker) int {
		return cmp.Or(cmp.Compare(a.Owner, b.Owner), cmp.Compare(a.RouteKey, b.RouteKey), cmp.Compare(a.Reason, b.Reason))
	})
	verdict.Current = len(verdict.Blockers) == 0
	return verdict, nil
}
