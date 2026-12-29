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

// TestGatewayConfigurationOnPostgres runs the gateway binding tests over the migrated tables,
// where the row locks and the trigger that forgets a binding on reassignment are the real ones.
func TestGatewayConfigurationOnPostgres(t *testing.T) {
	configTestStore = func(t *testing.T) (*Api, context.Context) {
		database := fmt.Sprintf("dcgateway%d", time.Now().UnixNano())
		mgr := postgresRdbManagerWithMigrations(t, database, schema.Migrations)
		return NewApi(mgr), attributeTestTenant("acme")
	}
	t.Cleanup(func() { configTestStore = nil })

	for name, test := range map[string]func(*testing.T){
		"TestGatewayBindingGeneration":   TestGatewayBindingGeneration,
		"TestGatewayBindingLocks":        TestGatewayBindingLocks,
		"TestGatewayBoundReports":        TestGatewayBoundReports,
		"TestGatewayChallengeReplay":     TestGatewayChallengeReplay,
		"TestGatewayCooldown":            TestGatewayCooldown,
		"TestGatewayDesiredRoutes":       TestGatewayDesiredRoutes,
		"TestGatewayDesiredStaleBinding": TestGatewayDesiredStaleBinding,
		"TestGatewayDisabledAtCommit":    TestGatewayDisabledAtCommit,
		"TestGatewayEnforceReplies":      TestGatewayEnforceReplies,
		"TestGatewayPreviousSession":     TestGatewayPreviousSession,
		"TestGatewaySessionAndExpiry":    TestGatewaySessionAndExpiry,
		"TestGatewaySibling":             TestGatewaySibling,
		"TestGatewaySubjectChild":        TestGatewaySubjectChild,
		"TestGatewayUncertainNoDirect":   TestGatewayUncertainNoDirect,
		"TestGatewayUnconfirmedStatus":   TestGatewayUnconfirmedStatus,
	} {
		t.Run(name, test)
	}
}
