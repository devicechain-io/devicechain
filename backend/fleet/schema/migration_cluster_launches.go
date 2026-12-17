// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270320010000",
	Migrate: func(tx *gorm.DB) error {
		type providerClusterLaunch struct {
			ID                   string    `gorm:"type:uuid;primaryKey"`
			ProjectID            string    `gorm:"type:text;not null"`
			ClusterUID           string    `gorm:"type:uuid;not null"`
			Cloud                string    `gorm:"type:text;not null"`
			CloudProject         string    `gorm:"type:text;not null"`
			Location             string    `gorm:"type:text;not null"`
			CloudName            string    `gorm:"type:text;not null"`
			RequestID            string    `gorm:"type:text;not null"`
			Request              string    `gorm:"type:text;not null"`
			RequestDigest        string    `gorm:"type:text;not null"`
			RequesterIssuer      string    `gorm:"type:text;not null"`
			RequesterSubject     string    `gorm:"type:text;not null"`
			RequesterIncarnation string    `gorm:"type:text;not null"`
			RequesterSid         string    `gorm:"type:text;not null"`
			State                string    `gorm:"type:text;not null"`
			OperationName        *string   `gorm:"type:text"`
			OperationID          *int64    `gorm:"type:bigint"`
			LastProgressAt       time.Time `gorm:"type:timestamptz;not null"`
		}
		type providerClusterLaunchEvent struct {
			LaunchID string    `gorm:"type:uuid;primaryKey"`
			Seq      int64     `gorm:"primaryKey;autoIncrement:false"`
			State    string    `gorm:"type:text;not null"`
			At       time.Time `gorm:"type:timestamptz;not null"`
		}
		for _, snapshot := range []any{&providerClusterLaunch{}, &providerClusterLaunchEvent{}} {
			if !tx.Migrator().HasTable(snapshot) {
				if err := tx.Migrator().CreateTable(snapshot); err != nil {
					return err
				}
			}
		}
		for _, c := range []struct{ table, name, definition string }{
			{"provider_cluster_launches", "fk_launch_project", "FOREIGN KEY (project_id) REFERENCES provider_projects (id)"},
			{"provider_cluster_launches", "fk_launch_target", "FOREIGN KEY (cluster_uid) REFERENCES cloud_identities (cluster_uid)"},
			{"provider_cluster_launches", "fk_launch_observation", "FOREIGN KEY (operation_id) REFERENCES cloud_operations (id)"},
			{"provider_cluster_launches", "ck_launch_request_v1", `CHECK (request_id <> '' AND jsonb_typeof(request::jsonb) = 'object' AND request_digest ~ '^sha256:[0-9a-f]{64}$')`},
			{"provider_cluster_launches", "ck_launch_person_v1", `CHECK (requester_issuer <> '' AND requester_subject <> '' AND requester_incarnation <> '' AND requester_sid <> '')`},
			{"provider_cluster_launches", "ck_launch_state_v1", `CHECK ((state = 'REQUESTED' AND operation_name IS NULL AND operation_id IS NULL)
				OR (state = 'UNKNOWN' AND operation_id IS NULL)
				OR (state IN ('SUCCEEDED','FAILED') AND operation_name IS NOT NULL AND operation_id IS NOT NULL))`},
			{"provider_cluster_launches", "ck_launch_operation_name_v1", `CHECK (operation_name <> '')`},
			{"provider_cluster_launches", "ck_launch_cloud_v1", `CHECK (cloud = 'gke'
				AND (request::jsonb->>'cloudProject') IS NOT DISTINCT FROM cloud_project
				AND (request::jsonb->>'location') IS NOT DISTINCT FROM location
				AND (request::jsonb->>'cloudName') IS NOT DISTINCT FROM cloud_name)`},
			{"provider_cluster_launch_events", "fk_launch_event", "FOREIGN KEY (launch_id) REFERENCES provider_cluster_launches (id)"},
		} {
			present, err := constraintExists(tx, c.table, c.name)
			if err != nil {
				return err
			}
			if !present {
				if err := tx.Exec("ALTER TABLE " + c.table + " ADD CONSTRAINT " + c.name + " " + c.definition).Error; err != nil {
					return err
				}
			}
		}
		for _, ddl := range launchStatements {
			if err := tx.Exec(ddl).Error; err != nil {
				return err
			}
		}
		return nil
	},
})

// A launch holds its target while it may have created something: before the outcome is
// known, and for good once it succeeded, because the identity stays INTENT until something
// else moves it on. Only a reconciled failure gives the target back.
//
// The target is held twice. The cluster UID is one writer-slot target across all provider
// projects. The cloud tuple is what the submission names, recorded when it was requested:
// an identity's own project, location and name can change while a launch is in flight, so
// another identity could otherwise take over the same tuple. Cloud names carry a nonce that
// is never reused, so holding a succeeded tuple for good costs nothing.
//
// No state repeats, so the state also determines the gap-free event number.
var launchStatements = []string{
	`CREATE UNIQUE INDEX IF NOT EXISTS uix_provider_cluster_launches_request
		ON provider_cluster_launches (project_id, request_id)`,
	`CREATE UNIQUE INDEX IF NOT EXISTS uix_provider_cluster_launches_target
		ON provider_cluster_launches (cluster_uid) WHERE state IN ('REQUESTED','UNKNOWN','SUCCEEDED')`,
	`CREATE UNIQUE INDEX IF NOT EXISTS uix_provider_cluster_launches_cloud
		ON provider_cluster_launches (cloud, cloud_project, location, cloud_name) WHERE state IN ('REQUESTED','UNKNOWN','SUCCEEDED')`,
	`CREATE OR REPLACE FUNCTION provider_cluster_launch_guard() RETURNS trigger LANGUAGE plpgsql AS $fn$
	DECLARE
		step bigint;
		matches boolean;
	BEGIN
		IF TG_TABLE_NAME = 'provider_cluster_launch_events' AND TG_OP = 'INSERT' THEN
			EXECUTE format('SELECT EXISTS (SELECT FROM %I.provider_cluster_launches
				WHERE id = $1 AND state = $2 AND last_progress_at = $3)', TG_TABLE_SCHEMA)
				INTO matches USING NEW.launch_id, NEW.state, NEW.at;
			IF matches AND NEW.seq = (CASE NEW.state WHEN 'REQUESTED' THEN 1 WHEN 'UNKNOWN' THEN 2 ELSE 3 END) THEN
				RETURN NEW;
			END IF;
		END IF;
		IF TG_TABLE_NAME = 'provider_cluster_launch_events' OR TG_OP IN ('DELETE','TRUNCATE') THEN
			RAISE EXCEPTION 'launch history is immutable' USING ERRCODE = 'restrict_violation';
		END IF;
		IF TG_OP = 'INSERT' AND NEW.state = 'REQUESTED' THEN
			step := 1;
		ELSIF TG_OP = 'UPDATE' THEN
			IF (to_jsonb(NEW) - ARRAY['state','operation_name','operation_id','last_progress_at'])
				IS DISTINCT FROM (to_jsonb(OLD) - ARRAY['state','operation_name','operation_id','last_progress_at']) THEN
				RAISE EXCEPTION 'immutable launch request' USING ERRCODE = 'restrict_violation';
			END IF;
			IF OLD.operation_name IS NOT NULL AND NEW.operation_name IS DISTINCT FROM OLD.operation_name THEN
				RAISE EXCEPTION 'launch operation is already bound' USING ERRCODE = 'restrict_violation';
			END IF;
			IF OLD.state = 'UNKNOWN' AND NEW.state = 'UNKNOWN' AND OLD.operation_name IS NULL AND NEW.operation_name IS NOT NULL THEN
				RETURN NULL; -- The submission answered. Its outcome is still unknown.
			END IF;
			IF OLD.state = 'REQUESTED' AND NEW.state = 'UNKNOWN' THEN
				step := 2;
			ELSIF OLD.state = 'UNKNOWN' AND NEW.state IN ('SUCCEEDED','FAILED') THEN
				-- Recording a new operation needs a key share of the identity. Wait for
				-- those in flight, then count in a fresh statement.
				EXECUTE format('SELECT FROM %I.cloud_identities WHERE cluster_uid = $1 FOR UPDATE', TG_TABLE_SCHEMA)
					USING NEW.cluster_uid;
				-- Every create of this cluster that no other launch has accounted for must
				-- be this one operation. A second, or one nobody attributed, may still be
				-- building the cluster.
				EXECUTE format($proof$
					SELECT coalesce(bool_and(o.id = $3 AND o.operation_name = $5
						AND o.operation_type = 'CREATE_CLUSTER' AND r.id IS NOT NULL
						AND o.observer_status = 'DONE'
						AND (($4 = 'SUCCEEDED' AND o.error_code IS NULL
								AND o.error_message IS NULL AND o.resolution IS NULL)
							OR ($4 = 'FAILED' AND o.error_code <> '' AND o.resolution = 'RECONCILED'))), false)
					FROM %1$I.cloud_operations o
					LEFT JOIN %1$I.runs r ON r.id = o.run_id AND r.cluster_uid = o.cluster_uid
						AND r.request_id = $2 AND r.kind = 'CREATE'
					WHERE o.cluster_uid = $1 AND coalesce(o.operation_type, 'CREATE_CLUSTER') = 'CREATE_CLUSTER'
						AND NOT EXISTS (SELECT FROM %1$I.provider_cluster_launches l
							WHERE l.operation_id = o.id AND l.id <> $2)
				$proof$, TG_TABLE_SCHEMA) INTO matches
					USING NEW.cluster_uid, NEW.id, NEW.operation_id, NEW.state, NEW.operation_name;
				IF NOT matches THEN
					RAISE EXCEPTION 'missing launch observation' USING ERRCODE = 'restrict_violation';
				END IF;
				step := 3;
			END IF;
		END IF;
		IF step IS NULL THEN
			RAISE EXCEPTION 'illegal launch transition' USING ERRCODE = 'restrict_violation';
		END IF;
		EXECUTE format('INSERT INTO %I.provider_cluster_launch_events (launch_id, seq, state, at)
			VALUES ($1, $2, $3, $4)', TG_TABLE_SCHEMA)
			USING NEW.id, step, NEW.state, NEW.last_progress_at;
		RETURN NULL;
	END
	$fn$`,
	`CREATE OR REPLACE TRIGGER tr_launch_guard AFTER INSERT OR UPDATE OR DELETE ON provider_cluster_launches
		FOR EACH ROW EXECUTE FUNCTION provider_cluster_launch_guard()`,
	`CREATE OR REPLACE TRIGGER tr_launch_event_guard BEFORE INSERT OR UPDATE OR DELETE ON provider_cluster_launch_events
		FOR EACH ROW EXECUTE FUNCTION provider_cluster_launch_guard()`,
	`CREATE OR REPLACE TRIGGER tr_launch_no_truncate BEFORE TRUNCATE ON provider_cluster_launches
		FOR EACH STATEMENT EXECUTE FUNCTION provider_cluster_launch_guard()`,
	`CREATE OR REPLACE TRIGGER tr_launch_event_no_truncate BEFORE TRUNCATE ON provider_cluster_launch_events
		FOR EACH STATEMENT EXECUTE FUNCTION provider_cluster_launch_guard()`,
}
