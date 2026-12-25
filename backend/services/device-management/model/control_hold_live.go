// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto"
	"crypto/rsa"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/handoff/gateclient"
	handoffidentity "github.com/devicechain-io/dc-microservice/handoff/identity"
)

// holdEvidence is this process's own ControlHoldEvidence: its credentials from
// user-management and command-delivery's own view of the gate.
type holdEvidence struct {
	live *handoffidentity.Live
	view func(context.Context) (handoff.Binding, error)
}

// NewControlHoldCoordination connects the holds to command-delivery's gate. The gate is nil while
// enforcement is compiled off or without an owner process.
func NewControlHoldCoordination(ms *core.Microservice, owner *controljournal.OwnerProcess, svc handoffidentity.ServiceTokens) (handoff.Gate, ControlHoldEvidence) {
	live := handoffidentity.NewLive(ms, owner, svc)
	if live == nil {
		return nil, nil
	}
	e := &holdEvidence{live: live}
	gate := gateclient.NewGateClient(owner, signedHoldAuthority{e}.Verify)
	if gate == nil {
		return nil, nil
	}
	e.view = gate.View
	return gate, e
}

func holdTenant(b handoff.Binding) controljournal.DispatchTenant {
	return controljournal.DispatchTenant{Tenant: b.Activation.Tenant, Incarnation: b.Incarnation, Audience: controljournal.CommandDelivery}
}

func (e *holdEvidence) ReadGate(ctx context.Context) (handoff.Binding, error) {
	b, err := e.view(ctx)
	if err == nil {
		err = e.Prepare(ctx, b)
	}
	return b, err
}

func (e *holdEvidence) Prepare(ctx context.Context, b handoff.Binding) error {
	return e.live.Renew(ctx, holdTenant(b), handoff.OpSeal, handoff.OpDecision)
}

func (e *holdEvidence) SigningKey(b handoff.Binding, op handoff.Operation, now time.Time) (handoff.Certification, crypto.Signer, error) {
	c, err := e.live.Local(holdTenant(b), op, now)
	return c, e.live.Signer, err
}

func (e *holdEvidence) DrainIssuer(c handoff.Certification) (string, *rsa.PublicKey, error) {
	return e.live.Issued(c.IssuerKeyID)
}

// Authorize checks who asks, under the locks. admit has already checked the activation, the tenant,
// the scope and the lease. A caller that signed in must still be signed in, and must be the one the
// request names. The platform's own passes (holder loss, repair) carry no sign-in.
// A purge takes no hold: a tenant's holds drain through its deletion.
func (e *holdEvidence) Authorize(ctx context.Context, req ControlHoldRequest, _ handoff.Binding, now time.Time) (bool, error) {
	claims, _ := auth.ClaimsFromContext(ctx)
	if claims != nil && (claims.ExpiresAt == nil || !now.Before(claims.ExpiresAt.Time)) {
		return false, nil
	}
	switch req.Operation {
	case holdPlace, holdExtend:
		return claims != nil && control.WriterFor(claims) == req.Actor, nil
	case holdJoin:
		// A fleet operation posts its lines after the person who started it has gone.
		return strings.HasPrefix(req.Actor, control.WriterFleetOpPrefix) || claims != nil && control.WriterFor(claims) == req.Actor, nil
	case holdLoss, holdRepair:
		return claims == nil, nil
	}
	return false, nil
}
