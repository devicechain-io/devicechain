// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package iam

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/stretchr/testify/require"
)

// Two pods review twenty enforcing tenants all the time, and each full read takes a turn at both
// owners. One more tenant is still activated in its first proof round, and its status and those of
// the others are right meanwhile. The turns are those of a real journal, in real time.
func TestClaimsV20ActivationBesideTheReviewOfOthers(t *testing.T) {
	c, db, in := returnFixture(t)
	ctx := t.Context()
	var tier Tenant
	require.NoError(t, db.Where("token = ?", in.Tenant).Take(&tier).Error)
	enforcing := make([]string, 20)
	for i := range enforcing {
		enforcing[i] = fmt.Sprintf("enforcing-%02d", i)
		require.NoError(t, c.store.CreateTenant(ctx, &Tenant{Token: enforcing[i], Enabled: true, TierID: tier.TierID}))
		_, err := appendControlAdmissionPolicy(db, ControlAdmissionPolicyRevision{TenantId: enforcing[i]}, control.ModeShadow, 0, "operator", "default")
		require.NoError(t, err)
		require.NoError(t, db.Model(&Tenant{}).Where("token = ?", enforcing[i]).UpdateColumn("control_creation_pending", false).Error)
		_, err = c.Request(ctx, requested(enforcing[i]))
		require.NoError(t, err)
		require.True(t, resumeUntil(t, c, enforcing[i], completeActivation).Active)
	}

	whole, owners := c.scan, []*cj.Journal{{}, {}}
	c.scan = func(ctx context.Context, tenant, revision string) cr.Census {
		v := whole(ctx, tenant, revision)
		read, cancel := context.WithTimeout(ctx, cj.ReadinessWait+900*time.Millisecond)
		defer cancel()
		var wg sync.WaitGroup
		busy := make([]bool, len(owners))
		for i, j := range owners {
			wg.Go(func() {
				// This journal has no store. Its admission still runs first.
				_, err := j.ReadReadiness(core.WithTenant(read, tenant), tenant, cj.GuardContract{}, nil)
				busy[i] = !errors.Is(err, cj.ErrStoreUnavailable)
			})
		}
		wg.Wait()
		for i, area := range []string{cj.DeviceManagement, cj.CommandDelivery} {
			if busy[i] {
				delete(v.Evidence, area)
				v.Blockers = append(v.Blockers, cj.ReadinessBlocker{Area: area, Code: "WRITER_UNVERIFIED", Subject: "one"},
					cj.ReadinessBlocker{Area: area, Code: "STORE_EVIDENCE_UNAVAILABLE"})
			}
		}
		return v
	}
	c.capable = func(ctx context.Context, tenant string, _ ...string) cr.Census { return whole(ctx, tenant, "") }

	background, stop := context.WithCancel(ctx)
	var pods sync.WaitGroup
	var reviews atomic.Int32
	defer pods.Wait()
	defer stop()
	for range 2 {
		pod := *c
		pod.losses = &lossWatch{clock: time.Now}
		pods.Go(func() {
			for background.Err() == nil {
				if err := pod.ReviewReleased(background); err != nil && background.Err() == nil {
					t.Errorf("review: %v", err)
				}
				reviews.Add(1)
				select {
				case <-background.Done():
				case <-time.After(2 * time.Second):
				}
			}
		})
	}
	require.Eventually(t, func() bool { return reviews.Load() >= 3 }, 20*time.Second, 10*time.Millisecond, "both pods keep reviewing")

	asked, err := c.Request(ctx, in)
	require.NoError(t, err)
	require.Equal(t, prepareActivation, asked.Phase, "%+v", asked.Blockers)
	done := resumeUntil(t, c, in.Tenant, completeActivation)
	require.True(t, done.Active)
	require.False(t, done.Fenced)
	var row journalRequest
	require.NoError(t, db.Where("tenant_id = ?", in.Tenant).Take(&row).Error)
	require.EqualValues(t, 1, row.ProofRound)
	for _, tenant := range enforcing[:2] {
		status, err := c.Status(ctx, tenant)
		require.NoError(t, err)
		require.True(t, status.Active, "%s: %+v", tenant, status.Blockers)
	}
	var n int64
	require.NoError(t, db.Model(&deliveryRecovery{}).Count(&n).Error)
	require.Zero(t, n)
}
