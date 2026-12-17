// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewOperationObserverSchema())

// NewOperationObserverSchema keeps what the Observer itself saw of a cloud operation beside
// the latest report from anyone. The shared columns are written by runners and the Observer
// alike, so on their own they cannot prove that the Observer saw anything.
//
// conflicted is set, and stays set, when two reports of one operation name a different type,
// target or run. Rows recorded earlier keep NULL observer columns, which prove nothing. An
// older manager does not write them, so its reports prove nothing either.
func NewOperationObserverSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270320005000",
		Migrate: func(tx *gorm.DB) error {
			for _, ddl := range operationObserverStatements {
				if err := tx.Exec(ddl).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}

// A run's attribution and an operation's are evidence: once recorded they do not change,
// whoever asks. The guards compare through jsonb so that one function covers both tables.
var operationObserverStatements = []string{
	`ALTER TABLE cloud_operations
		ADD COLUMN IF NOT EXISTS observer_status text,
		ADD COLUMN IF NOT EXISTS observer_type text,
		ADD COLUMN IF NOT EXISTS observer_target text,
		ADD COLUMN IF NOT EXISTS observer_run_id bigint,
		ADD COLUMN IF NOT EXISTS conflicted boolean NOT NULL DEFAULT false`,
	`CREATE OR REPLACE FUNCTION fleet_evidence_guard() RETURNS trigger LANGUAGE plpgsql AS $fn$
	DECLARE
		was jsonb := to_jsonb(OLD);
		becomes jsonb := to_jsonb(NEW);
		name text;
	BEGIN
		FOREACH name IN ARRAY TG_ARGV LOOP
			IF was->name IN ('null'::jsonb, 'false'::jsonb) THEN
				CONTINUE; -- Not recorded yet.
			END IF;
			IF becomes->name IS DISTINCT FROM was->name THEN
				RAISE EXCEPTION '%.% is evidence and cannot change once recorded', TG_TABLE_NAME, name
					USING ERRCODE = 'restrict_violation';
			END IF;
		END LOOP;
		RETURN NEW;
	END
	$fn$`,
	`CREATE OR REPLACE TRIGGER tr_cloud_operations_evidence BEFORE UPDATE ON cloud_operations
		FOR EACH ROW EXECUTE FUNCTION fleet_evidence_guard('cluster_uid', 'operation_name', 'operation_type', 'target_link',
			'run_id', 'observer_type', 'observer_target', 'observer_run_id', 'conflicted')`,
	`CREATE OR REPLACE TRIGGER tr_runs_evidence BEFORE UPDATE ON runs
		FOR EACH ROW EXECUTE FUNCTION fleet_evidence_guard('run_uid', 'cluster_uid', 'epoch', 'request_id',
			'actor_id', 'actor_issuer', 'kind')`,
}
