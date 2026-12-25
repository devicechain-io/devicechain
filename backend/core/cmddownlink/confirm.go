// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmddownlink

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"

	"github.com/devicechain-io/dc-microservice/handoff"
)

// DispatchConfirmer rotates a live command's nonce in command-delivery.
type DispatchConfirmer interface {
	ClaimDispatch(ctx context.Context, tenant, commandToken, dispatchNonce string) (string, bool, error)
}

// DispatchRef identifies the dispatch being replaced.
type DispatchRef struct {
	Tenant, Token, PriorNonce string
}

func (r DispatchRef) Valid() bool {
	return r.Tenant != "" && r.Token != "" && r.PriorNonce != ""
}

// ErrDispatchLost means CD definitively refused the stale delivery.
var ErrDispatchLost = errors.New("cmddownlink: dispatch confirmation lost")

// ConfirmedDispatch permits one synchronous attempt. Copies share consumption.
type ConfirmedDispatch struct {
	nonce string
	used  *atomic.Bool
}

// ConfirmOnce asks CD once. An error can mean the rotation committed but
// the reply was lost. Only an unambiguous win authorizes a send.
func ConfirmOnce(ctx context.Context, c DispatchConfirmer, ref DispatchRef) (*ConfirmedDispatch, error) {
	if c == nil || !ref.Valid() {
		return nil, errors.New("cmddownlink: missing confirmer or dispatch identity")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	nonce, won, err := c.ClaimDispatch(ctx, ref.Tenant, ref.Token, ref.PriorNonce)
	if err != nil {
		return nil, err
	}
	if !won && nonce == "" {
		return nil, ErrDispatchLost
	}
	if !won || nonce == "" || nonce == ref.PriorNonce {
		return nil, errors.New("cmddownlink: confirmation did not establish a fresh nonce")
	}
	return &ConfirmedDispatch{nonce: nonce, used: new(atomic.Bool)}, nil
}

// Nonce identifies the winning dispatch for all retries of its outcome.
func (d *ConfirmedDispatch) Nonce() string { return d.nonce }

// ShadowDispatchPrefix is the explicit mode field of a tagged confirmation.
// Keep the entire opaque nonce for settlement. Old grants carry no mode.
const ShadowDispatchPrefix = "SHADOW:"

func (d *ConfirmedDispatch) Shadow() bool {
	return strings.HasPrefix(d.nonce, ShadowDispatchPrefix) && len(d.nonce) > len(ShadowDispatchPrefix)
}

// Send consumes the confirmation before entering the transport. The callback
// checks its session and deadline and makes at most one wire attempt.
func (d *ConfirmedDispatch) Send(ctx context.Context, send func(context.Context) (handoff.Outcome, error)) (handoff.Outcome, error) {
	if d == nil || d.used == nil || !d.used.CompareAndSwap(false, true) {
		return handoff.Indeterminate, errors.New("cmddownlink: missing or spent confirmation")
	}
	if send == nil {
		return handoff.DefinitiveNoSend, errors.New("cmddownlink: missing send callback")
	}
	if err := ctx.Err(); err != nil {
		return handoff.DefinitiveNoSend, err
	}
	return send(ctx)
}
