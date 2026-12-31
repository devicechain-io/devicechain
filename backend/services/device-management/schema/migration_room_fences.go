// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"github.com/devicechain-io/dc-microservice/rdb"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewRoomFencesSchema())

type roomFence struct {
	TenantId   string `gorm:"primaryKey;not null;size:128;uniqueIndex:uix_room_fences_room"`
	Token      string `gorm:"primaryKey;not null;size:128"`
	BuildingId *uint  `gorm:"uniqueIndex:uix_room_fences_room;check:ck_room_fences_owner,(building_id IS NULL) = (fence_id IS NULL)"`
	SpaceKey   string `gorm:"not null;size:128;uniqueIndex:uix_room_fences_room"`
	FenceId    *uint  `gorm:"uniqueIndex:uix_room_fences_fence"`
}

func (roomFence) TableName() string { return "room_fences" }

func NewRoomFencesSchema() *gormigrate.Migration {
	return &gormigrate.Migration{ID: "20270701000004", Migrate: func(db *gorm.DB) error {
		row := &roomFence{}
		if !db.Migrator().HasTable(row) {
			if err := db.Migrator().CreateTable(row); err != nil {
				return err
			}
		}
		for _, index := range []string{"uix_room_fences_room", "uix_room_fences_fence"} {
			if !db.Migrator().HasIndex(row, index) {
				if err := db.Migrator().CreateIndex(row, index); err != nil {
					return err
				}
			}
		}
		if db.Dialector.Name() != "postgres" {
			return nil
		}
		return rdb.AlterBusyTables(db.Statement.Context, db, rdb.ShareRowExclusive,
			[]string{writerSchema + "buildings", writerSchema + "geo_fences"}, func(tx *gorm.DB) error {
				const alter = `ALTER TABLE "device-management".room_fences ADD CONSTRAINT `
				if err := addForeignKeyIfAbsent(tx, "room_fences", "fk_room_building", alter+
					`fk_room_building FOREIGN KEY (tenant_id,building_id) REFERENCES "device-management".buildings (tenant_id,id)`); err != nil {
					return err
				}
				return addForeignKeyIfAbsent(tx, "room_fences", "fk_room_fence", alter+
					`fk_room_fence FOREIGN KEY (fence_id) REFERENCES "device-management".geo_fences (id)`)
			})
	}}
}
