// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/devicechain-io/dc-device-state/affinity"
	"github.com/devicechain-io/dc-device-state/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

const (
	affinityLeaseTTL   = 30 * time.Second
	affinityPullWait   = 250 * time.Millisecond
	affinityRetryDelay = 500 * time.Millisecond
	// affinityTrimEvery and affinityTrimAfter pace the trim of a bucket feed below its
	// checkpoint: whichever comes first, applied deliveries or elapsed time.
	affinityTrimEvery = 1024
	affinityTrimAfter = 5 * time.Second
)

type affinityBucketMutation struct {
	ctx    context.Context
	tenant string
	run    func(*gorm.DB) error
	result chan error
}

type affinityBucketQueue struct {
	mutations chan affinityBucketMutation
	closed    chan struct{}
}

type affinityBucketWorker struct {
	writer  affinityBucketWriter
	handoff *affinityHandoff
	fence   *affinity.Fence
	mu      sync.RWMutex
	queue   *affinityBucketQueue
}

type affinityBucketWorkers struct {
	owner   string
	buckets [affinity.BucketCount]affinityBucketWorker
}

// answerHandoffs makes every bucket this pod serves answer device-fact handoffs (affinity_handoff.go).
func (w *affinityBucketWorkers) answerHandoffs(h *affinityHandoff) {
	for bucket := range w.buckets {
		w.buckets[bucket].handoff = h
	}
}

func newAffinityBucketWorkers(ctx context.Context, api *model.Api, instance, legacy string, topology affinity.RelayTopology,
	js nats.JetStreamContext) (*affinityBucketWorkers, error) {
	if err := messaging.VerifyProjectionFeeds(ctx, js, topology.Sources, topology.Buckets); err != nil {
		return nil, err
	}
	if len(topology.Buckets) != affinity.BucketCount {
		return nil, fmt.Errorf("affinity topology has %d bucket feeds", len(topology.Buckets))
	}
	fence, err := affinity.NewFence(instance)
	if err != nil {
		return nil, err
	}
	if err := fence.RequireExclusion(legacy); err != nil {
		return nil, err
	}
	workers := &affinityBucketWorkers{owner: rand.Text()}
	for bucket, feed := range topology.Buckets {
		info, err := js.StreamInfo(feed.Stream, nats.Context(ctx))
		if err != nil {
			return nil, err
		}
		workers.buckets[bucket].writer = affinityBucketWriter{api: api, fence: fence, js: js, feed: feed, created: info.Created}
		workers.buckets[bucket].fence = fence
	}
	return workers, nil
}

// run owns the lifetime of all local work. Cancellation stops new pulls,
// waits for mutation transactions to return and releases the leases.
func (w *affinityBucketWorkers) run(ctx context.Context) {
	var done sync.WaitGroup
	for bucket := range w.buckets {
		done.Go(func() { w.buckets[bucket].run(ctx, w.owner, bucket) })
	}
	done.Wait()
}

func (w *affinityBucketWorkers) mutateDevice(ctx context.Context, device string, run func(*gorm.DB) error) error {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return core.ErrNoTenant
	}
	bucket, err := affinity.Bucket(tenant, device)
	if err != nil {
		return err
	}
	worker := &w.buckets[bucket]
	worker.mu.RLock()
	queue := worker.queue
	worker.mu.RUnlock()
	if queue == nil {
		return model.ErrAffinityBucketUnowned
	}
	mutation := affinityBucketMutation{ctx: ctx, tenant: tenant, run: run, result: make(chan error, 1)}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-queue.closed:
		return model.ErrAffinityBucketUnowned
	case queue.mutations <- mutation:
		// The owner has accepted this function. Its caller's captured state
		// cannot be returned until the transaction and function have ended.
		return <-mutation.result
	}
}

func (w *affinityBucketWorker) run(ctx context.Context, owner string, bucket int) {
	db := w.writer.api.RDB.DB(ctx)
	for ctx.Err() == nil {
		claimCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		lease, err := w.fence.Claim(claimCtx, db, owner, affinity.RoutingVersion, bucket, affinityLeaseTTL)
		cancel()
		if err == nil {
			err = w.serve(ctx, lease)
			releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			releaseErr := w.fence.Release(releaseCtx, db, lease)
			cancel()
			if releaseErr != nil && !errors.Is(releaseErr, affinity.ErrStaleLease) {
				log.Warn().Err(releaseErr).Int("bucket", bucket).Msg("Unable to release projection bucket lease")
			}
		}
		if err != nil && ctx.Err() == nil && !errors.Is(err, affinity.ErrBucketHeld) {
			log.Warn().Err(err).Int("bucket", bucket).Msg("Projection bucket stopped pulling")
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(affinityRetryDelay):
		}
	}
}

func (w *affinityBucketWorker) serve(ctx context.Context, lease affinity.Lease) error {
	feed := w.writer.feed
	sub, err := w.writer.js.PullSubscribe(feed.Filter, feed.Durable, nats.Bind(feed.Stream, feed.Durable))
	if err != nil {
		return err
	}
	defer func() { _ = sub.Unsubscribe() }()
	queue := &affinityBucketQueue{mutations: make(chan affinityBucketMutation), closed: make(chan struct{})}
	w.mu.Lock()
	w.queue = queue
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		w.queue = nil
		close(queue.closed)
		w.mu.Unlock()
	}()
	if w.handoff != nil {
		// Answered only while the queue is open: a fact sent after this bucket is given up finds
		// no responder (or the successor), never a closed queue.
		handoffs, err := w.handoff.answer(ctx, lease.Bucket)
		if err != nil {
			return err
		}
		defer func() { _ = handoffs.Unsubscribe() }()
	}

	renewAt := time.Now().Add(affinityLeaseTTL / 3)
	trim := affinityBucketTrim{feed: feed, js: w.writer.js, at: time.Now()}
	for ctx.Err() == nil {
		if time.Now().After(renewAt) {
			renewCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			_, err := w.fence.Renew(renewCtx, w.writer.api.RDB.DB(renewCtx), lease, affinityLeaseTTL)
			cancel()
			if err != nil {
				return err
			}
			renewAt = time.Now().Add(affinityLeaseTTL / 3)
		}

		select {
		case job := <-queue.mutations:
			if err := w.mutate(ctx, lease, job); err != nil {
				return err
			}
		default:
			pullCtx, cancel := context.WithTimeout(ctx, affinityPullWait)
			msgs, err := sub.Fetch(1, nats.Context(pullCtx))
			cancel()
			if errors.Is(err, nats.ErrTimeout) || errors.Is(err, context.DeadlineExceeded) {
				continue
			}
			if err != nil {
				return err
			}
			if len(msgs) == 0 {
				continue
			}
			applyCtx, cancel := context.WithTimeout(ctx, affinityLeaseTTL/2)
			finish := StateMetrics.AffinityDelivery()
			err = retryFenceBusy(applyCtx, func() error { return w.writer.apply(applyCtx, lease, msgs[0], ackAffinityDelivery) })
			finish(err)
			cancel()
			if err != nil {
				return err
			}
			trim.applied(ctx, msgs[0])
		}
	}
	return ctx.Err()
}

func (w *affinityBucketWorker) mutate(ctx context.Context, lease affinity.Lease, job affinityBucketMutation) error {
	mutationCtx, cancel := context.WithTimeout(job.ctx, affinityLeaseTTL/2)
	stop := context.AfterFunc(ctx, cancel)
	defer cancel()
	defer stop()
	err := retryFenceBusy(mutationCtx, func() error {
		return w.fence.MutateTenant(mutationCtx, w.writer.api.RDB.DB(mutationCtx), lease, job.tenant, job.run)
	})
	if errors.Is(err, affinity.ErrStaleLease) {
		job.result <- errors.Join(model.ErrAffinityBucketUnowned, err)
		return err
	}
	if errors.Is(err, affinity.ErrFenceBusy) {
		// Still busy after the retries: defer this one mutation, keep the lease.
		job.result <- errors.Join(model.ErrAffinityBucketUnowned, err)
		return nil
	}
	job.result <- err
	return nil
}

// affinityBucketTrim removes a bucket feed's member records below what this owner has applied
// and acknowledged. A bucket feed is Limits/DiscardNew, sized to a sixteenth of its source, so
// without the trim it fills once cumulative traffic passes the source's byte ceiling and the
// relay stops. Nothing reads a member record below the checkpoint: the writer looks only above
// it, and a relay retry of a trimmed member republishes it into the source-coordinate ledger,
// which drops it. The purge is filtered to the member subjects, so the erasure fence markers
// the relay publishes against are kept. A failed trim is retried on the next pass.
type affinityBucketTrim struct {
	feed    messaging.ProjectionFeed
	js      nats.JetStreamContext
	at      time.Time
	pending int
}

func (t *affinityBucketTrim) applied(ctx context.Context, msg *nats.Msg) {
	t.pending++
	if t.pending < affinityTrimEvery && time.Since(t.at) < affinityTrimAfter {
		return
	}
	metadata, err := msg.Metadata()
	if err != nil {
		return
	}
	purgeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	// Sequence purges below it, so the applied delivery, now the checkpoint, goes too.
	err = t.js.PurgeStream(t.feed.Stream, &nats.StreamPurgeRequest{Subject: t.feed.Filter, Sequence: metadata.Sequence.Stream + 1},
		nats.Context(purgeCtx))
	if err != nil {
		log.Warn().Err(err).Str("stream", t.feed.Stream).Msg("Unable to trim the projection bucket feed below its checkpoint")
		return
	}
	t.pending, t.at = 0, time.Now()
}

// affinityBusyRetries and affinityBusyBackoff bound how long an owner waits out a busy fence.
const (
	affinityBusyRetries = 200
	affinityBusyBackoff = 5 * time.Millisecond
)

// retryFenceBusy re-runs a fenced operation the fence refused as busy. The fence lock is also
// taken, briefly, by every other pod's Claim attempt on this bucket (which then finds the lease
// held and gives up), so a busy fence is the ordinary case for a live owner, not a takeover: a
// takeover shows up as ErrStaleLease, which is returned at once. The refused attempt wrote
// nothing and acknowledged nothing, so running it again is the redelivery path.
func retryFenceBusy(ctx context.Context, run func() error) error {
	for attempt := 0; ; attempt++ {
		err := run()
		if !errors.Is(err, affinity.ErrFenceBusy) || attempt >= affinityBusyRetries || ctx.Err() != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(affinityBusyBackoff):
		}
	}
}
