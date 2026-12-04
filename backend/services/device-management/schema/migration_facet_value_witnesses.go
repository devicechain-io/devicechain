// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewFacetValueWitnessesSchema())

// The primary key starts with the complete lookup key. Separate witness rows let
// writes to different entities proceed without a shared per-facet counter lock.
type facetValueWitnessSnapshot struct {
	TenantID    string `gorm:"primaryKey;size:128"`
	EntityType  string `gorm:"primaryKey;size:32"`
	AttrKey     string `gorm:"primaryKey;size:256"`
	ValueType   string `gorm:"primaryKey;size:16"`
	AttributeID int64  `gorm:"primaryKey;autoIncrement:false"`
}

func (facetValueWitnessSnapshot) TableName() string { return "facet_value_witnesses" }

const facetValueWitnessTable = `"device-management".facet_value_witnesses`

func facetValueWitnessCondition(prefix string) string {
	return prefix + "scope = 'SHARED' AND " + prefix + "value IS NOT NULL AND " + prefix + "deleted_at IS NULL"
}

var backfillFacetValueWitnesses = `INSERT INTO ` + facetValueWitnessTable + `
 (tenant_id, entity_type, attr_key, value_type, attribute_id)
 SELECT tenant_id, entity_type, attr_key, value_type, id FROM "device-management".entity_attributes
 WHERE ` + facetValueWitnessCondition("") + ` ON CONFLICT DO NOTHING`

var maintainFacetValueWitnesses = `CREATE OR REPLACE FUNCTION "device-management".dc_maintain_facet_value_witness()
RETURNS trigger LANGUAGE plpgsql AS $witness$
DECLARE
  had_value boolean := false;
  has_value boolean := false;
BEGIN
  IF TG_OP = 'TRUNCATE' THEN
    TRUNCATE TABLE ` + facetValueWitnessTable + `;
    RETURN NULL;
  END IF;
  IF TG_OP <> 'INSERT' THEN
    had_value := ` + facetValueWitnessCondition("OLD.") + `;
  END IF;
  IF TG_OP <> 'DELETE' THEN
    has_value := ` + facetValueWitnessCondition("NEW.") + `;
  END IF;
  IF had_value AND has_value THEN
    IF (OLD.tenant_id, OLD.entity_type, OLD.attr_key, OLD.value_type, OLD.id)
       = (NEW.tenant_id, NEW.entity_type, NEW.attr_key, NEW.value_type, NEW.id) THEN
      RETURN NULL;
    END IF;
  END IF;
  IF had_value THEN
    DELETE FROM ` + facetValueWitnessTable + `
    WHERE (tenant_id, entity_type, attr_key, value_type, attribute_id)
        = (OLD.tenant_id, OLD.entity_type, OLD.attr_key, OLD.value_type, OLD.id);
  END IF;
  IF has_value THEN
    INSERT INTO ` + facetValueWitnessTable + ` (tenant_id, entity_type, attr_key, value_type, attribute_id)
    VALUES (NEW.tenant_id, NEW.entity_type, NEW.attr_key, NEW.value_type, NEW.id);
  END IF;
  RETURN NULL;
END;
$witness$`

// NewFacetValueWitnessesSchema maintains a sparse projection of existing
// attributes. A partial index on the source table still permits a sequential
// scan of that table. The projection contains no NULL values in any plan.
//
// The source write lock covers the backfill and trigger installation in one
// transaction. Existing and rolling pods keep writing to the same table, and
// their next write after the lock releases runs the triggers. If the process
// stops after commit but before gormigrate records the ID, replay can recreate
// the triggers and insert the already-present witnesses without duplicates.
func NewFacetValueWitnessesSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270113173000",
		Migrate: func(db *gorm.DB) error {
			if db.Dialector.Name() != "postgres" {
				return nil
			}
			return db.Transaction(func(tx *gorm.DB) error {
				if err := tx.Exec(`LOCK TABLE "device-management".entity_attributes IN SHARE ROW EXCLUSIVE MODE`).Error; err != nil {
					return err
				}
				if err := tx.AutoMigrate(&facetValueWitnessSnapshot{}); err != nil {
					return err
				}
				for _, stmt := range []string{
					backfillFacetValueWitnesses,
					maintainFacetValueWitnesses,
					`CREATE OR REPLACE TRIGGER dc_facet_value_witness_row
 AFTER INSERT OR UPDATE OR DELETE ON "device-management".entity_attributes
 FOR EACH ROW EXECUTE FUNCTION "device-management".dc_maintain_facet_value_witness()`,
					`CREATE OR REPLACE TRIGGER dc_facet_value_witness_truncate
 AFTER TRUNCATE ON "device-management".entity_attributes
 FOR EACH STATEMENT EXECUTE FUNCTION "device-management".dc_maintain_facet_value_witness()`,
					`ANALYZE ` + facetValueWitnessTable,
				} {
					if err := tx.Exec(stmt).Error; err != nil {
						return err
					}
				}
				return nil
			})
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("facet value witnesses cannot be rolled back during a rolling upgrade")
		},
	}
}
