// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package iam

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/stretchr/testify/require"
)

func TestControlAdmissionPolicyCASAndPurgeOnPostgres(t *testing.T) {
	s := newPlacementPostgres(t)
	ctx := context.Background()
	db := s.sys(ctx)
	tier := seedTier(t, s, "it-tier")
	for _, tenant := range []string{"a", "b"} {
		require.NoError(t, s.CreateTenant(ctx, &Tenant{Token: tenant, Enabled: true, TierID: tier.ID}))
	}
	require.NoError(t, schema.NewControlAdmissionPolicySchema().Migrate(db))
	require.NoError(t, schema.NewControlAdmissionPolicySchema().Migrate(db))
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for _, requested := range []control.Mode{control.ModeInherit, control.ModeShadow} {
		wg.Go(func() {
			_, err := s.SetControlAdmissionPolicy(ctx, "a", requested, 0, "operator", "same revision")
			results <- err
		})
	}
	wg.Wait()
	close(results)
	var writes int
	for err := range results {
		if err == nil {
			writes++
		} else {
			require.ErrorIs(t, err, ErrControlAdmissionPolicyRevision)
		}
	}
	require.Equal(t, 1, writes)
	_, err := s.SetControlAdmissionPolicy(ctx, "b", control.ModeShadow, 0, "operator", "other tenant")
	require.NoError(t, err)
	plan, err := tenantpurge.Classify(ctx, db)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(ctx, db, plan, "a", time.Now().UTC(), nil)
	require.NoError(t, err)
	var remaining []ControlAdmissionPolicyRevision
	require.NoError(t, db.Find(&remaining).Error)
	require.Len(t, remaining, 1)
	require.Equal(t, "b", remaining[0].TenantId)
}
