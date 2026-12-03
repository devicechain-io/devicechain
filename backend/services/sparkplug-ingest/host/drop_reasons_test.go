// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package host

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-sparkplug-ingest/config"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newDrops() *prometheus.CounterVec {
	v := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "ingest_drops"}, []string{"reason"})
	for _, r := range DropReasons {
		v.WithLabelValues(r)
	}
	return v
}

// dropCounts reads every reason's series; a reason with no series reads 0 and so cannot hide a
// drop counted under the wrong label.
func dropCounts(v *prometheus.CounterVec) map[string]float64 {
	out := map[string]float64{}
	for _, r := range DropReasons {
		out[r] = testutil.ToFloat64(v.WithLabelValues(r))
	}
	return out
}

func reasonClient(t *testing.T, pub Publisher, failures prometheus.Counter, drops *prometheus.CounterVec) *Client {
	t.Helper()
	c := NewClient(config.SparkplugSource{Tenant: "acme", HostId: "h", AutoRegister: true, DeviceTypeToken: "sp-node"}, Broker{}, &fakeIngester{}, admitAllSamples{}, fixedNow,
		Metrics{IngestFailures: failures, IngestDrops: drops})
	if pub != nil {
		c.SetPublisher(pub)
	}
	return c
}

func expectOnly(t *testing.T, drops *prometheus.CounterVec, failures prometheus.Counter, reason string, n float64) {
	t.Helper()
	want := map[string]float64{}
	for _, r := range DropReasons {
		want[r] = 0
	}
	want[reason] = n
	assert.Equal(t, want, dropCounts(drops), "each drop must land on exactly its own reason")
	assert.Equal(t, n, testutil.ToFloat64(failures), "ingest_failures_total must still count every drop")
}

func TestAnIngestDropCountsOnExactlyItsReason(t *testing.T) {
	t.Run("backpressure", func(t *testing.T) {
		failures, drops := newFailures(), newDrops()
		refusal := fmt.Errorf("emit: %w", &messaging.BackpressureError{Stream: "s", Durable: "d", Ratio: 0.93})
		c := reasonClient(t, &refusingPublisher{err: refusal}, failures, drops)
		c.Connect()
		t.Cleanup(c.Stop)
		c.ingestSamples("g/n", oneSample())
		expectOnly(t, drops, failures, DropBackpressure, 1)
	})
	t.Run("unplaced", func(t *testing.T) {
		failures, drops := newFailures(), newDrops()
		refusal := fmt.Errorf("emit: %w", messaging.ErrUnplacedTenant)
		c := reasonClient(t, &refusingPublisher{err: refusal}, failures, drops)
		c.Connect()
		t.Cleanup(c.Stop)
		c.ingestSamples("g/n", oneSample())
		// failures=1, backpressure=0, unplaced=1: placement is not a reader being behind.
		expectOnly(t, drops, failures, DropUnplaced, 1)
		assert.Equal(t, 0.0, testutil.ToFloat64(drops.WithLabelValues(DropBackpressure)))
	})
	t.Run("retry_exhausted", func(t *testing.T) {
		failures, drops := newFailures(), newDrops()
		down := errors.New("down")
		pub := &scriptedPublisher{results: []error{down, down, down, down}}
		c := quietClientDrops(t, pub, failures, drops)
		c.ingestSamples("g/n", oneSample())
		// Wait on the reason series, not on failures: countDrop increments failures first and
		// the reason second, so a wait on failures alone can read between the two. Summing
		// every reason keeps a drop counted under the wrong label visible to expectOnly.
		require.Eventually(t, func() bool {
			total := 0.0
			for _, n := range dropCounts(drops) {
				total += n
			}
			return total == 1
		}, 15*time.Second, 5*time.Millisecond)
		expectOnly(t, drops, failures, DropRetryExhausted, 1)
	})
	t.Run("shutdown", func(t *testing.T) {
		failures, drops := newFailures(), newDrops()
		pub := &scriptedPublisher{results: []error{errors.New("down"), nil}}
		c := quietClientDrops(t, pub, failures, drops)
		c.ingestSamples("g/n", oneSample())
		stopWithin(t, c, 10*time.Second)
		expectOnly(t, drops, failures, DropShutdown, 1)
	})
	t.Run("no_publisher", func(t *testing.T) {
		failures, drops := newFailures(), newDrops()
		c := reasonClient(t, nil, failures, drops)
		c.ingestSamples("g/n", oneSample())
		expectOnly(t, drops, failures, DropNoPublisher, 1)
	})
	t.Run("queue_full", func(t *testing.T) {
		failures, drops := newFailures(), newDrops()
		c := quietClientDrops(t, &scriptedPublisher{}, failures, drops)
		full := make(chan *publishItem, 1)
		full <- &publishItem{onDrop: func(string, error) {}}
		c.retryMu.Lock()
		c.retryCh = full
		c.retryMu.Unlock()
		it := &publishItem{pub: &Publication{}, onDrop: func(string, error) {}}
		c.published(it, errors.New("down"))
		expectOnly(t, drops, failures, DropQueueFull, 1)
	})
}

func quietClientDrops(t *testing.T, pub Publisher, failures prometheus.Counter, drops *prometheus.CounterVec) *Client {
	t.Helper()
	c := reasonClient(t, pub, failures, drops)
	c.newClient = func(*mqtt.ClientOptions) mqtt.Client { return newFakeClient() }
	c.Connect()
	t.Cleanup(c.Stop)
	return c
}

// The prepare step's own retry loop (resolving the device) abandons through ingestWithRetry,
// a second counting site: it must carry the reason too.
func TestAFailedPrepareIsCountedAsRetryExhausted(t *testing.T) {
	failures, drops := newFailures(), newDrops()
	c := reasonClient(t, &scriptedPublisher{}, failures, drops)
	ok := c.ingestWithRetry(func(_ context.Context) error { return errors.New("dm down") }, func(string, error) {})
	assert.False(t, ok)
	expectOnly(t, drops, failures, DropRetryExhausted, 1)
}

func TestEveryDropReasonIsListed(t *testing.T) {
	assert.ElementsMatch(t, []string{"backpressure", "retry_exhausted", "queue_full", "shutdown", "no_publisher", "unplaced"}, DropReasons)
}
