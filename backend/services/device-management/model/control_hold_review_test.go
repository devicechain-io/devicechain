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
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/handoff"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func holdCaller(ctx context.Context, anchors ...string) context.Context {
	return auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "acme", Username: "tester", Authorities: []string{string(auth.ControlHold), string(auth.DeviceWrite), string(auth.DeviceRead)}, ScopeAnchors: anchors})
}

// Simulate a process exit at the first instruction of Reopen, before CD
// has received anything. The replacement pod has only the database.
type crashBeforeReopen struct{ *holdFake }

func (crashBeforeReopen) Reopen(context.Context, holdAnswer) error { panic("crash") }

func TestHoldDecisionCrashReplay(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		t.Run(map[bool]string{false: "commit", true: "cancel"}[cancel], func(t *testing.T) {
			e := claimsPost(t)
			advance := controlClock(t)
			f := installHoldFake(e.api)
			e.api.holds.gate = crashBeforeReopen{f}
			req := deviceHold(e.dev.Token)
			req.RequestID = uuid.NewString()
			ctx := holdCaller(e.ctx)
			if cancel {
				f.onSeal = blockSeal
				_, err := e.api.PlaceControlHold(ctx, req)
				require.Error(t, err)
				require.PanicsWithValue(t, "crash", func() { _ = e.api.CancelPendingControlHold(ctx, req.RequestID) })
			} else {
				rows := make([]ControlClaim, MaxLiveControlClaims-1)
				for i := range rows {
					rows[i] = ControlClaim{Token: uuid.NewString(), HolderKind: ControlHolderPrincipal, HolderRef: "principal:tester", Purpose: string(control.PurposeHold), Class: string(control.ClassManual), ScopeKind: string(ControlScopeDevice), ScopeRef: "999999", Points: []byte(`[{"kind":"ALL"}]`), Reason: "seed", AcquiredAt: controlNow(), LeaseUntil: controlNow().Add(time.Hour), MaxUntil: controlNow().Add(MaxControlHoldDuration), AcquiredGeneration: 1, CreatedBy: "tester"}
				}
				require.NoError(t, e.api.RDB.DB(ctx).CreateInBatches(rows, 100).Error)
				require.PanicsWithValue(t, "crash", func() { _, _ = e.api.PlaceControlHold(ctx, req) })
			}
			row, err := outstandingHold(e.api.RDB.DB(ctx))
			require.NoError(t, err)
			var stored holdAnswer
			require.NoError(t, json.Unmarshal(row.Decision, &stored))
			advance(2 * time.Minute)
			pod := NewApi(e.api.RDB)
			next := installHoldFake(pod)
			if cancel {
				require.NoError(t, pod.CancelPendingControlHold(ctx, req.RequestID))
				require.Equal(t, handoff.Cancelled, stored.Body.Kind)
			} else {
				claim, err := pod.PlaceControlHold(ctx, req)
				require.NoError(t, err)
				require.Equal(t, stored.Body.ClaimToken, claim.Token)
				require.EqualValues(t, 1, controlGeneration(t, pod, ctx))
			}
			require.Len(t, next.answers, 1)
			require.Equal(t, stored.Body, next.answers[0].Body)
			require.NotEqual(t, stored.Signature, next.answers[0].Signature)
			require.True(t, next.answers[0].ValidUntil.After(controlNow()))
			require.Empty(t, next.seals)
		})
	}
}

func TestHoldScopedJoin(t *testing.T) {
	api, ctx, _ := controlFixture(t)
	id, err := api.ResolveEntityToken(ctx, "device", "d-humid")
	require.NoError(t, err)
	rel := seedRelType(t, api, ctx, "acme", "assigned", true)
	seedEdge(t, api, ctx, "acme", "r1", id, rel, "customer", "acme")
	claimsWriter(t, &postEnv{api: api, ctx: ctx})
	f := installHoldFake(api)
	_, err = api.PlaceControlHold(ctx, groupHold("arid", 1))
	require.NoError(t, err)
	scoped := holdCaller(ctx, "customer:acme")
	f.onSeal = blockSeal
	climate := "arid"
	req := &EntityAttributeSetRequest{EntityType: "device", Entity: "d-humid", Scope: "SHARED", AttrKey: "climate", ValueType: "STRING", Value: &climate}
	_, err = api.SetEntityAttribute(scoped, req)
	require.ErrorContains(t, err, "pending")
	pending, err := api.PendingControlHold(scoped)
	require.NoError(t, err)
	require.NotNil(t, pending)
	require.NotNil(t, pending.Reference)
	f.onSeal = nil
	_, err = api.SetEntityAttribute(scoped, req)
	require.NoError(t, err)
	require.Equal(t, []string{"d-arid", "d-humid"}, heldMemberTokens(t, api, ctx, "arid", 1))
}

func TestHoldSystemPrivate(t *testing.T) {
	for _, op := range []string{holdLoss, holdPurge, "REPAIR"} {
		t.Run(op, func(t *testing.T) {
			e := claimsPost(t)
			f := installHoldFake(e.api)
			f.onSeal = blockSeal
			_, err := e.api.runHold(controlFactContext(e.ctx), false, "", func(tx *gorm.DB, now time.Time, r *holdRound) error {
				_, err := r.admit(tx, now, holdRequest{Operation: op, Actor: "owner"})
				return err
			})
			require.Error(t, err)
			row, err := outstandingHold(e.api.RDB.DB(e.ctx))
			require.NoError(t, err)
			require.NotEmpty(t, row.RequestID)
			ctx := holdCaller(e.ctx)
			visible, err := e.api.PendingControlHold(ctx)
			require.NoError(t, err)
			require.Nil(t, visible)
			require.ErrorIs(t, e.api.CancelPendingControlHold(ctx, row.RequestID), gorm.ErrRecordNotFound)
			require.Empty(t, f.answers)
		})
	}
}

func TestHoldChangeReplay(t *testing.T) {
	e := claimsPost(t)
	f := installHoldFake(e.api)
	req := deviceHold(e.dev.Token)
	claim, err := e.api.PlaceControlHold(e.ctx, req)
	require.NoError(t, err)
	for _, change := range []func() (*ControlClaim, error){
		func() (*ControlClaim, error) {
			return e.api.RenewControlHold(e.ctx, claim.Token, req.ExpiresAt.Add(time.Hour))
		},
		func() (*ControlClaim, error) {
			return e.api.convertControlHoldOnAccessLoss(e.ctx, claim.Token, "tester")
		},
	} {
		f.lost = true
		_, err = change()
		require.ErrorContains(t, err, "lost reopen")
		before := controlGeneration(t, e.api, e.ctx)
		answer := f.answers[len(f.answers)-1]
		count := len(f.answers)
		f.lost = false
		got, err := change()
		require.NoError(t, err)
		require.Equal(t, claim.Token, got.Token)
		require.Equal(t, before, controlGeneration(t, e.api, e.ctx))
		require.Len(t, f.answers, count+1)
		require.Equal(t, answer, f.answers[count])
	}
}

type holdEffects struct {
	CacheEvictor
	evictions, events, published, groups int
}

func (h *holdEffects) EvictMemberships(context.Context, string, []uint)              { h.evictions++ }
func (h *holdEffects) EvictScopedGroupsExist(context.Context)                        { h.groups++ }
func (h *holdEffects) PublishDeviceAttribute(context.Context, *DeviceAttributeEvent) { h.events++ }
func (h *holdEffects) PublishDesiredConfiguration(context.Context, string, *DeviceConfigurationRevision) DesiredPublishResult {
	h.published++
	return DesiredPublishResult{Outcome: DesiredSentAndFlushed}
}

func heldWriter(t *testing.T) (*postEnv, *holdFake, *EntityAttributeSetRequest) {
	t.Helper()
	e := claimsPost(t)
	db := e.api.RDB.DB(core.WithSystemContext(e.ctx))
	require.NoError(t, db.AutoMigrate(&EntityRelationshipType{}, &DetectionRule{}, &DetectionRuleScopeRef{}))
	createDynamicGroup(t, e.api, e.ctx, "joined", `attr["k"] == "new"`)
	_, err := e.api.PublishEntityGroup(e.ctx, "joined", nil, nil, "tester")
	require.NoError(t, err)
	_, err = e.api.PlaceControlHold(e.ctx, groupHold("joined", 1))
	require.NoError(t, err)
	f := installHoldFake(e.api)
	f.seq = 2
	value := "new"
	return e, f, &EntityAttributeSetRequest{EntityType: "device", Entity: e.dev.Token, Scope: "SHARED", AttrKey: "k", ValueType: "STRING", Value: &value}
}

func TestHoldCommittedWriterEffects(t *testing.T) {
	for _, bulk := range []bool{false, true} {
		t.Run(map[bool]string{true: "bulk", false: "single"}[bulk], func(t *testing.T) {
			e, f, req := heldWriter(t)
			effects := &holdEffects{}
			e.api.CacheEvictor, e.api.DeviceDesiredPublisher, e.api.DeviceAttributePublisher = effects, effects, effects
			queue := e.api.controlObserver().queue
			before := len(queue)
			f.lost = true
			for i := 0; i < 2; i++ {
				if bulk {
					require.Equal(t, []FleetPostOutcome{FleetPosted, FleetPostLostRace}[i], e.post(t).Outcome)
				} else {
					attr, err := e.api.SetEntityAttribute(e.ctx, req)
					require.NoError(t, err)
					require.Equal(t, "new", attr.Value.String)
				}
				require.Equal(t, 1, effects.evictions)
				require.Zero(t, effects.published, "committing the write cannot authorize desired delivery in enforcement")
				require.Equal(t, 1, effects.events)
				require.Len(t, queue, before+1)
				require.Len(t, f.answers, i+1)
				require.EqualValues(t, 2, controlGeneration(t, e.api, e.ctx))
				f.lost = false
			}
			require.Equal(t, f.answers[0], f.answers[1])
		})
	}
}

func TestHoldJoinRefusals(t *testing.T) {
	for _, refusal := range []error{&ConfigurationRefusal{Code: CodeConfigurationConflict}, errPostDecided, errPostAbandoned, errFleetClaimLost, errFleetLeaseExpired, errSnapshotInactive, errors.New("new terminal refusal")} {
		t.Run(refusal.Error(), func(t *testing.T) {
			e, f, req := heldWriter(t)
			f.onSeal = func(*holdProof) error {
				attributeAfterReadHook = func(*gorm.DB) error { return refusal }
				return nil
			}
			t.Cleanup(func() { attributeAfterReadHook = nil })
			_, err := e.api.SetEntityAttribute(e.ctx, req)
			require.ErrorIs(t, err, refusal)
			require.Len(t, f.answers, 1)
			require.Equal(t, handoff.Cancelled, f.answers[0].Body.Kind)
			_, found := attrOf(t, e)
			require.False(t, found)
		})
	}
}

func TestHoldJoinLapsedOnRetry(t *testing.T) {
	api, ctx, advance := controlFixture(t)
	claimsWriter(t, &postEnv{api: api, ctx: ctx})
	f := installHoldFake(api)
	hold := groupHold("arid", 1)
	hold.ExpiresAt = controlNow().Add(30 * time.Second)
	_, err := api.PlaceControlHold(ctx, hold)
	require.NoError(t, err)
	climate := "arid"
	req := &EntityAttributeSetRequest{EntityType: "device", Entity: "d-humid", Scope: "SHARED", AttrKey: "climate", ValueType: "STRING", Value: &climate}
	f.onSeal = blockSeal
	_, err = api.SetEntityAttribute(ctx, req)
	require.ErrorContains(t, err, "pending")
	advance(31 * time.Second)
	_, err = api.SetEntityAttribute(ctx, req)
	require.ErrorIs(t, err, errHoldChanged)
	require.Len(t, f.answers, 2)
	require.Equal(t, handoff.Cancelled, f.answers[1].Body.Kind)
}

func TestHoldProofBeforeWrite(t *testing.T) {
	e, f, req := heldWriter(t)
	calls := 0
	attributeAfterReadHook = func(*gorm.DB) error { calls++; return nil }
	t.Cleanup(func() { attributeAfterReadHook = nil })
	f.onSeal = func(p *holdProof) error { p.Certificate.Operation = handoff.OpSeal; return nil }
	_, err := e.api.SetEntityAttribute(e.ctx, req)
	require.Error(t, err)
	require.Equal(t, 1, calls, "only the discovery pass")
	require.Empty(t, f.answers)
}

func TestHoldFinalTransactionRetries(t *testing.T) {
	e, f, req := heldWriter(t)
	failures := []error{errAttributeRowBusy, &pgconn.PgError{Code: "40P01"}, errConfigurationDeclarationMoved}
	f.onSeal = func(*holdProof) error {
		attributeAfterReadHook = func(*gorm.DB) error {
			if len(failures) == 0 {
				return nil
			}
			err := failures[0]
			failures = failures[1:]
			return err
		}
		return nil
	}
	t.Cleanup(func() { attributeAfterReadHook = nil })
	_, err := e.api.SetEntityAttribute(e.ctx, req)
	require.NoError(t, err)
	require.Empty(t, failures)
	require.Len(t, f.seals, 1)
	require.Len(t, f.answers, 1)
	require.Equal(t, handoff.Committed, f.answers[0].Body.Kind)
}

func TestHoldPurgeReturnedShadow(t *testing.T) {
	e := claimsPost(t)
	activateFixture(t, e.api, e.ctx, 18, 4, control.ModeShadow)
	f := installHoldFake(e.api)
	ctx := controlFactContext(e.ctx)
	require.NoError(t, e.api.DrainControlHoldsForPurge(ctx))
	require.Len(t, f.seals, 1)
	var seal holdSeal
	require.NoError(t, json.Unmarshal(f.seals[0], &seal))
	require.EqualValues(t, 18, seal.Body.Binding.Activation.Epoch)
	require.Empty(t, f.answers)
}

func TestHoldExpiredPurge(t *testing.T) {
	for _, cert := range []bool{false, true} {
		t.Run(map[bool]string{false: "proof", true: "certificate"}[cert], func(t *testing.T) {
			e := claimsPost(t)
			f := installHoldFake(e.api)
			ctx := controlFactContext(e.ctx)
			f.onSeal = func(p *holdProof) error {
				if cert {
					p.Certificate.ValidUntil = p.IssuedAt
				} else {
					p.ValidUntil = p.IssuedAt
				}
				return nil
			}
			require.ErrorIs(t, e.api.DrainControlHoldsForPurge(ctx), errHoldCancelled)
			require.Len(t, f.answers, 1)
			require.Equal(t, handoff.Cancelled, f.answers[0].Body.Kind)
			f.onSeal = nil
			require.NoError(t, e.api.DrainControlHoldsForPurge(ctx))
			require.NotEqual(t, f.seals[0], f.seals[1])
		})
	}
}

func TestHoldPrune(t *testing.T) {
	e := claimsPost(t)
	advance := controlClock(t)
	f := installHoldFake(e.api)
	_, err := e.api.PlaceControlHold(e.ctx, deviceHold(e.dev.Token))
	require.NoError(t, err)
	f.lost = true
	_, err = e.api.PlaceControlHold(e.ctx, deviceHold(e.dev.Token))
	require.Error(t, err)
	advance(holdRetention + time.Second)
	require.NoError(t, e.api.pruneHolds(e.ctx))
	var rows []holdIntent
	require.NoError(t, e.api.RDB.DB(e.ctx).Find(&rows).Error)
	require.Len(t, rows, 1)
	require.False(t, rows[0].Reopened)
}

func TestHoldShadowQueriesAndID(t *testing.T) {
	e := claimsPost(t)
	req := deviceHold(e.dev.Token)
	req.RequestID = "not-a-uuid"
	_, err := e.api.PlaceControlHold(e.ctx, req)
	require.ErrorIs(t, err, ErrInvalidControlHold)
	activateFixture(t, e.api, e.ctx, 18, 4, control.ModeShadow)
	_, err = e.api.PlaceControlHold(e.ctx, req)
	require.ErrorIs(t, err, ErrInvalidControlHold)
	require.NoError(t, e.api.RDB.DB(core.WithSystemContext(e.ctx)).Migrator().DropTable(&holdIntent{}))
	_, _, err = e.api.commandControlCoverage(e.ctx, []string{e.dev.Token})
	require.NoError(t, err)
	_, err = e.api.PlaceControlHold(e.ctx, deviceHold(e.dev.Token))
	require.NoError(t, err)
}

type expiredVerifier struct{ *holdFake }

func (expiredVerifier) Verify(context.Context, holdProof, handoff.Intent, handoff.Digest, time.Time) error {
	return ErrHoldProofExpired
}

func TestHoldVerifierExpiry(t *testing.T) {
	e := claimsPost(t)
	f := installHoldFake(e.api)
	e.api.holds.authority = expiredVerifier{f}
	_, err := e.api.PlaceControlHold(e.ctx, deviceHold(e.dev.Token))
	require.ErrorIs(t, err, errHoldCancelled)
	require.ErrorIs(t, e.api.DrainControlHoldsForPurge(controlFactContext(e.ctx)), errHoldCancelled)
	require.Len(t, f.answers, 2)
	for _, a := range f.answers {
		require.Equal(t, handoff.Cancelled, a.Body.Kind)
	}
}

func TestHoldRepairEvictsOnLostReopen(t *testing.T) {
	api, ctx, _ := controlFixture(t)
	claimsWriter(t, &postEnv{api: api, ctx: ctx})
	f := installHoldFake(api)
	_, err := api.PlaceControlHold(ctx, groupHold("arid", 1))
	require.NoError(t, err)
	tearDownHeldVersion(t, api, ctx, "arid", false)
	effects := &holdEffects{}
	api.CacheEvictor = effects
	f.lost = true
	n, err := api.restoreHeldGroupVersions(ctx)
	require.ErrorContains(t, err, "lost reopen")
	require.Equal(t, 1, n)
	require.Equal(t, 1, effects.groups)
	f.lost = false
	_, err = api.restoreHeldGroupVersions(ctx)
	require.NoError(t, err)
	require.Len(t, f.answers, 3)
	require.Equal(t, 1, effects.groups)
}

func TestHoldChangedCoordinates(t *testing.T) {
	e := claimsPost(t)
	f := installHoldFake(e.api)
	f.onSeal = func(*holdProof) error {
		f.seq++
		return nil
	}
	_, err := e.api.PlaceControlHold(e.ctx, deviceHold(e.dev.Token))
	require.ErrorIs(t, err, errHoldCancelled)
	require.Zero(t, controlGeneration(t, e.api, e.ctx))
}

func TestHoldPreviewDefers(t *testing.T) {
	e := claimsPost(t)
	f := installHoldFake(e.api)
	f.onSeal = blockSeal
	_, err := e.api.PlaceControlHold(e.ctx, deviceHold(e.dev.Token))
	require.ErrorIs(t, err, errControlDeferred)
	_, err = e.api.ControlCoverageOf(e.ctx, []uint{e.dev.ID})
	require.ErrorIs(t, err, errControlDeferred)
	_, _, err = e.api.commandControlCoverage(e.ctx, []string{e.dev.Token})
	require.ErrorIs(t, err, errControlDeferred)
}

func TestHoldDecisionBeforeLineClaim(t *testing.T) {
	e, f, _ := heldWriter(t)
	claims := 0
	fleetPostHook = func(stage string, tx *gorm.DB) {
		if stage == "claim" {
			claims++
			row, err := outstandingHold(tx)
			require.NoError(t, err)
			require.Equal(t, string(handoff.Committed), row.Phase)
			require.NotEmpty(t, row.Decision)
			require.Empty(t, f.answers)
		}
	}
	t.Cleanup(func() { fleetPostHook = nil })
	require.Equal(t, FleetPosted, e.post(t).Outcome)
	require.Equal(t, 1, claims)
}

func TestHoldQueuedAttributeRepair(t *testing.T) {
	api, ctx, _ := controlFixture(t)
	id, err := api.ResolveEntityToken(ctx, "device", "d-humid")
	require.NoError(t, err)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.AutoMigrate(&PendingAttributeRepair{}))
	claimsWriter(t, &postEnv{api: api, ctx: ctx})
	f := installHoldFake(api)
	_, err = api.PlaceControlHold(ctx, groupHold("arid", 1))
	require.NoError(t, err)
	require.NoError(t, db.Model(&EntityAttribute{}).Where("entity_id = ?", id).Update("value", "arid").Error)
	row := PendingAttributeRepair{EntityType: "device", EntityId: id, Scope: "SHARED", AttrKey: "climate"}
	require.NoError(t, db.Create(&row).Error)
	f.onSeal = blockSeal
	require.ErrorIs(t, api.DrainAttributeRepairs(ctx), errControlDeferred)
	require.Len(t, f.seals, 2)
	status, err := api.PendingControlHold(ctx)
	require.NoError(t, err)
	require.Nil(t, status)
	f.onSeal = nil
	require.NoError(t, api.DrainAttributeRepairs(ctx))
	require.Equal(t, []string{"d-arid", "d-humid"}, heldMemberTokens(t, api, ctx, "arid", 1))
	require.Equal(t, f.seals[1], f.seals[2])
}

// Another hold moved the gate while this line's join was draining. The line is asked to
// try again: nothing about the device or the value was refused.
func TestHoldContentionRetriesTheLine(t *testing.T) {
	for _, cause := range []error{errHoldChanged, errHoldCancelled} {
		t.Run(cause.Error(), func(t *testing.T) {
			advance := controlClock(t)
			e, f, _ := heldWriter(t)
			f.onSeal = func(*holdProof) error {
				if cause == errHoldCancelled {
					advance(2 * time.Minute)
					return errors.New("lost reply")
				}
				f.seq++
				return nil
			}
			require.Equal(t, FleetPostResult{Outcome: FleetPostRetry, Code: fleetControlDeferred}, e.post(t))
			_, found := attrOf(t, e)
			require.False(t, found)
			require.Equal(t, handoff.Cancelled, f.answers[0].Body.Kind)
		})
	}
}
