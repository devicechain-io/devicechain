// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

// The migration Job of an area-bound relational area.
//
// Such an area's pods sign in as a login that can only read and write rows (areadbrole.go), so
// they cannot apply their own migrations. A pre-install/pre-upgrade hook Job does, signed in as
// the instance's login, before the area's pods start or roll. A Job that fails fails the Helm
// install or upgrade with Helm's own sentence, which names the Job and not why; dcctl adds the
// Job's log (hookJobFailure), as it does for the broker administrator.

const (
	// areaMigrateJobSuffix ends the Job's name.
	areaMigrateJobSuffix = "-migrate"
	// maxJobNameLen is what a Job's name may be: the Job controller puts it in a label value.
	maxJobNameLen = 63
	// areaMigrateJobHashLen is how much of the name's digest a shortened name keeps.
	areaMigrateJobHashLen = 8
)

// areaMigrateJobName is the migration Job of an area: <instance>-<area>-migrate, or, when that
// does not fit in a label value, its first 54 bytes, a hyphen and the first 8 hex digits of the
// whole name's SHA-256 — so two names that agree for 54 bytes stay two Jobs. The chart's name
// helper spells the same rule (`trunc 54` + `sha256sum | trunc 8`).
func areaMigrateJobName(instance, area string) string {
	name := instance + "-" + area + areaMigrateJobSuffix
	if len(name) <= maxJobNameLen {
		return name
	}
	sum := sha256.Sum256([]byte(name))
	keep := maxJobNameLen - 1 - areaMigrateJobHashLen
	return name[:keep] + "-" + hex.EncodeToString(sum[:])[:areaMigrateJobHashLen]
}

// areaMigrateHookJob is the area's migration Job as a failure reports it.
func areaMigrateHookJob(instance, area string) hookJob {
	return hookJob{
		name: areaMigrateJobName(instance, area),
		what: fmt.Sprintf("The %s area's migration Job", area),
		retry: "Fix what it names and run the install or upgrade again: the Job re-applies only what is " +
			"not applied yet",
	}
}
