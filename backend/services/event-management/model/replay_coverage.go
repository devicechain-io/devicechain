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
//     class or credential binding), RetireReplayCoverageRoute or
//     InvalidateReplayCoverageStream before it makes the change; the call drops the affected
//     proofs and advances the revision. These hooks speak for EVERY replica of the owner (they
//     are for changes every replica sees, such as a database record). A declaration is PENDING
//     in every replica's set, beside what that replica's own census declares, because a census
//     taken before the replica has applied the change restates the route as it was: a census
//     can never remove or reclassify a pending declaration. A census that lists the route
//     exactly as pending (class, bypassability and binding: a rebind moves only the binding,
//     replaycoverage.Route) confirms it; until then the route is the stricter of the two
//     (blocked, or class-conflict, which replicas declaring different bindings also are). A
//     later hook replaces the pending declaration and a retirement clears it. A replica the
//     ledger has not held before takes the owner's pending declarations as its own, and so
//     does the first replica after a hook made while the owner had none, or after the last
//     replica holding one has gone before any confirmed it (heldReplica keeps it meanwhile).
//     An owner whose change fails after a successful hook calls the hook again with the route
//     as it remains (or retires a route it did not add), which the replicas' censuses then
//     confirm. A retirement withdraws the proof and leaves the route while any replica's
//     census still declares it, until that replica's census stops listing it.
//   - Census, per REPLICA. An owner runs several replicas, and during a rolling upgrade they
//     serve different configurations, so a census (replaycoverage.Replica) restates only the
//     routes ITS replica serves. The owner's route set is the union of the sets of every replica
//     the ledger holds; a route leaves the inventory only when no such replica declares it. A
//     route the replicas declare with different classes takes the blocked one if any does, and
//     blocks as class-conflict while provable classes disagree. A new process (a new
//     incarnation, or a lapsed lease) re-proves the bypassable routes it declares (routes its
//     owner can change without the hook, such as mounted configuration replaced by a rollout);
//     a census identical to the live one only renews the lease and leaves the revision alone.
//   - Replica lease. A replica counts for replaycoverage.ReplicaLease after its census, by the
//     database clock. One whose lease ran out still declares its routes and blocks its owner
//     (replica-expired): the ledger cannot tell a dead process from a live one it cannot hear, so
//     staleness only ever makes coverage LESS current. It is forgotten when it departs, when a
//     later process of the same name takes its census, or once it has been expired for
//     replaycoverage.ReplicaQuarantine (at the next change to its owner's inventory). A census or
//     departure from an EARLIER process of a replica is refused or ignored, so a late request from
//     a dead process cannot shrink what its successor declared. Every owner the caller requires
//     must have a live replica, or the tenant is not covered.
//   - Stream generation. A proof names its stream and the stream's generation, the broker's
//     creation time for it (replaycoverage.GenerationOf). Attestation and every verdict compare it
//     with what the broker says now, so a stream recreated by any path, hooked or not, withdraws
//     the proofs made against the stream it replaced.
//   - Lifetime. A proof expires ReplayCoverageProofLifetime after it was attested, by the
//     database clock. A bypass the census cannot see (a direct database edit) is bounded by it.
//     A verdict carries ValidUntil, the first moment a proof or replica lease it relied on runs
//     out, which moves no revision: a reader of the verdict checks it as well.
//   - Accounting. A proof names the tenant's accounting generation (replay_quota_accounts),
//     and stops counting when the ledger's own generation moves; it needs no owner to report
//     that. The account must exist, carry a resolved ceiling and belong to the current database
//     epoch, and the proof's source must be a registered, unfenced quota holder of the tenant.
//
// Blocked classes (replaycoverage.BlockedClasses) can never be proven: a tenant with one is
// not covered until the route is retired.
//
// Lock order: the tenant's quota account (if it exists), then its inventory row; tenant
// purge takes the account first as well. Nothing here is activated and replay stays locked
// off; event-sources is the first owner that calls it, through core/replaycoverage's transport.

// ReplayCoverageProofLifetime bounds how long one attestation counts.
const ReplayCoverageProofLifetime = time.Hour

// Blocker reasons, in the order a reader should fix them.
const (
	ReplayCoverageNoInventory     = "no-inventory"
	ReplayCoverageNoAccounting    = "no-accounting"
	ReplayCoverageNoCensus        = "no-census"
	ReplayCoverageReplicaExpired  = "replica-expired"
	ReplayCoverageBlockedClass    = "blocked-class"
	ReplayCoverageClassConflict   = "class-conflict"
	ReplayCoverageUnproven        = "unproven"
	ReplayCoverageExpired         = "expired"
	ReplayCoverageAccountingStale = "accounting-stale"
	ReplayCoverageSourceFenced    = "source-fenced"
	ReplayCoverageStreamGone      = "stream-gone"
	ReplayCoverageStreamRecreated = "stream-recreated"
	ReplayCoverageStreamRewound   = "stream-rewound"
)

var (
	ErrReplayCoverageInvalid         = errors.New("replay coverage request is malformed")
	ErrReplayCoverageStale           = errors.New("replay coverage inventory changed since the attestation was prepared")
	ErrReplayCoverageUnknownRoute    = errors.New("route is not in the tenant's replay coverage inventory")
	ErrReplayCoverageBlocked         = errors.New("route class can never be proven to charge the reading budget")
	ErrReplayCoverageNoCensus        = errors.New("a bypassable route is proven only while a live replica of its owner declares it")
	ErrReplayCoverageNoAccounting    = errors.New("tenant has no current live accounting")
	ErrReplayCoverageAccountingStale = errors.New("attestation names another accounting generation")
	ErrReplayCoverageSource          = errors.New("source is not a registered, unfenced reading quota holder of the tenant")
	ErrReplayCoverageClassConflict   = errors.New("the owner's replicas declare the route with different classes")
	ErrReplayCoverageStreamIdentity  = errors.New("attestation does not describe the stream the broker holds now")
	ErrReplayCoverageNoBroker        = errors.New("replay coverage needs the broker's stream identities")
	// ErrReplayCoverageSuperseded refuses a census from an earlier process of a replica whose
	// later process has already taken one. It is a refusal, not an outage.
	ErrReplayCoverageSuperseded = fmt.Errorf("%w: a later process of this replica has taken its census", ErrReplayCoverageInvalid)
)

// ReplayCoverageInventory is the tenant's inventory revision.
type ReplayCoverageInventory struct {
	TenantId  string    `gorm:"primaryKey;size:128"`
	Revision  int64     `gorm:"not null"`
	UpdatedAt time.Time `gorm:"not null"`
}

func (ReplayCoverageInventory) AuditExempt() bool { return true }

// ReplayCoverageOwner was an owner's latest census, before censuses became per replica
// (ReplayCoverageReplica). Nothing reads or writes it; the table stays because a migration
// created it.
type ReplayCoverageOwner struct {
	TenantId string    `gorm:"primaryKey;size:128"`
	Owner    string    `gorm:"primaryKey;size:64"`
	Revision int64     `gorm:"not null"`
	TakenAt  time.Time `gorm:"not null"`
}

func (ReplayCoverageOwner) AuditExempt() bool { return true }

// ReplayCoverageReplica is one replica's latest census of the tenant's routes, and its lease.
type ReplayCoverageReplica struct {
	TenantId    string    `gorm:"primaryKey;size:128"`
	Owner       string    `gorm:"primaryKey;size:64"`
	Replica     string    `gorm:"primaryKey;size:200"`
	Incarnation int64     `gorm:"not null"`
	Revision    int64     `gorm:"not null"`
	TakenAt     time.Time `gorm:"not null"`
	ExpiresAt   time.Time `gorm:"not null"`
}

func (ReplayCoverageReplica) AuditExempt() bool { return true }

// ReplayCoverageReplicaRoute is one route one replica declares: by its own census, or (Hooked)
// pending from an owner's hook until the replica's census confirms it.
type ReplayCoverageReplicaRoute struct {
	TenantId   string `gorm:"primaryKey;size:128"`
	Owner      string `gorm:"primaryKey;size:64"`
	Replica    string `gorm:"primaryKey;size:200"`
	RouteKey   string `gorm:"primaryKey;size:200"`
	Hooked     bool   `gorm:"primaryKey;not null;default:false"`
	Class      string `gorm:"not null;size:64"`
	Bypassable bool   `gorm:"not null"`
	Binding    string `gorm:"not null;size:200;default:''"`
}

// heldReplica holds an owner's pending declarations while no replica does: a hook made while the
// owner had none, or one whose last holder left before any replica confirmed it. It can never be
// a replica's name (rc.ValidateKey), and it has no lease. The next replica new to the ledger
// takes its declarations.
const heldReplica = "-"

func (ReplayCoverageReplicaRoute) AuditExempt() bool { return true }

// ReplayCoverageRoute is one declared route of the owner: the union of what its replicas
// declare (see the census rules at the top of this file).
type ReplayCoverageRoute struct {
	TenantId   string    `gorm:"primaryKey;size:128"`
	Owner      string    `gorm:"primaryKey;size:64"`
	RouteKey   string    `gorm:"primaryKey;size:200"`
	Class      string    `gorm:"not null;size:64"`
	Bypassable bool      `gorm:"not null"`
	Binding    string    `gorm:"not null;size:200;default:''"`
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
	// StreamGeneration is the broker's (replaycoverage.GenerationOf of the stream's creation
	// time, as replaycoverage.Streams reads it); the ledger compares it with the broker.
	Stream           string
	StreamGeneration int64
	// AccountingGeneration is the tenant's quota account generation the source accounts in.
	AccountingGeneration int64
	// SourceHolder is the registered quota holder (readingquota.Source.ReservationHolder).
	SourceHolder string
	// FirstSequence is the first stream sequence the proof covers. It cannot lie beyond the
	// stream's next sequence.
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
// for a tenant-wide reason; Replica names the replica of a replica-expired one.
type ReplayCoverageBlocker struct {
	Owner    string
	RouteKey string
	Replica  string
	Class    string
	Reason   string
}

// ReplayCoverage is the ledger's verdict for one tenant.
type ReplayCoverage struct {
	// Revision and AccountingGeneration are what the verdict was computed at.
	Revision             int64
	AccountingGeneration int64
	// Current is true exactly when there are no blockers.
	Current bool
	// ValidUntil is, for a current verdict, the first moment (database clock) a proof or a
	// replica lease it relied on runs out; it is zero otherwise. No revision moves then, so a
	// reader that holds on to the verdict checks this as well.
	ValidUntil time.Time
	Blockers   []ReplayCoverageBlocker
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

// advanceReplayCoverage moves the locked inventory to its next revision.
func advanceReplayCoverage(db *gorm.DB, inventory *ReplayCoverageInventory, now time.Time) (int64, error) {
	revision := inventory.Revision + 1
	if err := db.Model(&ReplayCoverageInventory{}).Where("tenant_id = ?", inventory.TenantId).
		Updates(map[string]any{"revision": revision, "updated_at": now}).Error; err != nil {
		return 0, err
	}
	inventory.Revision = revision
	return revision, nil
}

// changeReplayCoverage runs change under the coverage locks and advances the revision.
func (api *Api) changeReplayCoverage(ctx context.Context, change func(db *gorm.DB, revision int64, now time.Time) error) (int64, error) {
	var revision int64
	err := api.PersistInTx(ctx, func(tx *gorm.DB) error {
		inventory, _, now, err := lockReplayCoverage(ctx, tx)
		if err != nil {
			return err
		}
		db := tx.WithContext(ctx)
		if revision, err = advanceReplayCoverage(db, inventory, now); err != nil {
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
		DoUpdates: clause.AssignmentColumns([]string{"class", "bypassable", "binding", "declared_at"}),
	}).Create(&ReplayCoverageRoute{Owner: string(route.Owner), RouteKey: route.Key, Class: string(route.Class),
		Bypassable: route.Bypassable, Binding: route.Binding, DeclaredAt: now}).Error
}

func saveReplicaRoute(db *gorm.DB, replica string, route rc.Route, hooked bool) error {
	return db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "owner"}, {Name: "replica"}, {Name: "route_key"}, {Name: "hooked"}},
		DoUpdates: clause.AssignmentColumns([]string{"class", "bypassable", "binding"}),
	}).Create(&ReplayCoverageReplicaRoute{Owner: string(route.Owner), Replica: replica, RouteKey: route.Key,
		Hooked: hooked, Class: string(route.Class), Bypassable: route.Bypassable, Binding: route.Binding}).Error
}

// leaveReplica forgets a replica that has gone (departed, or reaped), first handing its pending
// declarations that no other replica holds to heldReplica, so a hook no replica has confirmed
// does not leave with its last holder.
func leaveReplica(db *gorm.DB, owner rc.Owner, replica string) error {
	var pending []ReplayCoverageReplicaRoute
	if err := db.Where("owner = ? AND replica = ? AND hooked = ?", string(owner), replica, true).Find(&pending).Error; err != nil {
		return err
	}
	for _, p := range pending {
		var others int64
		if err := db.Model(&ReplayCoverageReplicaRoute{}).Where("owner = ? AND route_key = ? AND hooked = ? AND replica <> ?",
			string(owner), p.RouteKey, true, replica).Count(&others).Error; err != nil {
			return err
		}
		if others != 0 {
			continue
		}
		route := rc.Route{Owner: owner, Key: p.RouteKey, Class: rc.Class(p.Class), Bypassable: p.Bypassable, Binding: p.Binding}
		if err := saveReplicaRoute(db, heldReplica, route, true); err != nil {
			return err
		}
	}
	return forgetReplica(db, owner, replica)
}

// forgetReplica removes one replica's census and its declarations.
func forgetReplica(db *gorm.DB, owner rc.Owner, replica string) error {
	if err := db.Where("owner = ? AND replica = ?", string(owner), replica).Delete(&ReplayCoverageReplicaRoute{}).Error; err != nil {
		return err
	}
	return db.Where("owner = ? AND replica = ?", string(owner), replica).Delete(&ReplayCoverageReplica{}).Error
}

// reapableReplicas names owner's replicas that have been expired for the whole quarantine.
func reapableReplicas(db *gorm.DB, owner rc.Owner, now time.Time) ([]string, error) {
	var names []string
	err := db.Model(&ReplayCoverageReplica{}).Where("owner = ? AND expires_at <= ?", string(owner),
		now.Add(-rc.ReplicaQuarantine)).Pluck("replica", &names).Error
	return names, err
}

// reapReplicas forgets owner's reapable replicas, and reports whether there were any.
func reapReplicas(db *gorm.DB, owner rc.Owner, now time.Time) (bool, error) {
	names, err := reapableReplicas(db, owner, now)
	if err != nil {
		return false, err
	}
	for _, name := range names {
		if err := leaveReplica(db, owner, name); err != nil {
			return false, err
		}
	}
	return len(names) > 0, nil
}

// mergeClasses is the class of a route its replicas declare with classes: a blocked class if
// any replica declares one (the first, in order), otherwise the first.
func mergeClasses(classes []string) string {
	sorted := slices.Clone(classes)
	slices.Sort(sorted)
	for _, class := range sorted {
		if rc.Class(class).Blocked() {
			return class
		}
	}
	return sorted[0]
}

// recomputeOwnerRoutes makes owner's routes the union of what its replicas declare. A route no
// replica declares is retired with its proof; a route whose class or bypassability moved, or
// whose key is in reprove, loses its proof.
func recomputeOwnerRoutes(db *gorm.DB, owner rc.Owner, now time.Time, reprove map[string]bool) error {
	var declared []ReplayCoverageReplicaRoute
	if err := db.Where("owner = ?", string(owner)).Find(&declared).Error; err != nil {
		return err
	}
	type union struct {
		classes    []string
		bindings   []string
		bypassable bool
	}
	merged := map[string]*union{}
	for _, d := range declared {
		u := merged[d.RouteKey]
		if u == nil {
			u = &union{}
			merged[d.RouteKey] = u
		}
		u.classes = append(u.classes, d.Class)
		u.bindings = append(u.bindings, d.Binding)
		u.bypassable = u.bypassable || d.Bypassable
	}
	var existing []ReplayCoverageRoute
	if err := db.Where("owner = ?", string(owner)).Find(&existing).Error; err != nil {
		return err
	}
	known := make(map[string]ReplayCoverageRoute, len(existing))
	for _, route := range existing {
		known[route.RouteKey] = route
		if merged[route.RouteKey] != nil {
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
	keys := make([]string, 0, len(merged))
	for key := range merged {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		u := merged[key]
		route := rc.Route{Owner: owner, Key: key, Class: rc.Class(mergeClasses(u.classes)), Bypassable: u.bypassable,
			Binding: slices.Min(u.bindings)}
		previous, had := known[key]
		if had && !reprove[key] && previous.Class == string(route.Class) && previous.Bypassable == route.Bypassable &&
			previous.Binding == route.Binding {
			continue
		}
		if err := dropRouteProofs(db, owner, key); err != nil {
			return err
		}
		if err := saveRoute(db, route, now); err != nil {
			return err
		}
	}
	return nil
}

// InvalidateReplayCoverageRoute declares route as it will be after a change to the route, its
// class or its credential binding, and drops the route's proof. The owner calls it BEFORE
// making the change and makes the change only if it succeeds. The declaration speaks for every
// replica of the owner. It returns the new revision.
func (api *Api) InvalidateReplayCoverageRoute(ctx context.Context, route rc.Route) (int64, error) {
	if err := route.Validate(); err != nil {
		return 0, err
	}
	return api.changeReplayCoverage(ctx, func(db *gorm.DB, _ int64, now time.Time) error {
		if err := dropRouteProofs(db, route.Owner, route.Key); err != nil {
			return err
		}
		var replicas []string
		if err := db.Model(&ReplayCoverageReplica{}).Where("owner = ?", string(route.Owner)).
			Pluck("replica", &replicas).Error; err != nil {
			return err
		}
		// A declaration held for no replica is replaced too; with no replica at all, it is held
		// for the owner's next one.
		var held int64
		if err := db.Model(&ReplayCoverageReplicaRoute{}).Where("owner = ? AND replica = ? AND route_key = ?",
			string(route.Owner), heldReplica, route.Key).Count(&held).Error; err != nil {
			return err
		}
		if len(replicas) == 0 || held != 0 {
			replicas = append(replicas, heldReplica)
		}
		for _, replica := range replicas {
			if err := saveReplicaRoute(db, replica, route, true); err != nil {
				return err
			}
		}
		return recomputeOwnerRoutes(db, route.Owner, now, map[string]bool{route.Key: true})
	})
}

// RetireReplayCoverageRoute withdraws a route's proof and clears every pending declaration of it,
// and removes the route unless a replica's census still declares it (then it stays, unproven,
// until that replica's census stops listing it). The owner calls it BEFORE it removes the route.
func (api *Api) RetireReplayCoverageRoute(ctx context.Context, owner rc.Owner, key string) (int64, error) {
	if err := (rc.Route{Owner: owner, Key: key, Class: rc.ClassNoSourceCapability}).Validate(); err != nil {
		return 0, err
	}
	return api.changeReplayCoverage(ctx, func(db *gorm.DB, _ int64, now time.Time) error {
		if err := dropRouteProofs(db, owner, key); err != nil {
			return err
		}
		if err := db.Where("owner = ? AND route_key = ? AND hooked = ?", string(owner), key, true).
			Delete(&ReplayCoverageReplicaRoute{}).Error; err != nil {
			return err
		}
		var declared int64
		if err := db.Model(&ReplayCoverageReplicaRoute{}).Where("owner = ? AND route_key = ?", string(owner), key).
			Count(&declared).Error; err != nil {
			return err
		}
		if declared != 0 {
			// What the censuses still declare may be another class than the pending one was.
			return recomputeOwnerRoutes(db, owner, now, nil)
		}
		return db.Where("owner = ? AND route_key = ?", string(owner), key).Delete(&ReplayCoverageRoute{}).Error
	})
}

// InvalidateReplayCoverageStream drops every proof on stream, whichever owner attested it,
// before the stream is recreated or its generation otherwise changes. A recreate that skips it
// still withdraws the proofs (the ledger compares every proof's generation with the broker);
// calling it moves the revision at the change.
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

// censusDeclarations is what replica declares after a census listing listed: the listed routes,
// and every pending declaration it holds (or, new to the ledger, inherits) that the census does
// not confirm. inherit adds the owner's pending declarations its other replicas hold, and those
// heldReplica holds (which the caller then removes: this replica holds them now). A census
// confirms a pending declaration only by listing the route exactly so, binding included.
func censusDeclarations(db *gorm.DB, owner rc.Owner, replica string, listed map[string]rc.Route, inherit bool) ([]ReplayCoverageReplicaRoute, error) {
	var pending []ReplayCoverageReplicaRoute
	if err := db.Where("owner = ? AND replica = ? AND hooked = ?", string(owner), replica, true).Find(&pending).Error; err != nil {
		return nil, err
	}
	if inherit {
		var others []ReplayCoverageReplicaRoute
		if err := db.Where("owner = ? AND replica <> ? AND hooked = ?", string(owner), replica, true).
			Order("replica").Find(&others).Error; err != nil {
			return nil, err
		}
		for _, o := range others {
			if !slices.ContainsFunc(pending, func(p ReplayCoverageReplicaRoute) bool { return p.RouteKey == o.RouteKey }) {
				pending = append(pending, o)
			}
		}
	}
	out := make([]ReplayCoverageReplicaRoute, 0, len(listed)+len(pending))
	for _, route := range listed {
		out = append(out, ReplayCoverageReplicaRoute{Owner: string(owner), Replica: replica, RouteKey: route.Key,
			Class: string(route.Class), Bypassable: route.Bypassable, Binding: route.Binding})
	}
	for _, p := range pending {
		if route, ok := listed[p.RouteKey]; ok && string(route.Class) == p.Class && route.Bypassable == p.Bypassable &&
			route.Binding == p.Binding {
			continue // confirmed
		}
		out = append(out, ReplayCoverageReplicaRoute{Owner: string(owner), Replica: replica, RouteKey: p.RouteKey,
			Hooked: true, Class: p.Class, Bypassable: p.Bypassable, Binding: p.Binding})
	}
	sortDeclarations(out)
	return out, nil
}

func sortDeclarations(d []ReplayCoverageReplicaRoute) {
	slices.SortFunc(d, func(a, b ReplayCoverageReplicaRoute) int {
		if c := cmp.Compare(a.RouteKey, b.RouteKey); c != 0 {
			return c
		}
		if a.Hooked == b.Hooked {
			return 0
		}
		if a.Hooked {
			return 1
		}
		return -1
	})
}

// replicaDeclaresExactly reports whether replica's stored declarations are exactly want.
func replicaDeclaresExactly(db *gorm.DB, owner rc.Owner, replica string, want []ReplayCoverageReplicaRoute) (bool, error) {
	var stored []ReplayCoverageReplicaRoute
	if err := db.Where("owner = ? AND replica = ?", string(owner), replica).Find(&stored).Error; err != nil {
		return false, err
	}
	if len(stored) != len(want) {
		return false, nil
	}
	sortDeclarations(stored)
	for i, s := range stored {
		w := want[i]
		if s.RouteKey != w.RouteKey || s.Hooked != w.Hooked || s.Class != w.Class || s.Bypassable != w.Bypassable ||
			s.Binding != w.Binding {
			return false, nil
		}
	}
	return true, nil
}

// CensusReplayCoverage replaces the route set replica declares for the tenant and renews its
// lease. See the census and lease rules at the top of this file. It returns the tenant's
// revision, which a pure renewal leaves where it was.
func (api *Api) CensusReplayCoverage(ctx context.Context, owner rc.Owner, replica rc.Replica, routes []rc.Route) (int64, error) {
	if !owner.Valid() {
		return 0, fmt.Errorf("%w: unknown owner %q", ErrReplayCoverageInvalid, owner)
	}
	if err := replica.Validate(); err != nil {
		return 0, err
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
	var revision int64
	err := api.PersistInTx(ctx, func(tx *gorm.DB) error {
		inventory, _, now, err := lockReplayCoverage(ctx, tx)
		if err != nil {
			return err
		}
		db := tx.WithContext(ctx)
		var held ReplayCoverageReplica
		found := db.Where("owner = ? AND replica = ?", string(owner), replica.Name).Limit(1).Find(&held)
		if found.Error != nil {
			return found.Error
		}
		had := found.RowsAffected != 0
		if had && held.Incarnation > replica.Incarnation {
			return ErrReplayCoverageSuperseded
		}
		live := had && held.Incarnation == replica.Incarnation && now.Before(held.ExpiresAt)
		// A process the ledger has not held before takes the owner's pending declarations.
		inherit := !had || held.Incarnation != replica.Incarnation
		declarations, err := censusDeclarations(db, owner, replica.Name, listed, inherit)
		if err != nil {
			return err
		}
		if live {
			same, err := replicaDeclaresExactly(db, owner, replica.Name, declarations)
			if err != nil {
				return err
			}
			reapable, err := reapableReplicas(db, owner, now)
			if err != nil {
				return err
			}
			if same && len(reapable) == 0 {
				revision = inventory.Revision
				return db.Model(&ReplayCoverageReplica{}).Where("owner = ? AND replica = ?", string(owner), replica.Name).
					Update("expires_at", now.Add(rc.ReplicaLease)).Error
			}
		}
		if revision, err = advanceReplayCoverage(db, inventory, now); err != nil {
			return err
		}
		if _, err := reapReplicas(db, owner, now); err != nil {
			return err
		}
		if err := forgetReplica(db, owner, replica.Name); err != nil {
			return err
		}
		if err := db.Create(&ReplayCoverageReplica{Owner: string(owner), Replica: replica.Name,
			Incarnation: replica.Incarnation, Revision: revision, TakenAt: now,
			ExpiresAt: now.Add(rc.ReplicaLease)}).Error; err != nil {
			return err
		}
		// A new process (or one whose lease lapsed) proves its bypassable routes again: the
		// change that matters to them happened before it could call anything.
		reprove := map[string]bool{}
		for _, d := range declarations {
			if err := db.Create(&d).Error; err != nil {
				return err
			}
		}
		if inherit {
			// This replica holds what was held for the owner's next replica now.
			if err := db.Where("owner = ? AND replica = ?", string(owner), heldReplica).
				Delete(&ReplayCoverageReplicaRoute{}).Error; err != nil {
				return err
			}
		}
		for _, route := range routes {
			if route.Bypassable && !live {
				reprove[route.Key] = true
			}
		}
		return recomputeOwnerRoutes(db, owner, now, reprove)
	})
	if err != nil {
		return 0, err
	}
	return revision, nil
}

// DepartReplayCoverage withdraws replica's census once it has stopped serving: the routes no
// other replica declares leave the inventory. A departure from an earlier process than the one
// the ledger holds changes nothing but the revision.
func (api *Api) DepartReplayCoverage(ctx context.Context, owner rc.Owner, replica rc.Replica) (int64, error) {
	if !owner.Valid() {
		return 0, fmt.Errorf("%w: unknown owner %q", ErrReplayCoverageInvalid, owner)
	}
	if err := replica.Validate(); err != nil {
		return 0, err
	}
	return api.changeReplayCoverage(ctx, func(db *gorm.DB, _ int64, now time.Time) error {
		var held ReplayCoverageReplica
		found := db.Where("owner = ? AND replica = ?", string(owner), replica.Name).Limit(1).Find(&held)
		if found.Error != nil {
			return found.Error
		}
		departed := found.RowsAffected != 0 && held.Incarnation <= replica.Incarnation
		if departed {
			if err := leaveReplica(db, owner, replica.Name); err != nil {
				return err
			}
		}
		reaped, err := reapReplicas(db, owner, now)
		if err != nil {
			return err
		}
		if !departed && !reaped {
			return nil
		}
		return recomputeOwnerRoutes(db, owner, now, nil)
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

// declaredBy returns the replicas of owner that declare key, with the class each declares.
func declaredBy(db *gorm.DB, owner, key string) ([]ReplayCoverageReplicaRoute, error) {
	var declared []ReplayCoverageReplicaRoute
	err := db.Where("owner = ? AND route_key = ?", owner, key).Find(&declared).Error
	return declared, err
}

// liveReplicaDeclares reports whether a replica among declared holds a live lease.
func liveReplicaDeclares(db *gorm.DB, owner string, declared []ReplayCoverageReplicaRoute, now time.Time) (bool, error) {
	if len(declared) == 0 {
		return false, nil
	}
	names := make([]string, 0, len(declared))
	for _, d := range declared {
		names = append(names, d.Replica)
	}
	var live int64
	err := db.Model(&ReplayCoverageReplica{}).Where("owner = ? AND replica IN ? AND expires_at > ?", owner, names, now).
		Count(&live).Error
	return live > 0, err
}

// AttestReplayCoverage records the proof for one route. It is refused unless the broker holds
// the named stream at the named generation (read through streams), the inventory is still at the
// attestation's revision, the route is declared, of a provable class its replicas agree on and,
// if bypassable, declared by a live replica, live accounting is current at the named generation,
// and the source is bound. Proofs on the same stream at a generation the broker no longer holds
// are withdrawn (the revision moves, and the attestation is refused as stale, to be prepared
// again).
func (api *Api) AttestReplayCoverage(ctx context.Context, streams rc.Streams, a ReplayCoverageAttestation) error {
	if err := a.validate(); err != nil {
		return err
	}
	if streams == nil {
		return ErrReplayCoverageNoBroker
	}
	identity, err := streams.StreamIdentity(ctx, a.Stream)
	switch {
	case errors.Is(err, rc.ErrStreamGone):
		return fmt.Errorf("%w: %w", ErrReplayCoverageStreamIdentity, err)
	case err != nil:
		return err
	case identity.Generation != a.StreamGeneration:
		return fmt.Errorf("%w: stream %s is at generation %d, not %d", ErrReplayCoverageStreamIdentity,
			a.Stream, identity.Generation, a.StreamGeneration)
	case a.FirstSequence-1 > identity.LastSequence:
		return fmt.Errorf("%w: stream %s has not reached sequence %d", ErrReplayCoverageStreamIdentity,
			a.Stream, a.FirstSequence-1)
	}
	withdrew := false
	err = api.PersistInTx(ctx, func(tx *gorm.DB) error {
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
		declared, err := declaredBy(db, string(a.Owner), a.RouteKey)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(declared, func(d ReplayCoverageReplicaRoute) bool {
			return d.Class != route.Class || d.Binding != route.Binding
		}) {
			return ErrReplayCoverageClassConflict
		}
		if route.Bypassable {
			live, err := liveReplicaDeclares(db, string(a.Owner), declared, now)
			if err != nil {
				return err
			}
			if !live {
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
		// The broker holds the stream at a.StreamGeneration, so a proof on it at any other
		// generation describes a stream that no longer exists.
		dead := db.Where("stream = ? AND stream_generation <> ?", a.Stream, a.StreamGeneration).Delete(&ReplayCoverageProof{})
		if dead.Error != nil {
			return dead.Error
		}
		if dead.RowsAffected != 0 {
			withdrew = true
			_, err := advanceReplayCoverage(db, inventory, now)
			return err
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
	if err != nil {
		return err
	}
	if withdrew {
		return fmt.Errorf("%w: proofs on stream %s at an earlier generation were withdrawn", ErrReplayCoverageStale, a.Stream)
	}
	return nil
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

// ReplayCoverage computes the tenant's verdict. required names the owners that must have a live
// replica (the enabled route owners); routes declared by any owner count either way. It reads the
// inventory under the inventory row's share lock, so no invalidation commits while it reads, and
// then asks the broker (streams) for the current generation of every stream a counted proof names.
func (api *Api) ReplayCoverage(ctx context.Context, streams rc.Streams, required []rc.Owner) (ReplayCoverage, error) {
	var verdict ReplayCoverage
	if err := validRequiredOwners(required); err != nil {
		return verdict, err
	}
	if streams == nil {
		return verdict, ErrReplayCoverageNoBroker
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return verdict, core.ErrNoTenant
	}
	block := func(b ReplayCoverageBlocker) { verdict.Blockers = append(verdict.Blockers, b) }
	var counted []ReplayCoverageProof
	var validUntil time.Time
	until := func(t time.Time) {
		if validUntil.IsZero() || t.Before(validUntil) {
			validUntil = t
		}
	}
	err := api.PersistInTx(ctx, func(tx *gorm.DB) error {
		db := tx.WithContext(ctx)
		var inventory ReplayCoverageInventory
		found := db.Clauses(clause.Locking{Strength: "SHARE"}).Where("tenant_id = ?", tenant).Limit(1).Find(&inventory)
		if found.Error != nil {
			return found.Error
		}
		if found.RowsAffected == 0 {
			block(ReplayCoverageBlocker{Reason: ReplayCoverageNoInventory})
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
			block(ReplayCoverageBlocker{Reason: ReplayCoverageNoAccounting})
		}
		now, err := replayQuotaClock(db)
		if err != nil {
			return err
		}

		var replicas []ReplayCoverageReplica
		if err := db.Find(&replicas).Error; err != nil {
			return err
		}
		liveOwners := map[string]bool{}
		for _, replica := range replicas {
			if now.Before(replica.ExpiresAt) {
				liveOwners[replica.Owner] = true
				until(replica.ExpiresAt)
				continue
			}
			block(ReplayCoverageBlocker{Owner: replica.Owner, Replica: replica.Replica, Reason: ReplayCoverageReplicaExpired})
		}
		for _, owner := range required {
			if !liveOwners[string(owner)] {
				block(ReplayCoverageBlocker{Owner: string(owner), Reason: ReplayCoverageNoCensus})
			}
		}

		var declared []ReplayCoverageReplicaRoute
		if err := db.Find(&declared).Error; err != nil {
			return err
		}
		classes := map[[2]string]map[string]bool{}
		for _, d := range declared {
			key := [2]string{d.Owner, d.RouteKey}
			if classes[key] == nil {
				classes[key] = map[string]bool{}
			}
			// A binding the replicas disagree on conflicts like a class does.
			classes[key][d.Class+"|"+d.Binding] = true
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
			at := func(reason string) ReplayCoverageBlocker {
				return ReplayCoverageBlocker{Owner: route.Owner, RouteKey: route.RouteKey, Class: route.Class, Reason: reason}
			}
			if !rc.Class(route.Class).Provable() {
				block(at(ReplayCoverageBlockedClass))
				continue
			}
			if len(classes[[2]string{route.Owner, route.RouteKey}]) > 1 {
				block(at(ReplayCoverageClassConflict))
				continue
			}
			proof, ok := proven[[2]string{route.Owner, route.RouteKey}]
			switch {
			case !ok:
				block(at(ReplayCoverageUnproven))
				continue
			case !now.Before(proof.ExpiresAt):
				block(at(ReplayCoverageExpired))
				continue
			case proof.AccountingGeneration != account.Generation:
				block(at(ReplayCoverageAccountingStale))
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
				block(at(ReplayCoverageSourceFenced))
				continue
			}
			until(proof.ExpiresAt)
			counted = append(counted, proof)
		}
		return nil
	})
	if err != nil {
		return ReplayCoverage{}, err
	}
	if err := checkProofStreams(ctx, streams, counted, block); err != nil {
		return ReplayCoverage{}, err
	}
	slices.SortFunc(verdict.Blockers, func(a, b ReplayCoverageBlocker) int {
		return cmp.Or(cmp.Compare(a.Owner, b.Owner), cmp.Compare(a.RouteKey, b.RouteKey),
			cmp.Compare(a.Replica, b.Replica), cmp.Compare(a.Reason, b.Reason))
	})
	verdict.Current = len(verdict.Blockers) == 0
	if verdict.Current {
		verdict.ValidUntil = validUntil
	}
	return verdict, nil
}

// checkProofStreams compares every counted proof's stream with what the broker says it is now.
// It runs after the verdict's transaction, so no lock waits on the broker; an answer it cannot
// read is an error, never a pass.
func checkProofStreams(ctx context.Context, streams rc.Streams, proofs []ReplayCoverageProof, block func(ReplayCoverageBlocker)) error {
	type answer struct {
		identity rc.StreamIdentity
		gone     bool
	}
	answers := map[string]answer{}
	for _, proof := range proofs {
		got, seen := answers[proof.Stream]
		if !seen {
			identity, err := streams.StreamIdentity(ctx, proof.Stream)
			switch {
			case errors.Is(err, rc.ErrStreamGone):
				got = answer{gone: true}
			case err != nil:
				return fmt.Errorf("replay coverage: reading stream %s from the broker: %w", proof.Stream, err)
			default:
				got = answer{identity: identity}
			}
			answers[proof.Stream] = got
		}
		reason := ""
		switch {
		case got.gone:
			reason = ReplayCoverageStreamGone
		case got.identity.Generation != proof.StreamGeneration:
			reason = ReplayCoverageStreamRecreated
		case proof.FirstSequence-1 > got.identity.LastSequence:
			reason = ReplayCoverageStreamRewound
		}
		if reason != "" {
			block(ReplayCoverageBlocker{Owner: proof.Owner, RouteKey: proof.RouteKey, Reason: reason})
		}
	}
	return nil
}
