// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// The instance operation journal: one row per requested step against one provider instance, and
// an append-only, gap-free event list per instance.
//
// The DDL is this migration's own snapshot, written out as SQL. Every statement is idempotent
// (IF NOT EXISTS, a catalog probe, CREATE OR REPLACE, DROP then CREATE for triggers), so the
// migration can be re-run after a partial apply.
//
// Lock order, for every writer of these tables: the provider_clusters row, then the
// provider_instances row, then the operation row, then the event append. Observe already takes
// the cluster before the instance; a journal write locks the instance FOR UPDATE before it reads
// or changes its operation.
var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20261210120000",
	Migrate: func(tx *gorm.DB) error {
		// The operation's composite reference names the instance, its project and its cluster
		// together, so an operation can never claim a project its instance is not in.
		present, err := constraintExists(tx, "provider_instances", "provider_instances_project_cluster_id_key")
		if err != nil {
			return err
		}
		if !present {
			if err := tx.Exec(`ALTER TABLE provider_instances ADD CONSTRAINT provider_instances_project_cluster_id_key
				UNIQUE (project_id, cluster_id, id)`).Error; err != nil {
				return err
			}
		}
		for _, statement := range instanceOperationStatements {
			if err := tx.Exec(statement).Error; err != nil {
				return err
			}
		}
		return nil
	},
})

// Frozen vocabularies. A reader treats a value it does not know as a refusal.
const (
	instanceActions      = `'Bootstrap','Upgrade','AreaChange','Restore','Teardown'`
	instanceOpStates     = `'REQUESTED','APPROVED','DISPATCHED','SUCCEEDED','FAILED','REFUSED','EXPIRED','CANCELLED'`
	instanceActiveStates = `'REQUESTED','APPROVED','DISPATCHED'`
	instanceTransitions  = `('REQUESTED','APPROVED'),('REQUESTED','REFUSED'),('REQUESTED','EXPIRED'),('REQUESTED','CANCELLED'),` +
		`('APPROVED','DISPATCHED'),('APPROVED','EXPIRED'),('APPROVED','CANCELLED'),('DISPATCHED','SUCCEEDED'),('DISPATCHED','FAILED')`
)

var instanceOperationStatements = []string{
	`CREATE TABLE IF NOT EXISTS provider_instance_operations (
		id text NOT NULL,
		project_id text NOT NULL,
		cluster_id text NOT NULL,
		instance_id text NOT NULL,
		action text NOT NULL,
		request text NOT NULL,
		request_digest text NOT NULL,
		state text NOT NULL,
		state_reason text NOT NULL DEFAULT '',
		requester_issuer text NOT NULL,
		requester_subject text NOT NULL,
		requester_incarnation text NOT NULL,
		requester_sid text NOT NULL,
		request_id text NOT NULL,
		created_at timestamptz NOT NULL,
		last_progress_at timestamptz NOT NULL,
		expires_at timestamptz,
		CONSTRAINT provider_instance_operations_pkey PRIMARY KEY (id),
		CONSTRAINT provider_instance_operations_instance_id_id_key UNIQUE (instance_id, id),
		CONSTRAINT fk_provider_instance_operations_instance FOREIGN KEY (project_id, cluster_id, instance_id)
			REFERENCES provider_instances (project_id, cluster_id, id),
		CONSTRAINT ck_provider_instance_operations_id_v1 CHECK (id <> ''),
		CONSTRAINT ck_provider_instance_operations_action_v1 CHECK (action IN (` + instanceActions + `)),
		CONSTRAINT ck_provider_instance_operations_state_v1 CHECK (state IN (` + instanceOpStates + `)),
		CONSTRAINT ck_provider_instance_operations_request_v1 CHECK (jsonb_typeof(request::jsonb) = 'object'),
		CONSTRAINT ck_provider_instance_operations_request_digest_v1 CHECK (request_digest ~ '^sha256:[0-9a-f]{64}$'),
		CONSTRAINT ck_provider_instance_operations_requester_v1 CHECK (requester_issuer <> '' AND requester_subject <> ''
			AND requester_incarnation <> '' AND requester_sid <> '')
	)`,
	// One active operation per instance.
	`CREATE UNIQUE INDEX IF NOT EXISTS uix_provider_instance_operations_one_active
		ON provider_instance_operations (instance_id) WHERE state IN (` + instanceActiveStates + `)`,
	`CREATE INDEX IF NOT EXISTS ix_provider_instance_operations_state_expires
		ON provider_instance_operations (state, expires_at)`,
	`CREATE INDEX IF NOT EXISTS ix_provider_instance_operations_project_instance
		ON provider_instance_operations (project_id, instance_id, created_at)`,

	`CREATE TABLE IF NOT EXISTS provider_instance_operation_events (
		instance_id text NOT NULL,
		seq bigint NOT NULL,
		operation_id text NOT NULL,
		type text NOT NULL,
		detail jsonb NOT NULL DEFAULT '{}',
		actor_issuer text NOT NULL DEFAULT '',
		actor_subject text NOT NULL DEFAULT '',
		actor_incarnation text NOT NULL DEFAULT '',
		actor_sid text NOT NULL DEFAULT '',
		request_id text NOT NULL DEFAULT '',
		at timestamptz NOT NULL,
		CONSTRAINT provider_instance_operation_events_pkey PRIMARY KEY (instance_id, seq),
		CONSTRAINT fk_provider_instance_operation_events_operation FOREIGN KEY (instance_id, operation_id)
			REFERENCES provider_instance_operations (instance_id, id),
		CONSTRAINT ck_provider_instance_operation_events_seq_v1 CHECK (seq >= 1),
		CONSTRAINT ck_provider_instance_operation_events_type_v1 CHECK (type IN (` + instanceOpStates + `)),
		CONSTRAINT ck_provider_instance_operation_events_detail_v1 CHECK (jsonb_typeof(detail) = 'object'),
		-- A person (all four set) or the system (none set); never part of an identity.
		CONSTRAINT ck_provider_instance_operation_events_actor_v1 CHECK (
			(actor_issuer <> '' AND actor_subject <> '' AND actor_incarnation <> '' AND actor_sid <> '')
			OR (actor_issuer = '' AND actor_subject = '' AND actor_incarnation = '' AND actor_sid = ''))
	)`,

	// No state is entered twice, so an operation has at most one event of each type.
	`CREATE UNIQUE INDEX IF NOT EXISTS uix_provider_instance_operation_events_operation_type
		ON provider_instance_operation_events (operation_id, type)`,

	// An operation is inserted REQUESTED. After that its request, digest, target and requester
	// never change, it moves only along the legal transitions, a terminal state never changes,
	// and nothing is deleted.
	`CREATE OR REPLACE FUNCTION provider_instance_operations_guard() RETURNS trigger LANGUAGE plpgsql AS $fn$
	BEGIN
		IF TG_OP = 'INSERT' THEN
			IF NEW.state <> 'REQUESTED' THEN
				RAISE EXCEPTION 'provider_instance_operations: an operation starts REQUESTED, not %', NEW.state
					USING ERRCODE = 'restrict_violation';
			END IF;
			RETURN NEW;
		END IF;
		IF TG_OP <> 'UPDATE' THEN
			RAISE EXCEPTION 'provider_instance_operations: % is not permitted', TG_OP USING ERRCODE = 'restrict_violation';
		END IF;
		IF NEW.id IS DISTINCT FROM OLD.id OR NEW.project_id IS DISTINCT FROM OLD.project_id
			OR NEW.cluster_id IS DISTINCT FROM OLD.cluster_id OR NEW.instance_id IS DISTINCT FROM OLD.instance_id
			OR NEW.action IS DISTINCT FROM OLD.action OR NEW.request IS DISTINCT FROM OLD.request
			OR NEW.request_digest IS DISTINCT FROM OLD.request_digest
			OR NEW.requester_issuer IS DISTINCT FROM OLD.requester_issuer
			OR NEW.requester_subject IS DISTINCT FROM OLD.requester_subject
			OR NEW.requester_incarnation IS DISTINCT FROM OLD.requester_incarnation
			OR NEW.requester_sid IS DISTINCT FROM OLD.requester_sid
			OR NEW.request_id IS DISTINCT FROM OLD.request_id OR NEW.created_at IS DISTINCT FROM OLD.created_at THEN
			RAISE EXCEPTION 'provider_instance_operations: the request is immutable' USING ERRCODE = 'restrict_violation';
		END IF;
		IF OLD.state NOT IN (` + instanceActiveStates + `) THEN
			RAISE EXCEPTION 'provider_instance_operations: % is terminal', OLD.state USING ERRCODE = 'restrict_violation';
		END IF;
		IF (OLD.state, NEW.state) NOT IN (` + instanceTransitions + `) THEN
			RAISE EXCEPTION 'provider_instance_operations: % to % is illegal', OLD.state, NEW.state
				USING ERRCODE = 'restrict_violation';
		END IF;
		RETURN NEW;
	END
	$fn$`,
	`DROP TRIGGER IF EXISTS tr_provider_instance_operations_guard ON provider_instance_operations`,
	`CREATE TRIGGER tr_provider_instance_operations_guard BEFORE INSERT OR UPDATE OR DELETE ON provider_instance_operations
		FOR EACH ROW EXECUTE FUNCTION provider_instance_operations_guard()`,
	`DROP TRIGGER IF EXISTS tr_provider_instance_operations_no_truncate ON provider_instance_operations`,
	`CREATE TRIGGER tr_provider_instance_operations_no_truncate BEFORE TRUNCATE ON provider_instance_operations
		FOR EACH STATEMENT EXECUTE FUNCTION provider_instance_operations_guard()`,

	// Every state an operation enters has its event by commit: a change without its event does
	// not commit. Tables are named through the trigger's own schema, never the search_path.
	`CREATE OR REPLACE FUNCTION provider_instance_operations_journalled() RETURNS trigger LANGUAGE plpgsql AS $fn$
	DECLARE
		found boolean;
	BEGIN
		EXECUTE format('SELECT EXISTS (SELECT 1 FROM %I.provider_instance_operation_events
			WHERE operation_id = $1 AND type = $2 AND at = $3)', TG_TABLE_SCHEMA)
			INTO found USING NEW.id, NEW.state, NEW.last_progress_at;
		IF NOT found THEN
			RAISE EXCEPTION 'provider_instance_operations: % entered % with no event', NEW.id, NEW.state
				USING ERRCODE = 'restrict_violation';
		END IF;
		RETURN NULL;
	END
	$fn$`,
	`DROP TRIGGER IF EXISTS tr_provider_instance_operations_journalled ON provider_instance_operations`,
	`CREATE CONSTRAINT TRIGGER tr_provider_instance_operations_journalled AFTER INSERT OR UPDATE ON provider_instance_operations
		DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION provider_instance_operations_journalled()`,

	// Events are append-only; each instance's seq runs 1, 2, 3, ... with no gap; and an event
	// records the state its operation is in, at the operation's progress time.
	`CREATE OR REPLACE FUNCTION provider_instance_operation_events_guard() RETURNS trigger LANGUAGE plpgsql AS $fn$
	DECLARE
		head bigint;
		op_state text;
		op_progress timestamptz;
	BEGIN
		IF TG_OP <> 'INSERT' THEN
			RAISE EXCEPTION 'provider_instance_operation_events: % is not permitted', TG_OP USING ERRCODE = 'restrict_violation';
		END IF;
		EXECUTE format('SELECT coalesce(max(seq), 0) FROM %I.provider_instance_operation_events WHERE instance_id = $1',
			TG_TABLE_SCHEMA) INTO head USING NEW.instance_id;
		IF NEW.seq <> head + 1 THEN
			RAISE EXCEPTION 'provider_instance_operation_events: seq % does not follow %', NEW.seq, head
				USING ERRCODE = 'restrict_violation';
		END IF;
		EXECUTE format('SELECT state, last_progress_at FROM %I.provider_instance_operations WHERE id = $1 AND instance_id = $2',
			TG_TABLE_SCHEMA) INTO op_state, op_progress USING NEW.operation_id, NEW.instance_id;
		IF op_state IS DISTINCT FROM NEW.type OR op_progress IS DISTINCT FROM NEW.at THEN
			RAISE EXCEPTION 'provider_instance_operation_events: % at % does not match the operation (% at %)',
				NEW.type, NEW.at, op_state, op_progress USING ERRCODE = 'restrict_violation';
		END IF;
		RETURN NEW;
	END
	$fn$`,
	`DROP TRIGGER IF EXISTS tr_provider_instance_operation_events_guard ON provider_instance_operation_events`,
	`CREATE TRIGGER tr_provider_instance_operation_events_guard BEFORE INSERT OR UPDATE OR DELETE ON provider_instance_operation_events
		FOR EACH ROW EXECUTE FUNCTION provider_instance_operation_events_guard()`,
	`DROP TRIGGER IF EXISTS tr_provider_instance_operation_events_no_truncate ON provider_instance_operation_events`,
	`CREATE TRIGGER tr_provider_instance_operation_events_no_truncate BEFORE TRUNCATE ON provider_instance_operation_events
		FOR EACH STATEMENT EXECUTE FUNCTION provider_instance_operation_events_guard()`,
}
