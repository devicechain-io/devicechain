// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package test

import "testing"

// Pooled sessions use core/rdb. The CLI and installer below own private pgx
// connections. Pin each SQL function and count so no new caller slips in.
var sanctionedAdvisoryTryLockCallers = map[singletonLockSite]singletonLockSanction{
	{"backend/cli/bootstrap/instancedb.go", "awaitAdmissionLock", "pg_advisory_lock"}:                                                     {1, "dcctl admission session"},
	{"backend/cli/bootstrap/instancedb.go", "lockLoginChanges", "pg_advisory_unlock"}:                                                     {1, "dcctl admission session"},
	{"backend/fleet/provider/install_database.go", "InstallDatabases.run", "pg_advisory_lock"}:                                            {1, "private installer connection"},
	{"backend/fleet/provider/install_database.go", "InstallDatabases.run", "pg_advisory_lock_shared"}:                                     {1, "private installer connection"},
	{"backend/services/command-delivery/model/api.go", "Api.TrySweepLock", "TryAdvisoryLock"}:                                             {1, "API seam faked by processor tests"},
	{"backend/services/command-delivery/model/api.go", "Api.TryReconcileLock", "TryAdvisoryLock"}:                                         {1, "API seam faked by processor tests"},
	{"backend/services/command-delivery/model/api_stranded.go", "Api.TryStrandedLock", "TryAdvisoryLock"}:                                 {1, "API seam faked by processor tests"},
	{"backend/services/device-management/model/unit_replacement.go", "Api.installClearedUnit", "TryAdvisoryLockSession"}:                  {1, "per-device replacement lock; a concurrent resume is refused, not a sweep"},
	{"backend/services/device-management/model/api_attribute_orphans.go", "Api.SweepAllDeviceAttributeOrphans", "TryAdvisoryLockSession"}: {1, "literal dcorphan lock key shared with older replicas"},
	{"backend/services/event-management/processor/backfill/tail.go", "TailSweeper.refreshWithLock", "TryAdvisoryLockSession"}:             {1, "per-window lock inside the loop, not a whole pass"},
	{"backend/services/event-management/processor/usage_rollup_sweep.go", "UsageRollupSweep.RunOnce", "TryAdvisoryLockSession"}:           {1, "injected session-lock seam"},
	{"backend/services/user-management/purge/coordinator.go", "NewCoordinator", "TryAdvisoryLockSession"}:                                 {1, "injected coordinator lock seam"},
}

func TestAdvisoryTryLockCallersAreSanctioned(t *testing.T) {
	sites, err := singletonLockSitesUnder(workspaceRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, issue := range singletonLockLedgerErrors(sites, sanctionedAdvisoryTryLockCallers) {
		t.Error(issue)
	}
}
