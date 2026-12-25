// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"testing"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/stretchr/testify/require"
)

type drainAsk struct {
	s      *Server
	issuer ed25519.PrivateKey
	live   cj.KeyLookup
}

func newDrainAsk(t *testing.T, s *Server) drainAsk {
	t.Helper()
	pub, issuer, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	s.mu.Lock()
	s.member = "member-one"
	s.mu.Unlock()
	return drainAsk{s, issuer, func(string) (ed25519.PublicKey, error) { return pub, nil }}
}

// challenge signs a challenge for boot (this boot's by default) about the tenant.
func (a drainAsk) challenge(t *testing.T, instance, tenant string, boot cj.MQTT5Boot) []byte {
	t.Helper()
	now := time.Now()
	q, err := cj.NewMQTT5Challenge(cj.MQTT5Closure{Instance: instance, Tenant: tenant, Incarnation: 5, Generation: 2,
		Digest: sha256.Sum256([]byte("closed"))}, boot, now, now.Add(5*time.Second))
	require.NoError(t, err)
	payload, err := q.Encode()
	require.NoError(t, err)
	raw, err := cj.SignActivationEvidence(cj.PurposeMQTT5Challenge, a.issuer, payload)
	require.NoError(t, err)
	return raw
}

func (a drainAsk) report(t *testing.T, raw []byte) (cj.MQTT5Report, error) {
	t.Helper()
	q, err := cj.OpenMQTT5Challenge(raw, a.live, time.Now())
	require.NoError(t, err)
	reply, err := a.s.AnswerMQTT5Drain(t.Context(), raw, a.live)
	if err != nil {
		return cj.MQTT5Report{}, err
	}
	return q.Verify(raw, reply, a.live, time.Now())
}

func TestDrainReportNamesTheLeaseAndThePolicyDoor(t *testing.T) {
	auth := &fenceAuth{}
	s, _ := fenceListener(t, auth, true)
	a := newDrainAsk(t, s)
	raw := a.challenge(t, qos1Instance, qos1Tenant, s.DrainBoot())

	// The first answer seals the tenant, and the SHADOW lease it must outlast has not elapsed.
	r, err := a.report(t, raw)
	require.NoError(t, err)
	require.False(t, r.Drained, "a stale lease is not a drain")
	require.False(t, r.PolicyAnswered)
	require.Zero(t, auth.modes.Load(), "no policy question until the tenant has drained")

	expireDrainWait(s)
	r, err = a.report(t, raw)
	require.NoError(t, err)
	require.True(t, r.Drained && r.PolicyAnswered)

	// A policy door that does not answer leaves the drain unproven by this listener.
	closed := qos1Tenant
	auth.closed.Store(&closed)
	r, err = a.report(t, raw)
	require.NoError(t, err)
	require.True(t, r.Drained)
	require.False(t, r.PolicyAnswered, "a failed policy probe must show in the report")
}

func TestDrainReportRefusesWhatIsNotForThisBoot(t *testing.T) {
	s, _ := fenceListener(t, &fenceAuth{}, true)
	a := newDrainAsk(t, s)
	boot := s.DrainBoot()
	require.NotEqual(t, cj.MQTT5Boot{}, boot)
	other := boot
	other.Member = "member-two"
	otherKey := boot
	otherKey.PublicKey[0] ^= 1
	for name, raw := range map[string][]byte{
		"a restarted boot's member": a.challenge(t, qos1Instance, qos1Tenant, other),
		"another process key":       a.challenge(t, qos1Instance, qos1Tenant, otherKey),
		"another instance":          a.challenge(t, "elsewhere", qos1Tenant, boot),
		"garbage":                   []byte("not evidence"),
	} {
		_, err := a.s.AnswerMQTT5Drain(t.Context(), raw, a.live)
		require.Error(t, err, name)
	}
	require.Nil(t, s.downlinkModes.sealed, "a refused challenge must not seal the tenant")

	// An issuer the instance does not hold cannot make the listener seal a tenant.
	stranger, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	_, err = s.AnswerMQTT5Drain(t.Context(), a.challenge(t, qos1Instance, qos1Tenant, boot),
		func(string) (ed25519.PublicKey, error) { return stranger, nil })
	require.Error(t, err)
	require.Nil(t, s.downlinkModes.sealed)
}

// A listener from an older release, or one that cannot enforce, has nothing to drain with and
// gives no report: silence is the blocker.
func TestDrainReportIsSilentWhereTheListenerCannotDrain(t *testing.T) {
	s, _ := fenceListener(t, &fenceAuth{}, false)
	a := newDrainAsk(t, s)
	_, err := a.s.AnswerMQTT5Drain(t.Context(), a.challenge(t, qos1Instance, qos1Tenant, s.DrainBoot()), a.live)
	require.ErrorIs(t, err, errModeUnavailable)

	bare := &Server{cfg: Config{Instance: qos1Instance}}
	require.Equal(t, cj.MQTT5Boot{}, bare.DrainBoot(), "no member or key yet")
}
