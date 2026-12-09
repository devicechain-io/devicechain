// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	rc "github.com/devicechain-io/dc-microservice/replaycoverage"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// fakeBroker is the broker as the ledger reads it. Every stream is at generation 7, far past any
// sequence a test names, unless a test says otherwise.
type fakeBroker struct {
	mu      sync.Mutex
	streams map[string]rc.StreamIdentity
	gone    map[string]bool
	err     error
}

func newFakeBroker() *fakeBroker {
	return &fakeBroker{streams: map[string]rc.StreamIdentity{}, gone: map[string]bool{}}
}

func (b *fakeBroker) StreamIdentity(_ context.Context, stream string) (rc.StreamIdentity, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case b.err != nil:
		return rc.StreamIdentity{}, b.err
	case b.gone[stream]:
		return rc.StreamIdentity{}, rc.ErrStreamGone
	}
	if identity, ok := b.streams[stream]; ok {
		return identity, nil
	}
	return rc.StreamIdentity{Generation: 7, LastSequence: 1 << 40}, nil
}

func (b *fakeBroker) set(stream string, identity rc.StreamIdentity) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.streams[stream] = identity
	delete(b.gone, stream)
}

// fixedCoverageClock pins the database clock the ledger reads; the returned pointer moves it.
func fixedCoverageClock(t *testing.T) *time.Time {
	t.Helper()
	now := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	previous := replayQuotaClock
	replayQuotaClock = func(*gorm.DB) (time.Time, error) { return now, nil }
	t.Cleanup(func() { replayQuotaClock = previous })
	return &now
}

var (
	replicaB = rc.Replica{Name: "event-sources-b", Incarnation: 100}
	external = rc.Route{Owner: rc.OwnerEventSources, Key: "external", Class: rc.ClassExternalMQTT}
)

// GAP 1. During a rolling upgrade the old replica still serves a route the new configuration
// dropped. The new replica's census must not retire it: the owner's inventory is the union of its
// replicas' sets, and the route leaves only when no replica declares it.
func TestReplayCoverageNewReplicaDoesNotRetireARouteAnOldReplicaServes(t *testing.T) {
	api := newCoverageTestApi(t)
	ctx, holder := coverageTenant(t, api, "acme")
	old, err := api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaA, []rc.Route{mqttRoute, external})
	require.NoError(t, err)
	require.NoError(t, api.AttestReplayCoverage(ctx, broker, attestation(old, holder, "mqtt", "events-1")))
	require.Equal(t, []string{"event-sources/external:" + ReplayCoverageBlockedClass}, blockerReasons(coverageVerdict(t, api, ctx)))

	// The new replica's configuration has no external source.
	revision, err := api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaB, []rc.Route{mqttRoute})
	require.NoError(t, err)
	require.Greater(t, revision, old)
	verdict := coverageVerdict(t, api, ctx)
	require.Equal(t, []string{"event-sources/external:" + ReplayCoverageBlockedClass}, blockerReasons(verdict),
		"the old replica still serves the external route")
	// The MQTT route both declare, and nothing about it moved, keeps its proof.
	require.NotContains(t, blockerReasons(verdict), "event-sources/mqtt:"+ReplayCoverageUnproven)

	// The old replica stops serving and departs; only then does the route leave.
	departed, err := api.DepartReplayCoverage(ctx, rc.OwnerEventSources, replicaA)
	require.NoError(t, err)
	require.Greater(t, departed, revision)
	verdict = coverageVerdict(t, api, ctx)
	require.True(t, verdict.Current, "%v", blockerReasons(verdict))
	require.ErrorIs(t, api.AttestReplayCoverage(ctx, broker, attestation(departed, holder, "external", "events-1")),
		ErrReplayCoverageUnknownRoute)
}

// A replica whose lease ran out may be dead or may be a live process the ledger cannot hear. Its
// routes stay and it blocks its owner, so staleness never makes coverage look more current; it is
// forgotten only after the quarantine.
func TestReplayCoverageExpiredReplicaBlocksUntilItsQuarantineEnds(t *testing.T) {
	api := newCoverageTestApi(t)
	now := fixedCoverageClock(t)
	ctx, holder := coverageTenant(t, api, "acme")
	_, err := api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaA, []rc.Route{mqttRoute, external})
	require.NoError(t, err)
	revision, err := api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaB, []rc.Route{mqttRoute})
	require.NoError(t, err)
	require.NoError(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "mqtt", "events-1")))

	// replica A goes silent; B renews. A's lease runs out at exactly ReplicaLease.
	renew := func() {
		t.Helper()
		_, err := api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaB, []rc.Route{mqttRoute})
		require.NoError(t, err)
	}
	start := *now
	*now = start.Add(rc.ReplicaLease - time.Nanosecond)
	renew()
	require.Equal(t, []string{"event-sources/external:" + ReplayCoverageBlockedClass}, blockerReasons(coverageVerdict(t, api, ctx)))
	*now = start.Add(rc.ReplicaLease)
	verdict := coverageVerdict(t, api, ctx)
	require.Equal(t, []string{"event-sources/:" + ReplayCoverageReplicaExpired + "@event-sources-a",
		"event-sources/external:" + ReplayCoverageBlockedClass}, blockerReasonsWithReplica(verdict))

	for *now = start.Add(rc.ReplicaLease); now.Before(start.Add(rc.ReplicaLease + rc.ReplicaQuarantine)); *now = now.Add(rc.RenewEvery) {
		renew()
	}
	// Past the quarantine the verdict still blocks until a change to the owner's inventory
	// forgets the replica: reading never forgets.
	*now = start.Add(rc.ReplicaLease + rc.ReplicaQuarantine)
	require.Contains(t, blockerReasonsWithReplica(coverageVerdict(t, api, ctx)),
		"event-sources/:"+ReplayCoverageReplicaExpired+"@event-sources-a")
	renew()
	// A is forgotten and its external route with it; what is left is B's proof, which has long
	// outlived its own lifetime.
	require.Equal(t, []string{"event-sources/mqtt:" + ReplayCoverageExpired}, blockerReasonsWithReplica(coverageVerdict(t, api, ctx)))
}

// A renewal (the same process, the same set, a live lease) moves no revision and keeps the proofs
// of bypassable routes; a new process, or one whose lease lapsed, re-proves them.
func TestReplayCoverageRenewalKeepsTheRevisionANewProcessReproves(t *testing.T) {
	api := newCoverageTestApi(t)
	now := fixedCoverageClock(t)
	ctx, holder := coverageTenant(t, api, "acme")
	mounted := rc.Route{Owner: rc.OwnerEventSources, Key: "capture", Class: rc.ClassAssertedCapture, Bypassable: true}
	routes := []rc.Route{mqttRoute, mounted}
	revision, err := api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaA, routes)
	require.NoError(t, err)
	for _, key := range []string{"mqtt", "capture"} {
		require.NoError(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, key, "events-1")))
	}
	*now = now.Add(rc.RenewEvery)
	renewed, err := api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaA, routes)
	require.NoError(t, err)
	require.Equal(t, revision, renewed)
	verdict := coverageVerdict(t, api, ctx)
	require.True(t, verdict.Current, "%v", blockerReasons(verdict))
	require.Equal(t, now.Add(rc.ReplicaLease), verdict.ValidUntil, "the lease runs out before the proofs")

	// A changed set from the same live process moves the revision, but re-proves nothing it kept.
	changed, err := api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaA, append(routes, httpRoute))
	require.NoError(t, err)
	require.Equal(t, revision+1, changed)
	require.Equal(t, []string{"event-sources/http:" + ReplayCoverageUnproven}, blockerReasons(coverageVerdict(t, api, ctx)))
	_, err = api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaA, routes)
	require.NoError(t, err)
	require.True(t, coverageVerdict(t, api, ctx).Current)

	// The pod's container restarts: a later process of the same replica re-proves the bypassable
	// route, and keeps the rest.
	restarted := replicaA
	restarted.Incarnation++
	_, err = api.CensusReplayCoverage(ctx, rc.OwnerEventSources, restarted, routes)
	require.NoError(t, err)
	require.Equal(t, []string{"event-sources/capture:" + ReplayCoverageUnproven}, blockerReasons(coverageVerdict(t, api, ctx)))

	// The same process whose lease lapsed re-proves it as well.
	revision, err = api.CensusReplayCoverage(ctx, rc.OwnerEventSources, restarted, routes)
	require.NoError(t, err)
	require.NoError(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "capture", "events-1")))
	require.True(t, coverageVerdict(t, api, ctx).Current)
	*now = now.Add(rc.ReplicaLease)
	lapsed, err := api.CensusReplayCoverage(ctx, rc.OwnerEventSources, restarted, routes)
	require.NoError(t, err)
	require.Equal(t, revision+1, lapsed)
	require.Equal(t, []string{"event-sources/capture:" + ReplayCoverageUnproven}, blockerReasons(coverageVerdict(t, api, ctx)))
}

// A late request from a dead process can never shrink what its successor declared.
func TestReplayCoverageAnEarlierProcessCannotShrinkItsSuccessor(t *testing.T) {
	api := newCoverageTestApi(t)
	ctx, _ := coverageTenant(t, api, "acme")
	later := replicaA
	later.Incarnation = 200
	revision, err := api.CensusReplayCoverage(ctx, rc.OwnerEventSources, later, []rc.Route{mqttRoute, external})
	require.NoError(t, err)

	_, err = api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaA, []rc.Route{mqttRoute})
	require.ErrorIs(t, err, ErrReplayCoverageSuperseded)
	require.ErrorIs(t, err, ErrReplayCoverageInvalid, "a refusal, not an outage")
	departed, err := api.DepartReplayCoverage(ctx, rc.OwnerEventSources, replicaA)
	require.NoError(t, err)
	verdict := coverageVerdict(t, api, ctx)
	require.Equal(t, departed, verdict.Revision)
	require.Greater(t, departed, revision)
	require.Contains(t, blockerReasons(verdict), "event-sources/external:"+ReplayCoverageBlockedClass)

	// A departure from an unknown replica changes nothing either.
	_, err = api.DepartReplayCoverage(ctx, rc.OwnerEventSources, rc.Replica{Name: "never-seen", Incarnation: 1})
	require.NoError(t, err)
	require.Contains(t, blockerReasons(coverageVerdict(t, api, ctx)), "event-sources/external:"+ReplayCoverageBlockedClass)

	// The successor itself departs: the routes go.
	_, err = api.DepartReplayCoverage(ctx, rc.OwnerEventSources, later)
	require.NoError(t, err)
	require.Equal(t, []string{"event-sources/:" + ReplayCoverageNoCensus}, blockerReasons(coverageVerdict(t, api, ctx)))

	for name, replica := range map[string]rc.Replica{
		"no name":        {Incarnation: 1},
		"bad name":       {Name: "a b", Incarnation: 1},
		"no incarnation": {Name: "event-sources-a"},
	} {
		_, err := api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replica, nil)
		require.ErrorIs(t, err, rc.ErrInvalidRoute, name)
		_, err = api.DepartReplayCoverage(ctx, rc.OwnerEventSources, replica)
		require.ErrorIs(t, err, rc.ErrInvalidRoute, name)
	}
}

// Replicas that declare one route with different classes cannot both be right: the blocked one
// wins, and two provable classes block as a conflict and refuse a proof.
func TestReplayCoverageReplicasDisagreeingOnAClassBlock(t *testing.T) {
	api := newCoverageTestApi(t)
	ctx, holder := coverageTenant(t, api, "acme")
	_, err := api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaA, []rc.Route{mqttRoute})
	require.NoError(t, err)
	asHTTP := mqttRoute
	asHTTP.Class = rc.ClassBoundHTTP
	revision, err := api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaB, []rc.Route{asHTTP})
	require.NoError(t, err)
	require.Equal(t, []string{"event-sources/mqtt:" + ReplayCoverageClassConflict}, blockerReasons(coverageVerdict(t, api, ctx)))
	require.ErrorIs(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "mqtt", "events-1")),
		ErrReplayCoverageClassConflict)

	asBlocked := mqttRoute
	asBlocked.Class = rc.ClassUnboundHTTP
	revision, err = api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaB, []rc.Route{asBlocked})
	require.NoError(t, err)
	require.Equal(t, []string{"event-sources/mqtt:" + ReplayCoverageBlockedClass}, blockerReasons(coverageVerdict(t, api, ctx)))
	require.ErrorIs(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "mqtt", "events-1")),
		ErrReplayCoverageBlocked)

	// Once they agree, the route is provable again.
	revision, err = api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaB, []rc.Route{mqttRoute})
	require.NoError(t, err)
	require.NoError(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "mqtt", "events-1")))
	require.True(t, coverageVerdict(t, api, ctx).Current)
}

// A required owner needs a LIVE replica; one whose every replica has lapsed has no census.
func TestReplayCoverageRequiredOwnerNeedsALiveReplica(t *testing.T) {
	api := newCoverageTestApi(t)
	now := fixedCoverageClock(t)
	ctx, _ := coverageTenant(t, api, "acme")
	_, err := api.CensusReplayCoverage(ctx, rc.OwnerDeviceManagement, replicaA, nil)
	require.NoError(t, err)
	require.True(t, coverageVerdict(t, api, ctx, rc.OwnerDeviceManagement).Current)
	*now = now.Add(rc.ReplicaLease)
	require.Equal(t, []string{"device-management/:" + ReplayCoverageNoCensus, "device-management/:" + ReplayCoverageReplicaExpired},
		blockerReasons(coverageVerdict(t, api, ctx, rc.OwnerDeviceManagement)))
}

// A bypassable route is proven only while a LIVE replica declares it.
func TestReplayCoverageBypassableRouteNeedsALiveDeclaringReplica(t *testing.T) {
	api := newCoverageTestApi(t)
	now := fixedCoverageClock(t)
	ctx, holder := coverageTenant(t, api, "acme")
	mounted := rc.Route{Owner: rc.OwnerEventSources, Key: "capture", Class: rc.ClassAssertedCapture, Bypassable: true}
	_, err := api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaA, []rc.Route{mounted})
	require.NoError(t, err)
	// B is live but does not declare the route; A declares it but has lapsed.
	*now = now.Add(rc.ReplicaLease)
	revision, err := api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaB, nil)
	require.NoError(t, err)
	require.ErrorIs(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "capture", "events-1")),
		ErrReplayCoverageNoCensus)
	revision, err = api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaA, []rc.Route{mounted})
	require.NoError(t, err)
	require.NoError(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "capture", "events-1")))
}

// The hooks speak for every replica: a declaration reaches each replica's set, so no census or
// departure of one replica retires it, and a retirement waits for every replica that declares it.
func TestReplayCoverageHooksSpeakForEveryReplica(t *testing.T) {
	api := newCoverageTestApi(t)
	ctx, holder := coverageTenant(t, api, "acme")
	dmX := rc.Replica{Name: "device-management-x", Incarnation: 1}
	dmY := rc.Replica{Name: "device-management-y", Incarnation: 1}
	for _, replica := range []rc.Replica{dmX, dmY} {
		_, err := api.CensusReplayCoverage(ctx, rc.OwnerDeviceManagement, replica, nil)
		require.NoError(t, err)
	}
	binding := rc.Route{Owner: rc.OwnerDeviceManagement, Key: "binding", Class: rc.ClassDeviceAuth}
	_, err := api.InvalidateReplayCoverageRoute(ctx, binding)
	require.NoError(t, err)
	// X departs (or restarts from a snapshot taken before the binding): Y still declares it.
	_, err = api.DepartReplayCoverage(ctx, rc.OwnerDeviceManagement, dmX)
	require.NoError(t, err)
	revision, err := api.CensusReplayCoverage(ctx, rc.OwnerDeviceManagement, dmX, nil)
	require.NoError(t, err)
	require.Equal(t, []string{"device-management/binding:" + ReplayCoverageUnproven},
		blockerReasons(coverageVerdict(t, api, ctx, rc.OwnerDeviceManagement)))
	attest := attestation(revision, holder, "binding", "events-1")
	attest.Owner = rc.OwnerDeviceManagement
	require.NoError(t, api.AttestReplayCoverage(ctx, broker, attest))
	require.True(t, coverageVerdict(t, api, ctx, rc.OwnerDeviceManagement).Current)

	// Retiring it withdraws the proof at once, but Y still declares it: it stays, unproven.
	_, err = api.RetireReplayCoverageRoute(ctx, rc.OwnerDeviceManagement, "binding")
	require.NoError(t, err)
	require.Equal(t, []string{"device-management/binding:" + ReplayCoverageUnproven},
		blockerReasons(coverageVerdict(t, api, ctx, rc.OwnerDeviceManagement)))
	_, err = api.CensusReplayCoverage(ctx, rc.OwnerDeviceManagement, dmY, nil)
	require.NoError(t, err)
	require.True(t, coverageVerdict(t, api, ctx, rc.OwnerDeviceManagement).Current)
}

// GAP 2. A stream recreated by a path that never called the ledger (the broker administrator's
// hook Job, an operator) still withdraws every proof made against the stream it replaced, because
// the generation is the broker's and the ledger compares it with the broker.
func TestReplayCoverageStreamGenerationComesFromTheBroker(t *testing.T) {
	api := newCoverageTestApi(t)
	ctx, holder := coverageTenant(t, api, "acme")
	streams := newFakeBroker()
	revision, err := api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaA, []rc.Route{mqttRoute, httpRoute})
	require.NoError(t, err)
	require.NoError(t, api.AttestReplayCoverage(ctx, streams, attestation(revision, holder, "mqtt", "events-1")))
	fromHundred := attestation(revision, holder, "http", "events-2")
	fromHundred.FirstSequence = 100
	require.NoError(t, api.AttestReplayCoverage(ctx, streams, fromHundred))
	verdict, err := api.ReplayCoverage(ctx, streams, []rc.Owner{rc.OwnerEventSources})
	require.NoError(t, err)
	require.True(t, verdict.Current)

	// events-1 is recreated with no hook: the inventory never heard, and the revision is unmoved.
	streams.set("events-1", rc.StreamIdentity{Generation: 8, LastSequence: 1 << 40})
	verdict, err = api.ReplayCoverage(ctx, streams, []rc.Owner{rc.OwnerEventSources})
	require.NoError(t, err)
	require.Equal(t, revision, verdict.Revision)
	require.Equal(t, []string{"event-sources/mqtt:" + ReplayCoverageStreamRecreated}, blockerReasons(verdict))
	require.Zero(t, verdict.ValidUntil)

	// An attestation for the old stream is refused; one for the new stream withdraws the dead
	// proofs, moves the revision and asks to be prepared again.
	require.ErrorIs(t, api.AttestReplayCoverage(ctx, streams, attestation(revision, holder, "mqtt", "events-1")),
		ErrReplayCoverageStreamIdentity)
	fresh := attestation(revision, holder, "mqtt", "events-1")
	fresh.StreamGeneration = 8
	require.ErrorIs(t, api.AttestReplayCoverage(ctx, streams, fresh), ErrReplayCoverageStale)
	verdict, err = api.ReplayCoverage(ctx, streams, []rc.Owner{rc.OwnerEventSources})
	require.NoError(t, err)
	require.Equal(t, revision+1, verdict.Revision)
	require.Equal(t, []string{"event-sources/mqtt:" + ReplayCoverageUnproven}, blockerReasons(verdict))
	fresh.Revision = verdict.Revision
	require.NoError(t, api.AttestReplayCoverage(ctx, streams, fresh))
	verdict, err = api.ReplayCoverage(ctx, streams, []rc.Owner{rc.OwnerEventSources})
	require.NoError(t, err)
	require.True(t, verdict.Current, "%v", blockerReasons(verdict))

	// A stream restored to an earlier point has gone backwards past where the proof starts.
	streams.set("events-2", rc.StreamIdentity{Generation: 7, LastSequence: 98})
	verdict, err = api.ReplayCoverage(ctx, streams, []rc.Owner{rc.OwnerEventSources})
	require.NoError(t, err)
	require.Equal(t, []string{"event-sources/http:" + ReplayCoverageStreamRewound}, blockerReasons(verdict))
	ahead := attestation(verdict.Revision, holder, "http", "events-2")
	ahead.FirstSequence = 100
	require.ErrorIs(t, api.AttestReplayCoverage(ctx, streams, ahead), ErrReplayCoverageStreamIdentity)

	// A stream the broker no longer holds.
	streams.mu.Lock()
	streams.gone["events-2"] = true
	streams.mu.Unlock()
	verdict, err = api.ReplayCoverage(ctx, streams, []rc.Owner{rc.OwnerEventSources})
	require.NoError(t, err)
	require.Equal(t, []string{"event-sources/http:" + ReplayCoverageStreamGone}, blockerReasons(verdict))
	require.ErrorIs(t, api.AttestReplayCoverage(ctx, streams, attestation(verdict.Revision, holder, "http", "events-2")),
		ErrReplayCoverageStreamIdentity)

	// A broker that cannot answer yields no verdict and no proof, never a pass.
	streams.err = errors.New("broker down")
	_, err = api.ReplayCoverage(ctx, streams, []rc.Owner{rc.OwnerEventSources})
	require.ErrorContains(t, err, "broker down")
	require.ErrorContains(t, api.AttestReplayCoverage(ctx, streams, fresh), "broker down")
	_, err = api.ReplayCoverage(ctx, nil, []rc.Owner{rc.OwnerEventSources})
	require.ErrorIs(t, err, ErrReplayCoverageNoBroker)
	require.ErrorIs(t, api.AttestReplayCoverage(ctx, nil, fresh), ErrReplayCoverageNoBroker)
}

// ValidUntil is the earliest proof expiry or live lease a current verdict relies on.
func TestReplayCoverageValidUntilIsTheFirstThingToRunOut(t *testing.T) {
	api := newCoverageTestApi(t)
	now := fixedCoverageClock(t)
	ctx, holder := coverageTenant(t, api, "acme")
	revision, err := api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaA, []rc.Route{mqttRoute})
	require.NoError(t, err)
	attested := *now
	require.NoError(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "mqtt", "events-1")))
	require.Equal(t, attested.Add(rc.ReplicaLease), coverageVerdict(t, api, ctx).ValidUntil)
	for now.Add(rc.RenewEvery).Before(attested.Add(ReplayCoverageProofLifetime)) {
		*now = now.Add(rc.RenewEvery)
		_, err := api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaA, []rc.Route{mqttRoute})
		require.NoError(t, err)
	}
	require.Equal(t, attested.Add(ReplayCoverageProofLifetime), coverageVerdict(t, api, ctx).ValidUntil)
}

func blockerReasonsWithReplica(v ReplayCoverage) []string {
	out := blockerReasons(v)
	for i, b := range v.Blockers {
		if b.Replica != "" {
			out[i] += "@" + b.Replica
		}
	}
	return out
}
