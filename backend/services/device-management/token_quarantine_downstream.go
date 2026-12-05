// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/nats-io/nats.go"
)

// Take each cut after the preceding stage's messages are gone. Capture forwards into the
// uplink, report and inbound streams. Uplinks resolve through inbound, which may republish
// a retrying envelope member once.
var tokenReuseDrainStages = [][]string{
	{streams.DeviceEventsCapture},
	{streams.IntegrationUplinks, streams.DeviceReports},
	{streams.InboundEvents},
	{streams.InboundEvents},
}

var _ model.TokenDownstreamDrain = tokenQuarantineBroker{}

func (b tokenQuarantineBroker) DownstreamStages() int { return len(tokenReuseDrainStages) }

func (b tokenQuarantineBroker) DownstreamCut(ctx context.Context, stage int) ([]model.TokenStreamCut, error) {
	js, names, err := b.downstreamStage(stage)
	if err != nil {
		return nil, err
	}
	return captureTokenReuseStage(ctx, js, names)
}

func (b tokenQuarantineBroker) DownstreamDrained(ctx context.Context, stage int, cut []model.TokenStreamCut) (bool, error) {
	js, names, err := b.downstreamStage(stage)
	if err != nil {
		return false, err
	}
	if len(cut) == 0 || !slices.EqualFunc(cut, names, func(at model.TokenStreamCut, name string) bool {
		return at.Stream == name
	}) {
		return false, fmt.Errorf("%w: stage %d stream membership changed", model.ErrTokenDownstreamCutInvalidated, stage)
	}
	return tokenReuseStageDrained(ctx, js, cut)
}

func (b tokenQuarantineBroker) downstreamStage(stage int) (nats.JetStreamContext, []string, error) {
	if stage < 0 || stage >= len(tokenReuseDrainStages) {
		return nil, nil, fmt.Errorf("invalid token reuse drain stage %d", stage)
	}
	conn := b.nats.Conn()
	if conn == nil {
		return nil, nil, errors.New("JetStream is unavailable")
	}
	js, err := conn.JetStream()
	if err != nil {
		return nil, nil, err
	}
	ms := b.nats.Microservice
	names := tokenReuseStageStreams(ms.InstanceId, ms.InstanceConfiguration.Infrastructure.Nats.ShardGroups, stage)
	return js, names, nil
}

// Include every configured group so a move cannot leave queued input on a prior group.
func tokenReuseStageStreams(instance string, shards *config.NatsShardGroupsConfiguration, stage int) []string {
	var names []string
	for _, suffix := range tokenReuseDrainStages[stage] {
		groups := 1
		if shards != nil && slices.Contains(shards.Suffixes, suffix) {
			groups = shards.Count
		}
		for group := range groups {
			names = append(names, messaging.StreamName(instance, messaging.GroupSuffix(suffix, group)))
		}
	}
	return names
}

func captureTokenReuseStage(ctx context.Context, js nats.JetStreamContext, names []string) ([]model.TokenStreamCut, error) {
	if len(names) == 0 {
		return nil, errors.New("an empty token reuse stage proves nothing")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cut := make([]model.TokenStreamCut, 0, len(names))
	for _, name := range names {
		info, err := tokenReuseStreamInfo(ctx, js, name)
		if err != nil {
			return nil, err
		}
		cut = append(cut, model.TokenStreamCut{Stream: name, LastSequence: info.State.LastSeq, CreatedAt: info.Created})
	}
	return cut, nil
}

// A durable's ACK floor does not exclude replay when that durable is recreated.
func tokenReuseStageDrained(ctx context.Context, js nats.JetStreamContext, cut []model.TokenStreamCut) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for _, at := range cut {
		info, err := tokenReuseStreamInfo(ctx, js, at.Stream)
		if err != nil {
			return false, err
		}
		if !info.Created.Equal(at.CreatedAt) || info.State.LastSeq < at.LastSequence {
			return false, fmt.Errorf("%w: stream %s changed", model.ErrTokenDownstreamCutInvalidated, at.Stream)
		}
		if info.State.Msgs != 0 && info.State.FirstSeq <= at.LastSequence {
			return false, nil
		}
	}
	return true, nil
}

func tokenReuseStreamInfo(ctx context.Context, js nats.JetStreamContext, name string) (*nats.StreamInfo, error) {
	info, err := js.StreamInfo(name, nats.Context(ctx))
	if err != nil {
		return nil, err
	}
	cluster := info.Cluster
	if cluster == nil {
		if info.Config.Replicas > 1 {
			return nil, fmt.Errorf("stream %s reported no cluster state", name)
		}
		return info, nil
	}
	if cluster.Leader == "" || len(cluster.Replicas)+1 < info.Config.Replicas {
		return nil, fmt.Errorf("stream %s has no settled leader and replica set", name)
	}
	for _, peer := range cluster.Replicas {
		if peer == nil || peer.Offline || !peer.Current {
			return nil, fmt.Errorf("stream %s has an unsettled replica", name)
		}
	}
	return info, nil
}
