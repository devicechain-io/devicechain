// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"slices"

	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// FleetOperationEnforcement reads the catalog afresh on every request. This is
// observation, not the locking activation check required by a future executor.
func (api *Api) FleetOperationEnforcement(ctx context.Context) string {
	return fleetOperationEnforcement(func() ([]string, error) {
		// A catalog read touches no tenant row, so it needs no system context.
		return fleetOperationEnforcementStates(api.RDB.DB(ctx))
	})
}

// fleetOperationEnforcementStates returns the tgenabled letters that decide whether the database
// enforces the writer protocol. Two triggers make up the guard, and each must be the expected one:
// the reserved name, a BEFORE row trigger on INSERT, UPDATE and DELETE, with no WHEN condition,
// calling a zero-argument plpgsql function of the reserved name in this area's schema whose body is
// the one this release ships and which carries no settings of its own (an ALTER FUNCTION ... SET
// that supplies the marker would silence the guard without changing a byte of the body). The first
// refuses an unmarked write; the second refuses a write from a session whose marker was set by a
// default when the session started, which the first cannot tell from a protocol writer's mark.
//
// Both are read in one statement and reduced to one list (fleetOperationGuardStates), so readiness
// reports ENFORCED only when both are enabled ALWAYS, NOT_INSTALLED when either is missing, and
// DISABLED otherwise.
func fleetOperationEnforcementStates(db *gorm.DB) ([]string, error) {
	var rows []fleetOperationGuardRow
	err := db.Raw(`SELECT 'protocol' AS guard, t.tgenabled::text AS state`+fleetOperationEnforcementCatalogSQL+`
UNION ALL
SELECT 'origin' AS guard, t.tgenabled::text AS state`+fleetOperationEnforcementCatalogSQL,
		FleetOperationEnforcementFunction, FleetOperationEnforcementFunctionMD5, FleetOperationEnforcementTrigger,
		FleetOperationOriginFunction, FleetOperationOriginFunctionMD5, FleetOperationOriginTrigger).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	return fleetOperationGuardStates(rows), nil
}

// fleetOperationGuardRow is one trigger of the guard as the catalog read reports it.
type fleetOperationGuardRow struct {
	Guard string
	State string
}

// fleetOperationGuardStates reduces the two triggers' letters to the list
// fleetOperationEnforcementFromStates reads: ["A"] when both are enabled ALWAYS, nothing when
// either is missing, and otherwise the letters that are not ALWAYS.
func fleetOperationGuardStates(rows []fleetOperationGuardRow) []string {
	byGuard := map[string][]string{}
	for _, row := range rows {
		byGuard[row.Guard] = append(byGuard[row.Guard], row.State)
	}
	protocol, origin := byGuard["protocol"], byGuard["origin"]
	if len(protocol) == 0 || len(origin) == 0 {
		return nil
	}
	if slices.Contains(protocol, "A") && slices.Contains(origin, "A") {
		return []string{"A"}
	}
	var states []string
	for _, state := range slices.Concat(protocol, origin) {
		if state != "A" {
			states = append(states, state)
		}
	}
	return states
}

// Shared by readiness and activation so the identity and shape of the guard
// cannot drift between the observation and the posting-time decision.
const fleetOperationEnforcementCatalogSQL = `
FROM pg_catalog.pg_trigger t
JOIN pg_catalog.pg_class c ON c.oid = t.tgrelid
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
JOIN pg_catalog.pg_proc p ON p.oid = t.tgfoid
JOIN pg_catalog.pg_namespace f ON f.oid = p.pronamespace
WHERE n.nspname = 'device-management' AND c.relname = 'entity_attributes'
  AND f.nspname = 'device-management' AND p.proname = ? AND p.pronargs = 0
  AND md5(p.prosrc) = ?
  AND p.proconfig IS NULL
  AND p.prolang = (SELECT oid FROM pg_catalog.pg_language WHERE lanname = 'plpgsql')
  AND t.tgname = ? AND NOT t.tgisinternal
  AND (t.tgtype::integer & 31) = 31 AND t.tgqual IS NULL`

// Inject the catalog read so the unavailable state is tested without Postgres.
func fleetOperationEnforcement(read func() ([]string, error)) string {
	states, err := read()
	if err != nil {
		log.Warn().Err(err).Msg("Unable to read the database catalog for fleet operation readiness; reporting UNREADABLE")
		return "UNREADABLE"
	}
	return fleetOperationEnforcementFromStates(states)
}

// fleetOperationEnforcementFromStates reduces readiness's catalog states. The
// posting-time activation SELECT applies the same ALWAYS-enabled requirement.
func fleetOperationEnforcementFromStates(states []string) string {
	for _, state := range states {
		if state == "A" {
			return "ENFORCED"
		}
	}
	if len(states) > 0 {
		return "DISABLED"
	}
	return "NOT_INSTALLED"
}
