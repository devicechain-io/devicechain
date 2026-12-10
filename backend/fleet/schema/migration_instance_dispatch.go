// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// The approvals given to an instance operation and its one dispatch record: what the commit point
// reads and writes when it lets a step run. It also makes an operation's request id unique and
// non-empty in its project, so a retried request is idempotent.
//
// Plain triggers are replaced atomically (CREATE OR REPLACE TRIGGER), so a replay never leaves a
// table unguarded; a constraint trigger cannot be replaced, and is dropped and created.
//
// The DDL is this migration's own snapshot, written out as SQL, and every statement is
// idempotent, so the migration can be re-run after a partial apply. The lock order is the
// journal's: instance, operation, then these rows (approvals in primary-key order), then appends.
var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20261210130000",
	Migrate: func(tx *gorm.DB) error {
		present, err := constraintExists(tx, "provider_instance_operations", "ck_provider_instance_operations_request_id_v1")
		if err != nil {
			return err
		}
		if !present {
			if err := tx.Exec(`ALTER TABLE provider_instance_operations ADD CONSTRAINT ck_provider_instance_operations_request_id_v1
				CHECK (request_id <> '')`).Error; err != nil {
				return err
			}
		}
		for _, statement := range instanceDispatchStatements {
			if err := tx.Exec(statement).Error; err != nil {
				return err
			}
		}
		return nil
	},
})

var instanceDispatchStatements = []string{
	// A request id names one request in its project, so a retried request finds the operation it
	// already journalled instead of journalling a second.
	`CREATE UNIQUE INDEX IF NOT EXISTS uix_provider_instance_operations_request_id
		ON provider_instance_operations (project_id, request_id)`,
	`CREATE TABLE IF NOT EXISTS provider_instance_operation_approvals (
		operation_id text NOT NULL,
		terms_digest text NOT NULL,
		approver_issuer text NOT NULL,
		approver_subject text NOT NULL,
		approver_incarnation text NOT NULL,
		approver_sid text NOT NULL,
		step_up_at timestamptz,
		at timestamptz NOT NULL,
		self_approved boolean NOT NULL DEFAULT false,
		confirmation text NOT NULL DEFAULT '',
		consumed_at timestamptz,
		CONSTRAINT provider_instance_operation_approvals_pkey PRIMARY KEY
			(operation_id, terms_digest, approver_issuer, approver_subject, approver_incarnation, approver_sid),
		CONSTRAINT fk_provider_instance_operation_approvals_operation FOREIGN KEY (operation_id)
			REFERENCES provider_instance_operations (id),
		CONSTRAINT ck_provider_instance_operation_approvals_terms_digest_v1 CHECK (terms_digest ~ '^sha256:[0-9a-f]{64}$'),
		CONSTRAINT ck_provider_instance_operation_approvals_approver_v1 CHECK (approver_issuer <> '' AND approver_subject <> ''
			AND approver_incarnation <> '' AND approver_sid <> '')
	)`,
	`CREATE TABLE IF NOT EXISTS provider_instance_operation_dispatches (
		operation_id text NOT NULL,
		terms_digest text NOT NULL,
		record text NOT NULL,
		record_digest text NOT NULL,
		dispatched_at timestamptz NOT NULL,
		CONSTRAINT provider_instance_operation_dispatches_pkey PRIMARY KEY (operation_id),
		CONSTRAINT fk_provider_instance_operation_dispatches_operation FOREIGN KEY (operation_id)
			REFERENCES provider_instance_operations (id),
		CONSTRAINT ck_provider_instance_operation_dispatches_terms_digest_v1 CHECK (terms_digest ~ '^sha256:[0-9a-f]{64}$'),
		CONSTRAINT ck_provider_instance_operation_dispatches_record_digest_v1 CHECK (record_digest ~ '^sha256:[0-9a-f]{64}$'),
		CONSTRAINT ck_provider_instance_operation_dispatches_record_v1 CHECK (jsonb_typeof(record::jsonb) = 'object')
	)`,

	// An approval is given only while its operation waits for approval; afterwards only its
	// consumption is written, once; nothing is deleted. The operation's row is share-locked while
	// its state is read, so a state change still in flight is waited for, not read around.
	`CREATE OR REPLACE FUNCTION provider_instance_operation_approvals_guard() RETURNS trigger LANGUAGE plpgsql AS $fn$
	DECLARE
		op_state text;
	BEGIN
		IF TG_OP = 'INSERT' THEN
			EXECUTE format('SELECT state FROM %I.provider_instance_operations WHERE id = $1 FOR SHARE', TG_TABLE_SCHEMA)
				INTO op_state USING NEW.operation_id;
			IF op_state IS DISTINCT FROM 'REQUESTED' THEN
				RAISE EXCEPTION 'provider_instance_operation_approvals: the operation is %, not REQUESTED', op_state
					USING ERRCODE = 'restrict_violation';
			END IF;
			IF NEW.consumed_at IS NOT NULL THEN
				RAISE EXCEPTION 'provider_instance_operation_approvals: an approval is given unconsumed'
					USING ERRCODE = 'restrict_violation';
			END IF;
			RETURN NEW;
		END IF;
		IF TG_OP <> 'UPDATE' THEN
			RAISE EXCEPTION 'provider_instance_operation_approvals: % is not permitted', TG_OP USING ERRCODE = 'restrict_violation';
		END IF;
		IF OLD.consumed_at IS NOT NULL OR NEW.consumed_at IS NULL
			OR (to_jsonb(NEW) - 'consumed_at') IS DISTINCT FROM (to_jsonb(OLD) - 'consumed_at') THEN
			RAISE EXCEPTION 'provider_instance_operation_approvals: only consumption is written, once'
				USING ERRCODE = 'restrict_violation';
		END IF;
		RETURN NEW;
	END
	$fn$`,
	`CREATE OR REPLACE TRIGGER tr_provider_instance_operation_approvals_guard BEFORE INSERT OR UPDATE OR DELETE ON provider_instance_operation_approvals
		FOR EACH ROW EXECUTE FUNCTION provider_instance_operation_approvals_guard()`,
	`CREATE OR REPLACE TRIGGER tr_provider_instance_operation_approvals_no_truncate BEFORE TRUNCATE ON provider_instance_operation_approvals
		FOR EACH STATEMENT EXECUTE FUNCTION provider_instance_operation_approvals_guard()`,

	// A dispatch is written once, while its operation is APPROVED, and never changed.
	`CREATE OR REPLACE FUNCTION provider_instance_operation_dispatches_guard() RETURNS trigger LANGUAGE plpgsql AS $fn$
	DECLARE
		op_state text;
	BEGIN
		IF TG_OP <> 'INSERT' THEN
			RAISE EXCEPTION 'provider_instance_operation_dispatches: % is not permitted', TG_OP USING ERRCODE = 'restrict_violation';
		END IF;
		EXECUTE format('SELECT state FROM %I.provider_instance_operations WHERE id = $1 FOR SHARE', TG_TABLE_SCHEMA)
			INTO op_state USING NEW.operation_id;
		IF op_state IS DISTINCT FROM 'APPROVED' THEN
			RAISE EXCEPTION 'provider_instance_operation_dispatches: the operation is %, not APPROVED', op_state
				USING ERRCODE = 'restrict_violation';
		END IF;
		RETURN NEW;
	END
	$fn$`,
	`CREATE OR REPLACE TRIGGER tr_provider_instance_operation_dispatches_guard BEFORE INSERT OR UPDATE OR DELETE ON provider_instance_operation_dispatches
		FOR EACH ROW EXECUTE FUNCTION provider_instance_operation_dispatches_guard()`,
	`CREATE OR REPLACE TRIGGER tr_provider_instance_operation_dispatches_no_truncate BEFORE TRUNCATE ON provider_instance_operation_dispatches
		FOR EACH STATEMENT EXECUTE FUNCTION provider_instance_operation_dispatches_guard()`,

	// An operation that enters DISPATCHED has its dispatch record by commit.
	`CREATE OR REPLACE FUNCTION provider_instance_operations_dispatched() RETURNS trigger LANGUAGE plpgsql AS $fn$
	DECLARE
		found boolean;
	BEGIN
		IF NEW.state <> 'DISPATCHED' OR OLD.state = 'DISPATCHED' THEN
			RETURN NULL;
		END IF;
		EXECUTE format('SELECT EXISTS (SELECT 1 FROM %I.provider_instance_operation_dispatches WHERE operation_id = $1)',
			TG_TABLE_SCHEMA) INTO found USING NEW.id;
		IF NOT found THEN
			RAISE EXCEPTION 'provider_instance_operations: % was dispatched with no dispatch record', NEW.id
				USING ERRCODE = 'restrict_violation';
		END IF;
		RETURN NULL;
	END
	$fn$`,
	`DROP TRIGGER IF EXISTS tr_provider_instance_operations_dispatched ON provider_instance_operations`,
	`CREATE CONSTRAINT TRIGGER tr_provider_instance_operations_dispatched AFTER UPDATE ON provider_instance_operations
		DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION provider_instance_operations_dispatched()`,
}
