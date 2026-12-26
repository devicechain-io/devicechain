// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build claimsfixture && integration

package model

import (
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/rdb"
)

// TestReplacementOnPostgres runs the replacement tests of an enforcing tenant on a real server.
// A build that enforces claims needs a released owner for them, which only the claimsfixture
// build has, so they are on hack/claims-enforced-tests.txt with this function as their
// counterpart. Each gets a migrated database of its own: they share one tenant name.
func TestReplacementOnPostgres(t *testing.T) {
	replacementStore = func(t *testing.T) *rdb.RdbManager {
		return postgresRdbManagerWithMigrations(t, fmt.Sprintf("dcreplace%d", time.Now().UnixNano()), schema.Migrations)
	}
	t.Cleanup(func() { replacementStore = nil })

	for name, test := range map[string]func(*testing.T){
		"TestClaimsReplacementChecksTheRoutesAgainAtTheSwap":     TestClaimsReplacementChecksTheRoutesAgainAtTheSwap,
		"TestClaimsReplacementNeedsRequiredDeviceAuthentication": TestClaimsReplacementNeedsRequiredDeviceAuthentication,
		"TestClaimsReplacementRefusesATenantThatDoesNotEnforce":  TestClaimsReplacementRefusesATenantThatDoesNotEnforce,
		"TestClaimsReplacementRefusesAnotherActivationAtTheSwap": TestClaimsReplacementRefusesAnotherActivationAtTheSwap,
		"TestClaimsReplacementWaitsForAPullAfterTheTypeChange":   TestClaimsReplacementWaitsForAPullAfterTheTypeChange,
		"TestClaimsReplacementWaitsForEarlierSends":              TestClaimsReplacementWaitsForEarlierSends,
		"TestReplacementConfirmationCoversTheRoutesOfTheDevice":  TestReplacementConfirmationCoversTheRoutesOfTheDevice,
		"TestReplacementConfirmationReadsTheUpdatesAgain":        TestReplacementConfirmationReadsTheUpdatesAgain,
		"TestReplacementConfirmsOnlyNamedOpenUpdates":            TestReplacementConfirmsOnlyNamedOpenUpdates,
		"TestReplacementOfADeviceAnAdapterRegistered":            TestReplacementOfADeviceAnAdapterRegistered,
		"TestReplacementRefusesATicketOfALivePod":                TestReplacementRefusesATicketOfALivePod,
	} {
		t.Run(name, test)
	}
}
