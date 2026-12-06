// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"time"

	"github.com/devicechain-io/dc-event-management/processor"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	nats "github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
)

// replayResolverProbeState is built on the initialize path, alongside the replay worker it
// reports on, and only read by runReplayResolverProbe, which runs on every start.
var replayResolverProbeState *prometheus.GaugeVec

func newReplayResolverProbeState() *prometheus.GaugeVec {
	return Microservice.NewGaugeVec("failed_replay_resolver_probe_failed",
		"Whether the last dedicated replay resolver probe failed, by reason", []string{"reason"})
}

func runReplayResolverProbe(ctx context.Context) {
	state := replayResolverProbeState
	if state == nil {
		// The replay worker is built together with this gauge; a start without one has no
		// probe to report.
		return
	}
	permission := state.WithLabelValues("permission")
	dependency := state.WithLabelValues("dependency")
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		err := probeReplayResolver(ctx)
		switch {
		case errors.Is(err, processor.ErrReplayResolverPermission), errors.Is(err, nats.ErrAuthorization):
			permission.Set(1)
			dependency.Set(0)
		case err != nil:
			permission.Set(0)
			dependency.Set(1)
		default:
			permission.Set(0)
			dependency.Set(0)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func probeReplayResolver(ctx context.Context) error {
	broker, err := NatsManager.OpenReplayConnection(mscfg.NatsReplayRequester)
	if err != nil {
		return err
	}
	defer broker.Close()
	request, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return processor.ProbeReplayResolver(request, broker.Conn(), Microservice.InstanceId)
}
