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
	// Concurrent retries must agree on one epoch even on the first prepare.
	require.NoError(t, schema.NewControlActivationSchema().Migrate(db))
	results = make(chan error, 2)
	for _, token := range []string{"a", "b"} {
		tenant, err := s.TenantByToken(ctx, token)
		require.NoError(t, err)
		req := activationRequest{PolicyStamp: control.PolicyStamp{Tenant: token, Revision: 1},
			Incarnation: tenant.ID, Step: prepareActivation, Actor: "operator", Reason: "fixture"}
		for range 2 {
			wg.Go(func() {
				_, err := s.advanceActivation(ctx, req)
				results <- err
			})
		}
		wg.Wait()
		require.NoError(t, <-results)
		require.NoError(t, <-results)
	}
	require.NoError(t, schema.NewControlActivationSchema().Migrate(db))
	var count int64
	require.NoError(t, db.Model(&activationEvent{}).Count(&count).Error)
	require.EqualValues(t, 2, count)
	plan, err := tenantpurge.Classify(ctx, db)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(ctx, db, plan, "a", time.Now().UTC(), nil)
	require.NoError(t, err)
	var remaining []ControlAdmissionPolicyRevision
	require.NoError(t, db.Find(&remaining).Error)
	require.Len(t, remaining, 1)
	require.Equal(t, "b", remaining[0].TenantId)
	var events []activationEvent
	require.NoError(t, db.Find(&events).Error)
	require.Len(t, events, 1)
	require.Equal(t, "b", events[0].TenantId)
	require.EqualValues(t, 1, events[0].Epoch)

	// An instance default is appended without locking any tenant row. A prepare that overlaps an
	// uncommitted first default must wait for it and then see the effective revision it moved,
	// not prepare the revision that default is about to supersede.
	tenant, err := s.TenantByToken(ctx, "b")
	require.NoError(t, err)
	req := activationRequest{PolicyStamp: control.PolicyStamp{Tenant: "b", Revision: 1},
		Incarnation: tenant.ID, Step: prepareActivation, Actor: "operator", Reason: "fixture"}
	_, err = s.advanceActivation(ctx, req)
	require.NoError(t, err, "counterweight: the retry is accepted before the default moves")
	writer := db.Begin()
	require.NoError(t, writer.Error)
	defer writer.Rollback()
	require.NoError(t, writer.Create(&ControlAdmissionPolicyRevision{TenantId: "", Revision: 1,
		Requested: control.ModeShadow, Actor: "operator", Reason: "first default"}).Error)
	prepared := make(chan error, 1)
	go func() {
		_, err := s.advanceActivation(ctx, req)
		prepared <- err
	}()
	select {
	case err := <-prepared:
		t.Fatalf("the prepare did not wait for the instance default writer: %v", err)
	case <-time.After(500 * time.Millisecond):
	}
	require.NoError(t, writer.Commit().Error)
	select {
	case err := <-prepared:
		require.ErrorIs(t, err, ErrControlAdmissionPolicyRevision)
	case <-time.After(10 * time.Second):
		t.Fatal("the prepare never resumed after the instance default committed")
	}
}
