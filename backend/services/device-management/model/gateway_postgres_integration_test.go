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
	"github.com/stretchr/testify/require"
)

// TestGatewayConfigurationOnPostgres runs the gateway binding tests over the migrated tables,
// where the row locks and the trigger that forgets a binding on reassignment are the real ones.
// TestGatewayCooldown is left out: it asserts on the last second of the cooldown, in real time.
func TestGatewayConfigurationOnPostgres(t *testing.T) {
	configTestStore = func(t *testing.T) (*Api, context.Context) {
		database := fmt.Sprintf("dcgateway%d", time.Now().UnixNano())
		mgr := postgresRdbManagerWithMigrations(t, database, schema.Migrations)
		ctx := attributeTestTenant("acme")
		testClockMoved = func(d time.Duration) {
			require.NoError(t, mgr.DB(ctx).Exec(`UPDATE gateway_bindings SET expires_at = expires_at - make_interval(secs => ?),
 previous_expires_at = previous_expires_at - make_interval(secs => ?)`, d.Seconds(), d.Seconds()).Error)
		}
		return NewApi(mgr), ctx
	}
	t.Cleanup(func() { configTestStore, testClockMoved = nil, nil })

	for name, test := range map[string]func(*testing.T){
		"TestGatewayBindingGeneration":          TestGatewayBindingGeneration,
		"TestGatewayBindingLocks":               TestGatewayBindingLocks,
		"TestGatewayBoundReports":               TestGatewayBoundReports,
		"TestGatewayChallengeReplay":            TestGatewayChallengeReplay,
		"TestGatewayDesiredRoutes":              TestGatewayDesiredRoutes,
		"TestGatewayDesiredStaleBinding":        TestGatewayDesiredStaleBinding,
		"TestGatewayDirectSyncStatements":       TestGatewayDirectSyncStatements,
		"TestGatewayDisabledAtCommit":           TestGatewayDisabledAtCommit,
		"TestGatewayEnforceReplies":             TestGatewayEnforceReplies,
		"TestGatewayPreviousSession":            TestGatewayPreviousSession,
		"TestGatewaySessionAndExpiry":           TestGatewaySessionAndExpiry,
		"TestGatewayExpiredStatusAfterTakeover": TestGatewayExpiredStatusAfterTakeover,
		"TestGatewayPushAfterAssignmentChange":  TestGatewayPushAfterAssignmentChange,
		"TestGatewaySibling":                    TestGatewaySibling,
		"TestGatewaySubjectChild":               TestGatewaySubjectChild,
		"TestGatewayUncertainNoDirect":          TestGatewayUncertainNoDirect,
		"TestGatewayUnconfirmedStatus":          TestGatewayUnconfirmedStatus,
	} {
		t.Run(name, test)
	}
}
