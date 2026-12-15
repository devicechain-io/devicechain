// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"encoding/json"

	"gorm.io/gorm"
)

// GuardContract pins both installation states of one owner's shared function.
// Every trigger must match the same version in one catalog snapshot.
type GuardContract struct {
	Schema, Function, DormantSource, ArmedSource string
	Triggers                                     []GuardTrigger
	DispatchStamps                               bool
	// Companion checks catalog objects outside this contract that must stay
	// exactly as an overlapping older release compares them. A DORMANT or
	// ARMED catalog whose companion fails is INCORRECT, for readiness, the
	// grant drain and the arm migration alike.
	Companion func(*gorm.DB) (bool, error)
}

type GuardTrigger struct {
	Table, Trigger string
	EventMask      int
}

type guardCatalog struct {
	Armed, MarkerDefault                                                 bool
	TriggerPresent, TriggerCorrect, ConstraintPresent, ConstraintCorrect bool
	EpochPresent, EpochCorrect, StampsPresent, StampsCorrect             bool
	PreparedPresent, PreparedCorrect                                     bool
	PreparedKeyCorrect, PreparedCheckCorrect                             bool
}

// controlActivationStages is the owning store's prepared-stamp table. It sits beside the policy
// projection rather than in it, so the previous release's whole-row policy read keeps its shape.
const controlActivationStages = "control_activation_stages"

// ActivationStage is a tenant's prepared activation stamp in an owning store: a row exists only
// while an epoch is prepared. It is tenant-scoped like the policy projection beside it, so the
// tenant-scope callback and the raw-SQL guards treat the table as tenant data.
type ActivationStage struct {
	TenantId         string `gorm:"primaryKey;size:128"`
	PreparedEpoch    int64  `gorm:"not null"`
	PreparedRevision int64  `gorm:"not null"`
}

func (ActivationStage) TableName() string { return "control_activation_stages" }
func (ActivationStage) AuditExempt() bool { return true }

// Inspect returns installation evidence only. Neither state authorizes effects.
func (guard GuardContract) Inspect(tx *gorm.DB) (string, error) {
	triggers, err := json.Marshal(guard.Triggers)
	if err != nil {
		return "", err
	}
	var row guardCatalog
	err = tx.Raw(`
WITH scope AS (
  SELECT oid FROM pg_catalog.pg_namespace WHERE nspname = ?
), expected AS (
  SELECT * FROM pg_catalog.jsonb_to_recordset(?::jsonb)
    AS e("Table" text, "Trigger" text, "EventMask" integer)
), guard_trigger AS (
  SELECT t.tgenabled, p.prosrc,
    (NOT t.tgisinternal AND t.tgtype = e."EventMask" AND t.tgqual IS NULL AND t.tgattr::text = ''
      AND t.tgnargs = 0 AND NOT p.prosecdef AND p.proconfig IS NULL AND l.lanname = 'plpgsql'
      AND p.pronamespace = (SELECT oid FROM scope) AND p.proname = ? AND p.pronargs = 0
      AND p.provolatile = 'v' AND c.relkind = 'r' AND c.relpersistence = 'p') AS correct
  FROM expected e JOIN pg_catalog.pg_class c
    ON c.relnamespace = (SELECT oid FROM scope) AND c.relname = e."Table"
  JOIN pg_catalog.pg_trigger t ON t.tgrelid = c.oid AND t.tgname = e."Trigger"
  JOIN pg_catalog.pg_proc p ON p.oid = t.tgfoid
  JOIN pg_catalog.pg_language l ON l.oid = p.prolang
), policy_table AS (
  SELECT oid FROM pg_catalog.pg_class
  WHERE relnamespace = (SELECT oid FROM scope) AND relname = ?
), guard_constraint AS (
  SELECT * FROM pg_catalog.pg_constraint
  WHERE conrelid = (SELECT oid FROM policy_table) AND conname IN
    ('control_guard_shadow_only', 'control_admission_policies_requested_check', 'control_admission_policies_effective_check')
), epoch AS (
  SELECT * FROM pg_catalog.pg_attribute
  WHERE attrelid = (SELECT oid FROM policy_table) AND attname = 'activation_epoch' AND NOT attisdropped
), stage_table AS (
  SELECT oid, relkind, relpersistence FROM pg_catalog.pg_class
  WHERE relnamespace = (SELECT oid FROM scope) AND relname = ?
), prepared AS (
  SELECT * FROM pg_catalog.pg_attribute
  WHERE attrelid = (SELECT oid FROM stage_table)
    AND attname IN ('prepared_epoch', 'prepared_revision') AND NOT attisdropped
), stamps AS (
  SELECT a.* FROM pg_catalog.pg_attribute a JOIN pg_catalog.pg_class c ON c.oid = a.attrelid
  WHERE c.relnamespace = (SELECT oid FROM scope) AND c.relname = ?
    AND a.attname IN ('activation_epoch', 'policy_revision') AND NOT a.attisdropped
)
SELECT (SELECT count(*) FROM guard_trigger) = ? AND EXISTS (SELECT 1 FROM expected) AS trigger_present,
  (SELECT bool_and(correct AND tgenabled = 'D' AND prosrc = ?) FROM guard_trigger) AS trigger_correct,
  (SELECT bool_and(correct AND tgenabled = 'A' AND prosrc = ?) FROM guard_trigger) AS armed,
  EXISTS (SELECT 1 FROM pg_catalog.pg_db_role_setting s, unnest(s.setconfig) setting
    WHERE (s.setdatabase = 0 OR s.setdatabase = (SELECT oid FROM pg_catalog.pg_database WHERE datname = current_database()))
      AND split_part(setting, '=', 1) IN ('devicechain.control_write', 'devicechain.attr_purge_tenant'))
    -- The guard reads the EFFECTIVE value, so a default from the server
    -- configuration or this pool's startup options counts too. Inspect runs
    -- in a transaction that has set neither marker itself.
    OR coalesce(current_setting('devicechain.control_write', true), '') <> ''
    OR coalesce(current_setting('devicechain.attr_purge_tenant', true), '') <> '' AS marker_default,
  (SELECT count(*) FROM guard_constraint) = 3 AS constraint_present,
  (SELECT count(*) FROM guard_constraint
    WHERE contype = 'c' AND convalidated AND pg_catalog.pg_get_expr(conbin, conrelid) =
      CASE conname
        WHEN 'control_guard_shadow_only' THEN '(activation_epoch IS NULL)'
        WHEN 'control_admission_policies_effective_check' THEN $$((effective)::text = 'SHADOW'::text)$$
        WHEN 'control_admission_policies_requested_check' THEN $$((requested)::text = ANY ((ARRAY['INHERIT'::character varying, 'SHADOW'::character varying])::text[]))$$
      END) = 3 AS constraint_correct,
  EXISTS (SELECT 1 FROM epoch) AS epoch_present,
  EXISTS (SELECT 1 FROM epoch WHERE atttypid = 'bigint'::regtype AND NOT attnotnull AND NOT atthasdef AND attidentity = '') AS epoch_correct,
  (SELECT count(*) FROM prepared) = 2 AS prepared_present,
  (SELECT count(*) FROM prepared WHERE atttypid = 'bigint'::regtype AND attnotnull
    AND NOT atthasdef AND attidentity = '') = 2 AS prepared_correct,
  EXISTS (SELECT 1 FROM stage_table s
    JOIN pg_catalog.pg_attribute a ON a.attrelid = s.oid
    JOIN pg_catalog.pg_constraint k ON k.conrelid = s.oid
    WHERE s.relkind = 'r' AND s.relpersistence = 'p' AND a.attname = 'tenant_id' AND NOT a.attisdropped
      AND pg_catalog.format_type(a.atttypid, a.atttypmod) = 'character varying(128)'
      AND k.contype = 'p' AND k.conkey = ARRAY[a.attnum]) AS prepared_key_correct,
  EXISTS (SELECT 1 FROM pg_catalog.pg_constraint
    WHERE conrelid = (SELECT oid FROM stage_table) AND conname = 'control_prepared_stamp'
      AND contype = 'c' AND convalidated
      AND pg_catalog.pg_get_expr(conbin, conrelid) = '((prepared_epoch > 0) AND (prepared_revision > 0))')
    AS prepared_check_correct,
  (SELECT count(*) FROM stamps) = 2 AS stamps_present,
  (SELECT count(*) FROM stamps WHERE atttypid = 'bigint'::regtype AND NOT attnotnull AND NOT atthasdef AND attidentity = '') = 2 AS stamps_correct
`, guard.Schema, string(triggers), guard.Function, "control_admission_policies", controlActivationStages,
		"command_control_verdicts", len(guard.Triggers), guard.DormantSource, guard.ArmedSource).Scan(&row).Error
	if err != nil {
		return "", err
	}
	state := row.status(guard.DispatchStamps)
	if guard.Companion != nil && (state == GuardDormant || state == GuardArmed) {
		ok, err := guard.Companion(tx)
		if err != nil {
			return "", err
		}
		if !ok {
			return GuardIncorrect, nil
		}
	}
	return state, nil
}

func (row guardCatalog) status(dispatchStamps bool) string {
	if !row.TriggerPresent || !row.ConstraintPresent || !row.EpochPresent || !row.PreparedPresent || (dispatchStamps && !row.StampsPresent) {
		return GuardMissing
	}
	if row.MarkerDefault || (!row.TriggerCorrect && !row.Armed) || !row.ConstraintCorrect || !row.EpochCorrect || !row.PreparedCorrect ||
		!row.PreparedKeyCorrect || !row.PreparedCheckCorrect || (dispatchStamps && !row.StampsCorrect) {
		return GuardIncorrect
	}
	if row.Armed {
		return GuardArmed
	}
	return GuardDormant
}
