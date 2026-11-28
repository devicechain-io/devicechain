// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fillStatus struct {
	jetstream.KeyValueStatus
	bytes uint64
	limit int64
}

func (s fillStatus) Bytes() uint64 { return s.bytes }
func (s fillStatus) Config() jetstream.KeyValueConfig {
	return jetstream.KeyValueConfig{MaxBytes: s.limit}
}

// fillStore answers Status from a queue of results, repeating the last one.
type fillStore struct {
	mu      sync.Mutex
	results []fillResult
	calls   int
}

type fillResult struct {
	status jetstream.KeyValueStatus
	err    error
}

func (f *fillStore) Status(context.Context) (jetstream.KeyValueStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.results[min(f.calls, len(f.results)-1)]
	f.calls++
	return r.status, r.err
}

func newFillSeries() (prometheus.Gauge, prometheus.Counter) {
	return prometheus.NewGauge(prometheus.GaugeOpts{Name: "fill"}),
		prometheus.NewCounter(prometheus.CounterOpts{Name: "failures"})
}

func TestSessionIndexFillRatio(t *testing.T) {
	r, err := sessionIndexFillRatio(fillStatus{bytes: 96 << 20, limit: 128 << 20})
	require.NoError(t, err)
	assert.Equal(t, 0.75, r)

	r, err = sessionIndexFillRatio(fillStatus{bytes: 128 << 20, limit: 128 << 20})
	require.NoError(t, err)
	assert.Equal(t, 1.0, r, "a full bucket reads 1, not 0")

	// A bucket with no ceiling has no fill: it is a failed sample, never an empty bucket.
	for _, limit := range []int64{0, -1} {
		_, err = sessionIndexFillRatio(fillStatus{bytes: 5, limit: limit})
		assert.ErrorIs(t, err, errSessionIndexUnbounded, "limit %d", limit)
	}
}

func TestSessionIndexFillSamplerSample(t *testing.T) {
	store := &fillStore{results: []fillResult{
		{status: fillStatus{bytes: 64 << 20, limit: 128 << 20}},
		{err: errors.New("broker unreachable")},
		{status: fillStatus{bytes: 7, limit: 0}},
		{status: fillStatus{bytes: 120 << 20, limit: 128 << 20}},
		{status: fillStatus{bytes: 32 << 20, limit: 128 << 20}},
	}}
	fill, failures := newFillSeries()
	s := &SessionIndexFillSampler{store: store, fill: fill, failures: failures}
	ctx := context.Background()

	s.sample(ctx)
	assert.Equal(t, 0.5, testutil.ToFloat64(fill))
	assert.Zero(t, testutil.ToFloat64(failures))
	assert.False(t, s.warned)

	// A sample that cannot read the bucket counts a failure and keeps the last value read, so a
	// sampler that stopped reading does not report an empty bucket and clear the alert.
	s.sample(ctx)
	assert.Equal(t, 0.5, testutil.ToFloat64(fill))
	assert.Equal(t, 1.0, testutil.ToFloat64(failures))
	assert.True(t, s.failing)

	s.sample(ctx) // unbounded: also a failure, not a zero
	assert.Equal(t, 0.5, testutil.ToFloat64(fill))
	assert.Equal(t, 2.0, testutil.ToFloat64(failures))

	s.sample(ctx)
	assert.InDelta(t, 120.0/128.0, testutil.ToFloat64(fill), 1e-9)
	assert.Equal(t, 2.0, testutil.ToFloat64(failures))
	assert.False(t, s.failing, "a good read ends the failing state")
	assert.True(t, s.warned, "over the near-full line")

	s.sample(ctx)
	assert.Equal(t, 0.25, testutil.ToFloat64(fill))
	assert.False(t, s.warned, "back under the line")
}

func TestSessionIndexFillSamplerStoppingIsNotAFailure(t *testing.T) {
	store := &fillStore{results: []fillResult{{err: context.Canceled}}}
	fill, failures := newFillSeries()
	s := &SessionIndexFillSampler{store: store, fill: fill, failures: failures}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s.sample(ctx)
	assert.Zero(t, testutil.ToFloat64(failures))
	// Negative control: the same error on a live context is a failure, so the assertion above is
	// about the stop and not about this error.
	s.sample(context.Background())
	assert.Equal(t, 1.0, testutil.ToFloat64(failures))
}

func TestStartSessionIndexFillSamplerSamplesUntilStopped(t *testing.T) {
	store := &fillStore{results: []fillResult{{status: fillStatus{bytes: 1 << 20, limit: 4 << 20}}}}
	fill, failures := newFillSeries()
	s := StartSessionIndexFillSampler(store, fill, failures, time.Millisecond)
	// It samples at once, not one interval later.
	require.Eventually(t, func() bool { return testutil.ToFloat64(fill) == 0.25 }, 5*time.Second, time.Millisecond)
	require.Eventually(t, func() bool {
		store.mu.Lock()
		defer store.mu.Unlock()
		return store.calls >= 3
	}, 5*time.Second, time.Millisecond, "it keeps sampling on the interval")
	s.Stop()
	store.mu.Lock()
	after := store.calls
	store.mu.Unlock()
	time.Sleep(20 * time.Millisecond)
	store.mu.Lock()
	defer store.mu.Unlock()
	assert.Equal(t, after, store.calls, "no sample after Stop returns")

	var nilSampler *SessionIndexFillSampler
	nilSampler.Stop() // a nil sampler is a no-op
}

func TestStartSessionIndexFillSamplerSamplesAtOnce(t *testing.T) {
	store := &fillStore{results: []fillResult{{status: fillStatus{bytes: 3 << 20, limit: 4 << 20}}}}
	fill, failures := newFillSeries()
	// An interval far longer than the test: the value can only come from the sample taken at start.
	s := StartSessionIndexFillSampler(store, fill, failures, time.Hour)
	defer s.Stop()
	require.Eventually(t, func() bool { return testutil.ToFloat64(fill) == 0.75 }, 5*time.Second, time.Millisecond)
}

func TestSessionIndexFillSamplerNilSeries(t *testing.T) {
	store := &fillStore{results: []fillResult{
		{status: fillStatus{bytes: 1, limit: 2}},
		{err: errors.New("down")},
	}}
	s := &SessionIndexFillSampler{store: store}
	s.sample(context.Background())
	s.sample(context.Background())
}
