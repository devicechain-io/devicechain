// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type heldLock struct {
	Locktype string
	Mode     string
}

// TestTheControlReaderTakesNoLockOnPostgres reads what the reader's own backend holds, from
// inside its transaction after its last statement: nothing but shared access to the tables it
// read and its own virtual transaction. No advisory lock (the claims and family locks are
// advisory), no row lock, no transaction id (it wrote nothing). The transaction is read-only
// and reads one snapshot.
func TestTheControlReaderTakesNoLockOnPostgres(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	_, err := api.PlaceControlHold(ctx, pgDeviceHold("d-humid"))
	require.NoError(t, err)
	_, err = api.PlaceControlHold(ctx, pgGroupHold("arid", 1))
	require.NoError(t, err)
	arid, humid := controlDeviceID(t, api, ctx, "d-arid"), controlDeviceID(t, api, ctx, "d-humid")

	var locks []heldLock
	var readOnly, isolation string
	controlCoverageReadHook = func(tx *gorm.DB) {
		sys := tx.WithContext(core.WithSystemContext(context.Background()))
		require.NoError(t, sys.Raw("SELECT locktype, mode FROM pg_locks WHERE pid = pg_backend_pid()").Scan(&locks).Error)
		require.NoError(t, sys.Raw("SHOW transaction_read_only").Scan(&readOnly).Error)
		require.NoError(t, sys.Raw("SHOW transaction_isolation").Scan(&isolation).Error)
	}
	t.Cleanup(func() { controlCoverageReadHook = nil })

	got := coverage(t, api, ctx, arid, humid)
	require.Len(t, got.Devices[arid].Claims, 1, "the fixture: the group hold covers its member")
	require.Len(t, got.Devices[humid].Claims, 1, "the fixture: the device hold covers its device")
	require.NotEmpty(t, locks, "the hook ran inside the reader's transaction")
	for _, l := range locks {
		switch l.Locktype {
		case "relation":
			require.Equal(t, "AccessShareLock", l.Mode, "the reader holds a table lock stronger than a plain read's")
		case "virtualxid":
		default:
			t.Fatalf("the reader holds a %s lock (%s): it must take none", l.Locktype, l.Mode)
		}
	}
	require.Equal(t, "on", readOnly)
	require.Equal(t, "repeatable read", isolation)
	controlCoverageReadHook = nil

	// And it does not wait for anyone who does hold them: with the claims lock AND the family
	// lock held elsewhere, the read and a scope-state read both answer at once.
	releaseClaims := holdAdvisory(t, api, controlClaimsKey(tenant))
	releaseFamily := holdAdvisory(t, api, deviceFamilyKey(tenant))
	done := make(chan error, 1)
	go func() {
		c, err := api.ControlCoverageOf(ctx, []uint{arid, humid})
		if err == nil {
			_, err = api.ControlClaimScopeStates(ctx, append(c.Devices[arid].Claims, c.Devices[humid].Claims...))
		}
		done <- err
	}()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("the reader waited behind the claims or family lock")
	}
	releaseClaims()
	releaseFamily()
}

// TestTheControlReaderIsCoherentUnderConcurrentPlacementOnPostgres: one writer places and
// releases a hold on a device over and over, so an ODD generation has exactly one live claim on
// it and an EVEN one has none. Every observation must agree with itself: a reader that took the
// generation and the claims from different moments would pair an even generation with a claim.
func TestTheControlReaderIsCoherentUnderConcurrentPlacementOnPostgres(t *testing.T) {
	api, ctx, _ := controlPG(t)
	humid := controlDeviceID(t, api, ctx, "d-humid")
	const rounds = 40
	var wg sync.WaitGroup
	var stop atomic.Bool
	var writeErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer stop.Store(true)
		for i := 0; i < rounds; i++ {
			claim, err := api.PlaceControlHold(ctx, pgDeviceHold("d-humid"))
			if err == nil {
				_, err = api.ReleaseControlHold(ctx, claim.Token)
			}
			if err != nil {
				writeErr = err
				return
			}
		}
	}()
	observations, odd := 0, 0
	for !stop.Load() {
		got, err := api.ControlCoverageOf(ctx, []uint{humid})
		require.NoError(t, err)
		claims := got.Devices[humid].Claims
		require.Equal(t, int(got.Generation%2), len(claims),
			"generation %d was read with %d live claim(s): the generation and the claims are not one observation", got.Generation, len(claims))
		for _, c := range claims {
			require.Equal(t, got.Generation, c.AcquiredGeneration)
		}
		observations++
		odd += int(got.Generation % 2)
	}
	wg.Wait()
	require.NoError(t, writeErr)
	final := coverage(t, api, ctx, humid)
	require.Equal(t, int64(2*rounds), final.Generation)
	require.Empty(t, final.Devices[humid].Claims)
	t.Logf("%d coherent observations during %d placements and releases (%d saw the hold)", observations, rounds, odd)
}

// TestObservationOnPostgres is the observer end to end on a real server: effects on a held
// tenant commit while a claim change's locks are held elsewhere, the counts flush additively
// from two replicas, another tenant's counts stay its own, and the read stays cheap with many
// holds.
func TestObservationOnPostgres(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	require.NoError(t, api.FlushControlObservations(ctx))
	require.Empty(t, controlEventsOf(t, api, ctx), "a tenant that never held a claim writes no row")
	held, err := api.PlaceControlHold(ctx, pgGroupHold("arid", 1)) // KEY setpoint
	require.NoError(t, err)
	agent := controlWriterCtx(tenant, "optimizer", true)
	set := func(a *Api, c context.Context, device, key string) {
		t.Helper()
		v := "21"
		_, err := a.SetEntityAttribute(c, &EntityAttributeSetRequest{EntityType: string(entity.TypeDevice), Entity: device,
			Scope: string(AttributeScopeShared), AttrKey: key, ValueType: string(AttributeValueString), Value: &v})
		require.NoError(t, err, "a hold refuses nothing in this build")
	}

	// The claims lock is held by someone else for the whole of these writes and their judging:
	// neither the effect nor its observation touches it.
	releaseClaims := holdAdvisory(t, api, controlClaimsKey(tenant))
	start := time.Now()
	set(api, agent, "d-arid", "setpoint")
	set(api, agent, "d-arid", "setpoint")
	set(api, agent, "d-humid", "setpoint")
	api.drainControlObservations(ctx)
	require.Less(t, time.Since(start), 10*time.Second, "an effect or its observation waited on the claims lock")
	releaseClaims()

	replica := NewApi(api.RDB)
	set(replica, agent, "d-arid", "setpoint")
	require.NoError(t, api.FlushControlObservations(ctx))
	require.NoError(t, replica.FlushControlObservations(ctx))

	got := map[string]int64{}
	for _, r := range controlEventsOf(t, api, ctx) {
		require.Equal(t, tenant, r.TenantId)
		require.Equal(t, ControlPathSet, r.Path)
		got[r.Outcome+"/"+r.Class+"/"+r.ClaimToken] += r.Effects
	}
	require.Equal(t, map[string]int64{
		"WOULD_REFUSE/OPTIMIZATION/" + held.Token: 3, // two from this replica, one added by the other
		"ADMITTED/OPTIMIZATION/":                  1,
	}, got)

	// Another tenant's context reads none of these rows.
	require.Empty(t, controlEventsOf(t, api, attributeTestTenant(tenant+"x")))

	// The cost of one read, stated rather than assumed: never-held, held, and held with a
	// hundred device holds on the tenant.
	arid := controlDeviceID(t, api, ctx, "d-arid")
	timeReads := func(c context.Context, label string) {
		const n = 200
		begin := time.Now()
		for i := 0; i < n; i++ {
			_, err := api.ControlCoverageOf(c, []uint{arid})
			require.NoError(t, err)
		}
		t.Logf("control coverage read, %s: %s each", label, time.Since(begin)/n)
	}
	timeReads(attributeTestTenant(tenant+"x"), "tenant that never held a claim")
	timeReads(ctx, "tenant with one group hold")
	for i := 0; i < 100; i++ {
		token := fmt.Sprintf("bulk-%d", i)
		seedDevice(t, api, ctx, token)
		_, err := api.PlaceControlHold(ctx, pgDeviceHold(token))
		require.NoError(t, err)
	}
	timeReads(ctx, "tenant with 101 holds")
	release := holdAdvisory(t, api, controlClaimsKey(tenant))
	timeReads(ctx, "tenant with 101 holds while the claims lock is held elsewhere")
	release()
}
