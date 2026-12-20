// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"time"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewShadowObservationsSchema())

// Keep the registry's SELECT * and INSERT shapes intact during overlap.
// The audit must outlive the registration, so there is no cascading FK.
type shadowObservationSnapshot struct {
	BootID       string    `gorm:"type:text;primaryKey"`
	Registration string    `gorm:"type:text;not null"`
	State        string    `gorm:"type:text;not null"`
	LookID       string    `gorm:"type:text;not null"`
	BeganAt      time.Time `gorm:"not null"`
	FirstAt      *time.Time
	FirstLook    string `gorm:"type:text;not null"`
	ObservedAt   *time.Time
	SecondLook   string  `gorm:"type:text;not null"`
	TenantID     *string `gorm:"type:varchar(128);check:shadow_observation_instance,tenant_id IS NULL"`
}

func (shadowObservationSnapshot) TableName() string { return "command_shadow_observations" }

func NewShadowObservationsSchema() *gormigrate.Migration {
	return commandMigrationV20("20270409000001", func(tx *gorm.DB) error {
		table := &shadowObservationSnapshot{}
		if !tx.Migrator().HasTable(table) {
			if err := tx.Migrator().CreateTable(table); err != nil {
				return err
			}
		}
		var ok bool
		err := tx.Raw(`SELECT
			(SELECT string_agg(a.attname||':'||format_type(a.atttypid,a.atttypmod)||
			 CASE WHEN a.attnotnull THEN '!' ELSE '' END,',' ORDER BY a.attnum)
			 FROM pg_attribute a WHERE a.attrelid=c.oid AND a.attnum>0 AND NOT a.attisdropped)
			= 'boot_id:text!,registration:text!,state:text!,look_id:text!,began_at:timestamp with time zone!,first_at:timestamp with time zone,first_look:text!,observed_at:timestamp with time zone,second_look:text!,tenant_id:character varying(128)'
			AND EXISTS (SELECT FROM pg_constraint WHERE conrelid=c.oid AND contype='p' AND conkey=ARRAY[1]::smallint[])
			AND EXISTS (SELECT FROM pg_constraint WHERE conrelid=c.oid AND contype='c' AND convalidated
			 AND pg_get_expr(conbin,conrelid)='(tenant_id IS NULL)')
			FROM pg_class c WHERE c.oid='"command-delivery".command_shadow_observations'::regclass`).Scan(&ok).Error
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("unexpected command shadow observation storage")
		}
		return nil
	})
}
