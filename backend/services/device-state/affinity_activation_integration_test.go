// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/contract"
	dmproto "github.com/devicechain-io/dc-device-management/proto"
	"github.com/devicechain-io/dc-device-state/affinity"
	"github.com/devicechain-io/dc-device-state/affinity/affinitytest"
	"github.com/devicechain-io/dc-device-state/model"
	"github.com/devicechain-io/dc-device-state/processor"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth/permtest"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// bucketIntervals is the same-key overlap detector: it counts mutation bodies that ran at the
// same time for the same bucket, across every pod of the test. A bucket holds every key routed
// to it, so zero overlapping bucket intervals is zero overlapping intervals for any key.
type bucketIntervals struct {
	mu       sync.Mutex
	active   [affinity.BucketCount]int
	overlaps [affinity.BucketCount]int
	bodies   int
}

func (d *bucketIntervals) enter(bucket int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.active[bucket] > 0 {
		d.overlaps[bucket]++
	}
	d.active[bucket]++
	d.bodies++
}

func (d *bucketIntervals) exit(bucket int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.active[bucket]--
}

func (d *bucketIntervals) total() (overlaps, bodies int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, n := range d.overlaps {
		overlaps += n
	}
	return overlaps, d.bodies
}

// intervalFence records the body of every mutation a writer runs, inside whatever fence it wraps.
type intervalFence struct {
	inner  affinityBucketFence
	det    *bucketIntervals
	bucket int
}

func (f intervalFence) MutateTenant(ctx context.Context, db *gorm.DB, lease affinity.Lease, tenant string, run func(*gorm.DB) error) error {
	return f.inner.MutateTenant(ctx, db, lease, tenant, func(tx *gorm.DB) error {
		f.det.enter(f.bucket)
		defer f.det.exit(f.bucket)
		// Widen the body a little so an unfenced writer's overlap is not left to luck; the
		// fenced arm must stay at zero however wide the body is.
		time.Sleep(200 * time.Microsecond)
		return run(tx)
	})
}

// unfencedFence is the negative control: a writer that takes no lease and no lock and commits
// whatever it pulls, as a per-pod hash queue would.
type unfencedFence struct{}

func (unfencedFence) MutateTenant(ctx context.Context, db *gorm.DB, _ affinity.Lease, _ string, run func(*gorm.DB) error) error {
	return db.WithContext(ctx).Transaction(run)
}

type activationFixture struct {
	t        *testing.T
	f        *affinitytest.Fixture
	b        *permtest.Broker
	topology affinity.RelayTopology
	det      *bucketIntervals
	pub      nats.JetStreamContext
	// handoffConn is the last pod's broker connection, which a test's non-owner forwards on.
	handoffConn *nats.Conn
}

func (a *activationFixture) newHandoff(api *model.Api) *affinityHandoff {
	return &affinityHandoff{nc: a.handoffConn, instance: a.f.Instance, apply: func(ctx context.Context, kind string, payload []byte) error {
		return processor.ApplyHandedOffFact(ctx, api, kind, payload)
	}}
}

func newActivationFixture(t *testing.T) *activationFixture {
	t.Helper()
	ctx := t.Context()
	f := affinitytest.New(t)
	plan, err := bootstrapJob(t, f, f.Owner, affinitytest.OwnerPassword, false)
	require.NoError(t, err)
	b := permtest.Start(t, f.Instance, permtest.WithProjectionFeeds(nil), permtest.WithOpenUser())
	plan.broker.Infrastructure.Nats = b.AdminNatsConfiguration()
	require.NoError(t, plan.run(ctx))
	topology := affinity.NewRelayTopology(f.Instance, nil)
	pub, err := b.ConnectOpen(t).JetStream()
	require.NoError(t, err)
	// A short AckWait so a delivery left unacked by a stopped pod returns within the test.
	for _, feed := range append([]affinityFeed{{topology.Sources[0].Stream, topology.Sources[0].Durable}}, bucketFeeds(topology)...) {
		info, err := pub.ConsumerInfo(feed.stream, feed.durable)
		require.NoError(t, err)
		info.Config.AckWait = 3 * time.Second
		_, err = pub.UpdateConsumer(feed.stream, &info.Config)
		require.NoError(t, err)
	}
	return &activationFixture{t: t, f: f, b: b, topology: topology, det: &bucketIntervals{}, pub: pub}
}

type affinityFeed struct{ stream, durable string }

func bucketFeeds(topology affinity.RelayTopology) []affinityFeed {
	out := make([]affinityFeed, 0, len(topology.Buckets))
	for _, feed := range topology.Buckets {
		out = append(out, affinityFeed{feed.Stream, feed.Durable})
	}
	return out
}

// startPod builds an `on` pod's runtime the way activateAffinity does — the runtime login,
// verify-only, the area's broker login — with the overlap detector around every bucket fence.
func (a *activationFixture) startPod(ctx context.Context) *affinityRuntime {
	t := a.t
	t.Helper()
	m, err := a.f.Serve(ctx)
	require.NoError(t, err)
	api := model.NewApi(m)
	js, err := a.b.Connect(t, "device-state").JetStream()
	require.NoError(t, err)
	workers, err := newAffinityBucketWorkers(ctx, api, a.f.Instance, a.f.Legacy, a.topology, js)
	require.NoError(t, err)
	for bucket := range workers.buckets {
		workers.buckets[bucket].writer.fence = intervalFence{inner: workers.buckets[bucket].writer.fence, det: a.det, bucket: bucket}
	}
	relay, err := affinity.OpenRelay(ctx, m.Database, a.f.Instance, a.f.Legacy, a.topology, js, nil)
	require.NoError(t, err)
	api.SetAffinityMutation(workers.mutateDevice)
	a.handoffConn = a.b.Connect(t, "device-state")
	workers.answerHandoffs(a.newHandoff(api))
	rt := &affinityRuntime{api: api, workers: workers, relay: relay, sources: 1, interval: time.Hour}
	rt.start(ctx)
	t.Cleanup(rt.stop)
	return rt
}

type sourceEvent struct {
	tenant string
	body   []byte
	valid  bool
}

// affinityWorkload is a seeded, mixed workload: per-device increasing times with some
// out-of-order and equal-time values, a dropped measurement, and a few undecodable members.
func affinityWorkload(tenants []string, devices, perDevice int) []sourceEvent {
	rng := rand.New(rand.NewPCG(41, 1))
	base := time.Unix(1_800_000_000, 0).UTC()
	var out []sourceEvent
	for step := range perDevice {
		for _, tenant := range tenants {
			for d := range devices {
				at := base.Add(time.Duration(step) * time.Second)
				switch rng.IntN(10) {
				case 0:
					at = at.Add(-3 * time.Second) // late
				case 1:
					at = base.Add(time.Duration(step-1) * time.Second) // equal to the previous step
				}
				entry := resolvedevent.ResolvedMeasurementsEntry{OccurredTime: at, Entries: []resolvedevent.ResolvedMeasurementEntry{
					{Name: "temperature", Value: strconv.Itoa(rng.IntN(1000))},
					{Name: "battery", Value: strconv.Itoa(100 - step)},
				}}
				if rng.IntN(15) == 0 {
					entry.Dropped = []resolvedevent.DroppedMeasurementEntry{{Name: "mode", Reason: resolvedevent.DropUndeclaredNonNumeric, Value: "eco"}}
				}
				body, err := resolvedevent.MarshalResolvedEvent(&resolvedevent.ResolvedEvent{
					Source: "affinity-activation", SourceDeviceToken: fmt.Sprintf("dev-%03d", d), DeviceIncarnation: uint64(d + 1),
					OccurredTime: at, ProcessedTime: at, EventType: eventtype.Measurement,
					Payload: &resolvedevent.ResolvedMeasurementsPayload{Entries: []resolvedevent.ResolvedMeasurementsEntry{entry}},
				})
				if err != nil {
					panic(err)
				}
				out = append(out, sourceEvent{tenant: tenant, body: body, valid: true})
				if rng.IntN(97) == 0 {
					out = append(out, sourceEvent{tenant: tenant, body: []byte{0xff}})
				}
			}
		}
	}
	return out
}

func (a *activationFixture) publish(events []sourceEvent) {
	a.t.Helper()
	source := a.topology.Sources[0]
	for _, ev := range events {
		_, err := a.pub.Publish(strings.Replace(source.Filter, ".*.", "."+ev.tenant+".", 1), ev.body)
		require.NoError(a.t, err)
	}
}

// drained reports whether the relay committed every source sequence and every bucket writer
// checkpointed and acknowledged its feed.
func (a *activationFixture) drained(db *gorm.DB) (bool, string) {
	source := a.topology.Sources[0]
	info, err := a.pub.StreamInfo(source.Stream)
	if err != nil {
		return false, err.Error()
	}
	var committed int64
	if err := db.Raw(`SELECT coalesce(max(committed_seq), 0) FROM "device-state".projection_affinity_relay_progress`).
		Scan(&committed).Error; err != nil {
		return false, err.Error()
	}
	if uint64(committed) != info.State.LastSeq {
		return false, fmt.Sprintf("relay committed %d of %d", committed, info.State.LastSeq)
	}
	for bucket, feed := range a.topology.Buckets {
		binfo, err := a.pub.StreamInfo(feed.Stream)
		if err != nil {
			return false, err.Error()
		}
		var checkpoint int64
		if err := db.Raw(`SELECT coalesce(max(stream_seq), 0) FROM "device-state".projection_affinity_bucket_checkpoints
			WHERE routing_version = ? AND bucket = ?`, affinity.RoutingVersion, bucket).Scan(&checkpoint).Error; err != nil {
			return false, err.Error()
		}
		cinfo, err := a.pub.ConsumerInfo(feed.Stream, feed.Durable)
		if err != nil {
			return false, err.Error()
		}
		if uint64(checkpoint) != binfo.State.LastSeq || cinfo.NumPending != 0 || cinfo.NumAckPending != 0 {
			return false, fmt.Sprintf("bucket %d checkpoint %d of %d, pending %d, ack pending %d",
				bucket, checkpoint, binfo.State.LastSeq, cinfo.NumPending, cinfo.NumAckPending)
		}
	}
	return true, ""
}

func (a *activationFixture) waitDrained(db *gorm.DB, within time.Duration) time.Duration {
	a.t.Helper()
	start := time.Now()
	var why string
	for time.Since(start) < within {
		var ok bool
		if ok, why = a.drained(db); ok {
			return time.Since(start)
		}
		time.Sleep(100 * time.Millisecond)
	}
	a.t.Fatalf("not drained after %s: %s", within, why)
	return 0
}

// projectionRows reads a projection table with the columns two databases cannot share (row
// ids and bookkeeping timestamps) removed, ordered by its natural key.
func projectionRows(t *testing.T, db *gorm.DB, table, order string) string {
	t.Helper()
	var rows []map[string]any
	require.NoError(t, db.Raw(`SELECT * FROM "device-state".`+table+` ORDER BY `+order).Scan(&rows).Error)
	for _, row := range rows {
		for _, column := range []string{"id", "created_at", "updated_at", "deleted_at"} {
			delete(row, column)
		}
	}
	out, err := json.MarshalIndent(rows, "", " ")
	require.NoError(t, err)
	return string(out)
}

// TestAffinityActivationCorrectnessGrading runs `on` pods over a seeded mixed workload with a pod
// stopped and a successor started part-way, then grades the run as the GKE A/B must: zero
// overlapping mutation intervals per key, an exact source-member disposition ledger, and parent and
// child state equal to a serial oracle after drain. The negative control below must fail the first.
func TestAffinityActivationCorrectnessGrading(t *testing.T) {
	a := newActivationFixture(t)
	super := a.f.Super(a.f.Instance)
	tenants := []string{"t-alpha", "t-beta", "t-gamma"}
	events := affinityWorkload(tenants, 20, 30)
	half := len(events) / 2

	podA, cancelA := context.WithCancel(t.Context())
	defer cancelA()
	podB, cancelB := context.WithCancel(t.Context())
	defer cancelB()
	first := a.startPod(podA)
	a.startPod(podB)

	start := time.Now()
	a.publish(events[:half])
	// Stop pod A part-way through the first half, as a rolling restart would.
	require.Eventually(t, func() bool {
		var n int64
		_ = super.Raw(`SELECT count(*) FROM "device-state".projection_affinity_source_dedup`).Scan(&n).Error
		return n > int64(half/3)
	}, time.Minute, 50*time.Millisecond)
	cancelA()
	first.stop()
	podC, cancelC := context.WithCancel(t.Context())
	defer cancelC()
	a.startPod(podC)
	a.publish(events[half:])
	elapsed := a.waitDrained(super, 3*time.Minute)
	t.Logf("drained %d source deliveries through two pods and a successor in %s (%.0f/s end to end, incl. publish)",
		len(events), time.Since(start).Round(time.Millisecond), float64(len(events))/time.Since(start).Seconds())
	_ = elapsed

	// 1. Zero overlapping mutation intervals for any key.
	overlaps, bodies := a.det.total()
	require.Positive(t, bodies)
	require.Zero(t, overlaps, "fenced writers overlapped on a bucket")

	// 2. The source-member disposition ledger is exact: every source sequence has exactly one
	// record, applied or disposed, and the applied ones are exactly the valid members.
	var valid, invalid int
	for _, ev := range events {
		if ev.valid {
			valid++
		} else {
			invalid++
		}
	}
	type ledgerRow struct {
		Seq  int64
		Kind string
	}
	var ledger []ledgerRow
	require.NoError(t, super.Raw(`
		SELECT source_seq AS seq, 'applied' AS kind FROM "device-state".projection_affinity_source_dedup
		UNION ALL
		SELECT source_seq, disposition FROM "device-state".projection_affinity_source_dispositions
		ORDER BY 1`).Scan(&ledger).Error)
	require.Len(t, ledger, len(events), "one ledger record per source member")
	kinds := map[string]int{}
	for i, row := range ledger {
		require.EqualValues(t, i+1, row.Seq, "source sequence %d has no single ledger record", i+1)
		want := "applied"
		if !events[i].valid {
			want = "invalid-member"
		}
		require.Equal(t, want, row.Kind, "source sequence %d", i+1)
		kinds[row.Kind]++
	}
	require.Equal(t, map[string]int{"applied": valid, "invalid-member": invalid}, kinds)

	// 3. Parent and child state equal the serial oracle: the legacy fold, one event at a time in
	// source order, on its own database.
	oracleDB := newParityPostgres(t)
	oracle := model.NewApi(&rdb.RdbManager{Database: oracleDB})
	for _, ev := range events {
		if !ev.valid {
			continue
		}
		event, err := resolvedevent.UnmarshalResolvedEvent(ev.body)
		require.NoError(t, err)
		update, err := processor.ProjectionUpdateForEvent(ev.tenant, event)
		require.NoError(t, err)
		require.NoError(t, oracle.MergeProjectionBatch(t.Context(), []model.ProjectionUpdate{update}))
	}
	for _, table := range []struct{ name, order string }{
		{"device_states", "tenant_id, device_token"},
		{"latest_measurements", "tenant_id, device_token, name"},
		{"dropped_measurements", "tenant_id, device_token, name, reason"},
	} {
		require.Equal(t, projectionRows(t, oracleDB, table.name, table.order), projectionRows(t, super, table.name, table.order),
			"%s differs from the serial oracle", table.name)
	}
}

// TestAffinityActivationNegativeControl adds one deliberately unfenced writer on the bucket the
// fenced owners are applying: the overlap detector must see it.
func TestAffinityActivationNegativeControl(t *testing.T) {
	a := newActivationFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a.startPod(ctx)
	a.startPod(ctx)

	tenant := "t-alpha"
	// Every device in one bucket, so the rogue and the owner contend for it.
	var devices []string
	target := -1
	for d := 0; len(devices) < 12; d++ {
		token := fmt.Sprintf("dev-%03d", d)
		bucket, err := affinity.Bucket(tenant, token)
		require.NoError(t, err)
		if target < 0 {
			target = bucket
		}
		if bucket == target {
			devices = append(devices, token)
		}
	}
	// The unfenced writer: the projection's own fold, through the runtime login, in a plain
	// transaction — no lease, no fence lock — on devices of the bucket the owners are writing.
	// A bucket durable cannot host it (MaxAckPending 1 serializes any two pullers, fenced or
	// not), so it is the shape the fence exists for: a write path routed around it.
	m, err := a.f.Serve(ctx)
	require.NoError(t, err)
	rogue := model.NewApi(m)
	go func() {
		at := time.Unix(1_700_000_000, 0).UTC()
		for i := 0; ctx.Err() == nil; i++ {
			device := devices[i%len(devices)]
			update, err := processor.ProjectionUpdateForEvent(tenant, &resolvedevent.ResolvedEvent{
				Source: "affinity-rogue", SourceDeviceToken: device, DeviceIncarnation: 1,
				OccurredTime: at, ProcessedTime: at, EventType: eventtype.Measurement,
				Payload: &resolvedevent.ResolvedMeasurementsPayload{Entries: []resolvedevent.ResolvedMeasurementsEntry{{
					OccurredTime: at, Entries: []resolvedevent.ResolvedMeasurementEntry{{Name: "rogue", Value: strconv.Itoa(i)}},
				}}},
			})
			if err != nil {
				return
			}
			_ = intervalFence{inner: unfencedFence{}, det: a.det, bucket: target}.MutateTenant(ctx, m.DB(ctx),
				affinity.Lease{}, tenant, func(tx *gorm.DB) error {
					return rogue.MergeProjectionBatchTx(tx.WithContext(core.WithTenant(ctx, tenant)), []model.ProjectionUpdate{update})
				})
		}
	}()

	base := time.Unix(1_800_000_000, 0).UTC()
	var events []sourceEvent
	for step := range 150 {
		for _, device := range devices {
			at := base.Add(time.Duration(step) * time.Second)
			body, err := resolvedevent.MarshalResolvedEvent(&resolvedevent.ResolvedEvent{
				Source: "affinity-negative", SourceDeviceToken: device, DeviceIncarnation: 1,
				OccurredTime: at, ProcessedTime: at, EventType: eventtype.Measurement,
				Payload: &resolvedevent.ResolvedMeasurementsPayload{Entries: []resolvedevent.ResolvedMeasurementsEntry{{
					OccurredTime: at, Entries: []resolvedevent.ResolvedMeasurementEntry{{Name: "temperature", Value: strconv.Itoa(step)}},
				}}},
			})
			require.NoError(t, err)
			events = append(events, sourceEvent{tenant: tenant, body: body, valid: true})
		}
	}
	a.publish(events)
	require.Eventually(t, func() bool {
		overlaps, _ := a.det.total()
		return overlaps > 0
	}, 2*time.Minute, 100*time.Millisecond, "the overlap detector never saw the unfenced writer")
	overlaps, bodies := a.det.total()
	t.Logf("negative control: %d overlapping intervals in %d mutation bodies", overlaps, bodies)
}

// TestAffinityGateActivatesOnABootstrappedInstance drives the production path: the gate's
// broker callback, with activateAffinity bound as newAffinityProjection binds it, on the area's
// own database and broker logins. Every check passes, the legacy state processors are not built,
// mutations are owner-routed, and a resolved event reaches the projection through the relay and
// a fenced bucket writer.
func TestAffinityGateActivatesOnABootstrappedInstance(t *testing.T) {
	ctx := t.Context()
	f := affinitytest.New(t)
	b := permtest.Start(t, f.Instance, permtest.WithProjectionFeeds(nil), permtest.WithOpenUser())
	plan, err := bootstrapJob(t, f, f.Owner, affinitytest.OwnerPassword, false)
	require.NoError(t, err)
	plan.broker.Infrastructure.Nats = b.AdminNatsConfiguration()
	require.NoError(t, plan.run(ctx))

	savedMS, savedRdb, savedApi, savedGate, savedRuntime := Microservice, RdbManager, Api, AffinityGate, AffinityRuntime
	savedState, savedSweep, savedDropped, savedRelay := StateMetrics, InactivitySweepMetrics, DroppedEvicted, AffinityRelayMetrics
	savedProcessors, savedOwners, savedDeletion := StateProcessors, OwnershipProcessor, DeletionProcessor
	savedWriter, savedOwnerReader, savedStop := InboundEventsWriter, OwnershipReader, stopStreamSharding
	t.Cleanup(func() {
		if AffinityRuntime != nil {
			AffinityRuntime.stop()
		}
		Microservice, RdbManager, Api, AffinityGate, AffinityRuntime = savedMS, savedRdb, savedApi, savedGate, savedRuntime
		StateMetrics, InactivitySweepMetrics, DroppedEvicted, AffinityRelayMetrics = savedState, savedSweep, savedDropped, savedRelay
		StateProcessors, OwnershipProcessor, DeletionProcessor = savedProcessors, savedOwners, savedDeletion
		InboundEventsWriter, OwnershipReader, stopStreamSharding = savedWriter, savedOwnerReader, savedStop
	})

	gate, m := gateManager(t, f)
	gate.activate = activateAffinity
	require.NoError(t, m.ExecuteInitialize(ctx))
	require.NoError(t, gate.afterRdb(ctx, m))
	AffinityGate, AffinityRuntime = gate, nil
	var icfg mscfg.InstanceConfiguration
	icfg.Infrastructure.Nats = b.NatsConfiguration("device-state")
	Microservice = &core.Microservice{InstanceId: f.Instance, FunctionalArea: affinity.Schema, InstanceConfiguration: icfg, Deployed: true}
	Microservice.UseMetricsRegistry(prometheus.NewRegistry())
	broker := messaging.NewNatsManager(Microservice, core.NewNoOpLifecycleCallbacks(), nil)
	require.NoError(t, broker.ExecuteInitialize(ctx))
	t.Cleanup(broker.Close)
	RdbManager, Api = m, model.NewApi(m)
	buildMetrics()
	require.NotNil(t, AffinityRelayMetrics)

	activated := make(chan error, 1)
	go func() { activated <- gate.components(broker) }()
	select {
	case err := <-activated:
		require.NoError(t, err)
	case <-time.After(45 * time.Second):
		t.Fatalf("activation did not return; broker violations: %v", b.Violations())
	}
	require.NotNil(t, AffinityRuntime)
	require.Empty(t, StateProcessors, "an `on` pod builds no legacy state processor")
	require.True(t, Api.AffinityMutationsEnabled())
	require.NotNil(t, OwnershipProcessor)
	require.NotNil(t, DeletionProcessor)

	AffinityRuntime.start(ctx)
	pub, err := b.ConnectOpen(t).JetStream()
	require.NoError(t, err)
	source := gate.topology.Sources[0]
	_, err = pub.Publish(strings.Replace(source.Filter, ".*.", ".t-alpha.", 1), parityMeasurement(t, "21.5"))
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		rows, err := Api.DeviceStatesByDeviceToken(core.WithTenant(ctx, "t-alpha"), []string{"sensor"})
		return err == nil && len(rows) == 1
	}, time.Minute, 100*time.Millisecond, "the event never reached the projection")
	b.RequireNoViolations(t)
}

// TestAffinityActivationThroughput (opt-in: DC_AFFINITY_BENCH=1) preloads a backlog, starts one
// `on` pod, and times the relay and the bucket writers separately, beside the round trips that
// bound them, so a local figure can be scaled to a cluster's latencies.
func TestAffinityActivationThroughput(t *testing.T) {
	if os.Getenv("DC_AFFINITY_BENCH") == "" {
		t.Skip("set DC_AFFINITY_BENCH=1 to run")
	}
	a := newActivationFixture(t)
	super := a.f.Super(a.f.Instance)
	events := affinityWorkload([]string{"t-alpha", "t-beta"}, 50, 30)
	a.publish(events)

	db := a.f.AsRuntime()
	start := time.Now()
	for range 200 {
		require.NoError(t, db.Exec("SELECT 1").Error)
	}
	pgRTT := time.Since(start) / 200
	start = time.Now()
	for range 200 {
		_, err := a.pub.StreamInfo(a.topology.Sources[0].Stream)
		require.NoError(t, err)
	}
	natsRTT := time.Since(start) / 200

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	start = time.Now()
	a.startPod(ctx)
	var relayed time.Duration
	for time.Since(start) < 10*time.Minute {
		var committed int64
		require.NoError(t, super.Raw(`SELECT coalesce(max(committed_seq), 0) FROM "device-state".projection_affinity_relay_progress`).
			Scan(&committed).Error)
		if relayed == 0 && committed == int64(len(events)) {
			relayed = time.Since(start)
		}
		if ok, _ := a.drained(super); ok {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	drained := time.Since(start)
	require.NotZero(t, relayed)
	t.Logf("round trips: PostgreSQL %s, NATS %s", pgRTT, natsRTT)
	t.Logf("relay: %d source deliveries in %s = %.0f/s (%.1f ms each)", len(events), relayed.Round(time.Millisecond),
		float64(len(events))/relayed.Seconds(), float64(relayed.Milliseconds())/float64(len(events)))
	t.Logf("relay + writers drained in %s = %.0f/s", drained.Round(time.Millisecond), float64(len(events))/drained.Seconds())
}

// TestAffinityFactHandoffReachesTheOwner: ownership facts consumed by a pod that owns no bucket
// are forwarded to each device's bucket owner and committed there — including while an owner
// has stopped and its buckets wait for the successor's claim — and a fact with no owner to take
// it is refused, never reported applied.
func TestAffinityFactHandoffReachesTheOwner(t *testing.T) {
	a := newActivationFixture(t)
	super := a.f.Super(a.f.Instance)
	tenant := "t-alpha"
	const devices = 40
	events := affinityWorkload([]string{tenant}, devices, 2)
	podA, cancelA := context.WithCancel(t.Context())
	defer cancelA()
	first := a.startPod(podA)
	podB, cancelB := context.WithCancel(t.Context())
	defer cancelB()
	second := a.startPod(podB)
	a.publish(events)
	a.waitDrained(super, 3*time.Minute)

	// The non-owner: no mutation is ever accepted locally, as on a pod that owns no bucket.
	m, err := a.f.Serve(t.Context())
	require.NoError(t, err)
	nonOwner := model.NewApi(m)
	nonOwner.SetAffinityMutation(func(context.Context, string, func(*gorm.DB) error) error {
		return model.ErrAffinityBucketUnowned
	})
	handoff := a.newHandoff(nonOwner)
	changed := time.Unix(1_900_000_000, 0).UTC()
	tctx := core.WithTenant(t.Context(), tenant)
	forward := func(device, anchor string) error {
		var index uint64
		_, err := fmt.Sscanf(device, "dev-%03d", &index)
		require.NoError(t, err)
		payload, err := dmproto.MarshalDeviceOwnershipChangedEvent(&contract.DeviceOwnershipChangedEvent{
			DeviceIncarnation: index + 1, // the incarnation affinityWorkload's events carry
			DeviceToken:       device, Anchors: []string{anchor}, ChangedTime: changed,
		})
		require.NoError(t, err)
		// What the ownership processor sees first on this pod, before it hands the fact off.
		require.ErrorIs(t, processor.ApplyHandedOffFact(tctx, nonOwner, processor.FactOwnership, payload), model.ErrAffinityBucketUnowned)
		return handoff.forward(tctx, messaging.Message{Value: payload}, processor.FactOwnership, tenant, device)
	}
	anchors := func() map[string]string {
		var rows []struct {
			DeviceToken  string
			ScopeAnchors string
		}
		require.NoError(t, super.Raw(`SELECT device_token, coalesce(scope_anchors::text, '') AS scope_anchors
			FROM "device-state".device_states WHERE tenant_id = ?`, tenant).Scan(&rows).Error)
		out := map[string]string{}
		for _, row := range rows {
			out[row.DeviceToken] = row.ScopeAnchors
		}
		return out
	}

	for d := range devices / 2 {
		require.NoError(t, forward(fmt.Sprintf("dev-%03d", d), "customer:cust-a"))
	}
	// Pod A stops: its buckets are unowned until B or the successor claims them. The handoff
	// waits through the gap instead of giving up.
	cancelA()
	first.stop()
	podC, cancelC := context.WithCancel(t.Context())
	defer cancelC()
	a.startPod(podC)
	for d := devices / 2; d < devices; d++ {
		require.NoError(t, forward(fmt.Sprintf("dev-%03d", d), "customer:cust-a"))
	}
	got := anchors()
	require.Len(t, got, devices)
	for device, value := range got {
		require.Contains(t, value, "customer:cust-a", "device %s never received its handed-off fact", device)
	}

	// Negative control: with no pod serving any bucket, a fact is refused after the wait — it
	// is deferred for redelivery, never acknowledged as applied.
	cancelB()
	second.stop()
	cancelC()
	time.Sleep(time.Second) // the successor's loops observe the cancellation and unsubscribe
	handoff.wait = 2 * time.Second
	require.Error(t, forward("dev-000", "customer:cust-b"))
	require.NotContains(t, anchors()["dev-000"], "customer:cust-b")
}
