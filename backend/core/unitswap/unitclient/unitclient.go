// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package unitclient is device-management's side of the replacement exchange with the owners of a
// unit's work. It is not in core/unitswap, which the owners themselves import.
//
// Pattern-exempt: private client of one wire protocol.
package unitclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/unitswap"
)

// Client asks an owner to close, settle or release one unit. It makes one request per pod at most: the
// replacement outbox asks again, with the same operation.
type Client struct {
	Resolve func(context.Context) ([]string, error)
	Call    func(ctx context.Context, ip, step string, payload func(target string) ([]byte, error)) ([]byte, int, error)
}

// New is nil while enforcement is compiled off or without an enrolled process.
func New(p *controljournal.OwnerProcess) *Client {
	if !control.Enforced || p == nil {
		return nil
	}
	return &Client{Resolve: func(ctx context.Context) ([]string, error) {
		return net.DefaultResolver.LookupHost(ctx, "command-delivery-gate")
	}, Call: p.CallUnit}
}

// Exchange is device-management's ReplacementOwners.Exchange. Only a 200 from an endorsed pod with a
// receipt for exactly this step is an answer; anything else leaves the slot empty.
// update-management has no exchange yet, so its step always fails.
func (c *Client) Exchange(ctx context.Context, owner string, b unitswap.Binding, generation uint) (unitswap.Receipt, error) {
	var none unitswap.Receipt
	if c == nil || c.Resolve == nil || c.Call == nil || owner != unitswap.Commands {
		return none, fmt.Errorf("%w: no exchange with %s", unitswap.ErrUnavailable, owner)
	}
	if err := b.Validate(ctx); err != nil {
		return none, err
	}
	step := "close"
	if generation != 0 {
		step = "release"
	}
	var receipt unitswap.Receipt
	if err := c.ask(ctx, step, unitswap.Request{Binding: b, Generation: generation}, &receipt); err != nil {
		return none, err
	}
	if err := unitswap.VerifyReceipt(ctx, receipt, b, owner, generation); err != nil {
		return none, err
	}
	return receipt, nil
}

// Settle asks command-delivery which sends to the closed unit have not ended. The answer counts only
// for this operation under this activation.
func (c *Client) Settle(ctx context.Context, b unitswap.Binding, active control.PolicyStamp) (unitswap.Settled, error) {
	var none, got unitswap.Settled
	if c == nil || c.Resolve == nil || c.Call == nil {
		return none, fmt.Errorf("%w: no exchange with %s", unitswap.ErrUnavailable, unitswap.Commands)
	}
	if err := b.Validate(ctx); err != nil {
		return none, err
	}
	if err := c.ask(ctx, "settle", unitswap.Request{Binding: b, Epoch: active.Epoch, Revision: active.Revision}, &got); err != nil {
		return none, err
	}
	epoch := got.Incarnation.Epoch
	got.Incarnation.Epoch = b.Incarnation.Epoch
	if !epoch.Equal(b.Incarnation.Epoch) || got.Binding != b || active.Tenant != b.Tenant ||
		got.Epoch != active.Epoch || got.Revision != active.Revision || got.Open < 0 {
		return none, fmt.Errorf("%w: an answer for another operation or activation", unitswap.ErrBlocked)
	}
	return got, nil
}

func (c *Client) ask(ctx context.Context, step string, in unitswap.Request, answer any) error {
	payload := func(target string) ([]byte, error) {
		in.Target, in.Deadline = target, time.Now().Add(controljournal.OwnerRPCTimeout).UTC()
		return json.Marshal(in)
	}
	ips, err := c.Resolve(ctx)
	if err != nil {
		return fmt.Errorf("%w: %w", unitswap.ErrUnavailable, err)
	}
	rand.Shuffle(len(ips), func(i, j int) { ips[i], ips[j] = ips[j], ips[i] })
	last := 0
	for _, ip := range ips {
		raw, status, err := c.Call(ctx, ip, step, payload)
		if err != nil || status != 200 {
			last = status
			continue
		}
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		if d.Decode(answer) != nil || d.More() {
			return fmt.Errorf("%w: a malformed answer to %s", unitswap.ErrBlocked, step)
		}
		return nil
	}
	return fmt.Errorf("%w: no pod of %s answered %s (last status %d)", unitswap.ErrUnavailable, unitswap.Commands, step, last)
}
