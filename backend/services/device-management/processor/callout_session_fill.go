// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"
)

// How full the session-discriminator bucket is.
//
// The bucket is a State-tier KV bucket with a byte ceiling, and like every KV bucket it refuses a
// write that would cross it rather than evicting an older entry. A refused write here is a refused
// connect: a device connecting with a client id it has not used before cannot be recorded, so it is
// refused (callout_session_limited_total{reason="session_store_unavailable"}), and that is true of
// every device of every tenant at once. An id already recorded is admitted without a write (its
// last-seen refresh is best effort), so a full bucket refuses only ids it has not recorded and
// looks healthy to every device reconnecting on one it has.
//
// Nothing else reports its fill: the platform's stream sampler deliberately gives KV buckets the
// replication series only, because a Cache bucket is meant to sit near its ceiling. This bucket is
// not a cache, and it does not age out (an entry lives ten years, and a slot is released only by
// evicting the session it counts), so it only fills. The sampler below reads it, and the
// DeviceMqttSessionIndexNearFull alert fires on its ratio long before the refusals start.
//
// 🔑 A FULL BUCKET REFUSES; IT DOES NOT EVICT ANOTHER DEVICE'S ENTRY. Dropping the least recently
// seen device's entry to make room would release every slot it counts while their sessions stay at
// the broker, which is the one thing the bound may never do. Evicting those sessions first would
// make one device's connect remove another device's sessions, possibly another tenant's, and
// finding the oldest entry means reading the whole bucket on a connect. The ceiling is raised
// instead (see the alert's runbook entry).

// SessionIndexFillInterval is how often the bucket's fill is read, and sessionIndexFillTimeout how
// long one read may take.
const (
	SessionIndexFillInterval = 30 * time.Second
	sessionIndexFillTimeout  = 5 * time.Second
	// sessionIndexNearFull is where the sampler logs that the bucket is filling. The alert's own
	// threshold is the same.
	sessionIndexNearFull = 0.8
)

// sessionIndexStatusReader is the part of jetstream.KeyValue the sampler reads.
type sessionIndexStatusReader interface {
	Status(ctx context.Context) (jetstream.KeyValueStatus, error)
}

// errSessionIndexUnbounded is a bucket with no byte ceiling: it has no fill to report, and every
// bucket the platform creates has one, so it is reported as a failed sample rather than as empty.
var errSessionIndexUnbounded = errors.New("the MQTT session-discriminator bucket has no byte ceiling")

// sessionIndexFillRatio is the bucket's stored bytes over its byte ceiling.
func sessionIndexFillRatio(status jetstream.KeyValueStatus) (float64, error) {
	limit := status.Config().MaxBytes
	if limit <= 0 {
		return 0, errSessionIndexUnbounded
	}
	return float64(status.Bytes()) / float64(limit), nil
}

// SessionIndexFillSampler reads the bucket's fill every interval and publishes it on fill. A
// sample that cannot read the bucket is counted on failures and leaves fill at the last value it
// read.
type SessionIndexFillSampler struct {
	store    sessionIndexStatusReader
	fill     prometheus.Gauge
	failures prometheus.Counter
	// warned is whether the last sample was at or over sessionIndexNearFull, and failing whether
	// it could not read the bucket, so each is logged when it starts rather than every sample;
	// only the sampling goroutine touches them.
	warned  bool
	failing bool
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

// StartSessionIndexFillSampler starts sampling store every interval (SessionIndexFillInterval in
// production). fill and failures may be nil. Stop it before the broker connection closes.
func StartSessionIndexFillSampler(store sessionIndexStatusReader, fill prometheus.Gauge, failures prometheus.Counter,
	interval time.Duration) *SessionIndexFillSampler {
	ctx, cancel := context.WithCancel(context.Background())
	s := &SessionIndexFillSampler{store: store, fill: fill, failures: failures, cancel: cancel}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		t := time.NewTicker(interval)
		defer t.Stop()
		s.sample(ctx)
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.sample(ctx)
			}
		}
	}()
	return s
}

// Stop ends the sampling. A nil sampler is a no-op.
func (s *SessionIndexFillSampler) Stop() {
	if s == nil {
		return
	}
	s.cancel()
	s.wg.Wait()
}

// sample reads the bucket once.
func (s *SessionIndexFillSampler) sample(ctx context.Context) {
	rctx, cancel := context.WithTimeout(ctx, sessionIndexFillTimeout)
	defer cancel()
	status, err := s.store.Status(rctx)
	var ratio float64
	if err == nil {
		ratio, err = sessionIndexFillRatio(status)
	}
	if err != nil {
		if ctx.Err() != nil {
			return // stopping: not a failure of the bucket
		}
		if s.failures != nil {
			s.failures.Inc()
		}
		if !s.failing {
			s.failing = true
			log.Warn().Err(err).Msg("Could not read how full the MQTT session-discriminator bucket is; its fill stays at the last value read.")
		}
		return
	}
	if s.failing {
		s.failing = false
		log.Info().Msg("Reading how full the MQTT session-discriminator bucket is again.")
	}
	if s.fill != nil {
		s.fill.Set(ratio)
	}
	switch {
	case ratio >= sessionIndexNearFull && !s.warned:
		s.warned = true
		log.Warn().Float64("fill", ratio).
			Msg("The MQTT session-discriminator bucket is near its ceiling; once full, devices connecting with a client id they have not used before are refused.")
	case ratio < sessionIndexNearFull && s.warned:
		s.warned = false
		log.Info().Float64("fill", ratio).Msg("The MQTT session-discriminator bucket is back below its near-full threshold.")
	}
}
