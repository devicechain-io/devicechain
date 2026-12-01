// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/devicechain-io/dc-microservice/control"
)

// AttributeGeneration survives unset, including an unset of an absent key.
// Previous-release pods bump these heads too (v1.9.0 already did), so a head's ORIGIN columns can
// be left behind by an older pod's bump; see Origin. A head is evidence only when read in a
// transaction that passed the future activation check.
// The surrogate ID follows PendingAttributeRepair; the tenant-bearing unique
// key also follows the area's attribute upsert convention. There is no device FK:
// previous-release device deletes must remain possible during a rolling upgrade.
type AttributeGeneration struct {
	ID         uint   `gorm:"primaryKey"`
	TenantId   string `gorm:"not null;size:128;uniqueIndex:uix_attribute_generation_key,priority:1"`
	DeviceId   uint   `gorm:"type:bigint;not null;uniqueIndex:uix_attribute_generation_key,priority:2"`
	Scope      string `gorm:"not null;size:32;uniqueIndex:uix_attribute_generation_key,priority:3"`
	AttrKey    string `gorm:"not null;size:256;uniqueIndex:uix_attribute_generation_key,priority:4"`
	Generation int64  `gorm:"not null"`
	UpdatedAt  time.Time

	// The ORIGIN of the write that set this head (ADR-088 C1; NewAttributeOriginSchema): its
	// control.Class, a writer reference ("principal:", "service:" or "fleetop:"), and the
	// generation they were written for. Recorded, never enforced. Read them ONLY through Origin:
	// a raw read would take a class an older pod's bump left behind for the value it replaced.
	//
	// The writer reference that names a person is the same sign-in name fleet operation contracts
	// and events already hold. It is deleted with the device and with the tenant, and never served.
	OriginClass      sql.NullString `gorm:"size:16"`
	OriginWriter     sql.NullString `gorm:"type:text"`
	OriginGeneration sql.NullInt64
}

// Origin is the ONE reader of the origin columns. The stamp is recorded only when it was written
// for the head's current generation: a previous-release pod's bump moves the generation and leaves
// the columns alone, and a stamp for an earlier generation describes a value that no longer
// stands. An unknown class or an invalid writer is unrecorded too. Unrecorded is never read as a
// class by a display; only an admission rule may read it as the lowest.
func (h AttributeGeneration) Origin() (control.Stamp, bool) {
	if !h.OriginGeneration.Valid || h.OriginGeneration.Int64 != h.Generation {
		return control.Stamp{}, false
	}
	class, recorded := control.Parse(h.OriginClass)
	if !recorded || !h.OriginWriter.Valid {
		return control.Stamp{}, false
	}
	stamp := control.Stamp{Class: class, Writer: h.OriginWriter.String}
	if stamp.Validate() != nil {
		return control.Stamp{}, false
	}
	return stamp, true
}

// TableName sorts the table beside entity_attributes and AFTER devices. Tenant purge orders the
// tables that have no foreign key alphabetically, so it deletes a tenant's devices before this
// table, which is the order every writer and device delete take: device row first, then its child
// rows. Had the table sorted before devices, purge would hold a head row a device delete is about
// to remove while waiting for that delete's device row lock, and the two would deadlock (40P01).
func (AttributeGeneration) TableName() string { return "entity_attribute_generations" }

func attributeGeneration(tx *gorm.DB, deviceID uint, scope, key string) (int64, bool, error) {
	var head AttributeGeneration
	err := tx.Where("device_id = ? AND scope = ? AND attr_key = ?", deviceID, scope, key).First(&head).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, false, nil
	}
	return head.Generation, err == nil, err
}

// bumpAttributeGenerationTx moves a head to a fresh generation and writes its origin in the same
// upsert, on the insert and on the conflict arm alike: the stamp's class and writer with
// origin_generation = the new generation, or, for a nil stamp, all three NULL explicitly, so a
// head moved by an unstamped write never keeps the class of the value it replaced.
func bumpAttributeGenerationTx(tx *gorm.DB, deviceID uint, scope, key string, stamp *control.Stamp) (int64, error) {
	var next int64
	updates := map[string]any{"updated_at": time.Now()}
	if tx.Dialector.Name() == "postgres" {
		if err := tx.Raw(`SELECT nextval('"device-management".entity_attribute_generation_seq')`).Scan(&next).Error; err != nil {
			return 0, err
		}
		// One nextval per bump: the value just drawn is both the insert's and the update's.
		updates["generation"] = next
	} else {
		// SQLite tests are single-writer; allocate inside the owning transaction. The tenant's own
		// maximum is enough there: a head is compared only with heads of the same device.
		if err := tx.Model(&AttributeGeneration{}).
			Select("COALESCE(MAX(generation), 0) + 1").Scan(&next).Error; err != nil {
			return 0, err
		}
		updates["generation"] = next
	}
	head := AttributeGeneration{DeviceId: deviceID, Scope: scope, AttrKey: key, Generation: next}
	if stamp != nil {
		head.OriginClass = sql.NullString{String: string(stamp.Class), Valid: true}
		head.OriginWriter = sql.NullString{String: stamp.Writer, Valid: true}
		head.OriginGeneration = sql.NullInt64{Int64: next, Valid: true}
	}
	updates["origin_class"], updates["origin_writer"], updates["origin_generation"] =
		head.OriginClass, head.OriginWriter, head.OriginGeneration
	err := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "device_id"}, {Name: "scope"}, {Name: "attr_key"}},
		DoUpdates: clause.Assignments(updates),
	}, clause.Returning{}).Create(&head).Error
	return head.Generation, err
}
