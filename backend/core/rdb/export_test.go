// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import "gorm.io/gorm"

// ApproveEventTriggersForTest approves event triggers by name for the length of a test and
// returns the restore. Only a test instrument that is itself an event trigger needs it.
func ApproveEventTriggersForTest(names ...string) (restore func()) {
	saved := approvedEventTriggers
	approvedEventTriggers = map[string]bool{}
	for n := range saved {
		approvedEventTriggers[n] = true
	}
	for _, n := range names {
		approvedEventTriggers[n] = true
	}
	return func() { approvedEventTriggers = saved }
}

// ApproveDefinerRoutinesForTest approves SECURITY DEFINER routines for the length of a test and
// returns the restore. Only a test instrument that is itself one needs it.
func ApproveDefinerRoutinesForTest(approvals ...DefinerApproval) (restore func()) {
	saved := approvedDefinerRoutines
	approvedDefinerRoutines = map[DefinerApproval]bool{}
	for a := range saved {
		approvedDefinerRoutines[a] = true
	}
	for _, a := range approvals {
		approvedDefinerRoutines[a] = true
	}
	return func() { approvedDefinerRoutines = saved }
}

// ReadBusyTableForTest reports whether a table is held, by a transaction of any age, and by one
// whose age db cannot see.
func ReadBusyTableForTest(db *gorm.DB, table string) ([]bool, error) {
	h, err := readBusyTable(db, busyTableHolders, table, -1, -1, 0)
	return []bool{h.Busy, h.Stuck, h.Unknown}, err
}
