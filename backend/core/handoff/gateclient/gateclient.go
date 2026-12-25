// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package gateclient is device-management's route to command-delivery's dispatch gate. It is not
// in core/handoff, which must not import controljournal: messaging pulls handoff into every program.
//
// Pattern-exempt: private client of one wire protocol.
package gateclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"net"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/handoff/identity/workload"
)

// ErrGateUnknown: the gate may or may not have acted. Repeat the same signed envelope.
var ErrGateUnknown = errors.New("handoff: the dispatch gate's outcome is unknown")

const gateDeadline = 10 * time.Second

// GateClient: only a verified 200 is an answer; every other status, a timeout or a broken connection
// is ErrGateUnknown, never "not sealed" or "reopened". A nil client refuses every call the same way.
type GateClient struct {
	Resolve func(context.Context) ([]string, error)
	Call    func(ctx context.Context, ip, step string, body []byte) ([]byte, controljournal.OwnerBoot, int, error)
	Verify  func(context.Context, handoff.Envelope[handoff.Drained], handoff.Intent, handoff.Digest, time.Time) error
	Pause   func(context.Context, time.Duration) error
}

// NewGateClient is nil while enforcement is compiled off or without a process or verifier.
func NewGateClient(p *controljournal.OwnerProcess, verify func(context.Context, handoff.Envelope[handoff.Drained], handoff.Intent, handoff.Digest, time.Time) error) *GateClient {
	if !control.Enforced || p == nil || verify == nil {
		return nil
	}
	return &GateClient{Resolve: func(ctx context.Context) ([]string, error) {
		return net.DefaultResolver.LookupHost(ctx, "command-delivery-gate")
	}, Call: p.CallGate, Verify: verify}
}

func (c *GateClient) Seal(ctx context.Context, seal handoff.Envelope[handoff.Intent]) (handoff.Envelope[handoff.Drained], error) {
	var out handoff.Envelope[handoff.Drained]
	body, err := workload.Canonical(seal)
	if err != nil || c == nil {
		return out, ErrGateUnknown
	}
	hash := sha256.Sum256(body)
	err = c.post(ctx, "seal", body, func(answer []byte, peer controljournal.OwnerBoot) error {
		var d handoff.Envelope[handoff.Drained]
		dec := json.NewDecoder(bytes.NewReader(answer))
		dec.DisallowUnknownFields()
		if dec.Decode(&d) != nil || dec.More() || d.Certificate.Operation != handoff.OpDrained || d.Body.Intent != seal.Body ||
			d.Body.SealHash != handoff.Digest(hash) || d.Body.State != handoff.GateDrained || d.Body.Outstanding != handoff.DrainOutstanding ||
			d.Certificate.Producer.Workload != controljournal.CommandDelivery || d.Certificate.Producer.PodUID != peer.PodUID ||
			c.Verify == nil || c.Verify(ctx, d, seal.Body, handoff.Digest(hash), time.Now()) != nil {
			return ErrGateUnknown
		}
		out = d
		return nil
	})
	return out, err
}

func (c *GateClient) Reopen(ctx context.Context, decision handoff.Envelope[handoff.Decision]) error {
	body, err := workload.Canonical(decision)
	if err != nil || c == nil {
		return ErrGateUnknown
	}
	return c.post(ctx, "reopen", body, func(answer []byte, _ controljournal.OwnerBoot) error {
		if string(answer) == "{}" {
			return nil
		}
		return ErrGateUnknown
	})
}

// View reads the gate's current coordinates for the tenant of ctx, whatever state the gate is in.
func (c *GateClient) View(ctx context.Context) (handoff.Binding, error) {
	var out handoff.Binding
	tenant, ok := core.TenantFromContext(ctx)
	if c == nil || !ok || tenant == "" || core.IsSystemContext(ctx) {
		return out, ErrGateUnknown
	}
	err := c.post(ctx, "view", []byte(tenant), func(answer []byte, _ controljournal.OwnerBoot) error {
		var b handoff.Binding
		dec := json.NewDecoder(bytes.NewReader(answer))
		dec.DisallowUnknownFields()
		if dec.Decode(&b) != nil || dec.More() || b.Activation.Tenant != tenant || b.RequestID != "" || b.GateSequence <= 0 {
			return ErrGateUnknown
		}
		out = b
		return nil
	})
	return out, err
}

// post asks every pod in turn (an old one answers 404), then waits with jitter, longer after a 429.
func (c *GateClient) post(ctx context.Context, step string, body []byte, accept func([]byte, controljournal.OwnerBoot) error) error {
	if c.Resolve == nil || c.Call == nil {
		return ErrGateUnknown
	}
	ctx, cancel := context.WithTimeout(ctx, gateDeadline)
	defer cancel()
	for round := 0; ctx.Err() == nil; round++ {
		ips, _ := c.Resolve(ctx)
		rand.Shuffle(len(ips), func(i, j int) { ips[i], ips[j] = ips[j], ips[i] })
		limited := false
		for _, ip := range ips {
			answer, peer, status, err := c.Call(ctx, ip, step, body)
			if err == nil && status == 200 && accept(answer, peer) == nil {
				return nil
			}
			limited = limited || err == nil && status == 429
		}
		base := 100 * time.Millisecond
		if limited {
			base = time.Second
		}
		wait := min(base<<min(round, 3), 5*time.Second)
		if c.pause(ctx, wait/2+rand.N(wait)) != nil {
			break
		}
	}
	return ErrGateUnknown
}

func (c *GateClient) pause(ctx context.Context, d time.Duration) error {
	if c.Pause != nil {
		return c.Pause(ctx, d)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}
