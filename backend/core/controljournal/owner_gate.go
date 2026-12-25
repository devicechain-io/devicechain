// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"context"
	"errors"
	"strings"
	"time"
)

const gatePrefix = ownerPrefix + "gate/"

// ErrGateRequest is a request that is not the signed handoff envelope its path takes.
var ErrGateRequest = errors.New("claims: not a handoff envelope for this path")

// GateAPI is what the owner's API adds to take device-management's calls on the dispatch gate.
// A seal and a reopen receive the raw body of a signed handoff envelope, never an owner operation:
// the gate authenticates the envelope itself, the way it does for any caller. A view carries no
// envelope, so the listener authenticates its caller and passes only the tenant. The listener's
// own limits, body bound and deadline apply, and an owner without this API answers 404.
type GateAPI interface {
	AnswerSeal(context.Context, []byte) ([]byte, error)
	AnswerReopen(context.Context, []byte) ([]byte, error)
	AnswerView(ctx context.Context, tenant string) ([]byte, error)
}

// handleGate runs after the body is read and before any owner-operation check, because a gate
// body carries no registry signature. An answer that is empty or too large is refused as
// the owner paths refuse theirs.
func (t *OwnerTransport) handleGate(ctx context.Context, path string, raw []byte) ([]byte, int) {
	gate, ok := t.api.(GateAPI)
	if !ok {
		return nil, 404
	}
	answer := gate.AnswerSeal
	switch strings.TrimPrefix(path, gatePrefix) {
	case "seal":
	case "reopen":
		answer = gate.AnswerReopen
	case "view":
		self, issuer, _, err := t.process.endorsed(time.Now())
		if err != nil || self.Area != CommandDelivery {
			return nil, 503
		}
		if raw, err = openCaller(self, issuer, PurposeGateView, raw, time.Now()); err != nil {
			return nil, 403
		}
		answer = func(ctx context.Context, tenant []byte) ([]byte, error) { return gate.AnswerView(ctx, string(tenant)) }
	default:
		return nil, 404
	}
	out, err := answer(ctx, raw)
	return ownerAnswer(ctx, out, err, ErrGateRequest)
}

// ownerAnswer maps a gate or unit answer to its status; badRequest is the API's refusal of the body.
func ownerAnswer(ctx context.Context, out []byte, err, badRequest error) ([]byte, int) {
	switch {
	case errors.Is(err, badRequest):
		return nil, 400
	case errors.Is(err, ErrStoreUnavailable) || ctx.Err() != nil:
		return nil, 503
	case err != nil:
		return nil, 409
	case len(out) > MaxOwnerBytes:
		return nil, 413
	case len(out) == 0:
		return nil, 503
	}
	return out, 200
}
