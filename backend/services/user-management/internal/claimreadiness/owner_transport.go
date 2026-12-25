// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"context"
	"net"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
)

// NewOwners is the coordinator's owner transport: the capability scan, the receipt
// collection, the abort, recovery and delivery calls and the registry readback, all
// over the one signed owner client. It is nil unless the build enforces, because the
// client is, and then the coordinator is not armed. Collect asks for an ENFORCE receipt
// only with a pinned route manifest, and for a return to SHADOW only without one.
func NewOwners(client *OwnerClient, capabilities Capabilities) *Owners {
	if client == nil || capabilities == nil {
		return nil
	}
	return &Owners{Capabilities: capabilities, Collect: client.Collect, Abort: client, Registered: client.Registered, Claims: client.Claims, Routes: client.Routes}
}

// A writer is asked only when it is the area's own, trusted pod with an address. The census
// lists writers in a fixed order, so two calls on one census choose the same pod.
func firstOwner(writers []Writer) (Writer, bool) {
	for _, w := range writers {
		if w.ExpectedArea && w.Trusted && net.ParseIP(w.IP) != nil {
			return w, true
		}
	}
	return Writer{}, false
}

// Resolve proves the process key of the census's own pod for the area.
func (c *OwnerClient) Resolve(ctx context.Context, census Census, _ cj.ActivationProof, area string) (AbortTarget, error) {
	w, ok := firstOwner(census.Writers[area])
	if !ok {
		return AbortTarget{}, cj.ErrOwnerProof
	}
	target, err := c.Identify(ctx, area, w)
	if retryOwner(ctx, err) {
		target, err = c.Identify(ctx, area, w)
	}
	return target, err
}

// Probe sends a signed floor challenge to the exact boot and returns the signed answer.
func (c *OwnerClient) Probe(ctx context.Context, boot cj.OwnerBoot, challenge []byte) ([]byte, error) {
	return c.Call(ctx, boot, "floor", challenge)
}

// Send delivers one signed owner operation to the exact boot.
func (c *OwnerClient) Send(ctx context.Context, boot cj.OwnerBoot, request []byte) ([]byte, error) {
	return c.Call(ctx, boot, "operation", request)
}

// Deliver sends one signed delivery operation to the exact boot.
func (c *OwnerClient) Deliver(ctx context.Context, boot cj.OwnerBoot, request []byte) ([]byte, error) {
	return c.Call(ctx, boot, "delivery", request)
}

// Registered reads command-delivery's registry under a WRITERS_IDLE read-back of the proof.
// Both layers of the answer are authenticated before any boot is returned; the caller still
// matches each one against its own census.
func (c *OwnerClient) Registered(ctx context.Context, census Census, proof cj.ActivationProof) ([]cj.ShadowBoot, error) {
	if c == nil || len(census.Continuity) == 0 {
		return nil, cj.ErrOwnerProof
	}
	target, err := c.Resolve(ctx, census, proof, cj.CommandDelivery)
	if err != nil {
		return nil, err
	}
	return c.registeredFrom(ctx, target, census, proof)
}

func (c *OwnerClient) registeredFrom(ctx context.Context, target AbortTarget, census Census, proof cj.ActivationProof) ([]cj.ShadowBoot, error) {
	floor := census.Floors.Command
	op := cj.OwnerOperation{ActivationProof: proof, Owner: cj.CommandDelivery, Action: cj.ReceiptWritersIdle, Subject: cj.StoreSubject,
		Boot: target.Boot, Deadline: time.Now().UTC().Add(2 * cj.OwnerRPCTimeout).Truncate(time.Microsecond), Continuity: census.Continuity}
	op.ErasureEpoch = &floor
	raw, err := op.Encode()
	if err != nil {
		return nil, err
	}
	request, err := c.sign(ctx, cj.PurposeActivationBinding, raw)
	if err != nil {
		return nil, err
	}
	answer, err := c.Call(ctx, target.Boot, "registered", request)
	if err != nil {
		return nil, err
	}
	boots, err := op.VerifyRegistered(request, answer, c.keys(ctx), time.Now())
	if err != nil {
		return nil, err
	}
	// QUIESCE collects nothing after this read, so no later step would notice a
	// publisher that started while the registry was read.
	if !c.sameWriters(ctx, census) {
		return nil, cj.ErrOwnerProof
	}
	return boots, nil
}
