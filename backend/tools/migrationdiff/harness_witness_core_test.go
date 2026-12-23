// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

var harnessWitnessCore = []harnessWitnessStub{
	{selector: "^Test(AlterBusyTable", passes: []string{
		"TestAlterBusyTableAlarmCyclePurge",
		"TestAlterBusyTableAttemptSharesOneWait",
		"TestAlterBusyTableCallbackRollback",
		"TestAlterBusyTableChangeSpendsTheSharedWait",
		"TestAlterBusyTablesShareOnlyLockTime",
		"TestAlterBusyTablesReleasesBeforeRetry",
		"TestMigrationStartupOneDeadlinePostgres",
	}},
}
