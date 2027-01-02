// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"

	"github.com/devicechain-io/dc-device-management/internal/selector"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// This file implements the ADR-062 S2 membership subsystem inside device-management:
// the maintenance of the entity_group_membership read-model + the entity_group_facet_ref
// reverse index. It has four entry points:
//
//   - RegisterGroupVersionForScoping / DeregisterGroupVersionForScoping — enroll or GC a
//     frozen group@version (called by S4 when a rule first references / last un-references
//     it): extract the frozen selector's facet keys into the reverse index and backfill the
//     read-model with a set query.
//   - recomputeMembershipForAttr — the incremental hook the attribute set/delete path
//     calls: re-evaluate the one changed entity against exactly the group@versions whose
//     selector references the changed facet key (reverse-index bounded), upserting/deleting
//     its membership rows.
//   - enrollNewEntitiesOnTx - the create hook for selectors matching no attributes.
//   - MembershipsForEntity — the hot read the resolver (S3) stamps onto an event.
//
// Everything runs against the FROZEN version selector (EntityGroupVersion.Selector), never
// the group's live draft — a rule's target set must not drift under a draft edit. CLIENT
// (device-reported) attributes are structurally excluded: the lowering pins facets to
// SHARED, so recompute only ever fires on SHARED writes.

// membershipScopeEligible reports whether an attribute write can affect group membership:
// its family must be anchor-able (device/area/customer/asset — the families a group
// collects and the resolver anchors) and its scope must be SHARED (the only scope the
// selector lowering reads; a CLIENT attribute can never change membership, the ADR-062
// security invariant). It is the recompute-hook analogue of dynamicThresholdEligible.
func membershipScopeEligible(entityType, scope string) bool {
	if !ValidGroupMemberType(entity.Type(entityType)) {
		return false
	}
	return AttributeScope(scope) == AttributeScopeShared
}

// isMemberBySelector tests whether one entity satisfies an explicit (frozen) selector
// source — the single-entity membership test off the FROZEN version's selector, distinct
// from IsGroupMember which uses a group's live draft. It mirrors IsGroupMember's dynamic
// branch but takes the selector text explicitly (so a caller evaluates the version a rule
// pinned, not the current draft) and runs the count on the caller's db handle (a tx during
// same-txn recompute). lowerSelectorSource executes no query — it reads the dialect for the
// numeric cast and returns the SQL string — so passing api.RDB.DB(ctx) there while running
// the actual count on db is correct.
func (api *Api) isMemberBySelector(ctx context.Context, db *gorm.DB, memberType, source string, entityId uint) (bool, error) {
	frag, args, table, err := api.lowerSelectorSource(ctx, memberType, source)
	if err != nil {
		return false, err
	}
	memberModel, _, _ := memberModelAndTable(memberType)
	var count int64
	err = db.Model(memberModel).
		Where(table+".id = ?", entityId).
		Where(frag, args...).
		Limit(1).Count(&count).Error
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

// lockMembershipFamily takes a transaction-scoped exclusive advisory lock keyed on
// (tenant, memberType), excluding all other membership maintenance for that family.
// Group-level work and non-device writers use this mode. This makes same-txn
// recompute actually diverge-free: same-txn alone is not serializable, so two concurrent
// writes to DIFFERENT facets of the same entity — or a write racing a Register — could
// write-skew the read-model into a permanent stale/missed membership (there is no reconcile
// sweep). Serializing per family forces the second writer to re-evaluate against the first's
// committed state. It is Postgres-only (pg_advisory_xact_lock auto-releases at commit);
// under sqlite (tests) the single writer already serializes, so it is a no-op.
//
// CORRECTNESS DEPENDS ON READ COMMITTED (Postgres's default): the serialization argument
// relies on each statement taking a FRESH snapshot after the lock is acquired, so a
// transaction that blocks behind the lock then sees the holder's committed writes. Under
// REPEATABLE READ / SERIALIZABLE the blocked transaction's snapshot predates the lock wait and
// the skew reopens silently — do NOT raise default_transaction_isolation for these connections
// without revisiting recomputeMembershipForAttr and registerGroupVersionOnTx.
//
// Device writers use the same key in shared mode, only after K_dev; different
// devices can then proceed together, while writers of the same device serialize
// on K_dev. Both modes precede the reverse-index read, even without scoped groups.
func (api *Api) lockMembershipFamily(ctx context.Context, tx *gorm.DB, memberType string) error {
	return api.lockMembershipFamilySQL(ctx, tx, memberType, "SELECT pg_advisory_xact_lock(?)")
}

func (api *Api) lockMembershipFamilySQL(ctx context.Context, tx *gorm.DB, memberType, sql string) error {
	// Family before claims: a transaction that already holds the control claims lock may only
	// re-take a family it held first (api_control_claims.go).
	if err := controlClaimLockOrderOK(tx, memberType); err != nil {
		return err
	}
	if tx.Dialector.Name() != "postgres" {
		return nil
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return core.ErrNoTenant
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(tenant + "\x00" + memberType))
	key := int64(h.Sum64())
	// Each mode is its own literal statement so the raw-SQL guard can read it statically.
	switch sql {
	case "SELECT pg_advisory_xact_lock(?)":
		return tx.Exec("SELECT pg_advisory_xact_lock(?)", key).Error
	case "SELECT pg_advisory_xact_lock_shared(?)":
		return tx.Exec("SELECT pg_advisory_xact_lock_shared(?)", key).Error
	default:
		return fmt.Errorf("membership family lock: unknown lock statement %q", sql)
	}
}

// membershipWriterLockSQL asserts the owner protocol before selecting shared mode.
// A missing/wrong owner is a programming error, never an exclusive-mode fallback.
// Check even on SQLite, so the protocol cannot disappear from unit coverage.
func membershipWriterLockSQL(tx *gorm.DB, memberType string, entityID uint) (string, error) {
	if memberType != string(entity.TypeDevice) {
		return "SELECT pg_advisory_xact_lock(?)", nil
	}
	if err := assertMembershipDeviceOwner(tx, entityID); err != nil {
		return "", err
	}
	return "SELECT pg_advisory_xact_lock_shared(?)", nil
}

func assertMembershipDeviceOwner(tx *gorm.DB, id uint) error {
	missing := fmt.Errorf("shared membership family lock requires K_dev for device %d on this transaction", id)
	if tx == nil || tx.Statement == nil {
		return missing
	}
	if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok {
		return missing
	}
	state, _ := tx.Statement.Context.Value(attributeTxContextKey{}).(*attributeTxState)
	writerHeld := state != nil && state.locked && state.owner == id && state.pool == tx.Statement.ConnPool
	created, ok := tx.Statement.Context.Value(createdDeviceMembershipOwnerKey{}).(createdDeviceMembershipOwner)
	creatorHeld := ok && created.id == id && created.pool == tx.Statement.ConnPool
	if !writerHeld && !creatorHeld {
		return missing
	}
	// ROLLBACK TO SAVEPOINT can release K_dev without undoing the Go state. The owner
	// setting is set right after K_dev is granted and reverts with it, so read that rather
	// than pg_locks: the view copies the whole lock table under every lock-partition lock,
	// a server-wide stall paid on each write that this lock mode exists to speed up.
	if tx.Dialector.Name() == "postgres" {
		var held bool
		if err := tx.Raw("SELECT COALESCE(current_setting('"+deviceOwnerSetting+"', true), '') = CAST(CAST(? AS bigint) AS text)", id).Scan(&held).Error; err != nil {
			return err
		}
		if !held {
			return missing
		}
	}
	return nil
}

func (api *Api) lockMembershipWriterFamily(ctx context.Context, tx *gorm.DB, memberType string, id uint) error {
	sql, err := membershipWriterLockSQL(tx, memberType, id)
	if err != nil {
		return err
	}
	return api.lockMembershipFamilySQL(ctx, tx, memberType, sql)
}

// membersMatchingFrozenOnTx resolves the full member set of a frozen version's selector on
// the given transaction (so a Register's backfill reads under its family lock). It lowers
// the FROZEN selector text — exactly what the pinned version matches — to the indexed
// predicate and reads every matching id/token in one query. It is an internal admin-time
// backfill (rule arming), so it is not externally paginated; the family lock bounds
// concurrency.
func (api *Api) membersMatchingFrozenOnTx(ctx context.Context, tx *gorm.DB, frozen *EntityGroupVersion) ([]EntityMember, error) {
	frag, args, table, err := api.lowerSelectorSource(ctx, frozen.MemberType, frozen.Selector)
	if err != nil {
		return nil, err
	}
	memberModel, _, _ := memberModelAndTable(frozen.MemberType)
	members := make([]EntityMember, 0)
	err = tx.Model(memberModel).Where(frag, args...).
		Select(table+".id", table+".token").Order(table + ".id").Find(&members).Error
	if err != nil {
		return nil, err
	}
	return members, nil
}

// RegisterGroupVersionForScoping enrolls a frozen group@version for membership maintenance:
// it extracts the frozen selector's facet keys into the reverse index and backfills the
// read-model with an authoritative set query, so the group@v is fully materialized. It is
// idempotent — re-registering an already-enrolled group@v rebuilds it — and rejects a static
// or unpublished-version reference (only a published dynamic group@version is scopeable). The
// whole enrollment — the family lock, the reverse-index rebuild, the backfill read, and the
// membership insert — runs in ONE transaction so a partial backfill can never leave a
// half-populated read-model, and a concurrent recompute cannot interleave (it blocks on the
// same family lock). This is the standalone (whole-transaction) form; the S4 publish/rollback
// path composes the read-model reconcile into its own txn via registerGroupVersionOnTx and
// owns the refcount that decides register-vs-deregister (reconcileEnrollmentOnTx), so this
// wrapper is an admin/test entry point and does NOT itself consult a reference count.
func (api *Api) RegisterGroupVersionForScoping(ctx context.Context, groupToken string, version int32) error {
	group, frozen, keys, err := api.loadGroupVersionForScoping(ctx, api.RDB.DB(ctx), groupToken, version)
	if err != nil {
		return err
	}
	var evictIds []uint
	db := api.RDB.DB(ctx)
	err = db.Transaction(func(tx *gorm.DB) error {
		evictIds, err = api.registerGroupVersionOnTx(ctx, tx, group, frozen, keys)
		return err
	}, attributeActivationTx(db, attributeClaimsEnabled && frozen.MemberType == "device")...)
	if err != nil {
		return err
	}
	// Evict the backfilled members' membership caches post-commit so the resolver stamps
	// the newly-materialized memberships (the ADR-062 arming visibility invariant), and the
	// tenant's scoped-groups-exist gate so the resolver stops short-circuiting.
	api.evictMemberships(ctx, frozen.MemberType, evictIds)
	api.evictScopedGroupsExist(ctx)
	return nil
}

// loadGroupVersionForScoping resolves a (groupToken, version) to the group, its frozen
// version, and the frozen selector's referenced facet keys — the immutable inputs a
// registration needs. It rejects a static-group reference (only a dynamic group is
// scopeable) and fails closed if the group or version is absent. It runs on the caller's db
// handle: a reconcile INSIDE the publish/rollback transaction passes its tx (so the reads
// share that connection + the family advisory lock it already holds, rather than borrowing a
// second pool connection mid-transaction); the standalone path passes the plain handle. The
// tenant callback applies identically to either. The group's mode and the frozen version are
// effectively immutable, so which snapshot the reads see does not affect correctness.
func (api *Api) loadGroupVersionForScoping(ctx context.Context, db *gorm.DB, groupToken string, version int32) (*EntityGroup, *EntityGroupVersion, []string, error) {
	var group EntityGroup
	if err := db.Where("token = ?", groupToken).First(&group).Error; err != nil {
		return nil, nil, nil, err
	}
	if MembershipMode(group.MembershipMode) != MembershipDynamic {
		return nil, nil, nil, fmt.Errorf("only a dynamic entity group can be scoped (group %q is %q)", groupToken, group.MembershipMode)
	}
	var frozen EntityGroupVersion
	if err := db.Where("entity_group_id = ? AND version = ?", group.ID, version).First(&frozen).Error; err != nil {
		return nil, nil, nil, err
	}
	// Compile the frozen selector to extract its referenced facet keys. It already
	// cleared the publish gate, so this cannot reject; compile is how Keys() is reached.
	sel, err := selector.Compile(frozen.Selector, frozen.MemberType)
	if err != nil {
		return nil, nil, nil, err
	}
	return &group, &frozen, sel.Keys(), nil
}

// registerGroupVersionOnTx is the transaction body of a registration: it (re)builds the
// reverse-index + read-model rows for one frozen group@v under the family lock, returning
// the entity ids whose membership cache must be evicted post-commit (both prior and new
// members). It runs on a caller-provided tx so the S4 publish/rollback path can enroll a
// group@v in the SAME transaction that flips a profile's active version (ADR-062 arming: the
// read-model and the version that makes a scoped rule live commit atomically, so a rule can
// never go live against a half-built read-model). RegisterGroupVersionForScoping wraps it in
// its own transaction for the standalone admin/test path; the caller owns eviction.
func (api *Api) registerGroupVersionOnTx(ctx context.Context, tx *gorm.DB, group *EntityGroup, frozen *EntityGroupVersion, keys []string) ([]uint, error) {
	// Serialize against every concurrent recompute (and other Register) of this family
	// so the backfill snapshot below cannot be raced into a permanent hole.
	if err := api.lockMembershipFamily(ctx, tx, frozen.MemberType); err != nil {
		return nil, err
	}
	// Rebuild is register-idempotent: clear any prior enrollment for this exact
	// group@v, then re-insert. Scoped to (group_id, selector_version) so a different
	// version's rows are untouched. Hard-delete (Unscoped): these are derived rows whose
	// unique indexes exclude deleted_at, so a soft-delete tombstone would collide with
	// the re-insert below.
	if err := tx.Unscoped().Where("group_id = ? AND selector_version = ?", group.ID, frozen.Version).
		Delete(&EntityGroupFacetRef{}).Error; err != nil {
		return nil, err
	}
	// Collect the PRIOR members before wiping them, so a re-register that drops a
	// no-longer-matching entity evicts its (now stale-positive) cache too — not only the
	// new member set (the wipe exists precisely to correct drift).
	var evictIds []uint
	var prior []EntityGroupMembership
	if err := tx.Where("group_id = ? AND selector_version = ?", group.ID, frozen.Version).Find(&prior).Error; err != nil {
		return nil, err
	}
	for _, m := range prior {
		evictIds = append(evictIds, m.EntityId)
	}
	if err := tx.Unscoped().Where("group_id = ? AND selector_version = ?", group.ID, frozen.Version).
		Delete(&EntityGroupMembership{}).Error; err != nil {
		return nil, err
	}
	for _, k := range keys {
		ref := &EntityGroupFacetRef{
			FacetKey:        k,
			MemberType:      frozen.MemberType,
			GroupId:         group.ID,
			SelectorVersion: frozen.Version,
			GroupToken:      group.Token,
		}
		if err := tx.Create(ref).Error; err != nil {
			return nil, err
		}
	}
	sel, err := selector.Compile(frozen.Selector, frozen.MemberType)
	if err != nil {
		return nil, err
	}
	matchesEmpty, err := sel.MatchesEmpty()
	if err != nil {
		return nil, err
	}
	if matchesEmpty {
		ref := &EntityGroupFacetRef{
			FacetKey: createEnrollFacetKey, MemberType: frozen.MemberType,
			GroupId: group.ID, SelectorVersion: frozen.Version, GroupToken: group.Token,
		}
		// Also safe if a selector explicitly references the reserved key itself.
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(ref).Error; err != nil {
			return nil, err
		}
	}
	// Backfill under the lock: read the full member set on the tx, then batch-insert.
	members, err := api.membersMatchingFrozenOnTx(ctx, tx, frozen)
	if err != nil {
		return nil, err
	}
	if frozen.MemberType == "device" && len(members) > 0 {
		if err := api.guardHeldJoin(tx, controlGroupScopeRef(group.Token, frozen.Version)); err != nil {
			return nil, err
		}
	}
	rows := make([]EntityGroupMembership, 0, len(members))
	for _, m := range members {
		rows = append(rows, EntityGroupMembership{
			EntityType:      frozen.MemberType,
			EntityId:        m.Id,
			GroupId:         group.ID,
			SelectorVersion: frozen.Version,
			GroupToken:      group.Token,
		})
		evictIds = append(evictIds, m.Id)
	}
	if len(rows) > 0 {
		if err := tx.CreateInBatches(rows, 200).Error; err != nil {
			return nil, err
		}
	}
	return evictIds, nil
}

// DeregisterGroupVersionForScoping GCs a group@version's read-model + reverse-index rows. It
// is safe to call for a never-registered group@v (deletes nothing). This is the standalone
// (whole-transaction) admin/test form and does NOT itself consult a reference count — the S4
// publish/rollback path decides register-vs-deregister from the DetectionRuleScopeRef refcount
// (reconcileEnrollmentOnTx) and composes deregisterGroupVersionOnTx into its own txn. Do NOT
// wire this into a live path without a refcount guard: it tears the rows down unconditionally.
func (api *Api) DeregisterGroupVersionForScoping(ctx context.Context, groupToken string, version int32) error {
	group, err := api.entityGroupByToken(ctx, groupToken)
	if err != nil {
		return err
	}
	var evictType string
	var evictIds []uint
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		// Take the family lock, mirroring registerGroupVersionOnTx (ADR-062 S5): the reconcile
		// path locks via lockAffectedFamiliesOnTx before composing deregisterGroupVersionOnTx,
		// but this standalone wrapper is the caller that would otherwise tear rows down lock-free
		// and race a concurrent recompute into an orphan membership row. Advisory xact locks are
		// re-entrant, so this is harmless if a caller already holds it.
		if err := api.lockMembershipFamily(ctx, tx, group.MemberType); err != nil {
			return err
		}
		evictType, evictIds, err = api.deregisterGroupVersionOnTx(ctx, tx, group.ID, version)
		return err
	})
	if err != nil {
		return err
	}
	api.evictMemberships(ctx, evictType, evictIds)
	api.evictScopedGroupsExist(ctx)
	return nil
}

// deregisterGroupVersionOnTx is the transaction body of a deregistration: it tears down one
// group@v's read-model + reverse-index rows on the caller's tx, returning the entity family
// and ids to evict post-commit. It runs on a caller-provided tx so the S4 publish/rollback
// reconcile can GC a no-longer-referenced group@v in the same transaction that flips the
// profile's active version.
func (api *Api) deregisterGroupVersionOnTx(ctx context.Context, tx *gorm.DB, groupId uint, version int32) (string, []uint, error) {
	// Collect the affected members before tearing their rows down, so their caches can
	// be evicted post-commit (they lose this membership).
	var evictType string
	var evictIds []uint
	var members []EntityGroupMembership
	if err := tx.Where("group_id = ? AND selector_version = ?", groupId, version).Find(&members).Error; err != nil {
		return "", nil, err
	}
	for _, m := range members {
		evictType = m.EntityType
		evictIds = append(evictIds, m.EntityId)
	}
	if err := tx.Unscoped().Where("group_id = ? AND selector_version = ?", groupId, version).
		Delete(&EntityGroupFacetRef{}).Error; err != nil {
		return "", nil, err
	}
	if err := tx.Unscoped().Where("group_id = ? AND selector_version = ?", groupId, version).
		Delete(&EntityGroupMembership{}).Error; err != nil {
		return "", nil, err
	}
	return evictType, evictIds, nil
}

// recomputeMembershipForAttr re-evaluates one entity's membership after a SHARED-scope
// facet write, bounded by the reverse index (ADR-062 §3): it finds the group@versions
// whose frozen selector references the changed facet key FOR THIS FAMILY, re-tests the one
// entity against each frozen selector, and upserts (member) or deletes (non-member) its
// membership row. O(groups-referencing-K), usually zero — with no rule-referenced group
// referencing the key, the reverse-index lookup is empty and this is a no-op.
//
// It runs on the caller's db handle (the attribute-write tx — same-txn recompute, the
// exec-spec decision): a recompute failure rolls the attribute write back rather than
// leaving the attribute changed but membership stale (which, absent a reconcile sweep,
// would be a silently-dropped membership update — the at-most-once hole ADR-062 rejects).
// The returned change reports whether any rule-referenced group existed for the key
// (i.e. real work happened) — the caller evicts the entity's membership cache post-commit
// only then, preserving pay-nothing for tenants with no rule-scoped groups — and whether a
// device ENTERED OR LEFT an access scope (ADR-081), when the caller announces its new
// anchors (afterMembershipRecompute).
func (api *Api) recomputeMembershipForAttr(ctx context.Context, db *gorm.DB, entityType string, entityId uint, keys ...string) (membershipChange, error) {
	// Serialize this family's membership maintenance BEFORE reading the reverse index (ADR-062
	// S5): a concurrent write to a DIFFERENT facet of the same entity, a Register, or a
	// Deregister must not write-skew the read-model. Reading refs FIRST (the prior shape) let
	// two hazards through under READ COMMITTED, because an MVCC select neither sees nor blocks
	// on another transaction's uncommitted rows:
	//   (a) missed enrollment — a concurrent Register whose facet-ref insert had not yet
	//       committed was read as an empty ref set, so this write skipped the lock and its
	//       recompute entirely; the entity was then silently never enrolled (and, absent a
	//       reconcile sweep, stayed missing — the at-most-once hole ADR-062 rejects).
	//   (b) orphan resurrection — a stale ref read before a concurrent Deregister committed
	//       re-upserted a membership row for a group@v whose reverse index was being torn down,
	//       leaving a membership row with no facet ref.
	// The family lock excludes Register/Deregister before this ref read, so their
	// committed work is visible here. Writers of the same device also serialize on
	// K_dev. The lock is shared only for device writers already holding this entity's K_dev.
	// Non-device writers remain exclusive to prevent different-facet write skew.
	if err := api.lockMembershipWriterFamily(ctx, db, entityType, entityId); err != nil {
		return membershipChange{}, err
	}
	refs := make([]EntityGroupFacetRef, 0)
	if err := db.
		Distinct("group_id", "selector_version", "group_token").
		Where("facet_key IN ? AND member_type = ?", keys, entityType).
		Find(&refs).Error; err != nil {
		return membershipChange{}, err
	}
	if len(refs) == 0 {
		return membershipChange{}, nil
	}
	change := membershipChange{touched: true}
	var access map[uint]accessGroup
	if entityType == string(entity.TypeDevice) {
		var err error
		if access, err = accessGroupsOnDB(db); err != nil {
			return membershipChange{}, err
		}
	}
	for _, ref := range refs {
		var frozen EntityGroupVersion
		err := db.Where("entity_group_id = ? AND version = ?", ref.GroupId, ref.SelectorVersion).First(&frozen).Error
		if err != nil {
			// The referenced version vanished (a group deleted mid-flight): skip it; the
			// deregister/teardown path removes the stale ref, and a resolve can't stamp a
			// version whose group is gone.
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue
			}
			return membershipChange{}, err
		}
		isMember, err := api.isMemberBySelector(ctx, db, frozen.MemberType, frozen.Selector, entityId)
		if err != nil {
			return membershipChange{}, err
		}
		var moved int64
		if isMember {
			if moved, err = api.upsertMembership(db, entityType, entityId, ref.GroupId, ref.SelectorVersion, ref.GroupToken); err != nil {
				return membershipChange{}, err
			}
		} else {
			// Hard-delete: a soft-delete tombstone would block a later re-join's insert
			// (the unique index excludes deleted_at).
			res := db.Unscoped().
				Where("entity_type = ? AND entity_id = ? AND group_id = ? AND selector_version = ?",
					entityType, entityId, ref.GroupId, ref.SelectorVersion).
				Delete(&EntityGroupMembership{})
			if res.Error != nil {
				return membershipChange{}, res.Error
			}
			moved = res.RowsAffected
		}
		if isMember && moved > 0 && entityType == "device" {
			if err := api.guardHeldJoin(db, controlGroupScopeRef(ref.GroupToken, ref.SelectorVersion)); err != nil {
				return membershipChange{}, err
			}
		}
		if g, ok := access[ref.GroupId]; ok && moved > 0 && g.Version == ref.SelectorVersion {
			change.access = true
		}
	}
	return change, nil
}

// enrollNewEntitiesOnTx enrolls newly inserted, attribute-free entities. All create
// requests (including templates, provisioning and import) carry metadata/properties,
// not EntityAttributes; those documents are not selector attributes.
func (api *Api) enrollNewEntitiesOnTx(ctx context.Context, tx *gorm.DB, entityType string, ids []uint) (membershipChange, error) {
	// Lock BEFORE the indexed ref read: uncommitted registration refs are invisible
	// to MVCC (see recomputeMembershipForAttr). Accept one uncontended advisory lock
	// per create even without groups on Postgres; SQLite checks ownership but takes no SQL lock.
	// Creators insert first, retaining their existing locks before this lock. This
	// cannot deadlock with Register: a family-lock holder never waits on a row lock
	// held by another creator; registration reads member rows without locking them.
	// Ownership queuing must remain LAST, after enrollment and all other locks.
	// Shared mode is for the one-device create (provisioning, import, CreateDevice). A bulk
	// create keeps the single exclusive lock: shared would cost it a K_dev, an owner setting
	// and a family request per device (up to MaxBulkDeviceCount locks held in one
	// transaction, and several times the base create's latency) to gain concurrency that
	// one amortized exclusive lock already makes moot.
	if entityType == string(entity.TypeDevice) && len(ids) == 1 {
		ownerTx, err := lockCreatedDeviceForMembership(tx, ids[0])
		if err != nil {
			return membershipChange{}, err
		}
		if err := api.lockMembershipWriterFamily(ctx, ownerTx, entityType, ids[0]); err != nil {
			return membershipChange{}, err
		}
	} else {
		if err := api.lockMembershipFamily(ctx, tx, entityType); err != nil {
			return membershipChange{}, err
		}
	}
	var refs []EntityGroupFacetRef
	if err := tx.Where("facet_key = ? AND member_type = ?", createEnrollFacetKey, entityType).Find(&refs).Error; err != nil {
		return membershipChange{}, err
	}
	if len(refs) == 0 {
		return membershipChange{}, nil
	}
	change := membershipChange{touched: true}
	var access map[uint]accessGroup
	if entityType == string(entity.TypeDevice) {
		var err error
		if access, err = accessGroupsOnDB(tx); err != nil {
			return membershipChange{}, err
		}
	}
	for _, ref := range refs {
		var frozen EntityGroupVersion
		err := tx.Where("entity_group_id = ? AND version = ?", ref.GroupId, ref.SelectorVersion).First(&frozen).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue // the group went away mid-flight; its teardown removes the ref
		}
		if err != nil {
			return membershipChange{}, err
		}
		// The marker is a hint, not a verdict: evaluate the frozen selector against the new
		// entities, so a selector that names the reserved key itself (which writes the same
		// ref through Keys()) cannot enroll a non-member, and a create that ever does carry
		// attributes is still judged by what it carries. One set query per group.
		members, err := api.membersAmongOnTx(ctx, tx, &frozen, ids)
		if err != nil {
			return membershipChange{}, err
		}
		for _, id := range members {
			moved, err := api.upsertMembership(tx, entityType, id, ref.GroupId, ref.SelectorVersion, ref.GroupToken)
			if err != nil {
				return membershipChange{}, err
			}
			if g, ok := access[ref.GroupId]; ok && moved > 0 && g.Version == ref.SelectorVersion {
				change.access = true
			}
		}
	}
	return change, nil
}

// membersAmongOnTx returns which of ids satisfy a frozen version's selector, in one query on
// the caller's transaction.
func (api *Api) membersAmongOnTx(ctx context.Context, tx *gorm.DB, frozen *EntityGroupVersion, ids []uint) ([]uint, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	frag, args, table, err := api.lowerSelectorSource(ctx, frozen.MemberType, frozen.Selector)
	if err != nil {
		return nil, err
	}
	memberModel, _, _ := memberModelAndTable(frozen.MemberType)
	matched := make([]uint, 0, len(ids))
	err = tx.Model(memberModel).Where(table+".id IN ?", ids).Where(frag, args...).
		Order(table+".id").Pluck(table+".id", &matched).Error
	return matched, err
}

// upsertMembership inserts a positive membership row on the given db handle, treating a
// duplicate as success via ON CONFLICT DO NOTHING (the entity was already a member —
// recompute is idempotent, and the insert is race-safe on its own even independent of the
// family lock). The group token is denormalized onto the row for the resolver's stamp.
// It returns how many rows it inserted: 0 when the entity already was a member.
func (api *Api) upsertMembership(db *gorm.DB, entityType string, entityId, groupId uint, version int32, groupToken string) (int64, error) {
	row := &EntityGroupMembership{
		EntityType:      entityType,
		EntityId:        entityId,
		GroupId:         groupId,
		SelectorVersion: version,
		GroupToken:      groupToken,
	}
	res := db.Clauses(clause.OnConflict{DoNothing: true}).Create(row)
	return res.RowsAffected, res.Error
}

// membershipChange is what one membership recompute did: touched when a rule- or
// access-referenced group existed for the key (the entity's cached memberships are then
// dropped), access when a device entered or left an access scope's published version (its
// anchors changed, and it is announced).
type membershipChange struct {
	touched, access bool
}

// or folds another recompute's change into this one.
func (c membershipChange) or(o membershipChange) membershipChange {
	return membershipChange{touched: c.touched || o.touched, access: c.access || o.access}
}

// queueAccessChangeOnTx queues, in the recompute's transaction, the ownership fact of a
// device that entered or left an access scope, so device-state moves its live view
// (ownership_outbox.go). Call it LAST in the transaction, for the reason queueOwnershipOnTx
// gives: the recompute is followed by the configuration reconcile, which takes the device's
// configuration lock.
func queueAccessChangeOnTx(tx *gorm.DB, entityType string, entityId uint, change membershipChange) error {
	if err := finishMembership(tx); err != nil {
		return err
	}
	if !change.access || entityType != string(entity.TypeDevice) {
		return nil
	}
	_, err := queueOwnershipOnTx(tx, []uint{entityId})
	return err
}

// afterMembershipRecompute fires, post-commit, what a recompute's change calls for: the
// entity's cached memberships dropped. A device that entered or left an access scope had its
// ownership fact queued in the transaction (queueAccessChangeOnTx).
func (api *Api) afterMembershipRecompute(ctx context.Context, entityType string, entityId uint, change membershipChange) {
	if change.touched {
		api.evictMemberships(ctx, entityType, []uint{entityId})
	}
}

// AnyScopedGroups reports whether the tenant has ANY registered rule-scoped group@v (any
// reverse-index row). The resolver checks it once per event (cached) to short-circuit the
// per-entity membership reads entirely for a tenant not using rule scoping — ADR-062
// Decision 7 pay-nothing: zero scoped groups ⇒ no stamp, no per-target lookups.
// The empty-match sentinel counts as a ref too. Currently every lowerable selector
// has at least one facet leaf (bare constants and non-facet predicates are rejected),
// so zero-key selectors cannot exist and this does not change the existence result.
func (api *Api) AnyScopedGroups(ctx context.Context) (bool, error) {
	rows := make([]EntityGroupFacetRef, 0, 1)
	if err := api.RDB.DB(ctx).Select("id").Limit(1).Find(&rows).Error; err != nil {
		return false, err
	}
	return len(rows) > 0, nil
}

// writeAttrThenRecompute runs an attribute write and, when the write can affect
// dynamic-group membership (an anchor-able family + SHARED scope), the membership recompute
// in ONE transaction (ADR-062 S2 same-txn recompute) so a recompute failure rolls the write
// back — the attribute row and the read-model can never diverge.
//
// A SHARED device write also reconciles the device's configuration revisions in the same
// transaction (reconcileDeviceConfigurationOnTx): a write the configuration document
// refuses rolls back, and a revision is never minted for a write that did not commit.
//
// Every DEVICE write, CLIENT scope included, runs in a transaction through
// runDeviceAttributeTx, because the per-device attribute lock (applyAttributePatchTx) is
// transaction-scoped. Only an ineligible write of a non-device family still runs bare.
func (api *Api) writeAttrThenRecompute(ctx context.Context, entityType string, entityId uint,
	attrKey, scope string, stamp control.Stamp, write func(db *gorm.DB) error) error {
	if entityType != string(entity.TypeDevice) && !membershipScopeEligible(entityType, scope) && !configurationScopeEligible(entityType, scope) {
		return write(api.RDB.DB(ctx))
	}
	var change membershipChange
	var minted *DeviceConfigurationRevision
	err := api.runAttributeEntityTx(ctx, entityType, "set", func(tx *gorm.DB) error {
		change, minted = membershipChange{}, nil
		tx, err := api.scopedAttributeWrite(tx, entityType, scope, entityId)
		if err != nil {
			return err
		}
		if err := write(tx); err != nil {
			return err
		}
		change, minted, err = api.reconcileAttributeWriteOnTx(ctx, tx, entityType, entityId, attrKey, scope, stamp)
		return err
	})
	if err != nil {
		return err
	}
	api.publishMintedConfiguration(ctx, entityId, minted)
	api.afterMembershipRecompute(ctx, entityType, entityId, change)
	return nil
}

// reconcileAttributeWriteOnTx keeps single writes and facet imports on the same
// membership, configuration and access-outbox path. Publish only after commit.
func (api *Api) reconcileAttributeWriteOnTx(ctx context.Context, tx *gorm.DB, entityType string, entityId uint,
	attrKey, scope string, stamp control.Stamp) (membershipChange, *DeviceConfigurationRevision, error) {
	return api.reconcileAttributePatchOnTx(ctx, tx, entityType, entityId, scope, []string{attrKey}, nil, control.Effect{Stamp: stamp, Kind: control.KindDirect})
}

// A declared patch has already checked every key against one active profile.
func (api *Api) reconcileAttributePatchOnTx(ctx context.Context, tx *gorm.DB, entityType string, entityId uint,
	scope string, keys []string, declared *configurationDeclaration, caller control.Effect) (membershipChange, *DeviceConfigurationRevision, error) {
	var change membershipChange
	var admit configurationAdmission
	if configurationScopeEligible(entityType, scope) {
		admit = api.prepareConfigurationAdmission(tx, entityId, caller, keys)
	}
	if membershipScopeEligible(entityType, scope) {
		var err error
		change, err = api.recomputeMembershipForAttr(ctx, tx, entityType, entityId, keys...)
		if err != nil {
			return change, nil, err
		}
	}
	var minted *DeviceConfigurationRevision
	var err error
	if declared != nil {
		minted, err = api.reconcileDeclaredConfiguration(ctx, tx, entityId, declared, keys, true, admit)
	} else {
		minted, err = api.reconcileDeviceConfigurationOnTx(ctx, tx, entityType, entityId, scope, keys[0], true, admit)
	}
	if err != nil {
		return change, nil, err
	}
	return change, minted, queueAccessChangeOnTx(tx, entityType, entityId, change)
}

// MembershipsForEntity returns the group@versions the entity currently belongs to (its
// positive rows). It is the hot read the resolver (S3) stamps onto an event; an entity in
// no rule-scoped group returns an empty slice (the pay-nothing common case).
//
// CACHE (S3): the CachedApi decorator wraps this read with negative caching (an empty
// result is cached — the common case). Every path that mutates a membership row evicts the
// affected entities' cache keys post-commit so a stale stamp is never served: the attribute
// set/delete recompute (writeAttrThenRecompute / DeleteEntityAttribute — per entity), entity
// delete (deleteEdgeEntity), and RegisterGroupVersionForScoping / DeregisterGroupVersionForScoping
// / DeleteEntityGroup (which evict every affected member), and entity creation
// (enrollNewEntitiesOnTx). The TTL is a self-healing backstop.
func (api *Api) MembershipsForEntity(ctx context.Context, entityType string, entityId uint) ([]GroupMembership, error) {
	rows := make([]EntityGroupMembership, 0)
	if err := api.RDB.DB(ctx).
		Where("entity_type = ? AND entity_id = ?", entityType, entityId).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]GroupMembership, 0, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	// Which rows are an access scope's published version: one read of the tenant's access
	// scopes (at most MaxAccessScopeGroups), and only for an entity in some group at all.
	access, err := accessGroupsOnDB(api.RDB.DB(ctx))
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		g, ok := access[r.GroupId]
		out = append(out, GroupMembership{GroupId: r.GroupId, GroupToken: r.GroupToken, SelectorVersion: r.SelectorVersion,
			AccessScope: ok && entityType == string(entity.TypeDevice) && g.Version == r.SelectorVersion})
	}
	return out, nil
}

// purgeEntityMemberships removes an entity's membership rows — called from the
// deleteEdgeEntity cascade so a deleted member leaves no dangling membership (its rows
// address it by (entity_type, entity_id) with no DB foreign key, mirroring the attribute
// cascade). Reverse-index rows are keyed by group, not entity, so they are untouched here.
func (api *Api) purgeEntityMemberships(tx *gorm.DB, entityType string, entityId uint) error {
	return tx.Unscoped().Where("entity_type = ? AND entity_id = ?", entityType, entityId).
		Delete(&EntityGroupMembership{}).Error
}

// purgeGroupScopingRows removes ALL of a group's scoping rows — both its membership
// rows (where it is the scoping group) and its reverse-index rows — across every version.
// It is called from DeleteEntityGroup's cascade so a deleted group leaves no orphan
// read-model or reverse-index rows. Hard-delete for the same tombstone-vs-unique-index
// reason as the rest of the subsystem.
func (api *Api) purgeGroupScopingRows(tx *gorm.DB, groupId uint) error {
	if err := tx.Unscoped().Where("group_id = ?", groupId).Delete(&EntityGroupMembership{}).Error; err != nil {
		return err
	}
	return tx.Unscoped().Where("group_id = ?", groupId).Delete(&EntityGroupFacetRef{}).Error
}
