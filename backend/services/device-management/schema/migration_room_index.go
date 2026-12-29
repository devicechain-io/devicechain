// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"encoding/json"
	"errors"

	"github.com/devicechain-io/dc-device-management/internal/roomindex"
	"github.com/devicechain-io/dc-microservice/rdb"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var _ = MigrationChain.Register(NewRoomIndexSchema())

type roomIndexSpace struct {
	FloorOrder *int64
	OriginXMm  *int64
	OriginYMm  *int64
	OutlineMm  *string `gorm:"type:jsonb"`
}

func (roomIndexSpace) TableName() string { return "building_spaces" }

type roomIndexBuilding struct {
	ID               uint
	TenantId         string
	PublishedVersion int32
}

func (roomIndexBuilding) TableName() string { return "buildings" }

type roomIndexVersion struct {
	Document datatypes.JSON
}

func (roomIndexVersion) TableName() string { return "building_versions" }

func NewRoomIndexSchema() *gormigrate.Migration {
	return &gormigrate.Migration{ID: "20270701000003", Migrate: func(db *gorm.DB) error {
		if db.Dialector.Name() == "postgres" {
			err := rdb.AlterBusyTables(db.Statement.Context, db, rdb.AccessExclusive, []string{writerSchema + "building_spaces"}, func(tx *gorm.DB) error {
				return tx.Exec(`ALTER TABLE "device-management".building_spaces
					ADD COLUMN IF NOT EXISTS floor_order bigint,
					ADD COLUMN IF NOT EXISTS origin_x_mm bigint,
					ADD COLUMN IF NOT EXISTS origin_y_mm bigint,
					ADD COLUMN IF NOT EXISTS outline_mm jsonb`).Error
			})
			if err != nil {
				return err
			}
		} else {
			row := &roomIndexSpace{}
			for _, field := range []string{"FloorOrder", "OriginXMm", "OriginYMm", "OutlineMm"} {
				if !db.Migrator().HasColumn(row, field) {
					if err := db.Migrator().AddColumn(row, field); err != nil {
						return err
					}
				}
			}
		}
		return fillRoomIndex(db)
	}}
}

// One bounded plan per commit, in publish lock order. A restart skips completed
// rows. Old writers can still publish NULLs during overlap, so readers must
// stay disabled until those writers drain and a final sweep has run.
func fillRoomIndex(db *gorm.DB) error {
	var after uint
	for {
		var b roomIndexBuilding
		err := retryOwnerMigration(db.Statement.Context, func() error {
			b = roomIndexBuilding{}
			return db.Transaction(func(tx *gorm.DB) error {
				if tx.Dialector.Name() == "postgres" {
					if err := tx.Exec("SET LOCAL lock_timeout = '500ms'").Error; err != nil {
						return err
					}
				}
				q := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
					Where(`id > ? AND EXISTS (SELECT 1 FROM building_spaces s WHERE s.tenant_id = buildings.tenant_id
						AND s.building_id = buildings.id AND s.version = buildings.published_version AND s.outline_mm IS NULL)`, after).
					Order("id").Limit(1).Find(&b)
				if q.Error != nil || q.RowsAffected == 0 {
					return q.Error
				}
				return fillBuildingRooms(tx, b)
			})
		})
		if err != nil || b.ID == 0 {
			return err
		}
		after = b.ID
	}
}

func fillBuildingRooms(tx *gorm.DB, b roomIndexBuilding) error {
	var v roomIndexVersion
	const active = "tenant_id = ? AND building_id = ? AND version = ?"
	if err := tx.Where(active, b.TenantId, b.ID, b.PublishedVersion).Take(&v).Error; err != nil {
		return err
	}
	var plan struct {
		Floors []struct {
			Key   string
			Order int64
			Rooms []struct {
				Key     string
				Polygon [][2]float64
			}
		}
	}
	if err := json.Unmarshal(v.Document, &plan); err != nil {
		return err
	}
	missing := func() *gorm.DB {
		return tx.Model(&roomIndexSpace{}).Where(active, b.TenantId, b.ID, b.PublishedVersion).Where("outline_mm IS NULL")
	}
	for _, floor := range plan.Floors {
		for _, room := range floor.Rooms {
			origin, outline, err := roomindex.Local(room.Polygon)
			if err != nil {
				return err
			}
			data := roomIndexSpace{FloorOrder: &floor.Order, OriginXMm: &origin[0], OriginYMm: &origin[1], OutlineMm: new(string(outline))}
			if err := missing().Where("floor_key = ? AND space_key = ?", floor.Key, room.Key).Updates(data).Error; err != nil {
				return err
			}
		}
	}
	var left int64
	if err := missing().Count(&left).Error; err != nil {
		return err
	}
	if left != 0 {
		return errors.New("active building room missing from published document")
	}
	return nil
}
