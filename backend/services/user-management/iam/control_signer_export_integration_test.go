// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package iam

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/partition"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func ClaimsPostgresForTest(t *testing.T) (*Store, *rdb.RdbManager, ControlRequest) {
	t.Helper()
	s, _, key := claimsStore(t, false)
	_, err := s.EnsurePlacement(t.Context(), partition.DefaultP)
	require.NoError(t, err)
	return s, s.db, requested(key.tenant)
}

// SeedTenantsForTest adds n tenants like the fixture's own and returns their tokens.
func SeedTenantsForTest(t *testing.T, s *Store, n int) []string {
	t.Helper()
	var tier TenantTier
	require.NoError(t, s.sys(t.Context()).Take(&tier).Error)
	names := make([]string, n)
	for i := range names {
		names[i] = fmt.Sprintf("fleet-%04d", i)
		tenant := Tenant{Token: names[i], Enabled: true, TierID: tier.ID}
		require.NoError(t, s.CreateTenant(t.Context(), &tenant))
		require.NoError(t, s.sys(t.Context()).Model(&tenant).UpdateColumn("control_creation_pending", false).Error)
		_, err := appendControlAdmissionPolicy(s.sys(t.Context()), ControlAdmissionPolicyRevision{TenantId: names[i]}, control.ModeShadow, 0, "operator", "default")
		require.NoError(t, err)
	}
	return names
}

// SecondPodForTest opens the same database as another replica would, with its own connections.
func SecondPodForTest(t *testing.T, s *Store) *Store {
	t.Helper()
	mgr := &rdb.RdbManager{Microservice: s.db.Microservice, Migrations: s.db.Migrations, InstanceConfig: s.db.InstanceConfig}
	require.NoError(t, mgr.ExecuteInitialize(t.Context()))
	t.Cleanup(func() {
		if pool, err := mgr.Database.DB(); err == nil {
			_ = pool.Close()
		}
	})
	return NewStore(mgr)
}

// EndorseOwnersAgainForTest lets a long fixture outlive the one minute an endorsement is good for.
func EndorseOwnersAgainForTest(c *Coordinator) { clear(c.discovery.(*fakeAbortOwners).targets) }

// SlowPassForTest makes every pass count as over its limit until the test ends.
func SlowPassForTest(t *testing.T) {
	before := renewalSlow
	renewalSlow = 0
	t.Cleanup(func() { renewalSlow = before })
}

// ReleasedStatementForTest signs one tenant's renewal and counts the reads of the key registry.
func ReleasedStatementForTest(t *testing.T, c *Coordinator, tenant string) ([]byte, int) {
	t.Helper()
	reads := 0
	query := c.store.db.Database.Callback().Query()
	require.NoError(t, query.After("gorm:query").Register("test:key_reads", func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "iam_control_activation_signing_keys") {
			reads++
		}
	}))
	defer func() { require.NoError(t, query.Remove("test:key_reads")) }()
	releases, err := c.releasedTenants(t.Context(), "", 0)
	require.NoError(t, err)
	i := slices.IndexFunc(releases, func(r releasedTenant) bool { return r.TenantId == tenant })
	require.GreaterOrEqual(t, i, 0)
	statement, err := c.releasedStatement(t.Context(), releases[i])
	require.NoError(t, err)
	return statement, reads
}

func LossesForTest(t *testing.T, s *Store) int64 {
	t.Helper()
	var n int64
	require.NoError(t, s.sys(t.Context()).Model(&deliveryRecovery{}).Count(&n).Error)
	return n
}
