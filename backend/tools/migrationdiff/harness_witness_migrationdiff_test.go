// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

var harnessWitnessMigrationdiff = []harnessWitnessStub{
	{selector: "^TestUpgrade(UnderOldWriters", passes: []string{
		"TestUpgradeUnderOldWriters",
		"TestUpgradeCredentialReaders",
		"TestUpgradeLostCommit",
		"TestUpgradePriorUnitEveryCommit",
		"TestUpgradePriorUnitBackfill",
		"TestUpgradePriorUnitBudget",
	}},
}
