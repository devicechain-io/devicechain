// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"strings"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlWriterEvidenceSchema())

// writerEvidenceRelations are the tables that hold a tenant's route and activation evidence and came
// after the interlock (NewControlWriterAdmissionSchema).
const writerEvidenceRelations = "control_activation_rounds control_http_pull_exclusions control_external_route_history"

// writerEvidenceFloorSource also counts their guards, so no floor is raised without them.
var writerEvidenceFloorSource = strings.Replace(writerFloorSource, "guards <> 19", "guards <> 22", 1)

// NewControlWriterEvidenceSchema extends the writer interlock to them. The guards and the count change
// together, so the catalog check always sees one set or the other.
func NewControlWriterEvidenceSchema() *gormigrate.Migration {
	return commandMigrationV20("20270420000407", func(tx *gorm.DB) error {
		done, err := writerEvidenceGuarded(tx)
		if err != nil {
			return err
		}
		if !done {
			for _, table := range strings.Fields(writerEvidenceRelations) {
				if err := attachWriterTrigger(tx, table, "dc_admit_control_writer", "BEFORE INSERT OR UPDATE OR DELETE OR TRUNCATE", "STATEMENT WHEN "+writerGuardWhen, "dc_admit_control_writer"); err != nil {
					return err
				}
			}
			if err := tx.Exec("CREATE OR REPLACE FUNCTION " + writerSchema + "dc_preserve_writer_floor() RETURNS trigger LANGUAGE plpgsql SET search_path = pg_catalog AS $writer$" + writerEvidenceFloorSource + "$writer$").Error; err != nil {
				return err
			}
		}
		return checkRaisableWriters(tx)
	})
}

func writerEvidenceGuarded(tx *gorm.DB) (done bool, err error) {
	err = tx.Raw(`SELECT EXISTS (SELECT FROM pg_catalog.pg_proc
 WHERE oid = pg_catalog.to_regprocedure('"command-delivery".dc_preserve_writer_floor()') AND prosrc = ?)`, writerEvidenceFloorSource).Scan(&done).Error
	return done, err
}

// checkRaisableWriters is the catalog check a raise needs: every guard, these included.
func checkRaisableWriters(tx *gorm.DB) error {
	done, err := writerEvidenceGuarded(tx)
	if err == nil && !done {
		err = errors.New("the command-delivery evidence tables have no control writer guard")
	}
	if err != nil {
		return err
	}
	return CheckControlWriterAdmission(tx)
}
