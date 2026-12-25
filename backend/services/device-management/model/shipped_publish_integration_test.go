// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
)

// TestShippedDesiredPublishOnPostgres runs the tests that publish an ordinary tenant's desired
// configuration. A build that enforces claims publishes it only on PostgreSQL, so on SQLite they
// are on hack/claims-enforced-tests.txt with this function as their counterpart.
func TestShippedDesiredPublishOnPostgres(t *testing.T) {
	configTestStore = func(t *testing.T) (*Api, context.Context) {
		// A database of its own, as the in-memory store is: these tests share a tenant name.
		database := fmt.Sprintf("dcpublish%d", time.Now().UnixNano())
		mgr := postgresRdbManagerWithMigrations(t, database, schema.Migrations)
		return NewApi(mgr), attributeTestTenant("acme")
	}
	t.Cleanup(func() { configTestStore = nil })

	for name, test := range map[string]func(*testing.T){
		"TestARestoredRevisionIsDeliveredOnlyAfterItCommits":     TestARestoredRevisionIsDeliveredOnlyAfterItCommits,
		"TestEnabledFleetPostAndReplay":                          TestEnabledFleetPostAndReplay,
		"TestEnablingADeviceRedeliversItsLatestRevisionOnce":     TestEnablingADeviceRedeliversItsLatestRevisionOnce,
		"TestFacetBulkPostDeliversCommittedDesiredConfiguration": TestFacetBulkPostDeliversCommittedDesiredConfiguration,
		"TestMintedRevisionIsDeliveredAfterCommit":               TestMintedRevisionIsDeliveredAfterCommit,
		"TestRestoringARevisionMintsANewOneWithItsContent":       TestRestoringARevisionMintsANewOneWithItsContent,
		"TestRevisionMintedWhileDisabledIsHeldUntilEnable":       TestRevisionMintedWhileDisabledIsHeldUntilEnable,
		"TestSnapshotPostKeyedImagesAndPublication":              TestSnapshotPostKeyedImagesAndPublication,
		"TestSyncInsideTheCooldownDoesNothing":                   TestSyncInsideTheCooldownDoesNothing,
		"TestSyncMintsWhatAProfilePublishLeftStaleAndDelivers":   TestSyncMintsWhatAProfilePublishLeftStaleAndDelivers,
	} {
		t.Run(name, test)
	}
}
