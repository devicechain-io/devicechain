// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package iam

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/stretchr/testify/require"
)

// A stage stops command-delivery's verdict refresh, so from then on it reports a waiting command's
// verdict as stale. That stops a new request, but not a recorded round. Every other blocker still
// does, and so does a SENT command, which command-delivery reports by refusing GRANTS_CLEAR.
func TestClaimsV20ActivationWithWaitingCommands(t *testing.T) {
	for _, sent := range []bool{false, true} {
		t.Run(map[bool]string{false: "waiting", true: "sent"}[sent], func(t *testing.T) {
			c, db, in := returnFixture(t)
			ctx := t.Context()
			clean, owners := c.scan, c.owners
			blocked := func(codes ...string) {
				c.scan = func(ctx context.Context, tenant, revision string) cr.Census {
					v := clean(ctx, tenant, revision)
					for _, code := range codes {
						v.Blockers = append(v.Blockers, cj.ReadinessBlocker{Area: cj.CommandDelivery, Code: code})
					}
					return v
				}
			}
			c.owners = func(ctx context.Context, v cr.Census, p cj.ActivationProof, w cr.Requirement, d *cj.ActivationReceipt) (cj.ActivationReceipt, error) {
				if sent && w.Kind == cj.ReceiptGrantsClear {
					return cj.ActivationReceipt{}, errActivationFenced
				}
				return owners(ctx, v, p, w, d)
			}
			phase := func() string {
				status, err := c.Status(ctx, in.Tenant)
				require.NoError(t, err)
				return status.Phase
			}
			blocked("COMMAND_VERDICT_STALE")
			status, err := c.Request(ctx, in)
			require.NoError(t, err)
			require.Equal(t, "BLOCKED", status.Phase)
			require.Equal(t, "COMMAND_VERDICT_STALE", status.Blockers[0].Code)

			blocked()
			status, err = c.Request(ctx, in)
			require.NoError(t, err)
			require.Equal(t, prepareActivation, status.Phase)
			for _, next := range []string{drainActivation, quiesceActivation, commitActivation} {
				blocked("COMMAND_VERDICT_STALE", "CLAIM_FLOOR_STALE")
				require.ErrorContains(t, c.Resume(ctx), "CLAIM_FLOOR_STALE")
				ExpireLeaseForTest(t, c.store)
				blocked("COMMAND_VERDICT_STALE")
				if sent && next == quiesceActivation {
					for range 3 {
						require.ErrorContains(t, c.Resume(ctx), "control activation fenced")
						ExpireLeaseForTest(t, c.store)
					}
					require.Equal(t, drainActivation, phase())
					policy, err := c.store.ControlAdmissionPolicy(ctx, in.Tenant)
					require.NoError(t, err)
					require.Equal(t, control.ModeShadow, policy.Requested)
					return
				}
				require.NoError(t, c.Resume(ctx))
				require.Equal(t, next, phase())
			}
			require.True(t, resumeUntil(t, c, in.Tenant, completeActivation).Active)
			var row journalRequest
			require.NoError(t, db.Where("tenant_id = ?", in.Tenant).Take(&row).Error)
			require.EqualValues(t, 1, row.ProofRound)
		})
	}
}
