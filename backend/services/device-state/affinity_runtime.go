// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/devicechain-io/dc-device-state/affinity"
	"github.com/devicechain-io/dc-device-state/config"
	"github.com/devicechain-io/dc-device-state/model"
	"github.com/devicechain-io/dc-device-state/processor"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/shardgroups"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"
)

// errAffinityShardedSources refuses an `on` pod whose resolved events are sharded: the relay
// needs the live tenant placement for more than one source, and this build does not wire it.
var errAffinityShardedSources = errors.New("projection.deviceAffinity=on refused: resolved events are sharded " +
	"across more than one source; the affinity relay is activated only for an unsharded source in this build")

// affinityRuntime is the `on` pod's projection: one relay loop per physical resolved-events
// source and the fenced per-bucket writers. It replaces the legacy state processors, which an
// `on` pod never builds; facts and sweeps reach the writers through Api.SetAffinityMutation.
type affinityRuntime struct {
	api      *model.Api
	workers  *affinityBucketWorkers
	relay    *affinity.Relay
	sources  int
	interval time.Duration

	cancel context.CancelFunc
	done   sync.WaitGroup
}

// AffinityRuntime is set by an `on` pod's broker callback once the gate's checks have passed.
var AffinityRuntime *affinityRuntime

// activateAffinity builds an `on` pod's data plane. It runs only from the gate's broker callback,
// after the runtime login, the marker, the legacy role's exclusion, the broker feeds and the
// relay marker have all been verified on this connection.
func activateAffinity(ctx context.Context, g *affinityGate, nmgr *messaging.NatsManager, js nats.JetStreamContext) error {
	if len(g.topology.Sources) != 1 {
		return errAffinityShardedSources
	}
	if Api == nil {
		return errors.New("projection.deviceAffinity=on refused: the projection API is not initialized")
	}
	if AffinityRuntime != nil {
		AffinityRuntime.stop()
		AffinityRuntime = nil
	}
	stop, err := shardgroups.Enable(nmgr)
	if err != nil {
		return err
	}
	stopStreamSharding = stop
	inbound, err := nmgr.NewWriter(streams.InboundEvents)
	if err != nil {
		return err
	}
	InboundEventsWriter = inbound
	Api.SetDemotionEmitter(model.NewDemotionEmitter(InboundEventsWriter, time.Now))

	workers, err := newAffinityBucketWorkers(ctx, Api, g.instance, g.legacy, *g.topology, js)
	if err != nil {
		return err
	}
	relay, err := affinity.OpenRelay(ctx, g.db, g.instance, g.legacy, *g.topology, js, nil)
	if err != nil {
		return err
	}
	// Bound before GraphQL is built (core/service starts it after the broker), so no mutation
	// ever takes the legacy transaction path on an `on` pod.
	Api.SetAffinityMutation(workers.mutateDevice)
	StateProcessors = nil
	handoff := &affinityHandoff{nc: nmgr.Conn(), instance: g.instance, apply: func(ctx context.Context, kind string, payload []byte) error {
		return processor.ApplyHandedOffFact(ctx, Api, kind, payload)
	}}
	workers.answerHandoffs(handoff)
	AffinityRuntime = &affinityRuntime{api: Api, workers: workers, relay: relay, sources: len(g.topology.Sources),
		interval: config.InactivityRecheckInterval * time.Second}
	if err := createFactConsumers(nmgr); err != nil {
		return err
	}
	OwnershipProcessor.Handoff = handoff.forward
	DeletionProcessor.Handoff = handoff.forward
	return nil
}

// start runs the writers, the relay and the inactivity sweep until stop.
func (r *affinityRuntime) start(ctx context.Context) {
	ctx, r.cancel = context.WithCancel(ctx)
	r.done.Go(func() { r.workers.run(ctx) })
	for group := range r.sources {
		r.done.Go(func() { r.runRelay(ctx, group) })
	}
	r.done.Go(func() { r.runInactivity(ctx) })
}

// stop cancels the loops and waits: the writers release their leases, the relay leaves its
// durable for a successor.
func (r *affinityRuntime) stop() {
	if r.cancel != nil {
		r.cancel()
	}
	r.done.Wait()
	r.relay.Close()
}

func (r *affinityRuntime) runRelay(ctx context.Context, group int) {
	for ctx.Err() == nil {
		var finish func(string)
		if AffinityRelayMetrics != nil {
			finish = AffinityRelayMetrics.Start()
		}
		err := r.relay.Step(ctx, group)
		result := core.ResultOK
		idle := errors.Is(err, nats.ErrTimeout) || (err != nil && ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded))
		switch {
		case err == nil:
		case idle:
			result = "idle"
		case errors.Is(err, affinity.ErrRelayBusy):
			result = "busy"
		default:
			result = core.ResultRetry
		}
		if finish != nil {
			finish(result)
		}
		if err == nil || idle {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		if !errors.Is(err, affinity.ErrRelayBusy) {
			log.Warn().Err(err).Int("group", group).Msg("Projection relay step failed; retrying")
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(affinityRetryDelay):
		}
	}
}

func (r *affinityRuntime) runInactivity(ctx context.Context) {
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			started := time.Now()
			count, err := r.api.SweepInactive(core.WithSystemContext(ctx), started)
			if err == nil && count > 0 {
				log.Info().Msg(fmt.Sprintf("Inactivity monitor marked %d device(s) inactive", count))
			}
			if InactivitySweepMetrics != nil {
				InactivitySweepMetrics.RecordPass(ctx, err, started, "inactivity-sweep")
			}
		}
	}
}
