// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type unitWire struct {
	wireAPI
	steps []string
	self  string
}

func (u *unitWire) AnswerUnit(_ context.Context, step, self string, payload []byte) ([]byte, error) {
	u.steps, u.self = append(u.steps, step+":"+string(payload)), self
	return []byte(`{}`), nil
}

// unitPair is a device-management caller and a command-delivery listener of one instance.
func unitPair(t *testing.T) (caller, owner *operationFixture, api *unitWire, addr string) {
	caller, owner = newOperationFixture(t), newOperationFixture(t)
	boot := caller.op.Boot
	boot.Area, boot.PodUID, boot.KeyID = CommandDelivery, "cd-pod", ActivationKeyID(owner.p.hello.PublicKey)
	owner.enrol(t, boot, caller.issuer)
	api = &unitWire{}
	return caller, owner, api, serveWire(t, NewOwnerTransport(owner.p, api), nil)
}

func TestUnitExchangeAcceptsOnlyALiveDeviceManagementBoot(t *testing.T) {
	caller, _, api, addr := unitPair(t)
	var target string
	payload := func(pod string) ([]byte, error) { target = pod; return []byte("close-it"), nil }
	_, status, err := caller.p.callUnit(t.Context(), addr, "close", payload)
	require.NoError(t, err)
	require.Equal(t, 200, status)
	require.Equal(t, "cd-pod", target)
	require.Equal(t, []string{"close:close-it"}, api.steps)
	require.Equal(t, "cd-pod", api.self)

	_, _, err = caller.p.CallUnit(t.Context(), "127.0.0.1", "close", payload)
	require.Error(t, err, "compiled off")

	// Another area, another instance: the registry signed both, and neither is served.
	for _, change := range []func(*OwnerBoot){
		func(b *OwnerBoot) { b.Area = CommandDelivery },
		func(b *OwnerBoot) { b.Instance = "elsewhere" },
	} {
		other := newOperationFixture(t)
		boot := other.op.Boot
		change(&boot)
		other.enrol(t, boot, caller.issuer)
		_, status, err = other.p.callUnit(t.Context(), addr, "close", payload)
		require.True(t, err != nil || status == 403)
	}
	require.Len(t, api.steps, 1, "a refused caller reached the owner's API")
}

func TestUnitSignatureServesOneStepWhileItsBootLives(t *testing.T) {
	caller, owner, _, _ := unitPair(t)
	self, issuer, _, err := owner.p.endorsed(time.Now())
	require.NoError(t, err)
	_, _, evidence, err := caller.p.endorsed(time.Now())
	require.NoError(t, err)
	wrap := func(purpose ActivationPurpose) []byte {
		sig, err := SignActivationEvidence(purpose, caller.p.key, []byte("body"))
		require.NoError(t, err)
		raw, err := ownerBytes(unitEnvelope{Endorsement: evidence, Signed: sig})
		require.NoError(t, err)
		return raw
	}
	now := time.Now()
	got, err := openUnit(self, issuer, "close", wrap(PurposeUnitClose), now)
	require.NoError(t, err)
	require.Equal(t, "body", string(got))
	for _, c := range []struct {
		step    string
		purpose ActivationPurpose
	}{{"release", PurposeUnitClose}, {"close", PurposeUnitRelease}, {"settle", PurposeUnitClose}, {"close", PurposeUnitSettle}, {"close", PurposeOwnerOperation}, {"release", PurposeActivationBinding}} {
		_, err = openUnit(self, issuer, c.step, wrap(c.purpose), now)
		require.Error(t, err, "%s signed for %s", c.step, c.purpose)
	}
	elsewhere := self
	elsewhere.Instance = "elsewhere"
	_, err = openUnit(elsewhere, issuer, "close", wrap(PurposeUnitClose), now)
	require.Error(t, err, "a caller of another instance")
	_, err = openUnit(self, issuer, "close", []byte(`{"Certificate":{},"Body":{}}`), now)
	require.Error(t, err, "a hold envelope")
	_, err = openUnit(self, issuer, "close", wrap(PurposeUnitClose), now.Add(OwnerLifetime+time.Second))
	require.Error(t, err, "a boot whose endorsement ran out")
}
