// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdbguard

var rawAllowDeviceState = rawAreaAllowList{
	sql: []siteEntry{
		{
			Path: "backend/services/device-state/affinity/relay_store.go", Func: "sqlRelayTx.dispose", Count: 1,
			Why: "the affinity relay's poison-member record: INSERT ... ON CONFLICT DO NOTHING of one row whose " +
				"tenant_id is the tenant the relay read from that member's own envelope, bound as a parameter. " +
				"The relay serves every tenant on a source shard by design; it writes, never reads, tenant rows " +
				"here, and the tenant purge deletes them by tenant_id",
		},
		{
			Path: "backend/services/device-state/affinity/affinitytest/fixture.go", Func: "New", Count: 3,
			Why: "integration-test fixture only (imported by _test files): creates and drops a throwaway " +
				"database and its three roles, every identifier from a random it-dsaff-* instance id quoted by " +
				"QuoteIdentifier. Role and database DDL; no tenant row",
		},
		{
			Path: "backend/services/device-state/affinity/affinitytest/fixture.go", Func: "Fixture.Exec", Count: 1,
			Why: "integration-test fixture only: runs the setup statements its own tests pass in, failing the " +
				"test on the first error. It is the fixture's statement runner, not a data path",
		},
	},
}
