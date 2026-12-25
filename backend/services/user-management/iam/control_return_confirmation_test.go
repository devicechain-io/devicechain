// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/stretchr/testify/require"
)

// confirmationFixture is an enforcing tenant with claims at generation 7 and an open return.
func confirmationFixture(t *testing.T) (*Coordinator, *cj.ClaimsSeen, ControlConfirmation) {
	t.Helper()
	c, in := placedCoordinatorFixture(t)
	ctx := t.Context()
	_, err := c.Request(ctx, in)
	require.NoError(t, err)
	pass := func() {
		for range 3 {
			require.NoError(t, c.Resume(ctx))
		}
	}
	pass()
	in.Target, in.RequestID, in.ExpectedRevision, in.ExpectedEffectiveRevision = control.ModeShadow, "back", 2, 2
	_, err = c.Request(ctx, in)
	require.NoError(t, err)
	pass()
	seen := &cj.ClaimsSeen{Generation: 7, Live: 1, Claims: []cj.LiveClaim{{ID: 3, Token: "hold", Holder: "principal:kim"}}}
	c.claims = func(_ context.Context, _ cr.Census, q cj.ClaimsLook) (cj.ClaimsSeen, error) {
		require.Equal(t, in.Tenant, q.Tenant)
		return *seen, nil
	}
	got, err := c.Claims(ctx, in.Tenant, 0)
	require.NoError(t, err)
	require.Equal(t, *seen, got.ClaimsSeen)
	require.Equal(t, "back", got.RequestID)
	require.EqualValues(t, 2, got.Epoch)
	require.False(t, got.Confirmed)
	return c, seen, ControlConfirmation{Tenant: in.Tenant, RequestID: got.RequestID, Actor: "operator", Reason: " looked ", Incident: "INC-7",
		ExpectedEpoch: got.Epoch, ExpectedIncarnation: got.Incarnation, ClaimGeneration: got.Generation}
}

func openReturn(t *testing.T, c *Coordinator) journalRequest {
	t.Helper()
	var row journalRequest
	require.NoError(t, c.store.sys(t.Context()).Where("epoch = 2").Take(&row).Error)
	return row
}

func refusedUnconfirmed(t *testing.T, c *Coordinator) {
	t.Helper()
	require.ErrorContains(t, c.Resume(t.Context()), errClaimsUnconfirmed.Error())
	ExpireLeaseForTest(t, c.store)
	p, err := c.store.ControlAdmissionPolicy(t.Context(), "acme")
	require.NoError(t, err)
	require.Equal(t, control.ModeEnforce, p.Requested)
}

func TestReturnWaitsForConfirmedClaims(t *testing.T) {
	c, seen, in := confirmationFixture(t)
	ctx := t.Context()
	owners := c.owners
	OnOwnerCallForTest(c, func() { t.Fatal("staged an owner before the confirmation") })
	for range 3 {
		refusedUnconfirmed(t, c)
	}
	row := openReturn(t, c)
	require.Equal(t, prepareActivation, row.Phase)
	require.EqualValues(t, 1, row.ProofRound, "waiting opens no round")
	status, err := c.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.Contains(t, status.Blockers, claimsUnconfirmedBlocker)

	for name, change := range map[string]func(*ControlConfirmation){
		"generation not read": func(in *ControlConfirmation) { in.ClaimGeneration = 6 },
		"another epoch":       func(in *ControlConfirmation) { in.ExpectedEpoch = 1 },
		"another incarnation": func(in *ControlConfirmation) { in.ExpectedIncarnation++ },
		"another request":     func(in *ControlConfirmation) { in.RequestID = "one" },
		"no reason":           func(in *ControlConfirmation) { in.Reason = " " },
		"no incident":         func(in *ControlConfirmation) { in.Incident = " " },
		"no operator":         func(in *ControlConfirmation) { in.Actor = "" },
	} {
		bad := in
		change(&bad)
		_, err := c.ConfirmClaims(ctx, bad)
		require.Error(t, err, name)
	}
	count := func() (n int64) {
		require.NoError(t, c.store.sys(ctx).Model(&returnConfirmation{}).Count(&n).Error)
		return n
	}
	require.Zero(t, count())

	for range 2 {
		status, err = c.ConfirmClaims(ctx, in)
		require.NoError(t, err)
		require.NotContains(t, status.Blockers, claimsUnconfirmedBlocker)
	}
	require.EqualValues(t, 1, count(), "a repeated confirmation is one row")
	other := in
	other.Actor = "someone else"
	_, err = c.ConfirmClaims(ctx, other)
	require.ErrorIs(t, err, errActivationFenced)

	// A claim added after the operator looked must be shown and confirmed again.
	seen.Generation++
	refusedUnconfirmed(t, c)
	_, err = c.ConfirmClaims(ctx, ControlConfirmation{Tenant: in.Tenant, RequestID: in.RequestID, Actor: "operator", Reason: "again", Incident: "INC-7",
		ExpectedEpoch: in.ExpectedEpoch, ExpectedIncarnation: in.ExpectedIncarnation, ClaimGeneration: 9})
	require.ErrorIs(t, err, ErrControlClaimsChanged)
	again := in
	again.ClaimGeneration = seen.Generation
	_, err = c.ConfirmClaims(ctx, again)
	require.NoError(t, err)
	c.owners = owners
	for range 6 {
		require.NoError(t, c.Resume(ctx))
	}
	require.Equal(t, completeActivation, openReturn(t, c).Phase)
	// Lost answers can be asked again at any time. Nothing new can be confirmed.
	_, err = c.ConfirmClaims(ctx, in)
	require.NoError(t, err)
	seen.Generation++
	again.ClaimGeneration = seen.Generation
	_, err = c.ConfirmClaims(ctx, again)
	require.ErrorIs(t, err, errActivationFenced)
	require.EqualValues(t, 2, count())
}

// The first read is before any owner is staged. A claim can still land until
// device-management holds its stage, and COMMIT ends whatever is there by then.
func TestReturnReadsTheClaimsAgain(t *testing.T) {
	for phase, prepare := range map[string]func(*Coordinator, *cj.ClaimsSeen){
		prepareActivation: func(c *Coordinator, seen *cj.ClaimsSeen) {
			owners := c.owners
			c.owners = func(ctx context.Context, v cr.Census, p cj.ActivationProof, w cr.Requirement, d *cj.ActivationReceipt) (cj.ActivationReceipt, error) {
				if w == storeProof(cj.DeviceManagement, cj.ReceiptStaged) {
					seen.Generation = 8
				}
				return owners(ctx, v, p, w, d)
			}
		},
		quiesceActivation: func(c *Coordinator, seen *cj.ClaimsSeen) {
			registered, calls := c.registered, 0
			c.registered = func(ctx context.Context, v cr.Census, p cj.ActivationProof) ([]cj.ShadowBoot, error) {
				if calls++; calls == 2 { // DRAIN asks first, then the pass that would COMMIT
					seen.Generation = 8
				}
				return registered(ctx, v, p)
			}
		},
	} {
		t.Run(phase, func(t *testing.T) {
			c, seen, in := confirmationFixture(t)
			_, err := c.ConfirmClaims(t.Context(), in)
			require.NoError(t, err)
			prepare(c, seen)
			for seen.Generation == 7 {
				if openReturn(t, c).Phase == phase {
					refusedUnconfirmed(t, c)
				} else {
					require.NoError(t, c.Resume(t.Context()))
				}
			}
			require.Equal(t, phase, openReturn(t, c).Phase)
			got, err := c.Claims(t.Context(), in.Tenant, 0)
			require.NoError(t, err)
			require.False(t, got.Confirmed)
			in.ClaimGeneration = 8
			_, err = c.ConfirmClaims(t.Context(), in)
			require.NoError(t, err)
			for range 6 {
				require.NoError(t, c.Resume(t.Context()))
			}
			require.Equal(t, completeActivation, openReturn(t, c).Phase)
		})
	}
}
