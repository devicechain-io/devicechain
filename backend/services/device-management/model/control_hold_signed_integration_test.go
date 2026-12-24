// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/handoff"
	handoffidentity "github.com/devicechain-io/dc-microservice/handoff/identity"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// Certificates use the production issuer and the same boot key across
// operations. The test supplies the Kubernetes projection and registration.
func certifyHoldFixture(t *testing.T, issuer handoffidentity.Certifier, b handoff.Binding, from, to string, ops ...handoff.Operation) (map[handoff.Operation]handoff.Certification, ed25519.PrivateKey) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	now := time.Now().UTC().Add(-time.Second)
	until := now.Add(3 * time.Minute)
	account, pod := "dc-"+from, from+"-pod"
	projection, err := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss": issuer.ClusterIssuer, "aud": handoffidentity.WorkloadAudience,
		"sub": "system:serviceaccount:instance:" + account, "iat": now.Unix(), "exp": until.Unix(),
		"kubernetes.io": map[string]any{"namespace": "instance",
			"serviceaccount": map[string]string{"name": account, "uid": account},
			"pod":            map[string]string{"name": pod, "uid": pod}},
	}).SignedString(issuer.Key)
	require.NoError(t, err)
	certs := make(map[handoff.Operation]handoff.Certification, len(ops))
	for _, op := range ops {
		certs[op], err = issuer.Certify(projection, handoffidentity.Grant{
			Namespace: "instance", ServiceAccount: account, AccountUID: account, PodName: pod,
			Producer:  handoff.Producer{Workload: from, Release: "v2", PodUID: pod, BootID: pod, KeyID: handoffidentity.BootKeyID(pub)},
			PublicKey: pub, Tenant: b.Activation.Tenant, Incarnation: b.Incarnation,
			Lifecycle: handoffidentity.TenantActive, Operation: op, Audience: to, ValidUntil: until,
		}, now)
		require.NoError(t, err)
	}
	return certs, key
}

type signedHoldFixture struct {
	t              *testing.T
	binding        handoff.Binding
	issuer         handoffidentity.Certifier
	dm             map[handoff.Operation]handoff.Certification
	dmKey, cdKey   ed25519.PrivateKey
	cd             handoff.Certification
	running, forge bool
	seals          []holdSeal
	proof          holdProof
	answers        []holdAnswer
	decisions      int
}

func (f *signedHoldFixture) ReadGate(context.Context) (handoff.Binding, error) { return f.binding, nil }
func (f *signedHoldFixture) Authorize(context.Context, ControlHoldRequest, handoff.Binding, time.Time) (bool, error) {
	return true, nil
}
func (f *signedHoldFixture) SigningKey(_ handoff.Binding, op handoff.Operation, _ time.Time) (handoff.Certification, ed25519.PrivateKey, error) {
	if op == handoff.OpDecision {
		f.decisions++
	}
	return f.dm[op], f.dmKey, nil
}
func (f *signedHoldFixture) DrainIssuer(context.Context, handoff.Binding, time.Time) (string, *rsa.PublicKey, handoff.Producer, error) {
	return f.issuer.Issuer, &f.issuer.Key.PublicKey, f.cd.Producer, nil
}

func (f *signedHoldFixture) Seal(ctx context.Context, seal holdSeal) (holdProof, error) {
	f.seals = append(f.seals, seal)
	expected := f.binding
	expected.RequestID = seal.Body.Binding.RequestID
	hash, err := handoffidentity.Verify(ctx, seal, handoffidentity.Expected{
		Issuer: f.issuer.Issuer, Key: &f.issuer.Key.PublicKey, Producer: f.dm[handoff.OpSeal].Producer,
		Audience: "command-delivery", Binding: expected,
	}, time.Now().UTC(), nil)
	require.NoError(f.t, err)
	if f.running {
		return holdProof{}, blockedDispatch{}
	}
	if f.proof.Signature == "" {
		body := handoff.Drained{Intent: seal.Body, SealHash: hash, State: handoff.GateDrained}
		f.proof, err = handoffidentity.Sign(f.cdKey, f.cd, body, time.Now().UTC(), f.cd.ValidUntil)
		require.NoError(f.t, err)
	}
	reply := f.proof
	if f.forge {
		reply.Signature = "forged"
	}
	return reply, nil
}

var errLostReopenReply = errors.New("lost decision reply after reopen")

func (f *signedHoldFixture) Reopen(ctx context.Context, answer holdAnswer) error {
	sealHash, err := handoffidentity.Digest(f.seals[0])
	require.NoError(f.t, err)
	drainHash, err := handoffidentity.Digest(f.proof)
	require.NoError(f.t, err)
	intent := f.seals[0].Body
	_, err = handoffidentity.Verify(ctx, answer, handoffidentity.Expected{
		Issuer: f.issuer.Issuer, Key: &f.issuer.Key.PublicKey, Producer: f.dm[handoff.OpDecision].Producer,
		Audience: "command-delivery", Binding: intent.Binding, Intent: intent, SealHash: sealHash, DrainedHash: drainHash,
	}, time.Now().UTC(), nil)
	if err != nil {
		return err
	}
	f.answers = append(f.answers, answer)
	if len(f.answers) == 1 {
		f.binding.GateSequence++
		return errLostReopenReply
	}
	require.Equal(f.t, f.answers[0], answer)
	return nil
}

func TestClaimsV20DMSignedHoldDrainAndReplayPostgres(t *testing.T) {
	one, two, _, ctx, tenant := holdPods(t)
	owner, _, err := readControlOwner(one.RDB.DB(ctx), tenant)
	require.NoError(t, err)
	issuerKey, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	f := &signedHoldFixture{t: t, running: true,
		issuer: handoffidentity.Certifier{Issuer: "um", Key: issuerKey, ClusterIssuer: "cluster", ClusterKey: &issuerKey.PublicKey},
		binding: handoff.Binding{Activation: control.PolicyStamp{Tenant: tenant, Epoch: owner.Epoch, Revision: owner.Revision}, Incarnation: owner.Incarnation,
			PlacementGroup: owner.PlacementGroup, PlacementEpoch: owner.PlacementEpoch,
			DMErasureEpoch: owner.ErasureEpoch, CDErasureEpoch: 42, GateSequence: 1}}
	f.dm, f.dmKey = certifyHoldFixture(t, f.issuer, f.binding, "device-management", "command-delivery", handoff.OpSeal, handoff.OpDecision)
	cd, cdKey := certifyHoldFixture(t, f.issuer, f.binding, "command-delivery", "device-management", handoff.OpDrained)
	f.cd, f.cdKey = cd[handoff.OpDrained], cdKey
	one.ConfigureControlHoldCoordination(f, f)
	two.ConfigureControlHoldCoordination(f, f)
	req := pgDeviceHold("d-arid")
	req.RequestID = uuid.NewString()

	claim, err := one.PlaceControlHold(ctx, req)
	require.ErrorContains(t, err, req.RequestID)
	require.Nil(t, claim)
	require.Zero(t, controlGeneration(t, one, ctx), "a running send must precede the hold")
	require.Empty(t, f.answers)

	f.running, f.forge = false, true
	claim, err = two.PlaceControlHold(ctx, req)
	require.ErrorIs(t, err, handoffidentity.ErrEnvelope, "a forged drain must be refused")
	require.Nil(t, claim)
	require.Zero(t, controlGeneration(t, two, ctx))
	require.Empty(t, f.answers)

	f.forge = false
	_, err = two.PlaceControlHold(ctx, req)
	require.ErrorIs(t, err, errLostReopenReply)
	require.EqualValues(t, 1, controlGeneration(t, two, ctx))
	row, err := outstandingHold(two.RDB.DB(ctx))
	require.NoError(t, err)
	require.Equal(t, string(handoff.Committed), row.Phase)
	var stored holdAnswer
	require.NoError(t, json.Unmarshal(row.Decision, &stored))
	restarted := NewApi(one.RDB)
	restarted.ConfigureControlHoldCoordination(f, f)
	claim, err = restarted.PlaceControlHold(ctx, req)
	require.NoError(t, err)
	require.Equal(t, stored.Body.ClaimToken, claim.Token)
	require.EqualValues(t, 1, controlGeneration(t, one, ctx), "a lost reopen response must not apply the hold twice")
	require.Equal(t, []holdAnswer{stored, stored}, f.answers)
	require.Equal(t, 1, f.decisions)
	require.Equal(t, []holdSeal{f.seals[0], f.seals[0], f.seals[0]}, f.seals)
	row, err = outstandingHold(one.RDB.DB(ctx))
	require.NoError(t, err)
	require.Empty(t, row.RequestID)
}
