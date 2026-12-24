// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"time"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/rdb"
)

var _ = MigrationChain.Register(NewShadowPublishersSchema())

// A companion preserves old pods' INSERT and prepared SELECT * shapes.
// No backfill: a current API lookup cannot identify an earlier process.
type shadowPublisherSnapshot struct {
	BootID             string    `gorm:"type:text;primaryKey"`
	PodUID             string    `gorm:"column:pod_uid;not null"`
	NodeUID            string    `gorm:"column:node_uid;not null"`
	ContainerID        string    `gorm:"not null"`
	ContainerStartedAt time.Time `gorm:"not null"`
	ProcessStartedAt   time.Time `gorm:"not null"`
	TenantID           *string   `gorm:"type:varchar(128);check:shadow_publisher_instance,tenant_id IS NULL"`
}

func (shadowPublisherSnapshot) TableName() string { return "command_shadow_publishers" }

func NewShadowPublishersSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270414000001",
		Migrate: func(db *gorm.DB) error {
			if db.Dialector.Name() != "postgres" {
				return nil
			}
			const child = `"command-delivery".command_shadow_publishers`
			table := &shadowPublisherSnapshot{}
			if !db.Migrator().HasTable(table) {
				if err := db.Migrator().CreateTable(table); err != nil {
					return err
				}
			}
			var linked bool
			if err := db.Raw(`SELECT EXISTS (SELECT FROM pg_constraint
 WHERE conrelid=?::regclass AND conname='shadow_publisher_boot')`, child).Row().Scan(&linked); err != nil {
				return err
			}
			if linked {
				return rdb.AlterBusyTable(db.Statement.Context, db, child, installShadowPublishers)
			}
			// Before the FK exists, the v1.18 purge sees two independent
			// tenant_id tables and visits boots before publishers.
			return rdb.AlterBusyTables(db.Statement.Context, db, rdb.ShareRowExclusive,
				[]string{`"command-delivery".command_shadow_boots`, child}, func(tx *gorm.DB) error {
					if err := tx.Exec(shadowPublisherBootFK).Error; err != nil {
						return err
					}
					return installShadowPublishers(tx)
				})
		},
		Rollback: func(*gorm.DB) error { return errors.New("command activation proofs must survive rollback") },
	}
}

const shadowPublisherBootFK = `ALTER TABLE "command-delivery".command_shadow_publishers
 ADD CONSTRAINT shadow_publisher_boot FOREIGN KEY (boot_id)
 REFERENCES "command-delivery".command_shadow_boots(boot_id) ON DELETE CASCADE`

func installShadowPublishers(tx *gorm.DB) error {
	var ok bool
	if err := tx.Raw(`SELECT
 (SELECT string_agg(a.attname||':'||format_type(a.atttypid,a.atttypmod)||
 CASE WHEN a.attnotnull THEN '!' ELSE '' END,',' ORDER BY a.attnum)
 FROM pg_attribute a WHERE a.attrelid=c.oid AND a.attnum>0 AND NOT a.attisdropped)
 = 'boot_id:text!,pod_uid:text!,node_uid:text!,container_id:text!,container_started_at:timestamp with time zone!,process_started_at:timestamp with time zone!,tenant_id:character varying(128)'
 AND EXISTS (SELECT FROM pg_constraint WHERE conrelid=c.oid AND contype='p' AND conkey=ARRAY[1]::smallint[])
 AND EXISTS (SELECT FROM pg_constraint WHERE conrelid=c.oid AND contype='c' AND convalidated AND pg_get_expr(conbin,conrelid)='(tenant_id IS NULL)')
 AND EXISTS (SELECT FROM pg_constraint WHERE conrelid=c.oid AND contype='f' AND convalidated AND confdeltype='c'
 AND confrelid='"command-delivery".command_shadow_boots'::regclass AND conkey=ARRAY[1]::smallint[] AND confkey=ARRAY[1]::smallint[])
 FROM pg_class c WHERE c.oid='"command-delivery".command_shadow_publishers'::regclass`).Scan(&ok).Error; err != nil {
		return err
	}
	if !ok {
		return errors.New("unexpected command shadow publisher storage")
	}
	// A pin goes only with its registration, including old clients deleting
	// the parent. BootID is already constrained to equal process_key_id.
	return tx.Exec(`CREATE OR REPLACE FUNCTION "command-delivery".dc_protect_publisher() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_OP = 'UPDATE' OR EXISTS (SELECT FROM "command-delivery".command_shadow_boots WHERE boot_id=OLD.boot_id) THEN
 RAISE EXCEPTION 'immutable publisher identity';
 END IF;
 RETURN OLD;
END;
$$;
CREATE OR REPLACE TRIGGER dc_protect_publisher BEFORE DELETE OR UPDATE ON "command-delivery".command_shadow_publishers
 FOR EACH ROW EXECUTE FUNCTION "command-delivery".dc_protect_publisher()`).Error
}
