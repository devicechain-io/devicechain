// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/devicechain-io/dc-device-management/internal/selector"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ReconcileMembershipEnrollment repairs pre-upgrade empty-match enrollment, once at
// process startup. A version whose reverse index still holds every selector key only gains
// rows (the creation marker and missing members); a referenced version that lost a selector
// key is rebuilt by a full registration (rebuildIncompleteEnrollment). Failures must never
// refuse service startup. The session lock serializes replicas, and the family lock
// serializes each repair with registration, deregistration, creation and attribute
// recomputation.
func (api *Api) ReconcileMembershipEnrollment(ctx context.Context) error {
	if api.RDB.Database.Dialector.Name() == "postgres" {
		return api.RDB.WithAdvisoryLock(ctx, rdb.AdvisoryLockKey("device-management/membership-enrollment"),
			api.reconcileMembershipEnrollment)
	}
	return api.reconcileMembershipEnrollment(ctx)
}

func (api *Api) reconcileMembershipEnrollment(ctx context.Context) error {
	started := time.Now()
	var tenantCount, groupCount, sentinels, memberships, heldRestored, attemptedTenants int
	defer func() {
		if ctx.Err() != nil {
			return
		}
		log.Info().Int("tenants", tenantCount).Int("groups", groupCount).
			Int("sentinels_added", sentinels).Int("memberships_added", memberships).Int("held_versions_restored", heldRestored).
			Dur("duration", time.Since(started)).Msg("Membership enrollment reconcile finished")
	}()
	// System context is only for tenant discovery. Every subsequent query is tenant scoped.
	tenantsSet := map[string]bool{}
	for _, model := range []interface{}{&EntityGroupFacetRef{}, &DetectionRuleScopeRef{}, &EntityGroup{}} {
		if err := ctx.Err(); err != nil {
			return err
		}
		var tenants []string
		if err := api.RDB.DB(core.WithSystemContext(ctx)).Model(model).Distinct().Order("tenant_id").Pluck("tenant_id", &tenants).Error; err != nil {
			if cerr := ctx.Err(); cerr != nil {
				return cerr
			}
			return fmt.Errorf("discover membership enrollment tenants: %w", err)
		}
		for _, tenant := range tenants {
			tenantsSet[tenant] = true
		}
	}
	tenants := make([]string, 0, len(tenantsSet))
	for tenant := range tenantsSet {
		tenants = append(tenants, tenant)
	}
	slices.Sort(tenants)
	for _, tenant := range tenants {
		if err := ctx.Err(); err != nil {
			return err
		}
		tenantCount++
		tenantCtx := core.WithTenant(ctx, tenant)
		refs, err := enrollmentReconcileRefs(api.RDB.DB(tenantCtx))
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if err != nil {
			log.Error().Err(err).Str("tenant", tenant).Msg("Could not enumerate membership enrollment groups")
			continue
		}
		attemptedTenants++
		// Held versions first, by the full registration a placement does. A failure here is
		// logged and left to the claims sweep, which re-asserts the same thing on its interval.
		restored, err := api.restoreHeldGroupVersions(tenantCtx)
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		heldRestored += restored
		if err != nil {
			log.Error().Err(err).Str("tenant", tenant).Msg("Could not restore held group versions")
		}
		for _, ref := range refs {
			if err := ctx.Err(); err != nil {
				return err
			}
			groupCount++
			addedSentinel, addedMembers, err := api.reconcileEnrollmentGroup(tenantCtx, ref)
			if cerr := ctx.Err(); cerr != nil {
				return cerr
			}
			sentinels += addedSentinel
			memberships += addedMembers
			if err != nil {
				log.Error().Err(err).Str("tenant", tenant).Uint("group_id", ref.GroupId).
					Str("group", ref.GroupToken).Int32("version", ref.SelectorVersion).Msg("Could not reconcile membership enrollment")
				continue
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(tenants) > 0 && attemptedTenants == 0 {
		return fmt.Errorf("membership enrollment could not enumerate groups for any of %d tenants", len(tenants))
	}
	return nil
}

// Include published pins even when registration left no facet rows at all.
func enrollmentReconcileRefs(db *gorm.DB) ([]EntityGroupFacetRef, error) {
	var refs []EntityGroupFacetRef
	if err := db.Model(&EntityGroupFacetRef{}).Distinct("group_id", "selector_version", "member_type", "group_token").Find(&refs).Error; err != nil {
		return nil, err
	}
	var pins []DetectionRuleScopeRef
	if err := db.Find(&pins).Error; err != nil {
		return nil, err
	}
	var groups []EntityGroup
	if err := db.Find(&groups).Error; err != nil {
		return nil, err
	}
	pinsByToken := make(map[string][]int32)
	for _, pin := range pins {
		pinsByToken[pin.GroupToken] = append(pinsByToken[pin.GroupToken], pin.GroupVersion)
	}
	// A held group version a pod that does not count holds tore down is NOT listed here:
	// restoreHeldGroupVersions rebuilds those in full first (reconcileMembershipEnrollment), and
	// counts them. A rule- or access-pinned version listed here with no facet rows at all is
	// rebuilt in full by reconcileEnrollmentGroup (rebuildIncompleteEnrollment).
	for _, g := range groups {
		if g.IsAccessScope() && g.ActiveVersion.Valid {
			refs = append(refs, EntityGroupFacetRef{GroupId: g.ID, SelectorVersion: g.ActiveVersion.Int32, MemberType: g.MemberType, GroupToken: g.Token})
		}
		for _, version := range pinsByToken[g.Token] {
			refs = append(refs, EntityGroupFacetRef{GroupId: g.ID, SelectorVersion: version, MemberType: g.MemberType, GroupToken: g.Token})
		}
	}
	slices.SortFunc(refs, func(a, b EntityGroupFacetRef) int {
		if a.GroupId < b.GroupId {
			return -1
		}
		if a.GroupId > b.GroupId {
			return 1
		}
		if a.SelectorVersion < b.SelectorVersion {
			return -1
		}
		if a.SelectorVersion > b.SelectorVersion {
			return 1
		}
		return 0
	})
	return slices.CompactFunc(refs, func(a, b EntityGroupFacetRef) bool {
		return a.GroupId == b.GroupId && a.SelectorVersion == b.SelectorVersion
	}), nil
}

// enrollmentRepairPageSize bounds memory and time holding the family lock, including
// the ownership queue's per-page deduplication work.
var enrollmentRepairPageSize = 500

// enrollmentRegistrationOnTx must be called under the membership family lock.
// A missing registration is normal: deregistration can run between repair pages.
func enrollmentRegistrationOnTx(tx *gorm.DB, ref EntityGroupFacetRef) (registered, accessPinned bool, err error) {
	var group EntityGroup
	err = tx.Where("id = ?", ref.GroupId).First(&group).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	var refs, pins int64
	if err = tx.Model(&EntityGroupFacetRef{}).Where("group_id = ? AND selector_version = ?", ref.GroupId, ref.SelectorVersion).Count(&refs).Error; err != nil {
		return false, false, err
	}
	if err = tx.Model(&DetectionRuleScopeRef{}).Where("group_token = ? AND group_version = ?", group.Token, ref.SelectorVersion).Count(&pins).Error; err != nil {
		return false, false, err
	}
	accessPinned = group.IsAccessScope() && group.ActiveVersion.Valid && group.ActiveVersion.Int32 == ref.SelectorVersion
	// An unreleased control claim on the version is a registration too (scopeRefcountOnTx).
	holds, err := controlHoldReferencesOnTx(tx, group.Token, ref.SelectorVersion)
	if err != nil {
		return false, false, err
	}
	return refs > 0 || pins > 0 || accessPinned || holds > 0, accessPinned, nil
}

// rebuildIncompleteEnrollment registers ref's version in full, by the same registration a
// placement or a publish does, when something references it (a live rule pin, an access
// scope's published version or an unreleased hold: scopeRefcountOnTx) and its reverse index
// lacks a row for one of its selector's keys (scopeMaterializedOnTx). It reports whether it
// rebuilt, and how many members the version gained.
//
// 🔴 The add-only repair below cannot do this: it writes the creation marker and the missing
// members, never a selector key's row, so a version it repaired would keep members that stop
// matching and never take ones that start (recomputeMembershipForAttr finds no row for the key),
// and a version whose selector does not match an entity with no attributes it skips outright.
// A registration also drops a member that no longer matches; if the version is an access scope's
// published version, every device that gained or lost the anchor is owed its new owners
// (ownership_outbox.go), queued last in the transaction as every other access change does.
func (api *Api) rebuildIncompleteEnrollment(ctx context.Context, ref EntityGroupFacetRef) (bool, int, error) {
	var evictIds []uint
	var memberType string
	var added int
	rebuilt := false
	db := api.RDB.DB(ctx)
	err := db.Transaction(func(tx *gorm.DB) error {
		evictIds, memberType, added, rebuilt = nil, "", 0, false
		if err := api.lockMembershipFamily(ctx, tx, ref.MemberType); err != nil {
			return err
		}
		n, err := api.scopeRefcountOnTx(tx, ref.GroupToken, ref.SelectorVersion)
		if err != nil || n == 0 {
			return err // unreferenced: the add-only path (or nothing) applies
		}
		group, frozen, keys, err := api.loadGroupVersionForScoping(ctx, tx, ref.GroupToken, ref.SelectorVersion)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil // deleted since the read; its teardown removes the rows
		}
		if err != nil {
			return err
		}
		if group.ID != ref.GroupId {
			return nil // the token now names another group; this one is gone
		}
		complete, err := api.scopeMaterializedOnTx(tx, group.ID, ref.SelectorVersion, keys)
		if err != nil || complete {
			return err
		}
		before, err := enrolledEntityIdsOnTx(tx, group.ID, ref.SelectorVersion)
		if err != nil {
			return err
		}
		access, err := api.accessMembersSnapshotOnTx(tx, []ruleScope{{Token: group.Token, Version: ref.SelectorVersion}})
		if err != nil {
			return err
		}
		if evictIds, err = api.registerGroupVersionOnTx(ctx, tx, group, frozen, keys); err != nil {
			return err
		}
		rebuilt, memberType = true, frozen.MemberType
		after, err := enrolledEntityIdsOnTx(tx, group.ID, ref.SelectorVersion)
		if err != nil {
			return err
		}
		for _, id := range after {
			if !slices.Contains(before, id) {
				added++
			}
		}
		// LAST: no more locks after taking ownership outbox row locks.
		return api.queueAccessMembershipChangesOnTx(tx, access)
	}, attributeActivationTx(db, attributeClaimsEnabled && ref.MemberType == "device")...)
	if err != nil {
		return false, 0, err
	}
	if rebuilt {
		api.evictMemberships(ctx, memberType, evictIds)
		api.evictScopedGroupsExist(ctx)
	}
	return rebuilt, added, nil
}

// enrolledEntityIdsOnTx returns the entity ids group@version's read-model holds, ascending.
func enrolledEntityIdsOnTx(tx *gorm.DB, groupId uint, version int32) ([]uint, error) {
	ids := make([]uint, 0)
	err := tx.Model(&EntityGroupMembership{}).Where("group_id = ? AND selector_version = ?", groupId, version).
		Order("entity_id").Pluck("entity_id", &ids).Error
	return ids, err
}

func (api *Api) reconcileEnrollmentGroup(ctx context.Context, ref EntityGroupFacetRef) (int, int, error) {
	if rebuilt, added, err := api.rebuildIncompleteEnrollment(ctx, ref); err != nil || rebuilt {
		return 0, added, err
	}
	var sentinel int
	var frozen EntityGroupVersion
	var repair bool
	// Restore the creation marker in its own short transaction, so creates can
	// enroll immediately while the historical membership backfill progresses.
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := api.lockMembershipFamily(ctx, tx, ref.MemberType); err != nil {
			return err
		}
		registered, _, err := enrollmentRegistrationOnTx(tx, ref)
		if err != nil || !registered {
			return err
		}
		err = tx.Where("entity_group_id = ? AND version = ?", ref.GroupId, ref.SelectorVersion).First(&frozen).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		sel, err := selector.Compile(frozen.Selector, frozen.MemberType)
		if err != nil {
			return err
		}
		repair, err = sel.MatchesEmpty()
		if err != nil || !repair {
			return err
		}
		marker := EntityGroupFacetRef{GroupId: ref.GroupId, SelectorVersion: ref.SelectorVersion, GroupToken: ref.GroupToken, MemberType: frozen.MemberType, FacetKey: createEnrollFacetKey}
		res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&marker)
		sentinel = int(res.RowsAffected)
		return res.Error
	})
	if err != nil {
		return 0, 0, err
	}
	if sentinel > 0 {
		api.evictScopedGroupsExist(ctx)
	}
	if !repair {
		return sentinel, 0, nil
	}
	frag, args, table, err := api.lowerSelectorSource(ctx, frozen.MemberType, frozen.Selector)
	if err != nil {
		return sentinel, 0, err
	}
	memberModel, _, _ := memberModelAndTable(frozen.MemberType)
	var lastId uint
	var added int
	for {
		var ids []uint
		var inserted int
		db := api.RDB.DB(ctx)
		err := db.Transaction(func(tx *gorm.DB) error {
			if err := api.lockMembershipFamily(ctx, tx, frozen.MemberType); err != nil {
				return err
			}
			registered, accessPinned, err := enrollmentRegistrationOnTx(tx, ref)
			if err != nil || !registered {
				return err
			}
			existing := tx.Model(&EntityGroupMembership{}).Select("1").
				Where("group_id = ? AND selector_version = ? AND entity_type = ?", ref.GroupId, ref.SelectorVersion, frozen.MemberType).
				Where("entity_id = " + table + ".id")
			if err := tx.Model(memberModel).Where(table+".id > ?", lastId).
				Where(frag, args...).Where("NOT EXISTS (?)", existing).
				Order(table+".id").Limit(enrollmentRepairPageSize).Pluck(table+".id", &ids).Error; err != nil {
				return err
			}
			if len(ids) == 0 {
				return nil
			}
			if frozen.MemberType == "device" {
				if err := api.guardHeldJoin(tx, controlGroupScopeRef(ref.GroupToken, ref.SelectorVersion)); err != nil {
					return err
				}
			}
			rows := make([]EntityGroupMembership, 0, len(ids))
			for _, id := range ids {
				rows = append(rows, EntityGroupMembership{EntityType: frozen.MemberType, EntityId: id, GroupId: ref.GroupId, SelectorVersion: ref.SelectorVersion, GroupToken: ref.GroupToken})
			}
			res := rdb.CreateChunked(tx.Clauses(clause.OnConflict{DoNothing: true}), &rows)
			if res.Error != nil {
				return res.Error
			}
			inserted = int(res.RowsAffected)
			if accessPinned && frozen.MemberType == "device" {
				// LAST: no more locks after taking ownership outbox row locks.
				_, err = queueOwnershipOnTx(tx, ids)
				return err
			}
			return nil
		}, attributeActivationTx(db, attributeClaimsEnabled && frozen.MemberType == "device")...)
		if err != nil {
			return sentinel, added, err
		}
		if len(ids) == 0 {
			return sentinel, added, nil
		}
		added += inserted
		api.evictMemberships(ctx, frozen.MemberType, ids)
		lastId = ids[len(ids)-1]
	}
}
