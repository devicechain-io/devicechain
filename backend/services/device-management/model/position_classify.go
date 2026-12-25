// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"strings"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// Alarm position CLASSIFICATION: deciding, in device-management, whether an alarm is
// position-derived when the raise-alarm edge did not say.
//
// alarms.position_derived is three-valued. true and false are verdicts; NULL is "not classified
// yet", and a caller without location:read is denied a NULL alarm as it is denied a true one
// (position_withholding.go). The verdict normally arrives on the edge (RaiseAlarmRequest.
// RequiresPosition, judged by event-processing's compiler). Three writers cannot supply it:
//
//   - the upgrade's backfill, for every alarm that existed before the column;
//   - an edge from an event-processing replica older than the field, during a rolling upgrade.
//     The flag is ABSENT, which is not false: the integrator stores NULL and classifies the
//     alarm here at once;
//   - a device-management replica older than the column, which during the same rollout folds
//     edges and creates alarms without writing it at all. Those rows are NULL too, and the
//     classification task (ClassifyUnclassifiedAlarms, every replica, every minute) classifies
//     them.
//
// A successful pass classifies the outstanding NULLs.
//
// A false is a verdict about one contributor SET, and an old replica can change the set under it:
// folding a geofence rule's edge into an alarm already classified false bumps contributor_version
// and leaves position_derived as it was. Every classification is therefore stamped with the
// contributor version it was decided at (alarms.position_classified_version, written by this
// statement and by the integrator), and a trigger on the table (alarm_position_stale,
// schema/migration_alarm_position_stamp.go) turns a false whose stamp does not match the version
// a write leaves back into NULL, in that same write. The old replica's fold cannot leave a stale
// false readable even for a moment, and the next pass decides it again. Whatever an old replica
// writes, the next pass after it classifies.
//
// The classifier cannot run the compiler, so it makes the conservative textual version of its
// judgement. An alarm is position-derived when ANY of its contributors (the rule identities
// "{profileToken}/{ruleToken}" keyed in alarms.contributors) either names a rule whose definition
// contains the text inFence, in the profile's draft rules or in any published version of the
// profile, or names a rule that can no longer be found at all: its profile deleted (a profile
// delete removes its rules and versions with it), the rule deleted from the draft and never
// published, or a contributor id that is not in the "{profile}/{rule}" form. An unresolvable rule
// is treated as position-derived for the same reason the REACT dispatcher treats a rule it cannot
// compile so: an error here is towards withholding, never towards showing. An alarm with no
// contributor set (raised before the set existed, by the retired measurement evaluator, which had
// no geofence predicate) is not position-derived.
//
// 🔴 schema/migration_alarm_position_stamp.go carries the same statement as a literal, as a
// migration must. They are kept identical by TestClassifierMatchesTheMigration.
// (schema/migration_alarm_position_derived.go carries the earlier, unstamped statement it ran
// when it added the column; a migration is never edited.)

// classifyAlarmsSQL classifies every unclassified alarm and stamps each verdict with the
// contributor version it judged; callers append a tenant predicate and one or more alarm IDs.
// It is a CONSTANT with unqualified table names on purpose: the
// connection's search_path is pinned to this area's schema (core/rdb), and a constant is what the
// raw-SQL guard (backend/tools/rdbguard) can read, so the tables this statement
// touches are visible to it and to its allow-list entry. Every join binds p.tenant_id to the
// alarm's own tenant_id, so a rule is only ever resolved within the alarm's tenant.
//
// The published snapshot's keys are what ProfileSnapshot marshals to: the rule list under
// "rules" (its json tag) and each rule's "Token" and "Definition" (DetectionRule carries no json
// tags, so the stored key is the Go field name). TestProfileSnapshotStoredKeysArePinned pins them.
//
// It recognises a rule that reads a position by its text: inFence in a condition, or the crossing type,
// which names a gate and has no condition (matched as a whole value, as jsonb prints it, because a
// rule's name may well say "crossing"). The migrations carry the first alone, as crossing rules are
// newer than they are.
const classifyAlarmsSQL = `
UPDATE alarms AS a
   SET position_derived = (
       jsonb_typeof(a.contributors) = 'object'
       AND EXISTS (
           SELECT 1
             FROM jsonb_object_keys(a.contributors) AS k(key)
             CROSS JOIN LATERAL (
                 SELECT count(*) AS found, coalesce(bool_or(d.def LIKE '%inFence%' OR d.def LIKE '%: "crossing"%'), false) AS fence
                   FROM (
                       SELECT r.definition::text AS def
                         FROM device_profiles AS p
                         JOIN detection_rules AS r ON r.device_profile_id = p.id
                        WHERE p.tenant_id = a.tenant_id
                          AND p.token = split_part(k.key, '/', 1)
                          AND r.token = split_part(k.key, '/', 2)
                       UNION ALL
                       SELECT (e.rule -> 'Definition')::text AS def
                         FROM device_profiles AS p
                         JOIN device_profile_versions AS v ON v.device_profile_id = p.id
                        CROSS JOIN LATERAL jsonb_array_elements(
                              CASE WHEN jsonb_typeof(v.snapshot -> 'rules') = 'array'
                                   THEN v.snapshot -> 'rules' ELSE '[]'::jsonb END) AS e(rule)
                        WHERE p.tenant_id = a.tenant_id
                          AND p.token = split_part(k.key, '/', 1)
                          AND e.rule ->> 'Token' = split_part(k.key, '/', 2)
                   ) AS d
             ) AS s
            WHERE strpos(k.key, '/') = 0 OR s.found = 0 OR s.fence)),
       position_classified_version = a.contributor_version
 WHERE a.position_derived IS NULL`

// ClassifyUnclassifiedAlarms classifies alarms whose position_derived is NULL and returns the
// committed count. Each page rechecks the NULL verdict so overlapping passes can run safely.
func (api *Api) ClassifyUnclassifiedAlarms(ctx context.Context) (int64, error) {
	n, err := api.sweepTenantRows(ctx, &Alarm{}, func(db *gorm.DB) *gorm.DB {
		// The classifier has always covered soft-deleted rows too.
		return db.Unscoped().Where("position_derived IS NULL")
	}, func(tctx context.Context, tenant string, ids []uint) (int64, error) {
		res := api.RDB.DB(tctx).Exec(classifyAlarmsSQL+" AND a.tenant_id = ? AND a.id IN ?", tenant, ids)
		return res.RowsAffected, res.Error
	})
	if n > 0 {
		log.Info().Int64("alarms", n).Msg("Classified alarms whose position dependency was not known.")
	}
	return n, err
}

// classifyAlarm classifies one alarm, if it is still unclassified. A failure is logged and left
// to the periodic pass: the alarm stays NULL, which already withholds it from a caller without
// location:read, so nothing is shown that should not be while it waits.
//
// It binds the alarm's tenant from the context as well as its id: the alarm is the one the
// integrator just folded for that tenant, and the statement may not reach any other.
func (api *Api) classifyAlarm(ctx context.Context, id uint) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		log.Warn().Uint("alarm", id).Msg("Cannot classify an alarm without a tenant; it stays withheld until the next classification pass.")
		return
	}
	if err := api.RDB.Database.WithContext(ctx).Exec(classifyAlarmsSQL+" AND a.tenant_id = ? AND a.id = ?", tenant, id).Error; err != nil {
		log.Warn().Err(err).Uint("alarm", id).
			Msg("Could not classify an alarm's position dependency; it stays withheld until the next classification pass.")
	}
}

// normalizeClassifierSQL reduces a rendering of the classifier to a comparable form: the
// area's schema qualifier and the trailing semicolon dropped, whitespace collapsed. The migration
// names its tables schema-qualified, as migrations here do; the service relies on search_path.
func normalizeClassifierSQL(s string) string {
	s = strings.ReplaceAll(s, `"device-management".`, "")
	s = strings.TrimSuffix(strings.TrimSpace(s), ";")
	s = strings.ReplaceAll(s, `"alarms"`, "alarms")
	for _, t := range []string{"device_profiles", "detection_rules", "device_profile_versions"} {
		s = strings.ReplaceAll(s, `"`+t+`"`, t)
	}
	return strings.Join(strings.Fields(s), " ")
}
