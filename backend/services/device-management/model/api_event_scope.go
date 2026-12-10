// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"slices"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// EventScopeSnapshot contains the graph facts stamped onto one event. Memberships
// include the reporting device and its tracked targets. AccessScope is set only
// for the reporting device's memberships at the published access version.
type EventScopeSnapshot struct {
	Relationships []EntityRelationship
	Memberships   []GroupMembership
}

// EventScope reads from the tenant's database, including when called through CachedApi.
// The first SELECT fixes the snapshot for both stamps. A writer can commit between
// the reads without mixing its new memberships or access versions with older edges.
func (api *Api) EventScope(ctx context.Context, deviceId uint) (EventScopeSnapshot, error) {
	if _, ok := core.TenantFromContext(ctx); !ok {
		return EventScopeSnapshot{}, core.ErrNoTenant
	}
	db := api.RDB.DB(ctx)
	var snapshot EventScopeSnapshot
	err := db.Transaction(func(tx *gorm.DB) error {
		var err error
		snapshot, err = eventScopeOnDB(tx, deviceId)
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return EventScopeSnapshot{}, err
	}
	api.ceilings.observeTracked(len(snapshot.Relationships))
	return snapshot, nil
}

func eventScopeOnDB(db *gorm.DB, deviceId uint) (EventScopeSnapshot, error) {
	var snapshot EventScopeSnapshot
	query := entityRelationshipFilters(db, trackedDeviceRelationships(deviceId))(db.Model(&EntityRelationship{}))
	if err := query.Order((EntityRelationship{}).DefaultOrder()).Find(&snapshot.Relationships).Error; err != nil {
		return EventScopeSnapshot{}, err
	}

	device := membershipTarget{string(entity.TypeDevice), deviceId}
	targets := []membershipTarget{device}
	seen := map[membershipTarget]bool{device: true}
	for _, edge := range snapshot.Relationships {
		target := membershipTarget{edge.TargetType, edge.TargetId}
		if edge.TargetToken != "" && !seen[target] {
			seen[target] = true
			targets = append(targets, target)
		}
	}
	rows := make(map[membershipTarget][]EntityGroupMembership)
	for batch := range slices.Chunk(targets, rdb.MaxLookupKeys) {
		keys := make([][]any, len(batch))
		for i, target := range batch {
			keys[i] = []any{target.kind, target.id}
		}
		var memberships []EntityGroupMembership
		if err := db.Where("(entity_type, entity_id) IN ?", keys).Find(&memberships).Error; err != nil {
			return EventScopeSnapshot{}, err
		}
		for _, row := range memberships {
			target := membershipTarget{row.EntityType, row.EntityId}
			rows[target] = append(rows[target], row)
		}
	}
	var access map[uint]accessGroup
	if len(rows[device]) != 0 {
		var err error
		access, err = accessGroupsOnDB(db)
		if err != nil {
			return EventScopeSnapshot{}, err
		}
	}
	for _, target := range targets {
		for _, row := range rows[target] {
			group, ok := access[row.GroupId]
			snapshot.Memberships = append(snapshot.Memberships, GroupMembership{
				GroupId: row.GroupId, GroupToken: row.GroupToken, SelectorVersion: row.SelectorVersion,
				AccessScope: target == device && ok && group.Version == row.SelectorVersion,
			})
		}
	}
	return snapshot, nil
}

type membershipTarget struct {
	kind string
	id   uint
}
