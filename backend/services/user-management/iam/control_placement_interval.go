// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// controlPlacementInterval is one uninterrupted stretch of a tenant's route (its effective
// vpartition and that vpartition's shard group) that an owner-assisted activation relies on. The
// global placement generation also moves for other tenants, so "same group, newer generation"
// cannot tell an untouched tenant from one that moved away and back; this row can. Database
// triggers on the assignment and override tables, which every placement writer goes through
// whatever its release, refuse a move that touches a protected interval and close an unprotected
// one at the generation the move commits. A closed interval never reopens: a later activation
// starts a new one.
type controlPlacementInterval struct {
	TenantId         string `gorm:"primaryKey;size:128"`
	Incarnation      uint   `gorm:"primaryKey"`
	FirstEpoch       int64  `gorm:"primaryKey"`
	VPartition       int    `gorm:"column:vpartition"`
	ShardGroup       int
	FromGeneration   int64
	BrokenGeneration *int64
	Protected        bool
	CreatedAt        time.Time
}

func (controlPlacementInterval) TableName() string { return "iam_control_placement_intervals" }

// activationPlace is the tenant's authoritative route as advanceActivation read it under the
// config row lock. Routed is false when this store has no authoritative placement table (an
// unsharded test fixture): nothing is recorded and the plain placement comparison applies.
type activationPlace struct {
	rdb.EvidencePlacement
	VPartition int
	Routed     bool
}

// protectInterval opens or re-protects the tenant's current interval for an admitted request.
// It runs in the admission transaction, after the config row FOR SHARE, so no move can commit
// between the route read and this write. An unbroken interval on another route cannot exist (the
// triggers close it on the move); finding one fails closed.
func protectInterval(tx *gorm.DB, row journalRequest, place activationPlace) error {
	if !place.Routed {
		return nil
	}
	var open []controlPlacementInterval
	if err := tx.Where("tenant_id = ? AND incarnation = ? AND broken_generation IS NULL", row.TenantId, row.Incarnation).
		Clauses(clause.Locking{Strength: "UPDATE"}).Find(&open).Error; err != nil {
		return err
	}
	switch {
	case len(open) > 1:
		return errActivationFenced
	case len(open) == 1:
		i := open[0]
		if i.VPartition != place.VPartition || i.ShardGroup != place.Group || i.FromGeneration > int64(place.Generation) {
			return errActivationFenced
		}
		return tx.Model(&controlPlacementInterval{}).Where("tenant_id = ? AND incarnation = ? AND first_epoch = ?", i.TenantId, i.Incarnation, i.FirstEpoch).
			UpdateColumn("protected", true).Error
	}
	return tx.Create(&controlPlacementInterval{TenantId: row.TenantId, Incarnation: row.Incarnation, FirstEpoch: row.Epoch,
		VPartition: place.VPartition, ShardGroup: place.Group, FromGeneration: int64(place.Generation), Protected: true}).Error
}

// continuous reports whether the request's pinned placement still holds: the plain group and
// generation comparison, and, where placement is authoritative, a protected, unbroken interval on the same
// route that began no later than the pin and no later than the request's epoch. Missing history
// is never continuity.
func (row journalRequest) continuous(tx *gorm.DB, place activationPlace) (bool, error) {
	if !row.atPlacement(place.EvidencePlacement) {
		return false, nil
	}
	if !place.Routed {
		return true, nil
	}
	var n int64
	err := tx.Model(&controlPlacementInterval{}).Where(`tenant_id = ? AND incarnation = ? AND broken_generation IS NULL AND protected
		AND vpartition = ? AND shard_group = ? AND from_generation <= ? AND first_epoch <= ?`,
		row.TenantId, row.Incarnation, place.VPartition, row.PlacementGroup, row.PlacementEpoch, row.Epoch).Count(&n).Error
	return n == 1, err
}

// settleInterval lifts the move fence once nothing an owner holds depends on the route: no open
// request, and the tenant's last completed activation left it in SHADOW. An aborted request does
// not change the effective mode, so a released ENFORCE stays protected behind it.
//
// Intervals exist only where the migration chain runs, on PostgreSQL.
func settleInterval(tx *gorm.DB, tenant string, incarnation uint) error {
	if tx.Dialector.Name() != "postgres" {
		return nil
	}
	var open int64
	if err := tx.Model(&journalRequest{}).Where("tenant_id = ? AND incarnation = ? AND finished_at IS NULL", tenant, incarnation).Count(&open).Error; err != nil || open != 0 {
		return err
	}
	var last []journalRequest
	if err := tx.Where("tenant_id = ? AND incarnation = ? AND phase = ?", tenant, incarnation, completeActivation).
		Order("epoch DESC").Limit(1).Find(&last).Error; err != nil {
		return err
	}
	if len(last) == 1 && last[0].Target == control.ModeEnforce {
		return nil
	}
	return tx.Model(&controlPlacementInterval{}).Where("tenant_id = ? AND incarnation = ? AND broken_generation IS NULL", tenant, incarnation).
		UpdateColumn("protected", false).Error
}

// protectedRoute reports whether a placement change would touch a protected interval: one on
// the vpartition being reassigned, or the tenant whose pin changes. The database triggers refuse
// the same change; this answers first, with the fence error, for this release's own writers.
func protectedRoute(tx *gorm.DB, vpartition *int, tenant string) (bool, error) {
	if tx.Dialector.Name() != "postgres" {
		return false, nil
	}
	q := tx.Model(&controlPlacementInterval{}).Where("broken_generation IS NULL AND protected")
	if vpartition != nil {
		q = q.Where("vpartition = ?", *vpartition)
	} else {
		q = q.Where("tenant_id = ?", tenant)
	}
	var n int64
	err := q.Count(&n).Error
	return n != 0, err
}

func errFencedIf(fenced bool) error {
	if fenced {
		return errActivationFenced
	}
	return nil
}
