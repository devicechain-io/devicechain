// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"slices"
	"strconv"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The group row itself must stay behind the family lock in deletion. This
// separate fence covers even an empty edge set, through transaction end.
func lockRelationshipGroup(tx *gorm.DB, id uint) error {
	tenant, ok := core.TenantFromContext(tx.Statement.Context)
	if !ok {
		return core.ErrNoTenant
	}
	if tx.Dialector.Name() != "postgres" {
		return nil
	}
	return tx.Exec("SELECT pg_advisory_xact_lock(?)", relationshipGroupLockKey(tenant, id)).Error
}

func relationshipGroupLockKey(tenant string, id uint) int64 {
	return rdb.AdvisoryLockKey(tenant + "\x00static-membership\x00" + strconv.FormatUint(uint64(id), 10))
}

// Resolve IDs first, then take every group lock in ID order before any edge
// row or generation head. An edge can name a group at either end.
func lockRelationshipGroups(tx *gorm.DB, edges []EntityRelationship) ([]uint, error) {
	var ids []uint
	for i := range edges {
		if edges[i].SourceType == string(entity.TypeGroup) {
			ids = append(ids, edges[i].SourceId)
		}
		if edges[i].TargetType == string(entity.TypeGroup) {
			ids = append(ids, edges[i].TargetId)
		}
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	for _, id := range ids {
		if err := lockRelationshipGroup(tx, id); err != nil {
			return nil, err
		}
	}
	return ids, nil
}

func lockRelationshipGroupsForCreate(tx *gorm.DB, edges []EntityRelationship) error {
	ids, err := lockRelationshipGroups(tx, edges)
	if err != nil || len(ids) == 0 {
		return err
	}
	// A delete may have committed while we waited. Only inserts require
	// live endpoints, since removal must still be able to clean up old orphans.
	var live int64
	if err := tx.Model(&EntityGroup{}).Where("id IN ?", ids).Count(&live).Error; err != nil {
		return err
	}
	if live != int64(len(ids)) {
		return gorm.ErrRecordNotFound
	}
	// The device endpoints were resolved before that wait too, and device deletion
	// takes no group lock, so recheck them here and hold them. KEY SHARE conflicts
	// with the deleter's FOR UPDATE and its DELETE, and with no ordinary update: a
	// deleter already holding the row commits first and leaves nothing to find; one
	// arriving later waits for this commit and its edge scan removes the new edge.
	// The deleter takes no group lock, so this wait cannot close a cycle.
	var devices []uint
	for i := range edges {
		if edges[i].SourceType == string(entity.TypeDevice) {
			devices = append(devices, edges[i].SourceId)
		}
		if edges[i].TargetType == string(entity.TypeDevice) {
			devices = append(devices, edges[i].TargetId)
		}
	}
	if len(devices) == 0 {
		return nil
	}
	slices.Sort(devices)
	devices = slices.Compact(devices)
	var held []uint
	if err := tx.Model(&Device{}).Clauses(clause.Locking{Strength: "KEY SHARE"}).
		Where("id IN ?", devices).Order("id").Pluck("id", &held).Error; err != nil {
		return err
	}
	if len(held) != len(devices) {
		return gorm.ErrRecordNotFound
	}
	return nil
}

type staticMembershipChange struct {
	before, after                     bool
	beforeGeneration, afterGeneration int64
}

// setStaticDeviceMembershipOnTx runs inside the caller's device write
// transaction. The caller must hold the device lock (K_dev, checked) and must
// roll back on error. A standing erasure fence refuses even a no-op.
// Keep this dormant until all group deleters participate in the fence.
// Lock order: the group fence (K_grp) is taken here, and group deletion holds it
// before it takes the device's family lock (K_fam), so a caller must not already
// hold K_fam when it calls this.
func setStaticDeviceMembershipOnTx(tx *gorm.DB, groupToken string, deviceID uint, present bool) (staticMembershipChange, error) {
	var change staticMembershipChange
	if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok {
		return change, errors.New("static membership requires a transaction")
	}
	tenant, ok := core.TenantFromContext(tx.Statement.Context)
	if !ok || core.IsSystemContext(tx.Statement.Context) {
		return change, core.ErrNoTenant
	}
	// Fail closed on both preconditions rather than trusting the caller: the device lock
	// is what keeps the device row (re-read below) from being deleted under us, and an
	// already-satisfied request writes nothing, so no write callback would read the
	// erasure fence for it.
	if err := assertMembershipDeviceOwner(tx, deviceID); err != nil {
		return change, err
	}
	if err := rdb.ReadFenceIfEnforced(tx.Statement.Context, tx, tenant); err != nil {
		return change, err
	}
	var group EntityGroup
	if err := tx.Select("id").Where("token = ?", groupToken).Take(&group).Error; err != nil {
		return change, err
	}
	if err := lockRelationshipGroup(tx, group.ID); err != nil {
		return change, err
	}
	if err := tx.Select("id").Where("id = ? AND token = ? AND membership_mode = ? AND member_type = ? AND access_scope_at IS NULL",
		group.ID, groupToken, MembershipStatic, string(entity.TypeDevice)).Take(&EntityGroup{}).Error; err != nil {
		return change, err
	}
	var device Device
	if err := tx.Select("id", "token").Where("id = ?", deviceID).Take(&device).Error; err != nil {
		return change, err
	}
	var rt *EntityRelationshipType
	var err error
	if present {
		rt, err = ensureMembershipTypeOnDB(tx)
	} else {
		// Removal never creates the reserved type: with none, no member edge exists.
		var found []*EntityRelationshipType
		if err = rdb.FindByKeys(tx, &found, "token", []string{MembershipRelationshipType}); err == nil && len(found) == 0 {
			change.beforeGeneration, err = staticDeviceMembershipGeneration(tx, group.ID, device.ID)
			change.afterGeneration = change.beforeGeneration
			return change, err
		} else if err == nil {
			rt = found[0]
		}
	}
	if err != nil {
		return change, err
	}
	const predicate = "relationship_type_id = ? AND source_type = ? AND source_id = ? AND target_type = ? AND target_id = ?"
	args := []any{rt.ID, string(entity.TypeGroup), group.ID, string(entity.TypeDevice), device.ID}
	var count int64
	if err := tx.Model(&EntityRelationship{}).Where(predicate, args...).Count(&count).Error; err != nil {
		return change, err
	}
	change.before = count > 0
	change.beforeGeneration, err = staticDeviceMembershipGeneration(tx, group.ID, device.ID)
	if err != nil {
		return change, err
	}
	if change.before == present {
		change.after, change.afterGeneration = change.before, change.beforeGeneration
		return change, nil
	}
	if present {
		edge := &EntityRelationship{
			TokenReference:     rdb.TokenReference{Token: uuid.NewString()},
			RelationshipTypeId: rt.ID,
			SourceType:         string(entity.TypeGroup),
			SourceId:           group.ID,
			TargetType:         string(entity.TypeDevice),
			TargetId:           device.ID,
			TargetToken:        device.Token,
		}
		if err := createRelationshipWithGenerationTx(tx, edge); err != nil {
			return change, err
		}
		change.after, change.afterGeneration = true, edge.MembershipGeneration.Int64
	} else {
		if _, err := removeRelationshipsWithGenerationTx(tx, predicate, args...); err != nil {
			return change, err
		}
		change.afterGeneration, err = staticDeviceMembershipGeneration(tx, group.ID, device.ID)
	}
	return change, err
}
