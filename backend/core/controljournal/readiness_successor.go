// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"errors"

	"gorm.io/gorm"
)

// SuccessorGuardState names an owner's v2.0 guard for readiness, from the
// result of that owner's exact catalog inspection. An absent trigger is MISSING
// and every other difference is INCORRECT, as GuardContract.Inspect reports the
// predecessor. A failed inspection is therefore a state to report, not an error:
// an error would discard the rest of the owner's evidence.
//
// It must run in the inspection's transaction. PostgreSQL has aborted that
// transaction if the inspection failed on a statement, so the lookup here
// returns the failure and it is never mistaken for a damaged guard.
func SuccessorGuardState(tx *gorm.DB, owner string, triggers []string, inspection error) (string, error) {
	if inspection == nil {
		return GuardArmed, nil
	}
	var present int
	if err := tx.Raw(`SELECT count(DISTINCT t.tgname) FROM pg_catalog.pg_trigger t
JOIN pg_catalog.pg_class c ON c.oid = t.tgrelid
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = ? AND NOT t.tgisinternal AND t.tgname IN ?`, owner, triggers).Scan(&present).Error; err != nil {
		return "", errors.Join(inspection, err)
	}
	if present < len(triggers) {
		return GuardMissing, nil
	}
	return GuardIncorrect, nil
}
