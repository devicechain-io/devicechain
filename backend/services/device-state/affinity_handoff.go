// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-device-state/affinity"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"
)

const (
	// affinityHandoffWait bounds how long one delivery of a fact waits for its bucket's owner
	// before it is deferred (a delayed nak, one delivery spent). Five deliveries outlast an
	// owner gap of ten minutes, longer than the legacy path's database-outage budget.
	affinityHandoffWait = 2 * time.Minute
	// affinityHandoffRequest bounds one request to the owner, its fenced commit included.
	affinityHandoffTimeout = 10 * time.Second
	affinityHandoffBackoff = 250 * time.Millisecond
)

// affinityHandoff carries device facts between `on` pods. The ownership and deletion fact
// streams have one shared durable each, so a fact reaches whichever pod pulls it, while only the
// owner of the device's bucket may write the device. A non-owner forwards the fact over core
// NATS to the bucket's owner, which answers only while it serves the bucket, applies it through
// its fenced queue and replies once it has committed; the non-owner acknowledges the fact only
// then. The JetStream delivery stays the durable record throughout: while the non-owner waits
// (no owner yet, a takeover, a lost reply) it extends the delivery with InProgress, which spends
// no delivery, and a lost reply is retried against appliers that are ordered by the fact's own
// time, so the second application is a no-op.
type affinityHandoff struct {
	nc       *nats.Conn
	instance string
	apply    func(ctx context.Context, kind string, payload []byte) error
	// wait overrides affinityHandoffWait (tests).
	wait time.Duration
}

type affinityHandoffRequest struct {
	Kind    string `json:"kind"`
	Tenant  string `json:"tenant"`
	Device  string `json:"device"`
	Payload []byte `json:"payload"`
}

// forward is the non-owner's half (processor.FactHandoff).
func (h *affinityHandoff) forward(ctx context.Context, msg messaging.Message, kind, tenant, device string) error {
	bucket, err := affinity.Bucket(tenant, device)
	if err != nil {
		return err
	}
	data, err := json.Marshal(affinityHandoffRequest{Kind: kind, Tenant: tenant, Device: device, Payload: msg.Value})
	if err != nil {
		return err
	}
	subject := messaging.ProjectionHandoffSubject(h.instance, bucket)
	wait := h.wait
	if wait <= 0 {
		wait = affinityHandoffWait
	}
	deadline := time.Now().Add(wait)
	for {
		rctx, cancel := context.WithTimeout(ctx, affinityHandoffTimeout)
		reply, err := h.nc.RequestWithContext(rctx, subject, data)
		cancel()
		if err == nil && len(reply.Data) == 0 {
			return nil
		}
		if err == nil {
			err = errors.New(string(reply.Data))
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			return fmt.Errorf("handing a %s fact to the owner of bucket %d: %w", kind, bucket, err)
		}
		_ = msg.InProgress()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(affinityHandoffBackoff):
		}
	}
}

// answer is the owner's half: it subscribes to the bucket's handoff subject for as long as this
// worker serves the bucket. Facts are applied on the subscription's own goroutine, one at a
// time; the mutation itself runs on the worker's fenced queue.
func (h *affinityHandoff) answer(ctx context.Context, bucket int) (*nats.Subscription, error) {
	return h.nc.Subscribe(messaging.ProjectionHandoffSubject(h.instance, bucket), func(m *nats.Msg) {
		var req affinityHandoffRequest
		err := json.Unmarshal(m.Data, &req)
		if err == nil {
			var routed int
			if routed, err = affinity.Bucket(req.Tenant, req.Device); err == nil && routed != bucket {
				err = fmt.Errorf("fact for bucket %d sent to bucket %d", routed, bucket)
			}
		}
		if err == nil {
			actx, cancel := context.WithTimeout(core.WithTenant(ctx, req.Tenant), affinityHandoffTimeout)
			err = h.apply(actx, req.Kind, req.Payload)
			cancel()
		}
		var out []byte
		if err != nil {
			out = []byte(err.Error())
			if len(out) == 0 {
				out = []byte("handoff failed")
			}
		}
		if rerr := m.Respond(out); rerr != nil {
			log.Warn().Err(rerr).Int("bucket", bucket).Msg("Unable to answer a device-fact handoff")
		}
	})
}
