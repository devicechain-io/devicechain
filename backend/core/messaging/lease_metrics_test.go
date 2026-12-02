// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	nats "github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

// These tests read the lease series the way Prometheus does — gathered from the
// service's registry — against a real embedded JetStream server, with each replica
// on its own connection and its own registry, as two pods are. Every verdict reads
// BOTH the series that should have moved and the ones that must not have, because
// the defects worth catching here are misattributions (a standby counted as an
// owner, a crash counted as a clean handover, a loss counted as nothing), and a test
// that read only the moved series would pass every one of them.

// meteredReplica attaches lease metrics on a fresh registry to a manager built by
// newManagerOn, the way NewNatsManager builds them for a real service.
func meteredReplica(t *testing.T, b *outageBroker) (*NatsManager, *prometheus.Registry) {
	t.Helper()
	nmgr := newManagerOn(t, b)
	reg := prometheus.NewRegistry()
	nmgr.Microservice.UseMetricsRegistry(reg)
	nmgr.metrics = newStreamMetrics(nmgr.Microservice)
	return nmgr, reg
}

// leaseSeries returns the value of one series by name suffix and labels, and whether it
// is exported at all (absent is not the same as 0: pre-registration is under test).
func leaseSeries(t *testing.T, reg *prometheus.Registry, name string, labels map[string]string) (float64, bool) {
	t.Helper()
	families, err := reg.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	full := "devicechain_area_" + name
	for _, f := range families {
		if f.GetName() != full {
			continue
		}
		for _, m := range f.GetMetric() {
			if matchLabels(m, labels) {
				if f.GetType() == dto.MetricType_COUNTER {
					return m.GetCounter().GetValue(), true
				}
				return m.GetGauge().GetValue(), true
			}
		}
	}
	return 0, false
}

func matchLabels(m *dto.Metric, want map[string]string) bool {
	got := map[string]string{}
	for _, lp := range m.GetLabel() {
		got[lp.GetName()] = lp.GetValue()
	}
	if len(got) != len(want) {
		return false
	}
	for k, v := range want {
		if got[k] != v {
			return false
		}
	}
	return true
}

// mustSeries asserts one series is exported with the wanted value.
func mustSeries(t *testing.T, who string, reg *prometheus.Registry, name string, labels map[string]string, want float64) {
	t.Helper()
	got, ok := leaseSeries(t, reg, name, labels)
	if !ok {
		t.Errorf("%s: %s %v is not exported (every series of a known lease family must exist from its first request)", who, name, labels)
		return
	}
	if got != want {
		t.Errorf("%s: %s %v = %v, want %v", who, name, labels, got, want)
	}
}

func lbl(lease string, kv ...string) map[string]string {
	m := map[string]string{"lease": lease}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return m
}

// TestLeaseLabelIsBounded pins the label vocabulary: a per-object partition never
// becomes a series of its own, and a fixed partition keeps its name.
func TestLeaseLabelIsBounded(t *testing.T) {
	for partition, want := range map[string]string{
		"sparkplug":                       "sparkplug",
		"lwm2m":                           "lwm2m",
		"resolved-events-g3":              "resolved-events-g3",
		"singleton":                       "singleton",
		"detect:tenant-1":                 "detect:tenant-1",
		"event-sources:mqtt:src-1":        "event-sources:mqtt",
		"event-sources:mqtt:a:b:c":        "event-sources:mqtt",
		"event-sources:mqtt:9f1c-uuid-ab": "event-sources:mqtt",
	} {
		if got := leaseLabel(partition); got != want {
			t.Errorf("leaseLabel(%q) = %q, want %q", partition, got, want)
		}
	}
}

// TestLeaseMetricsStandbyContentionIsNotOwnership: a standby refused because another
// replica holds the partition counts a standby refusal and NOTHING else — no
// acquisition, no error, nothing held — while the owner counts one acquisition and
// holds one. Every series of the family exists on the standby from its first request.
func TestLeaseMetricsStandbyContentionIsNotOwnership(t *testing.T) {
	_, b := newJetStreamToggleManager(t)
	owner, ownerReg := meteredReplica(t, b)
	standby, standbyReg := meteredReplica(t, b)
	const partition, label = "event-sources:mqtt:source-7", "event-sources:mqtt"

	odl, err := owner.NewDistributedLease(DefaultLeaseTTL)
	if err != nil {
		t.Fatal(err)
	}
	sdl, err := standby.NewDistributedLease(DefaultLeaseTTL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := odl.Acquire(partition); err != nil {
		t.Fatalf("owner Acquire: %v", err)
	}
	for i := 0; i < 3; i++ {
		if _, err := sdl.Acquire(partition); !errors.Is(err, ErrLeaseHeld) {
			t.Fatalf("standby Acquire #%d = %v, want ErrLeaseHeld", i+1, err)
		}
	}

	mustSeries(t, "standby", standbyReg, "lease_standby_refusals_total", lbl(label), 3)
	mustSeries(t, "standby", standbyReg, "lease_acquisitions_total", lbl(label, "handover", "clean"), 0)
	mustSeries(t, "standby", standbyReg, "lease_acquisitions_total", lbl(label, "handover", "unclean"), 0)
	mustSeries(t, "standby", standbyReg, "lease_acquire_errors_total", lbl(label), 0)
	mustSeries(t, "standby", standbyReg, "lease_held", lbl(label), 0)
	mustSeries(t, "standby", standbyReg, "lease_renew_failures_total", lbl(label), 0)
	mustSeries(t, "standby", standbyReg, "lease_ownership_lost_total", lbl(label, "cause", "expired"), 0)
	mustSeries(t, "standby", standbyReg, "lease_ownership_lost_total", lbl(label, "cause", "displaced"), 0)
	for _, r := range []string{"released", "not_held", "unconfirmed", "withheld"} {
		mustSeries(t, "standby", standbyReg, "lease_releases_total", lbl(label, "result", r), 0)
	}

	// Never held before: no release on record, so the owner's first term is unclean.
	mustSeries(t, "owner", ownerReg, "lease_acquisitions_total", lbl(label, "handover", "unclean"), 1)
	mustSeries(t, "owner", ownerReg, "lease_acquisitions_total", lbl(label, "handover", "clean"), 0)
	mustSeries(t, "owner", ownerReg, "lease_standby_refusals_total", lbl(label), 0)
	mustSeries(t, "owner", ownerReg, "lease_held", lbl(label), 1)

	// The source id never reaches a label value.
	families, err := standbyReg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range families {
		for _, m := range f.GetMetric() {
			for _, lp := range m.GetLabel() {
				if strings.Contains(lp.GetValue(), "source-7") {
					t.Errorf("%s carries the per-source partition in label %s=%q", f.GetName(), lp.GetName(), lp.GetValue())
				}
			}
		}
	}
}

// TestLeaseMetricsCleanReleaseIsACleanHandover: a release that lands is counted as
// released, is NOT a loss of ownership (the holder watch sees the release's own delete
// and must not read it as being displaced), and the successor counts a clean handover.
func TestLeaseMetricsCleanReleaseIsACleanHandover(t *testing.T) {
	_, b := newJetStreamToggleManager(t)
	first, firstReg := meteredReplica(t, b)
	second, secondReg := meteredReplica(t, b)
	const partition = "sparkplug"

	fdl, err := first.NewDistributedLease(DefaultLeaseTTL)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := fdl.Acquire(partition)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	holder, err := lease.WatchHolder(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := lease.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	// Wait for the watch to deliver the release's own delete, so the verdict below is
	// read after the event that must not count, not before it.
	select {
	case <-holder.Lost():
	case <-time.After(5 * time.Second):
		t.Fatal("the holder watch never saw the release's delete")
	}

	mustSeries(t, "first", firstReg, "lease_releases_total", lbl(partition, "result", "released"), 1)
	mustSeries(t, "first", firstReg, "lease_ownership_lost_total", lbl(partition, "cause", "displaced"), 0)
	mustSeries(t, "first", firstReg, "lease_ownership_lost_total", lbl(partition, "cause", "expired"), 0)
	mustSeries(t, "first", firstReg, "lease_held", lbl(partition), 0)

	sdl, err := second.NewDistributedLease(DefaultLeaseTTL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sdl.Acquire(partition); err != nil {
		t.Fatalf("successor Acquire: %v", err)
	}
	mustSeries(t, "successor", secondReg, "lease_acquisitions_total", lbl(partition, "handover", "clean"), 1)
	mustSeries(t, "successor", secondReg, "lease_acquisitions_total", lbl(partition, "handover", "unclean"), 0)
	mustSeries(t, "successor", secondReg, "lease_held", lbl(partition), 1)
}

// TestLeaseMetricsCrashReplacementIsUnclean: an owner that stops without releasing —
// a crash — leaves its entry to expire, and the successor counts an UNCLEAN handover.
// This is the counterpart of the clean-release test above: the two differ only in
// whether the release happened, and each must land on its own side.
func TestLeaseMetricsCrashReplacementIsUnclean(t *testing.T) {
	_, b := newJetStreamToggleManager(t)
	crashed, crashedReg := meteredReplica(t, b)
	successor, successorReg := meteredReplica(t, b)
	const partition, ttl = "lwm2m", time.Second

	cdl, err := crashed.NewDistributedLease(ttl)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cdl.Acquire(partition); err != nil {
		t.Fatal(err)
	}
	mustSeries(t, "crashed owner", crashedReg, "lease_held", lbl(partition), 1)

	sdl, err := successor.NewDistributedLease(ttl)
	if err != nil {
		t.Fatal(err)
	}
	// The crashed owner never renews again. Its entry ages out on the bucket TTL.
	deadline := time.Now().Add(10 * time.Second)
	for {
		_, err := sdl.Acquire(partition)
		if err == nil {
			break
		}
		if !errors.Is(err, ErrLeaseHeld) || time.Now().After(deadline) {
			t.Fatalf("successor Acquire: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	mustSeries(t, "successor", successorReg, "lease_acquisitions_total", lbl(partition, "handover", "unclean"), 1)
	mustSeries(t, "successor", successorReg, "lease_acquisitions_total", lbl(partition, "handover", "clean"), 0)
	mustSeries(t, "successor", successorReg, "lease_acquire_errors_total", lbl(partition), 0)
	// The crashed replica's own gauge, read at scrape time, no longer claims the
	// partition once its window has closed, though nothing on it ran to say so.
	mustSeries(t, "crashed owner", crashedReg, "lease_held", lbl(partition), 0)
}

// flakyUpdateKV refuses every renewal (Update) while failing is set, as a broker that
// does not answer does, and passes everything else through.
type flakyUpdateKV struct {
	nats.KeyValue
	failing atomic.Bool
}

func (k *flakyUpdateKV) Update(key string, value []byte, last uint64) (uint64, error) {
	if k.failing.Load() {
		return 0, nats.ErrTimeout
	}
	return k.KeyValue.Update(key, value, last)
}

// flakyLease acquires partition through a flakyUpdateKV on a metered replica.
func flakyLease(t *testing.T, ttl time.Duration, partition string) (*Lease, *flakyUpdateKV, *prometheus.Registry) {
	t.Helper()
	_, b := newJetStreamToggleManager(t)
	nmgr, reg := meteredReplica(t, b)
	dl, err := nmgr.NewDistributedLease(ttl)
	if err != nil {
		t.Fatal(err)
	}
	flaky := &flakyUpdateKV{KeyValue: dl.kv}
	dl.kv = flaky
	lease, err := dl.Acquire(partition)
	if err != nil {
		t.Fatal(err)
	}
	return lease, flaky, reg
}

// TestLeaseMetricsTransientRenewalFailureIsNotALoss: renewals that fail for less than
// the validity window are counted as renewal failures and nothing more — the owner
// still holds the partition and no loss is recorded.
func TestLeaseMetricsTransientRenewalFailureIsNotALoss(t *testing.T) {
	const partition, ttl = "sparkplug", 3 * time.Second
	lease, flaky, reg := flakyLease(t, ttl, partition)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- lease.KeepAlive(ctx, 100*time.Millisecond) }()

	flaky.failing.Store(true)
	time.Sleep(600 * time.Millisecond) // several failed ticks, well inside the 3s window
	flaky.failing.Store(false)
	time.Sleep(400 * time.Millisecond) // renewals land again
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("KeepAlive returned %v across a transient failure, want nil", err)
	}

	if got, ok := leaseSeries(t, reg, "lease_renew_failures_total", lbl(partition)); !ok || got < 2 {
		t.Errorf("lease_renew_failures_total = %v (exported %v), want at least 2 failed ticks counted", got, ok)
	}
	mustSeries(t, "owner", reg, "lease_ownership_lost_total", lbl(partition, "cause", "expired"), 0)
	mustSeries(t, "owner", reg, "lease_ownership_lost_total", lbl(partition, "cause", "displaced"), 0)
	mustSeries(t, "owner", reg, "lease_held", lbl(partition), 1)
}

// TestLeaseMetricsTTLLossIsCountedOnce: renewals that keep failing past the validity
// window end the term as an expired loss — counted ONCE, though KeepAlive returning
// and the release that follows both see it — and the held gauge drops.
func TestLeaseMetricsTTLLossIsCountedOnce(t *testing.T) {
	const partition, ttl = "resolved-events-g2", time.Second
	lease, flaky, reg := flakyLease(t, ttl, partition)

	flaky.failing.Store(true)
	done := make(chan error, 1)
	go func() { done <- lease.KeepAlive(context.Background(), 100*time.Millisecond) }()
	select {
	case err := <-done:
		if !errors.Is(err, ErrNotHolder) {
			t.Fatalf("KeepAlive = %v, want ErrNotHolder once the window closed", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("KeepAlive did not report the loss")
	}
	// KeepAlive's own report, read BEFORE the release: the release would count an
	// expired window too, and reading only after it would let KeepAlive's report go
	// missing unseen.
	mustSeries(t, "owner", reg, "lease_ownership_lost_total", lbl(partition, "cause", "expired"), 1)
	// The self-eviction path the operators follow: release after the loss. It must not
	// count the loss a second time.
	_ = lease.Release()

	mustSeries(t, "owner", reg, "lease_ownership_lost_total", lbl(partition, "cause", "expired"), 1)
	mustSeries(t, "owner", reg, "lease_ownership_lost_total", lbl(partition, "cause", "displaced"), 0)
	mustSeries(t, "owner", reg, "lease_held", lbl(partition), 0)
	if got, _ := leaseSeries(t, reg, "lease_renew_failures_total", lbl(partition)); got < 1 {
		t.Errorf("lease_renew_failures_total = %v, want the failed renewals counted", got)
	}
}

// TestLeaseMetricsLossNoticedByTheTermIsCounted: a term that sees Held go false
// between KeepAlive ticks tears down and releases before KeepAlive can report the
// expiry. That is still a loss, not an ordinary release.
func TestLeaseMetricsLossNoticedByTheTermIsCounted(t *testing.T) {
	const partition = "sparkplug"
	lease, _, reg := flakyLease(t, DefaultLeaseTTL, partition)
	lease.mu.Lock()
	lease.lastRenew = time.Now().Add(-2 * DefaultLeaseTTL) // the window has closed
	lease.mu.Unlock()
	_ = lease.Release()
	mustSeries(t, "owner", reg, "lease_ownership_lost_total", lbl(partition, "cause", "expired"), 1)
	mustSeries(t, "owner", reg, "lease_held", lbl(partition), 0)
}

// TestLeaseMetricsDisplacementIsALoss: the holder watch seeing another owner's write
// over our entry is a loss of ownership, cause displaced, counted once.
func TestLeaseMetricsDisplacementIsALoss(t *testing.T) {
	const partition = "lwm2m"
	lease, flaky, reg := flakyLease(t, DefaultLeaseTTL, partition)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	holder, err := lease.WatchHolder(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := flaky.Put(kvKey(partition), []byte("another-owner")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-holder.Lost():
	case <-time.After(5 * time.Second):
		t.Fatal("the holder watch never saw the foreign write")
	}
	mustSeries(t, "owner", reg, "lease_ownership_lost_total", lbl(partition, "cause", "displaced"), 1)
	mustSeries(t, "owner", reg, "lease_ownership_lost_total", lbl(partition, "cause", "expired"), 0)
	mustSeries(t, "owner", reg, "lease_held", lbl(partition), 0)
	// A release after it is not a second loss, and it finds nothing of ours to delete:
	// it must not be reported as a release that landed.
	if err := lease.Release(); !errors.Is(err, ErrNotHolder) {
		t.Fatalf("Release after displacement = %v, want ErrNotHolder", err)
	}
	mustSeries(t, "owner", reg, "lease_ownership_lost_total", lbl(partition, "cause", "displaced"), 1)
	mustSeries(t, "owner", reg, "lease_ownership_lost_total", lbl(partition, "cause", "expired"), 0)
	mustSeries(t, "owner", reg, "lease_releases_total", lbl(partition, "result", "not_held"), 1)
	mustSeries(t, "owner", reg, "lease_releases_total", lbl(partition, "result", "released"), 0)
}

// TestLeaseMetricsUnconfirmedReleaseIsNotALandedRelease: a release the broker does not
// answer leaves the entry to expire, so the successor's handover will be unclean; it is
// counted as unconfirmed, never as released.
func TestLeaseMetricsUnconfirmedReleaseIsNotALandedRelease(t *testing.T) {
	_, b := newJetStreamToggleManager(t)
	nmgr, reg := meteredReplica(t, b)
	dl, err := nmgr.NewDistributedLease(DefaultLeaseTTL)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := dl.Acquire("sparkplug")
	if err != nil {
		t.Fatal(err)
	}
	jetStreamOff(t, b)
	if err := lease.Release(); err == nil || errors.Is(err, ErrNotHolder) {
		t.Fatalf("Release with JetStream down = %v, want the broker's error", err)
	}
	mustSeries(t, "owner", reg, "lease_releases_total", lbl("sparkplug", "result", "unconfirmed"), 1)
	mustSeries(t, "owner", reg, "lease_releases_total", lbl("sparkplug", "result", "released"), 0)
	mustSeries(t, "owner", reg, "lease_releases_total", lbl("sparkplug", "result", "not_held"), 0)
	mustSeries(t, "owner", reg, "lease_ownership_lost_total", lbl("sparkplug", "cause", "expired"), 0)
	mustSeries(t, "owner", reg, "lease_held", lbl("sparkplug"), 0)
}

// TestLeaseMetricsBrokerErrorIsNotStandby: a request the broker cannot serve is an
// acquire error, never a standby refusal and never ownership.
func TestLeaseMetricsBrokerErrorIsNotStandby(t *testing.T) {
	_, b := newJetStreamToggleManager(t)
	nmgr, reg := meteredReplica(t, b)
	dl, err := nmgr.NewDistributedLease(DefaultLeaseTTL)
	if err != nil {
		t.Fatal(err)
	}
	jetStreamOff(t, b)
	if _, err := dl.Acquire("sparkplug"); err == nil || errors.Is(err, ErrLeaseHeld) {
		t.Fatalf("Acquire with JetStream down = %v, want a broker error", err)
	}
	mustSeries(t, "replica", reg, "lease_acquire_errors_total", lbl("sparkplug"), 1)
	mustSeries(t, "replica", reg, "lease_standby_refusals_total", lbl("sparkplug"), 0)
	mustSeries(t, "replica", reg, "lease_acquisitions_total", lbl("sparkplug", "handover", "unclean"), 0)
	mustSeries(t, "replica", reg, "lease_held", lbl("sparkplug"), 0)
}

// TestAWithheldLeaseIsLeftToExpire: Withhold gives the lease up here without writing
// anything, so the entry stands until it expires and the successor's handover is
// unclean. It is counted as withheld — not as released, and not as a loss.
func TestAWithheldLeaseIsLeftToExpire(t *testing.T) {
	_, b := newJetStreamToggleManager(t)
	nmgr, reg := meteredReplica(t, b)
	dl, err := nmgr.NewDistributedLease(2 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	const partition = "detect:withheld"
	lease, err := dl.Acquire(partition)
	if err != nil {
		t.Fatal(err)
	}
	lease.Withhold()
	lease.Withhold() // idempotent
	if lease.stillValid() {
		t.Fatal("a withheld lease still reports itself valid")
	}
	if _, err := dl.Acquire(partition); !errors.Is(err, ErrLeaseHeld) {
		t.Fatalf("Acquire right after Withhold = %v, want ErrLeaseHeld: the entry must stand until it expires", err)
	}
	mustSeries(t, "owner", reg, "lease_releases_total", lbl(partition, "result", "withheld"), 1)
	mustSeries(t, "owner", reg, "lease_releases_total", lbl(partition, "result", "released"), 0)
	mustSeries(t, "owner", reg, "lease_ownership_lost_total", lbl(partition, "cause", "expired"), 0)
	mustSeries(t, "owner", reg, "lease_held", lbl(partition), 0)

	var next *Lease
	waitFor(t, "the withheld entry to expire", func() bool {
		next, err = dl.Acquire(partition)
		return err == nil
	})
	if next.HandoverClean() {
		t.Fatal("the successor of a withheld lease was handed a clean handover")
	}
}
