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
			ID                   string     `gorm:"type:uuid;primaryKey"`
			ProjectID            string     `gorm:"type:text;not null"`
			ClusterUID           string     `gorm:"type:uuid;not null"`
			Cloud                string     `gorm:"type:text;not null"`
			CloudProject         string     `gorm:"type:text;not null"`
			Location             string     `gorm:"type:text;not null"`
			CloudName            string     `gorm:"type:text;not null"`
			RequestID            string     `gorm:"type:text;not null"`
			Request              string     `gorm:"type:text;not null"`
			RequestDigest        string     `gorm:"type:text;not null"`
			RequesterIssuer      string     `gorm:"type:text;not null"`
			RequesterSubject     string     `gorm:"type:text;not null"`
			RequesterIncarnation string     `gorm:"type:text;not null"`
			RequesterSid         string     `gorm:"type:text;not null"`
			State                string     `gorm:"type:text;not null"`
			SubmissionDeadline   *time.Time `gorm:"type:timestamptz"`
			OperationName        *string    `gorm:"type:text"`
			OperationSource      *string    `gorm:"type:text"`
			OperationID          *int64     `gorm:"type:bigint"`
			CancelledIssuer      *string    `gorm:"type:text"`
			CancelledSubject     *string    `gorm:"type:text"`
			CancelledIncarnation *string    `gorm:"type:text"`
			CancelledSid         *string    `gorm:"type:text"`
			CancelReason         *string    `gorm:"type:text"`
			LastProgressAt       time.Time  `gorm:"type:timestamptz;not null"`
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
			{"provider_cluster_launches", "ck_launch_state_v1", `CHECK ((state IN ('REQUESTED','CANCELLED') AND submission_deadline IS NULL AND operation_name IS NULL AND operation_id IS NULL)
				OR (state = 'UNKNOWN' AND submission_deadline IS NOT NULL AND operation_id IS NULL)
				OR (state IN ('SUCCEEDED','FAILED') AND submission_deadline IS NOT NULL AND operation_name IS NOT NULL AND operation_id IS NOT NULL))`},
			{"provider_cluster_launches", "ck_launch_operation_name_v1", `CHECK (operation_name <> '')`},
			{"provider_cluster_launches", "ck_launch_operation_source_v1", `CHECK ((operation_name IS NULL) = (operation_source IS NULL)
				AND operation_source IN ('ANSWERED','ATTRIBUTED'))`},
			{"provider_cluster_launches", "ck_launch_cancel_v1", `CHECK (num_nonnulls(cancelled_issuer, cancelled_subject, cancelled_incarnation, cancelled_sid, cancel_reason)
				= (CASE state WHEN 'CANCELLED' THEN 5 ELSE 0 END)
				AND cancelled_issuer <> '' AND cancelled_subject <> '' AND cancelled_incarnation <> '' AND cancelled_sid <> '' AND cancel_reason <> '')`},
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
// else moves it on. A reconciled failure gives the target back, and so does the
// cancellation of a request that was never dispatched.
//
// The target is held twice. The cluster UID is one writer-slot target across all provider
// projects. The cloud tuple is what the submission names, recorded when it was requested:
// an identity's own project, location and name can change while a launch is in flight, so
// another identity could otherwise take over the same tuple.
//
// A managed cloud name is never allocated twice, so holding a succeeded tuple for good
// refuses nothing that could otherwise launch: tr_cloud_identities_name_once refuses the
// second identity first. Both layers compare the same four columns.
//
// The outcome is proved in two committed steps. The launch is first bound to its operation:
// ANSWERED by the submission, or ATTRIBUTED from evidence. Attribution waits for a complete
// listing recorded after the submission's deadline, because an operation seen earlier says
// nothing about a submission that is still running. Only a bound launch settles.
//
// The guard runs with its owner's rights and takes the locks itself, so the journal's role
// needs no right to change the evidence it is judged by. See LaunchJournalGrants.
//
// No state repeats, so the state also determines the gap-free event number.
var launchStatements = []string{
	`CREATE UNIQUE INDEX IF NOT EXISTS uix_provider_cluster_launches_request
		ON provider_cluster_launches (project_id, request_id)`,
	`CREATE UNIQUE INDEX IF NOT EXISTS uix_provider_cluster_launches_target
		ON provider_cluster_launches (cluster_uid) WHERE state IN ('REQUESTED','UNKNOWN','SUCCEEDED')`,
	`CREATE UNIQUE INDEX IF NOT EXISTS uix_provider_cluster_launches_cloud
		ON provider_cluster_launches (cloud, cloud_project, location, cloud_name) WHERE state IN ('REQUESTED','UNKNOWN','SUCCEEDED')`,
	// Every operation that could be this launch's create: each create of the cluster, or
	// operation of unknown or disputed type, that no other launch has accounted for. A
	// second one may still be building the cluster after the first has failed.
	`CREATE OR REPLACE VIEW provider_cluster_launch_evidence AS
		SELECT l.id AS launch_id, o.id AS operation_id, o.operation_name,
			coalesce(o.operation_type = 'CREATE_CLUSTER' AND o.observer_type = 'CREATE_CLUSTER'
				AND NOT o.conflicted AND r.id IS NOT NULL
				AND EXISTS (SELECT FROM unnest(ARRAY['/locations/','/zones/','/regions/']) AS kind (part)
					WHERE right(o.observer_target, length(part || l.location || '/clusters/' || l.cloud_name))
						= part || l.location || '/clusters/' || l.cloud_name), false) AS attributable,
			CASE WHEN o.observer_status IS DISTINCT FROM 'DONE' THEN 'UNKNOWN'
				WHEN o.error_code IS NULL AND o.error_message IS NULL AND o.resolution IS NULL THEN 'SUCCEEDED'
				WHEN o.error_code <> '' AND o.resolution = 'RECONCILED' THEN 'FAILED'
				ELSE 'UNKNOWN' END AS outcome
		FROM provider_cluster_launches l
		JOIN cloud_operations o ON o.cluster_uid = l.cluster_uid
		LEFT JOIN runs r ON r.id = o.run_id AND r.cluster_uid = l.cluster_uid AND r.request_id = l.id AND r.kind = 'CREATE'
		WHERE (o.operation_type IS NULL OR o.operation_type = 'CREATE_CLUSTER' OR o.observer_type = 'CREATE_CLUSTER' OR o.conflicted)
			AND NOT EXISTS (SELECT FROM provider_cluster_launches other WHERE other.operation_id = o.id AND other.id <> l.id)`,
	`CREATE OR REPLACE FUNCTION provider_cluster_launch_guard() RETURNS trigger LANGUAGE plpgsql
	SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
	DECLARE
		step bigint;
		matches boolean;
		mutable text[] := ARRAY['state','submission_deadline','operation_name','operation_source','operation_id','last_progress_at',
			'cancelled_issuer','cancelled_subject','cancelled_incarnation','cancelled_sid','cancel_reason'];
	BEGIN
		IF TG_TABLE_NAME = 'provider_cluster_launch_events' AND TG_OP = 'INSERT' THEN
			EXECUTE format('SELECT EXISTS (SELECT FROM %I.provider_cluster_launches
				WHERE id = $1 AND state = $2 AND last_progress_at = $3)', TG_TABLE_SCHEMA)
				INTO matches USING NEW.launch_id, NEW.state, NEW.at;
			IF matches AND NEW.seq = (CASE WHEN NEW.state = 'REQUESTED' THEN 1 WHEN NEW.state IN ('UNKNOWN','CANCELLED') THEN 2 ELSE 3 END) THEN
				RETURN NEW;
			END IF;
		END IF;
		IF TG_TABLE_NAME = 'provider_cluster_launch_events' OR TG_OP IN ('DELETE','TRUNCATE') THEN
			RAISE EXCEPTION 'launch history is immutable' USING ERRCODE = 'restrict_violation';
		END IF;
		IF TG_OP = 'INSERT' AND NEW.state = 'REQUESTED' THEN
			step := 1;
		ELSIF TG_OP = 'UPDATE' THEN
			IF (to_jsonb(NEW) - mutable) IS DISTINCT FROM (to_jsonb(OLD) - mutable) THEN
				RAISE EXCEPTION 'immutable launch request' USING ERRCODE = 'restrict_violation';
			END IF;
			IF OLD.submission_deadline IS NOT NULL AND NEW.submission_deadline IS DISTINCT FROM OLD.submission_deadline THEN
				RAISE EXCEPTION 'launch submission deadline is immutable' USING ERRCODE = 'restrict_violation';
			END IF;
			IF OLD.operation_name IS NOT NULL AND (NEW.operation_name, NEW.operation_source)
				IS DISTINCT FROM (OLD.operation_name, OLD.operation_source) THEN
				RAISE EXCEPTION 'launch operation is already bound' USING ERRCODE = 'restrict_violation';
			END IF;
			IF OLD.state = 'REQUESTED' AND NEW.state = 'CANCELLED' THEN
				step := 2;
			ELSIF OLD.state = 'REQUESTED' AND NEW.state = 'UNKNOWN' THEN
				EXECUTE format('SELECT EXISTS (SELECT FROM %I.cloud_identities WHERE cluster_uid = $1
					AND lifecycle = ''INTENT'' AND tombstoned_at IS NULL AND state_backend = ''pg''
					AND (cloud, project_id, location, cloud_name) = ($2, $3, $4, $5) FOR SHARE)', TG_TABLE_SCHEMA)
					INTO matches USING NEW.cluster_uid, NEW.cloud, NEW.cloud_project, NEW.location, NEW.cloud_name;
				IF NOT matches THEN
					RAISE EXCEPTION 'launch target has changed'
						USING ERRCODE = 'restrict_violation', CONSTRAINT = 'launch_target';
				END IF;
				step := 2;
			ELSIF OLD.state = 'UNKNOWN' AND NEW.state = 'UNKNOWN' AND OLD.operation_name IS NULL AND NEW.operation_source = 'ANSWERED' THEN
				RETURN NULL; -- The submission answered. Its outcome is still unknown.
			ELSIF OLD.state = 'UNKNOWN' AND ((NEW.state = 'UNKNOWN' AND OLD.operation_name IS NULL AND NEW.operation_source = 'ATTRIBUTED')
				OR (NEW.state IN ('SUCCEEDED','FAILED') AND OLD.operation_name IS NOT NULL)) THEN
				-- Recording a new operation needs a key share of the identity. Wait for
				-- those in flight, then hold the recorded ones and count them in a
				-- fresh statement.
				EXECUTE format('SELECT FROM %I.cloud_identities WHERE cluster_uid = $1 FOR UPDATE', TG_TABLE_SCHEMA)
					USING NEW.cluster_uid;
				EXECUTE format('SELECT FROM %I.cloud_operations WHERE cluster_uid = $1 ORDER BY id FOR SHARE', TG_TABLE_SCHEMA)
					USING NEW.cluster_uid;
				-- The one candidate must be this operation.
				EXECUTE format('SELECT coalesce(bool_and(attributable AND operation_name = $2
						AND ($3 = ''UNKNOWN'' OR (operation_id = $4 AND outcome = $3))), false)
					FROM %I.provider_cluster_launch_evidence WHERE launch_id = $1', TG_TABLE_SCHEMA)
					INTO matches USING NEW.id, NEW.operation_name, NEW.state, NEW.operation_id;
				IF matches AND NEW.state = 'UNKNOWN' THEN
					EXECUTE format('SELECT EXISTS (SELECT FROM %I.cluster_observations WHERE cluster_uid = $1
						AND observer_list_complete AND observer_listed_at > $2)', TG_TABLE_SCHEMA)
						INTO matches USING NEW.cluster_uid, NEW.submission_deadline;
				END IF;
				IF NOT matches THEN
					RAISE EXCEPTION 'missing launch observation'
						USING ERRCODE = 'restrict_violation', CONSTRAINT = 'launch_observation';
				END IF;
				IF NEW.state = 'UNKNOWN' THEN
					RETURN NULL;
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
	// ux_cloud_identities_live_cloud_name frees a destroyed identity's name. A managed
	// cluster may not take one that any identity or launch has ever held: evidence, state and
	// a holding launch are all recorded under it. Two live identities racing for one name
	// are still that index's to refuse. An observed cluster keeps the name its owner gave it.
	`CREATE OR REPLACE FUNCTION cloud_identity_name_once() RETURNS trigger LANGUAGE plpgsql
	SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
	DECLARE
		taken boolean;
	BEGIN
		EXECUTE format('SELECT EXISTS (SELECT FROM %1$I.cloud_identities WHERE cluster_uid <> $1
				AND (cloud, project_id, location, cloud_name) = ($2, $3, $4, $5))
			OR EXISTS (SELECT FROM %1$I.provider_cluster_launches WHERE cluster_uid <> $1
				AND (cloud, cloud_project, location, cloud_name) = ($2, $3, $4, $5))', TG_TABLE_SCHEMA)
			INTO taken USING NEW.cluster_uid, NEW.cloud, NEW.project_id, NEW.location, NEW.cloud_name;
		IF taken THEN
			RAISE EXCEPTION 'a managed cloud name is never allocated twice'
				USING ERRCODE = 'unique_violation', CONSTRAINT = 'cloud_identities_name_once';
		END IF;
		RETURN NEW;
	END
	$fn$`,
	`CREATE OR REPLACE TRIGGER tr_cloud_identities_name_once
		BEFORE INSERT OR UPDATE OF cloud, project_id, location, cloud_name ON cloud_identities
		FOR EACH ROW WHEN (NEW.management_mode = 'managed') EXECUTE FUNCTION cloud_identity_name_once()`,
}
