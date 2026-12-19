// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/handoff"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Only tests can supply a gate or a signing/verification implementation.
type holdFake struct {
	seals   [][]byte
	answers []holdAnswer
	seq     int64
	deny    bool
	onSeal  func(*holdProof) error
	lost    bool
	signed  int
}

func installHoldFake(api *Api) *holdFake {
	f := &holdFake{seq: 1}
	api.holds = holdCoordinator{gate: f, authority: f}
	return f
}

func (f *holdFake) Coordinates(context.Context) (holdCoordinates, error) {
	return holdCoordinates{Sequence: f.seq, Erasure: 42}, nil
}

func (f *holdFake) Current(_ context.Context, _ holdRequest, c holdCoordinates, _ time.Time) (bool, error) {
	return !f.deny && c.Sequence == f.seq && c.Erasure == 42, nil
}

func holdCertificate(b handoff.Binding, op handoff.Operation, now time.Time) handoff.Certification {
	return handoff.Certification{Tenant: b.Activation.Tenant, Incarnation: b.Incarnation, Operation: op, IssuedAt: now, ValidUntil: now.Add(time.Minute)}
}

func (f *holdFake) SignSeal(i handoff.Intent, now time.Time) (holdSeal, error) {
	f.signed++
	return holdSeal{Certificate: holdCertificate(i.Binding, handoff.OpSeal, now), Body: i, IssuedAt: now, ValidUntil: now.Add(time.Minute), Signature: uuid.NewString()}, nil
}
func (f *holdFake) SignDecision(d handoff.Decision, now time.Time) (holdAnswer, error) {
	return holdAnswer{Certificate: holdCertificate(d.Intent.Binding, handoff.OpDecision, now), Body: d, IssuedAt: now, ValidUntil: now.Add(time.Minute), Signature: uuid.NewString()}, nil
}
func (f *holdFake) Verify(_ context.Context, p holdProof, _ handoff.Intent, _ handoff.Digest, _ time.Time) error {
	if !controlNow().Before(p.ValidUntil) {
		return errors.New("external verifier expired")
	}
	if p.Signature != "authenticated" {
		return errControlDeferred
	}
	return nil
}
func (f *holdFake) Seal(_ context.Context, s holdSeal) (holdProof, error) {
	raw, err := json.Marshal(s)
	if err != nil {
		return holdProof{}, err
	}
	f.seals = append(f.seals, raw)
	p := holdProof{Certificate: holdCertificate(s.Body.Binding, handoff.OpDrained, s.IssuedAt), Body: handoff.Drained{Intent: s.Body, SealHash: sha256.Sum256(raw), State: handoff.GateDrained}, Signature: "authenticated", IssuedAt: s.IssuedAt, ValidUntil: s.ValidUntil}
	if f.onSeal != nil {
		err = f.onSeal(&p)
	}
	return p, err
}
func (f *holdFake) Reopen(_ context.Context, d holdAnswer) error {
	f.answers = append(f.answers, d)
	if f.lost {
		return errors.New("lost reopen")
	}
	f.seq = d.Body.Intent.Binding.GateSequence + 1
	return nil
}

type blockedDispatch struct{}

func (blockedDispatch) Error() string       { return "attempt 19" }
func (blockedDispatch) BlockerCount() int64 { return 2 }
func blockSeal(*holdProof) error            { return blockedDispatch{} }

func TestHoldRefusesInvalidDrain(t *testing.T) {
	for name, plant := range map[string]func(*holdProof){
		"absent":           func(p *holdProof) { *p = holdProof{} },
		"unauthenticated":  func(p *holdProof) { p.Signature = "forged" },
		"other intent":     func(p *holdProof) { p.Body.Intent.Binding.RequestID = uuid.NewString() },
		"other tenant":     func(p *holdProof) { p.Body.Intent.Binding.Activation.Tenant = "elsewhere" },
		"cert tenant":      func(p *holdProof) { p.Certificate.Tenant = "other" },
		"cert incarnation": func(p *holdProof) { p.Certificate.Incarnation++ },
		"cert operation":   func(p *holdProof) { p.Certificate.Operation = handoff.OpDecision },
		"cert truncated":   func(p *holdProof) { p.Certificate.ValidUntil = p.ValidUntil.Add(-time.Second) },
		"cert future":      func(p *holdProof) { p.Certificate.IssuedAt = p.ValidUntil },
		"other seal":       func(p *holdProof) { p.Body.SealHash[0]++ },
		"outstanding":      func(p *holdProof) { p.Body.Outstanding = 1 },
		"sealed":           func(p *holdProof) { p.Body.State = handoff.GateSealed },
		"expired":          func(p *holdProof) { p.ValidUntil = p.IssuedAt },
	} {
		t.Run(name, func(t *testing.T) {
			e := claimsPost(t)
			f := installHoldFake(e.api)
			f.onSeal = func(p *holdProof) error { plant(p); return nil }
			got, err := e.api.PlaceControlHold(e.ctx, deviceHold(e.dev.Token))
			require.Error(t, err)
			require.Nil(t, got)
			require.Zero(t, controlGeneration(t, e.api, e.ctx))
			if name == "expired" {
				require.Equal(t, handoff.Cancelled, f.answers[0].Body.Kind)
			} else {
				require.Empty(t, f.answers)
			}
		})
	}
}

func TestPendingHoldResumesExactSealAndFencesBulk(t *testing.T) {
	e := claimsPost(t)
	req := deviceHold(e.dev.Token)
	req.RequestID = uuid.NewString()
	f := installHoldFake(e.api)
	f.onSeal = blockSeal
	_, err := e.api.PlaceControlHold(e.ctx, req)
	require.ErrorContains(t, err, req.RequestID)
	require.Zero(t, controlGeneration(t, e.api, e.ctx))
	pending, err := e.api.PendingControlHold(e.ctx)
	require.NoError(t, err)
	require.Equal(t, req.RequestID, *pending.Reference)
	require.NotNil(t, pending.AgeSeconds)
	require.EqualValues(t, 2, *pending.BlockerCount)
	require.NotNil(t, pending.NextAction)
	limited := auth.WithClaims(e.ctx, &auth.Claims{Username: "tester", Tenant: "acme", TokenType: auth.TokenTypeAccess, ScopeAnchors: []string{"customer:other"}})
	hidden, err := e.api.PendingControlHold(limited)
	require.NoError(t, err)
	require.Equal(t, &PendingControlHold{BlockerCount: pending.BlockerCount}, hidden)
	other, err := e.api.PendingControlHold(core.WithTenant(e.ctx, "elsewhere"))
	require.NoError(t, err)
	require.Nil(t, other)
	changed := *req
	changed.Reason = "another request"
	_, err = e.api.PlaceControlHold(e.ctx, &changed)
	require.ErrorIs(t, err, ErrControlClaimsBusy)
	require.Equal(t, FleetPostResult{Outcome: FleetPostRetry, Code: "CONTROL_DEFERRED"}, e.post(t))
	_, found := attrOf(t, e)
	require.False(t, found)
	pod := NewApi(e.api.RDB)
	next := installHoldFake(pod)
	next.lost = true
	_, err = pod.PlaceControlHold(e.ctx, req)
	require.ErrorContains(t, err, "lost reopen")
	require.Equal(t, 0, next.signed)
	require.Equal(t, f.seals, next.seals)
	require.EqualValues(t, 1, controlGeneration(t, pod, e.ctx))
	next.lost = false
	claim, err := pod.PlaceControlHold(e.ctx, req)
	require.NoError(t, err)
	require.NotEmpty(t, claim.Token)
	require.Len(t, next.answers, 2)
	require.Equal(t, next.answers[0], next.answers[1])
	require.Equal(t, claim.Token, next.answers[0].Body.ClaimToken)
	require.EqualValues(t, 1, controlGeneration(t, pod, e.ctx))
	require.Equal(t, FleetPostRefused, e.post(t).Outcome)
}

func TestHoldCancellationWinsLateProof(t *testing.T) {
	e := claimsPost(t)
	f := installHoldFake(e.api)
	f.onSeal = func(p *holdProof) error {
		row, err := outstandingHold(e.api.RDB.DB(e.ctx))
		require.NoError(t, err)
		seal, err := row.decode()
		require.NoError(t, err)
		r := holdRound{api: e.api, row: row, seal: seal}
		_, err = r.cancel(e.ctx)
		require.NoError(t, err)
		return nil
	}
	_, err := e.api.PlaceControlHold(e.ctx, deviceHold(e.dev.Token))
	require.Error(t, err)
	require.Zero(t, controlGeneration(t, e.api, e.ctx))
	row, err := outstandingHold(e.api.RDB.DB(e.ctx))
	require.NoError(t, err)
	require.Equal(t, string(handoff.Cancelled), row.Phase)
	// The SQL transition also refuses a stale committer independently of
	// the locked read above. It may never overwrite the durable answer.
	seal, err := row.decode()
	require.NoError(t, err)
	r := holdRound{api: e.api, row: row}
	err = e.api.runControlClaimTx(e.ctx, false, func(tx *gorm.DB, now time.Time) error {
		_, err := r.decide(tx, now, handoff.Decision{Kind: handoff.Committed, Intent: seal.Body}, []byte("late"))
		return err
	})
	require.ErrorIs(t, err, errControlDeferred)
}

func TestHoldWindowLossAndStanding(t *testing.T) {
	e := claimsPost(t)
	advance := controlClock(t)
	f := installHoldFake(e.api)
	req := deviceHold(e.dev.Token)
	f.onSeal = func(*holdProof) error { advance(time.Minute); return errors.New("lost reply") }
	_, err := e.api.PlaceControlHold(e.ctx, req)
	require.ErrorIs(t, err, errHoldCancelled)
	require.Equal(t, handoff.Cancelled, f.answers[0].Body.Kind)
	f.onSeal = func(*holdProof) error { f.deny = true; return nil }
	_, err = e.api.PlaceControlHold(e.ctx, req)
	require.ErrorIs(t, err, errHoldCancelled)
	require.Zero(t, controlGeneration(t, e.api, e.ctx))
	f.deny = false
	f.onSeal = nil
	claim, err := e.api.PlaceControlHold(e.ctx, req)
	require.NoError(t, err)
	require.NotEmpty(t, claim.Token)
	require.NotEqual(t, f.answers[0].Body.Intent.Binding.RequestID, f.answers[2].Body.Intent.Binding.RequestID)
	_, err = e.api.RenewControlHold(e.ctx, claim.Token, req.ExpiresAt.Add(-time.Minute))
	require.NoError(t, err)
	require.Len(t, f.seals, 3)
	_, err = e.api.RenewControlHold(e.ctx, claim.Token, req.ExpiresAt)
	require.NoError(t, err)
	require.Len(t, f.seals, 4)
	require.Empty(t, f.answers[3].Body.ClaimToken)
	_, err = e.api.ReleaseControlHold(e.ctx, claim.Token)
	require.NoError(t, err)
	require.Len(t, f.seals, 4)
}

func TestHoldShadowNeverWaits(t *testing.T) {
	e := claimsPost(t)
	activateFixture(t, e.api, e.ctx, 18, 4, control.ModeShadow)
	f := installHoldFake(e.api)
	f.onSeal = blockSeal
	claim, err := e.api.PlaceControlHold(e.ctx, deviceHold(e.dev.Token))
	require.NoError(t, err)
	require.NotEmpty(t, claim.Token)
	require.Empty(t, f.seals)
	enforced, err := e.api.ControlEnforced(e.ctx)
	require.NoError(t, err)
	require.False(t, enforced)
}

func TestHoldPurgeNeedsOnlyCDDrain(t *testing.T) {
	e := claimsPost(t)
	f := installHoldFake(e.api)
	f.onSeal = blockSeal
	_, err := e.api.PlaceControlHold(e.ctx, deviceHold(e.dev.Token))
	require.Error(t, err)
	ctx := controlFactContext(e.ctx)
	require.ErrorContains(t, e.api.DrainControlHoldsForPurge(ctx), handoff.PurgeHeldReason)
	require.Len(t, f.answers, 1)
	require.Equal(t, handoff.Cancelled, f.answers[0].Body.Kind)
	f.onSeal = nil
	require.NoError(t, e.api.DrainControlHoldsForPurge(ctx))
	require.NoError(t, e.api.DrainControlHoldsForPurge(ctx))
	require.Len(t, f.answers, 1)
	require.Len(t, f.seals, 3)
	require.Equal(t, f.seals[1], f.seals[2])
	row, err := outstandingHold(e.api.RDB.DB(ctx))
	require.NoError(t, err)
	require.NotEmpty(t, row.Drain)
	require.Empty(t, row.Decision)
}

func TestHoldMembershipJoinNeedsDrain(t *testing.T) {
	api, ctx, _ := controlFixture(t)
	claimsWriter(t, &postEnv{api: api, ctx: ctx})
	f := installHoldFake(api)
	_, err := api.PlaceControlHold(ctx, groupHold("arid", 1))
	require.NoError(t, err)
	f.onSeal = blockSeal
	climate := "arid"
	_, err = api.SetEntityAttribute(ctx, &EntityAttributeSetRequest{EntityType: "device", Entity: "d-humid", Scope: "SHARED", AttrKey: "climate", ValueType: "STRING", Value: &climate})
	require.ErrorContains(t, err, "pending")
	require.Equal(t, []string{"d-arid"}, heldMemberTokens(t, api, ctx, "arid", 1))
	f.onSeal = nil
	setSharedClimate(t, api, ctx, "d-humid", "arid")
	require.Equal(t, []string{"d-arid", "d-humid"}, heldMemberTokens(t, api, ctx, "arid", 1))
	require.Len(t, f.seals, 3)
	require.Equal(t, f.seals[1], f.seals[2])
	require.EqualValues(t, 2, controlGeneration(t, api, ctx))
	tearDownHeldVersion(t, api, ctx, "arid", false)
	f.onSeal = blockSeal
	_, err = api.restoreHeldGroupVersions(ctx)
	require.ErrorContains(t, err, "pending")
	require.Empty(t, heldMemberTokens(t, api, ctx, "arid", 1))
	f.onSeal = nil
	_, err = api.restoreHeldGroupVersions(ctx)
	require.NoError(t, err)
	require.Equal(t, []string{"d-arid", "d-humid"}, heldMemberTokens(t, api, ctx, "arid", 1))
}

func TestPlacementMustReturnToken(t *testing.T) {
	e := claimsPost(t)
	f := installHoldFake(e.api)
	lease := controlNow().Add(time.Hour)
	_, err := e.api.runHold(e.ctx, false, "", func(tx *gorm.DB, now time.Time, r *holdRound) error {
		ok, err := r.admit(tx, now, holdRequest{Operation: holdPlace, ScopeKind: "DEVICE", ScopeRef: controlDeviceScopeRef(e.dev.ID), Lease: lease})
		if !ok || err != nil {
			return err
		}
		_, err = bumpControlClaimHeadTx(tx, now)
		return err // a broken placement didn't supply the claim token
	})
	require.ErrorIs(t, err, errControlDeferred)
	require.Empty(t, f.answers)
	require.Zero(t, controlGeneration(t, e.api, e.ctx))
}

func TestHoldScopedCancel(t *testing.T) {
	e := claimsPost(t)
	f := installHoldFake(e.api)
	f.onSeal = blockSeal
	req := deviceHold(e.dev.Token)
	req.RequestID = uuid.NewString()
	_, err := e.api.PlaceControlHold(e.ctx, req)
	require.Error(t, err)
	caller := &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "acme", Username: "tester", Authorities: []string{string(auth.ControlHold)}, ScopeAnchors: []string{"customer:other"}}
	require.ErrorIs(t, e.api.CancelPendingControlHold(auth.WithClaims(e.ctx, caller), req.RequestID), gorm.ErrRecordNotFound)
	caller.ScopeAnchors = nil
	require.NoError(t, e.api.CancelPendingControlHold(auth.WithClaims(e.ctx, caller), req.RequestID))
	require.Equal(t, handoff.Cancelled, f.answers[0].Body.Kind)
	require.Zero(t, controlGeneration(t, e.api, e.ctx))
	f.onSeal = nil
	_, err = e.api.PlaceControlHold(e.ctx, req)
	require.ErrorIs(t, err, errHoldCancelled)
	require.Len(t, f.seals, 1)
}
