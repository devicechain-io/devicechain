// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-device-management/internal/outcomeobserve"
	"github.com/devicechain-io/dc-microservice/outcome"
)

func (r *SchemaResolver) ObserveOutcomes(ctx context.Context, args struct{ Request string }) (string, error) {
	if err := intentSeamCaller(ctx); err != nil {
		return "", err
	}
	var b outcome.Batch
	if len(args.Request) > intentseam.PageByteBudget || !outcome.Decode(args.Request, &b) || !b.ValidSize() || len(b.After.Subject) > intentseam.PageByteBudget/16 {
		return "", errors.New("invalid outcome batch")
	}
	broker, _ := r.GetNats(ctx) // Read treats an absent manager as unavailable.
	a := outcomeobserve.Observe(ctx, r.GetApi(ctx), broker, b)
	wire, err := json.Marshal(a)
	if err != nil || len(wire) > intentseam.PageByteBudget/4 {
		wire, err = json.Marshal(outcome.Answer{Position: b.After, Reason: outcome.Unavailable})
	}
	return string(wire), err
}

func (r *SchemaResolver) InspectOutcomeTarget(ctx context.Context, args struct{ Spec string }) (string, error) {
	if err := intentSeamCaller(ctx); err != nil {
		return "", err
	}
	x, err := r.GetApi(ctx).InspectOutcomeTarget(ctx, args.Spec)
	if err != nil {
		return "", err
	}
	wire, err := json.Marshal(x)
	return string(wire), err
}
