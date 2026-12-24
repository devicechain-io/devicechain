// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type mqtt5DrainFixture struct {
	issuer, boot ed25519.PrivateKey
	live         KeyLookup
	q            MQTT5Challenge
	raw          []byte
	now          time.Time
}

func newMQTT5DrainFixture(t *testing.T) mqtt5DrainFixture {
	t.Helper()
	issuerPub, issuer, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	bootPub, boot, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	now := time.Now()
	closure := MQTT5Closure{Instance: "i", Tenant: "acme", Incarnation: 7, Generation: 3, PlacementGroup: 1,
		PlacementEpoch: 2, ErasureEpoch: 4, Digest: sha256.Sum256([]byte("closed"))}
	q, err := NewMQTT5Challenge(closure, MQTT5Boot{Member: "m1", PublicKey: [32]byte(bootPub)}, now, now.Add(5*time.Second))
	require.NoError(t, err)
	payload, err := q.Encode()
	require.NoError(t, err)
	raw, err := SignActivationEvidence(PurposeMQTT5Challenge, issuer, payload)
	require.NoError(t, err)
	live := func(id string) (ed25519.PublicKey, error) {
		require.Equal(t, ActivationKeyID(issuerPub), id)
		return issuerPub, nil
	}
	return mqtt5DrainFixture{issuer, boot, live, q, raw, now}
}

func TestMQTT5ReportAnswersOnlyItsExactChallenge(t *testing.T) {
	f := newMQTT5DrainFixture(t)
	want := MQTT5Report{ObservedAt: f.now, Drained: true, PolicyAnswered: true}
	reply, err := SignMQTT5Report(f.raw, f.boot, want)
	require.NoError(t, err)
	got, err := f.q.Verify(f.raw, reply, f.live, f.now)
	require.NoError(t, err)
	require.True(t, got.Drained && got.PolicyAnswered)

	// A report that is not the one for this challenge, boot, key or time proves nothing.
	other := newMQTT5DrainFixture(t)
	otherReply, err := SignMQTT5Report(other.raw, other.boot, want)
	require.NoError(t, err)
	// The same boot's own answer to an earlier challenge cannot answer this one.
	again, err := NewMQTT5Challenge(f.q.Closure, f.q.Boot, f.now, f.now.Add(5*time.Second))
	require.NoError(t, err)
	againPayload, err := again.Encode()
	require.NoError(t, err)
	againRaw, err := SignActivationEvidence(PurposeMQTT5Challenge, f.issuer, againPayload)
	require.NoError(t, err)
	earlier, err := SignMQTT5Report(againRaw, f.boot, want)
	require.NoError(t, err)
	_, strangerKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	stranger, err := SignMQTT5Report(f.raw, strangerKey, want)
	require.NoError(t, err)
	stale, err := SignMQTT5Report(f.raw, f.boot, MQTT5Report{ObservedAt: f.now.Add(-time.Minute), Drained: true})
	require.NoError(t, err)
	late, err := SignMQTT5Report(f.raw, f.boot, MQTT5Report{ObservedAt: f.q.Deadline, Drained: true})
	require.NoError(t, err)
	for name, bad := range map[string][]byte{"another fixture": otherReply, "another nonce, same boot": earlier, "another key": stranger, "before the challenge": stale, "after its deadline": late} {
		_, err := f.q.Verify(f.raw, bad, f.live, f.now)
		require.ErrorIs(t, err, ErrOwnerProof, name)
	}
	// The same reply does not verify against a challenge from an issuer the registry does not hold,
	// or once the challenge has expired.
	_, err = f.q.Verify(f.raw, reply, f.live, f.q.Deadline.Add(time.Second))
	require.ErrorIs(t, err, ErrOwnerProof)
	_, err = f.q.Verify(f.raw, reply, func(string) (ed25519.PublicKey, error) { return other.boot.Public().(ed25519.PublicKey), nil }, f.now)
	require.ErrorIs(t, err, ErrOwnerProof)
}

func TestMQTT5ChallengeNeedsACompleteBinding(t *testing.T) {
	f := newMQTT5DrainFixture(t)
	for name, edit := range map[string]func(*MQTT5Challenge){
		"no incarnation": func(q *MQTT5Challenge) { q.Closure.Incarnation = 0 },
		"no generation":  func(q *MQTT5Challenge) { q.Closure.Generation = 0 },
		"no digest":      func(q *MQTT5Challenge) { q.Closure.Digest = [32]byte{} },
		"no member":      func(q *MQTT5Challenge) { q.Boot.Member = "" },
		"no boot key":    func(q *MQTT5Challenge) { q.Boot.PublicKey = [32]byte{} },
		"too long":       func(q *MQTT5Challenge) { q.Deadline = q.IssuedAt.Add(MQTT5DrainLifetime + time.Second) },
	} {
		q := f.q
		edit(&q)
		_, err := NewMQTT5Challenge(q.Closure, q.Boot, f.now, q.Deadline)
		require.ErrorIs(t, err, ErrOwnerProof, name)
	}
	// A challenge signed for another purpose does not open as one.
	payload, err := f.q.Encode()
	require.NoError(t, err)
	wrong, err := SignActivationEvidence(PurposeMQTT5Report, f.issuer, payload)
	require.NoError(t, err)
	_, err = OpenMQTT5Challenge(wrong, f.live, f.now)
	require.ErrorIs(t, err, ErrOwnerProof)
}
