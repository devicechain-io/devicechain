// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	h "github.com/devicechain-io/dc-microservice/handoff"
)

var _ controljournal.GateAPI = (*Api)(nil)

// decodeGate takes exactly one signed handoff envelope of the type its path serves. A registry-
// signed owner operation, a second value or an unknown field is not one.
func decodeGate[T any](raw []byte, into *T) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(into) != nil || d.More() {
		return controljournal.ErrGateRequest
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return controljournal.ErrGateRequest
	}
	return nil
}

// gateStore is the dispatch store the owner listener serves the gate through. Until a build
// installs one the listener answers that the store is unavailable, which its caller retries.
func (api *Api) gateStore() (*DispatchStore, error) {
	if api.DispatchGate == nil {
		return nil, controljournal.ErrStoreUnavailable
	}
	return api.DispatchGate, nil
}

// AnswerSeal serves device-management's seal. The store authenticates the envelope and the
// tenant it names; nothing here trusts the body.
func (api *Api) AnswerSeal(ctx context.Context, raw []byte) ([]byte, error) {
	var in h.Envelope[h.Intent]
	if err := decodeGate(raw, &in); err != nil {
		return nil, err
	}
	store, err := api.gateStore()
	if err != nil {
		return nil, err
	}
	ctx = core.WithTenant(ctx, in.Body.Binding.Activation.Tenant)
	if p, ok := store.Authority.(gatePreparer); ok {
		if err := p.PrepareDrain(ctx, in); err != nil {
			return nil, err
		}
	}
	out, err := store.Seal(ctx, in)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

// AnswerView serves the gate's coordinates in every gate state. The listener has checked that a
// registered device-management process signed for exactly this tenant.
func (api *Api) AnswerView(ctx context.Context, tenant string) ([]byte, error) {
	store, err := api.gateStore()
	if err != nil {
		return nil, err
	}
	b, err := store.BrokerBinding(core.WithTenant(ctx, tenant))
	if err != nil {
		return nil, err
	}
	return json.Marshal(b)
}

// AnswerReopen serves device-management's decision. It answers with an empty envelope on success,
// which the listener sends as an acknowledgement.
func (api *Api) AnswerReopen(ctx context.Context, raw []byte) ([]byte, error) {
	var in h.Envelope[h.Decision]
	if err := decodeGate(raw, &in); err != nil {
		return nil, err
	}
	store, err := api.gateStore()
	if err != nil {
		return nil, err
	}
	ctx = core.WithTenant(ctx, in.Body.Intent.Binding.Activation.Tenant)
	if p, ok := store.Authority.(gatePreparer); ok {
		if err := p.PrepareDecision(ctx); err != nil {
			return nil, err
		}
	}
	if err := store.Reopen(ctx, in); err != nil {
		return nil, err
	}
	return []byte(`{}`), nil
}
