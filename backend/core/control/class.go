// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package control

import "database/sql"

// Class is an effect's origin class. The set is closed and the spellings are durable (they are
// stored). core/intent's Class spells its two members identically
// (TestIntentClassesAreControlClasses).
type Class string

const (
	// ClassEmergency is the highest class. Nothing produces it in this build.
	ClassEmergency Class = "EMERGENCY"
	// ClassSafety is a protection function's class. Nothing produces it in this build.
	ClassSafety Class = "SAFETY"
	// ClassManual is a person acting under their own first-party access token.
	ClassManual Class = "MANUAL"
	// ClassSchedule is the platform acting with a recorded cause: a rule reacting to an alarm, a
	// campaign firing on its schedule.
	ClassSchedule Class = "SCHEDULE"
	// ClassOptimization is the lowest class: an agent, a service account, a service acting with
	// no cause, or any origin that cannot be shown to be one of the above.
	ClassOptimization Class = "OPTIMIZATION"
)

// Classes lists every class, highest first.
func Classes() []Class {
	return []Class{ClassEmergency, ClassSafety, ClassManual, ClassSchedule, ClassOptimization}
}

// Valid reports whether c is a member of the closed set. The empty class is not.
func (c Class) Valid() bool { return c.Rank() > 0 }

// Rank places c in the total order: OPTIMIZATION is 1 and EMERGENCY is 5. An invalid class ranks
// 0, below every valid one, so comparing ranks can never raise an unrecognised value.
func (c Class) Rank() int {
	switch c {
	case ClassEmergency:
		return 5
	case ClassSafety:
		return 4
	case ClassManual:
		return 3
	case ClassSchedule:
		return 2
	case ClassOptimization:
		return 1
	default:
		return 0
	}
}

// Parse reads a stored class. A NULL, an empty string or a spelling this build does not know
// gives (ClassOptimization, false): the effect's class was not recorded, as for a row written
// before the column existed or by a pod of the previous release during a rolling upgrade. It
// never raises the class.
//
// recorded is the part a reader must not drop. Serving the OPTIMIZATION returned for an
// unrecorded row would be a plausible value standing in for a missing one; a display shows "not
// recorded", and only an admission rule reads the missing class as the lowest.
func Parse(s sql.NullString) (c Class, recorded bool) {
	if !s.Valid {
		return ClassOptimization, false
	}
	if c := Class(s.String); c.Valid() {
		return c, true
	}
	return ClassOptimization, false
}
