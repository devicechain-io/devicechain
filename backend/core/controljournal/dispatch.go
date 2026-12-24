// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"net/http"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	h "github.com/devicechain-io/dc-microservice/handoff"
)

const DispatchPath = "/dispatch"

type DispatchScope struct {
	Tenant      string
	Incarnation uint
	Operation   h.Operation
	Audience    string
}

func (s DispatchScope) Expected(p h.Producer) h.Certification {
	return h.Certification{Producer: p, Tenant: s.Tenant, Incarnation: s.Incarnation, Operation: s.Operation, Audience: s.Audience}
}

type DispatchRequest struct {
	OwnerHello
	DispatchScope
	Producer    h.Producer
	Endorsement []byte
}

// DispatchBoot returns only the public identity of a currently endorsed process.
func (p *OwnerProcess) DispatchBoot(now time.Time) (OwnerBoot, ed25519.PublicKey, error) {
	boot, _, _, err := p.endorsed(now)
	return boot, ed25519.PublicKey(bytes.Clone(p.hello.PublicKey)), err
}

// RequestDispatch uses the same bounded TLS channel and projection as renewal.
func (p *OwnerProcess) RequestDispatch(ctx context.Context, s DispatchScope, producer h.Producer) (h.Certification, error) {
	var cert h.Certification
	if !control.Enforced {
		return cert, ErrOwnerProof
	}
	proof, err := p.Endorsement(time.Now())
	if err != nil {
		return cert, err
	}
	body, err := ownerBytes(DispatchRequest{p.hello, s, producer, proof})
	if err != nil {
		return cert, err
	}
	err = ownerChannel(ctx, func(ctx context.Context, client *http.Client, base, token string) error {
		return postOwner(ctx, client, base+DispatchPath, token, body, &cert)
	})
	return cert, err
}
