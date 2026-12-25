// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/controljournal"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/handoff/identity"
	"github.com/stretchr/testify/require"
)

// device-management's seal and decision reach the gate through the listener's entry points, judged
// by the evidence this service wires, and the drain proof comes back certified for device-management.
func TestGateAnswersDeviceManagementWithLiveEvidence(t *testing.T) {
	exerciseGateAnswers(t, newDispatchFixture(t))
}

func exerciseGateAnswers(t *testing.T, f *dispatchFixture) {
	b := f.seal.Body.Binding
	key, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	issuer := identity.Certifier{Issuer: "um", Key: key, ClusterIssuer: "cluster", ClusterKey: &key.PublicKey}
	const cd, dm = controljournal.CommandDelivery, controljournal.DeviceManagement
	own := certifyDispatchBoot(t, issuer, b, cd, dm, "holder", h.OpDrained)
	client := dispatchScopes{own, map[h.Operation]bool{}}
	keys := auth.NewValidator(&key.PublicKey)
	// A restarted process holds no service token, so it does not know the issuer until it fetches one.
	name, down := "", error(nil)
	f.Authority = NewSignedDispatchAuthority(&BrokerProofs{Live: identity.Live{Client: client, Signer: own.key,
		Issuer: func() string { return name }, Key: keys.CachedKey,
		Warm: func(context.Context) error {
			if down == nil {
				name = issuer.Issuer
			}
			return down
		}}})
	f.API.DispatchGate = f.DispatchStore
	owner := certifyDispatchBoot(t, issuer, b, dm, cd, "owner", h.OpSeal, h.OpDecision)

	// A caller user-management certified nothing for is refused, and nothing is fetched for it.
	other, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	stranger := certifyDispatchBoot(t, identity.Certifier{Issuer: "um", Key: other, ClusterIssuer: "cluster",
		ClusterKey: &other.PublicKey}, b, dm, cd, "owner", h.OpSeal)
	raw, err := json.Marshal(signedRequest(t, stranger, h.OpSeal, f.seal.Body))
	require.NoError(t, err)
	_, err = f.API.AnswerSeal(f.ctx, raw)
	require.ErrorIs(t, err, controljournal.ErrOwnerProof)
	require.Empty(t, client.prepared)
	// Nor for a credential of another service, for another audience, or run out.
	strangerDM := certifyDispatchBoot(t, issuer, b, cd, cd, "owner", h.OpReserve)
	wrongWorkload := h.Envelope[h.Intent]{Certificate: strangerDM.certs[h.OpReserve], Body: f.seal.Body}
	good := signedRequest(t, owner, h.OpSeal, f.seal.Body)
	wrongAudience, expired, forged := good, good, good
	wrongAudience.Certificate.Audience = dm
	expired.ValidUntil = time.Now().Add(-time.Second)
	forged.Signature = own.certs[h.OpDrained].Signature
	for name, bad := range map[string]h.Envelope[h.Intent]{"another workload": wrongWorkload, "another audience": wrongAudience,
		"expired": expired, "forged": forged} {
		raw, err := json.Marshal(bad)
		require.NoError(t, err)
		_, err = f.API.AnswerSeal(f.ctx, raw)
		require.Error(t, err, name)
		require.Empty(t, client.prepared, name)
	}

	// The view answers the same coordinates in every state of the gate, until a decision moves them.
	view := func() (got h.Binding) {
		raw, err := f.API.AnswerView(context.Background(), b.Activation.Tenant)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, &got))
		return got
	}
	at := b
	at.RequestID = ""
	require.Equal(t, at, view())
	_, err = f.API.AnswerView(context.Background(), "another tenant")
	require.Error(t, err)

	seal := signedRequest(t, owner, h.OpSeal, f.seal.Body)
	raw, err = json.Marshal(seal)
	require.NoError(t, err)
	answer, err := f.API.AnswerSeal(f.ctx, raw)
	require.NoError(t, err)
	var drained h.Envelope[h.Drained]
	require.NoError(t, json.Unmarshal(answer, &drained))
	require.Equal(t, dm, drained.Certificate.Audience)
	require.Equal(t, cd, drained.Certificate.Producer.Workload)
	require.Equal(t, at, view(), "a drained gate")

	hash, err := identity.Digest(seal)
	require.NoError(t, err)
	drainedHash, err := identity.Digest(drained)
	require.NoError(t, err)
	decision := h.Decision{Intent: f.seal.Body, Kind: h.Committed, SealHash: hash, DrainedHash: drainedHash,
		Generation: 8, CoverageEpoch: 5, ClaimToken: "claim"}
	raw, err = json.Marshal(signedRequest(t, owner, h.OpDecision, decision))
	require.NoError(t, err)
	name, down = "", errors.New("user-management does not answer") // every replica restarted while the gate was drained
	_, err = f.API.AnswerReopen(f.ctx, raw)
	require.ErrorIs(t, err, controljournal.ErrStoreUnavailable)
	down = nil
	_, err = f.API.AnswerReopen(f.ctx, raw)
	require.NoError(t, err)
	var g dispatchGate
	require.NoError(t, f.db.Take(&g).Error)
	require.Equal(t, h.GateOpen, g.State)
	at.GateSequence++
	require.Equal(t, at, view(), "the gate moved on")
}
