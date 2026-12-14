// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import "gorm.io/gorm"

// GuardContract describes the dormant guard installed by an owning migration.
type GuardContract struct {
	Schema, Table, Trigger, Function, Source string
	TriggerType                              int
	DispatchStamps                           bool
}

type guardCatalog struct {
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

func readGuard(tx *gorm.DB, guard GuardContract) (string, error) {
	var row guardCatalog
	err := tx.Raw(`
WITH scope AS (
  SELECT oid FROM pg_catalog.pg_namespace WHERE nspname = ?
), guard_trigger AS (
  SELECT t.*, p.prosrc, p.proname, p.pronamespace, p.prosecdef, p.proconfig,
    l.lanname
  FROM pg_catalog.pg_trigger t JOIN pg_catalog.pg_class c ON c.oid = t.tgrelid
  JOIN pg_catalog.pg_proc p ON p.oid = t.tgfoid
  JOIN pg_catalog.pg_language l ON l.oid = p.prolang
  WHERE c.relnamespace = (SELECT oid FROM scope) AND c.relname = ? AND t.tgname = ?
), policy_table AS (
  SELECT oid FROM pg_catalog.pg_class
  WHERE relnamespace = (SELECT oid FROM scope) AND relname = ?
), guard_constraint AS (
  SELECT * FROM pg_catalog.pg_constraint
  WHERE conrelid = (SELECT oid FROM policy_table) AND conname = 'control_guard_shadow_only'
), epoch AS (
  SELECT * FROM pg_catalog.pg_attribute
  WHERE attrelid = (SELECT oid FROM policy_table) AND attname = 'activation_epoch' AND NOT attisdropped
), stage_table AS (
  SELECT oid, relkind FROM pg_catalog.pg_class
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
SELECT EXISTS (SELECT 1 FROM guard_trigger) AS trigger_present,
  EXISTS (SELECT 1 FROM guard_trigger
    WHERE NOT tgisinternal AND tgtype = ? AND tgenabled = 'D' AND tgqual IS NULL AND tgattr::text = ''
      AND tgnargs = 0 AND NOT prosecdef AND proconfig IS NULL AND lanname = 'plpgsql'
      AND pronamespace = (SELECT oid FROM scope) AND proname = ? AND prosrc = ?) AS trigger_correct,
  EXISTS (SELECT 1 FROM guard_constraint) AS constraint_present,
  EXISTS (SELECT 1 FROM guard_constraint
    WHERE contype = 'c' AND convalidated AND pg_catalog.pg_get_expr(conbin, conrelid) = '(activation_epoch IS NULL)'
  ) AS constraint_correct,
  EXISTS (SELECT 1 FROM epoch) AS epoch_present,
  EXISTS (SELECT 1 FROM epoch WHERE atttypid = 'bigint'::regtype AND NOT attnotnull AND NOT atthasdef) AS epoch_correct,
  (SELECT count(*) FROM prepared) = 2 AS prepared_present,
  (SELECT count(*) FROM prepared WHERE atttypid = 'bigint'::regtype AND attnotnull
    AND NOT atthasdef AND attidentity = '') = 2 AS prepared_correct,
  EXISTS (SELECT 1 FROM stage_table s
    JOIN pg_catalog.pg_attribute a ON a.attrelid = s.oid
    JOIN pg_catalog.pg_constraint k ON k.conrelid = s.oid
    WHERE s.relkind = 'r' AND a.attname = 'tenant_id' AND NOT a.attisdropped
      AND pg_catalog.format_type(a.atttypid, a.atttypmod) = 'character varying(128)'
      AND k.contype = 'p' AND k.conkey = ARRAY[a.attnum]) AS prepared_key_correct,
  EXISTS (SELECT 1 FROM pg_catalog.pg_constraint
    WHERE conrelid = (SELECT oid FROM stage_table) AND conname = 'control_prepared_stamp'
      AND contype = 'c' AND convalidated
      AND pg_catalog.pg_get_expr(conbin, conrelid) = '((prepared_epoch > 0) AND (prepared_revision > 0))')
    AS prepared_check_correct,
  (SELECT count(*) FROM stamps) = 2 AS stamps_present,
  (SELECT count(*) FROM stamps WHERE atttypid = 'bigint'::regtype AND NOT attnotnull AND NOT atthasdef) = 2 AS stamps_correct
`, guard.Schema, guard.Table, guard.Trigger, "control_admission_policies", controlActivationStages,
		"command_control_verdicts",
		guard.TriggerType, guard.Function, guard.Source).Scan(&row).Error
	if err != nil {
		return "", err
	}
	return row.status(guard.DispatchStamps), nil
}

func (row guardCatalog) status(dispatchStamps bool) string {
	if !row.TriggerPresent || !row.ConstraintPresent || !row.EpochPresent || !row.PreparedPresent || (dispatchStamps && !row.StampsPresent) {
		return GuardMissing
	}
	if !row.TriggerCorrect || !row.ConstraintCorrect || !row.EpochCorrect || !row.PreparedCorrect ||
		!row.PreparedKeyCorrect || !row.PreparedCheckCorrect || (dispatchStamps && !row.StampsCorrect) {
		return GuardIncorrect
	}
	return GuardDormant
}
