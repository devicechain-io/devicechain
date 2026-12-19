// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// sharedGate is one gate used by several pods at once. onDrain runs with no lock held,
// where the real gate would be waiting for commands already being sent.
type sharedGate struct {
	mu      sync.Mutex
	fake    *holdFake
	onDrain func()
}

func (g *sharedGate) Coordinates(ctx context.Context) (holdCoordinates, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.fake.Coordinates(ctx)
}
func (g *sharedGate) Current(ctx context.Context, r holdRequest, c holdCoordinates, now time.Time) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.fake.Current(ctx, r, c, now)
}
func (g *sharedGate) SignSeal(i handoff.Intent, now time.Time) (holdSeal, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.fake.SignSeal(i, now)
}
func (g *sharedGate) SignDecision(d handoff.Decision, now time.Time) (holdAnswer, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.fake.SignDecision(d, now)
}
func (g *sharedGate) Verify(ctx context.Context, p holdProof, i handoff.Intent, h handoff.Digest, now time.Time) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.fake.Verify(ctx, p, i, h, now)
}
func (g *sharedGate) Seal(ctx context.Context, s holdSeal) (holdProof, error) {
	if g.onDrain != nil {
		g.onDrain()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.fake.Seal(ctx, s)
}
func (g *sharedGate) Reopen(ctx context.Context, d holdAnswer) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.fake.Reopen(ctx, d)
}

func holdPods(t *testing.T) (one, two *Api, gate *sharedGate, ctx context.Context, tenant string) {
	t.Helper()
	one, ctx, tenant = controlPG(t)
	activateFixture(t, one, ctx, 17, 3, control.ModeEnforce)
	forceClaimsWriter(t, tenant)
	gate = &sharedGate{fake: &holdFake{seq: 1}}
	two = NewApi(one.RDB)
	for _, pod := range []*Api{one, two} {
		pod.holds = holdCoordinator{gate: gate, authority: gate}
	}
	return one, two, gate, ctx, tenant
}

func setClimate(api *Api, ctx context.Context, device, value string) error {
	_, err := api.SetEntityAttribute(ctx, &EntityAttributeSetRequest{EntityType: "device", Entity: device, Scope: "SHARED",
		AttrKey: "climate", ValueType: "STRING", Value: &value})
	return err
}

// A pending hold is committed and visible to every pod before its drain is asked for.
// A write arriving in that window waits, and one arriving after the decision does not.
func TestClaimsV20DMHoldPendingStopsOtherPods(t *testing.T) {
	one, two, gate, ctx, _ := holdPods(t)
	var during, second error
	gate.onDrain = func() {
		gate.onDrain = nil
		during = setClimate(two, ctx, "d-arid", "changed")
		_, second = two.PlaceControlHold(ctx, pgDeviceHold("d-humid"))
	}
	claim, err := one.PlaceControlHold(ctx, pgDeviceHold("d-arid"))
	require.NoError(t, err)
	require.NotEmpty(t, claim.Token)
	require.ErrorIs(t, during, errControlDeferred)
	require.ErrorIs(t, second, ErrControlClaimsBusy)
	require.EqualValues(t, 1, controlGeneration(t, one, ctx))
	require.NoError(t, setClimate(two, ctx, "d-arid", "changed"))
}

// A cancellation and a drained commit meet under the tenant's claims lock. Exactly one
// terminal answer is stored, and the claim exists only when that answer is a commit.
func TestClaimsV20DMHoldCancelRacesCommit(t *testing.T) {
	one, two, gate, ctx, tenant := holdPods(t)
	ctx = auth.WithClaims(ctx, &auth.Claims{Username: "tester", Tenant: tenant, TokenType: auth.TokenTypeAccess,
		Authorities: []string{string(auth.ControlHold)}})
	outcomes := map[string]int{}
	for i := range 30 {
		req := pgDeviceHold("d-arid")
		req.RequestID = uuid.NewString()
		cancelled := make(chan error, 1)
		gate.onDrain = func() {
			done := make(chan struct{})
			go func() {
				defer close(done)
				cancelled <- two.CancelPendingControlHold(ctx, req.RequestID)
			}()
			switch i % 3 {
			case 0: // the cancellation is stored before the drain answers
				<-done
			case 1: // they overlap
				time.Sleep(time.Duration(i) * 200 * time.Microsecond)
			}
		}
		before := controlGeneration(t, one, ctx)
		claim, placeErr := one.PlaceControlHold(ctx, req)
		cancelErr := <-cancelled
		gate.onDrain = nil
		for _, err := range []error{placeErr, cancelErr} {
			require.False(t, rdb.IsDeadlock(err), "%v", err)
		}
		var row holdIntent
		require.NoError(t, one.RDB.DB(ctx).Where("request_id = ?", req.RequestID).Take(&row).Error)
		outcomes[row.Phase]++
		var answer holdAnswer
		require.NoError(t, json.Unmarshal(row.Decision, &answer))
		require.Equal(t, row.Phase, string(answer.Body.Kind))
		if row.Phase == string(handoff.Cancelled) {
			require.Error(t, placeErr)
			require.Nil(t, claim)
			require.Equal(t, before, controlGeneration(t, one, ctx))
		} else {
			require.Equal(t, string(handoff.Committed), row.Phase)
			require.Equal(t, before+1, controlGeneration(t, one, ctx))
		}
		require.NoError(t, one.recoverHold(controlFactContext(ctx), "", false))
		row, err := outstandingHold(one.RDB.DB(ctx))
		require.NoError(t, err)
		require.Empty(t, row.RequestID)
	}
	t.Logf("outcomes: %v", outcomes)
	require.GreaterOrEqual(t, outcomes[string(handoff.Cancelled)], 10)
	require.NotZero(t, outcomes[string(handoff.Committed)])
}

// Joins to a held group, ordinary device writes, placements and releases from two pods
// take the device, family and claims locks in one order. None may deadlock, and every
// membership row left behind agrees with the stored attribute.
func TestClaimsV20DMHoldWritersDoNotDeadlock(t *testing.T) {
	one, two, _, ctx, tenant := holdPods(t)
	_, err := one.PlaceControlHold(ctx, groupHold("arid", 1))
	require.NoError(t, err)
	var wg sync.WaitGroup
	failures := make(chan error, 200)
	run := func(name string, work func(i int) error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 20 {
				err := work(i)
				var busy *AttributeWriteBusyError
				if err == nil || errors.Is(err, errControlDeferred) || errors.Is(err, ErrControlClaimsBusy) ||
					errors.Is(err, errHoldCancelled) || errors.As(err, &busy) {
					continue
				}
				failures <- fmt.Errorf("%s: %w", name, err)
			}
		}()
	}
	climate := func(i int) string { return []string{"arid", "humid"}[i%2] }
	run("join one", func(i int) error { return setClimate(one, ctx, "d-humid", climate(i)) })
	run("join two", func(i int) error { return setClimate(two, ctx, "d-arid", climate(i)) })
	run("same device", func(i int) error { return setClimate(two, ctx, "d-humid", climate(i+1)) })
	run("place and release", func(int) error {
		claim, err := two.PlaceControlHold(ctx, pgDeviceHold("d-arid"))
		if err != nil {
			return err
		}
		_, err = one.ReleaseControlHold(ctx, claim.Token)
		return err
	})
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Error(err)
	}
	// Whatever was left pending resumes or ends. Then both devices can still join.
	system := controlFactContext(ctx)
	require.NoError(t, one.recoverHold(system, "", true))
	for _, device := range []string{"d-arid", "d-humid"} {
		require.NoError(t, setClimate(one, ctx, device, "humid"))
		require.NoError(t, setClimate(two, ctx, device, "arid"))
	}
	require.ElementsMatch(t, []string{"d-arid", "d-humid"}, heldMemberTokens(t, one, ctx, "arid", 1))
	var open int64
	require.NoError(t, one.RDB.DB(core.WithSystemContext(ctx)).Model(&holdIntent{}).Where("tenant_id = ? AND NOT reopened", tenant).Count(&open).Error)
	require.Zero(t, open)
}
