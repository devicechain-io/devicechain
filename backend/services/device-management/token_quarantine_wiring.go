// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/messaging"
)

type tokenQuarantineBroker struct {
	nats   *messaging.NatsManager
	strict bool
}

func (b tokenQuarantineBroker) StrictMQTT() bool { return b.strict }

func (b tokenQuarantineBroker) CaptureBarrier(ctx context.Context) (model.TokenDrainBarrier, error) {
	seq, epoch, err := b.nats.TokenReuseMQTTBarrier(ctx)
	if err != nil {
		return model.TokenDrainBarrier{}, err
	}
	if seq > math.MaxInt64 {
		return model.TokenDrainBarrier{}, errors.New("MQTT stream sequence exceeds the supported range")
	}
	return model.TokenDrainBarrier{Sequence: int64(seq), Epoch: epoch}, nil
}

func (b tokenQuarantineBroker) BarrierDrained(ctx context.Context, tenant, token string, barrier model.TokenDrainBarrier) (bool, error) {
	return b.nats.TokenReuseMQTTDrained(ctx, tenant, token, uint64(barrier.Sequence), barrier.Epoch)
}

func (b tokenQuarantineBroker) DownstreamWindow(ctx context.Context, tenant string) (time.Duration, error) {
	return b.nats.TokenReuseWindow(ctx, tenant)
}

var _ model.TokenDownstreamDrain = tokenQuarantineBroker{}

func (b tokenQuarantineBroker) DownstreamStages() int { return len(messaging.TokenReuseDrainStages) }

func (b tokenQuarantineBroker) DownstreamCut(ctx context.Context, stage int) (messaging.TokenReuseCut, error) {
	return b.nats.TokenReuseStageCut(ctx, stage)
}

func (b tokenQuarantineBroker) DownstreamDrained(ctx context.Context, cut messaging.TokenReuseCut) (bool, error) {
	return b.nats.TokenReuseStageDrained(ctx, cut)
}
