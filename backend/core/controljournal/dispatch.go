// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ed25519"
	"io"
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

// DispatchTenant is what the credentials of one request share.
type DispatchTenant struct {
	Tenant      string
	Incarnation uint
	Audience    string
}

func (t DispatchTenant) Scope(op h.Operation) DispatchScope {
	return DispatchScope{Tenant: t.Tenant, Incarnation: t.Incarnation, Operation: op, Audience: t.Audience}
}

// DispatchRequest asks for all credentials one tenant needs. It gets every one or none.
type DispatchRequest struct {
	OwnerHello
	DispatchTenant
	Operations  []h.Operation
	Producer    h.Producer
	Endorsement []byte
}

// DispatchAnswer has one credential for each operation, in the order asked.
type DispatchAnswer struct{ Credentials []h.Certification }

// DispatchBoot returns only the public identity of a currently endorsed process.
func (p *OwnerProcess) DispatchBoot(now time.Time) (OwnerBoot, ed25519.PublicKey, error) {
	boot, _, _, err := p.endorsed(now)
	return boot, ed25519.PublicKey(bytes.Clone(p.hello.PublicKey)), err
}

// DispatchSigner restricts the owner key to handoff envelopes.
type DispatchSigner struct{ Owner *OwnerProcess }

func (s DispatchSigner) Public() crypto.PublicKey {
	return ed25519.PublicKey(bytes.Clone(s.Owner.hello.PublicKey))
}

func (s DispatchSigner) Sign(_ io.Reader, input []byte, _ crypto.SignerOpts) ([]byte, error) {
	if !control.Enforced || !bytes.HasPrefix(input, []byte("devicechain/handoff/v2/envelope\x00")) {
		return nil, ErrOwnerProof
	}
	if _, _, err := s.Owner.DispatchBoot(time.Now()); err != nil {
		return nil, err
	}
	return ed25519.Sign(s.Owner.key, input), nil
}

// RequestDispatch uses the same bounded TLS channel and projection as renewal.
func (p *OwnerProcess) RequestDispatch(ctx context.Context, t DispatchTenant, ops []h.Operation, producer h.Producer) ([]h.Certification, error) {
	if !control.Enforced {
		return nil, ErrOwnerProof
	}
	proof, err := p.Endorsement(time.Now())
	if err != nil {
		return nil, err
	}
	body, err := ownerBytes(DispatchRequest{p.hello, t, ops, producer, proof})
	if err != nil {
		return nil, err
	}
	var answer DispatchAnswer
	err = ownerChannel(ctx, func(ctx context.Context, client *http.Client, base, token string) error {
		return postOwner(ctx, client, base+DispatchPath, token, body, &answer)
	})
	return answer.Credentials, err
}
