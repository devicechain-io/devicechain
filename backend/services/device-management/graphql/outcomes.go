// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-device-management/internal/outcomeobserve"
	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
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

type OutcomeOfferResolver struct{ digest string }

func (r *OutcomeOfferResolver) State() string       { return model.IntentExecutionOffered }
func (r *OutcomeOfferResolver) TermsDigest() string { return r.digest }

func (r *SchemaResolver) outcomeCaller(ctx context.Context) error {
	if err := intentSeamCaller(ctx); err != nil {
		return err
	}
	if !r.GetApi(ctx).IntentActing {
		return outcomeobserve.Refusal(model.IntentExecutionUnavailable)
	}
	return nil
}

func (r *SchemaResolver) OfferOutcomeExecution(ctx context.Context, args struct{ Request string }) (*OutcomeOfferResolver, error) {
	if err := r.outcomeCaller(ctx); err != nil {
		return nil, err
	}
	var o outcome.Offer
	if len(args.Request) > intentseam.PageByteBudget || !outcome.Decode(args.Request, &o) {
		return nil, outcomeobserve.Refusal("INVALID_REVIEW")
	}
	digest, err := outcomeobserve.Offer(ctx, r.GetApi(ctx), o)
	if err != nil {
		return nil, err
	}
	return &OutcomeOfferResolver{digest}, nil
}

func (r *SchemaResolver) RevokeOutcomeOffer(ctx context.Context, args struct{ ReviewDigest string }) (bool, error) {
	if err := intentSeamCaller(ctx); err != nil {
		return false, err
	}
	err := outcomeobserve.Revoke(ctx, r.GetApi(ctx), args.ReviewDigest)
	return err == nil, err
}

func (r *SchemaResolver) StartOutcomeExecution(ctx context.Context, args struct{ ReviewDigest, TermsDigest string }) (string, error) {
	if _, err := fleetCaller(ctx, auth.IntentActuationPolicy, auth.DeviceWrite, auth.FleetOperate); err != nil {
		return "", err
	}
	if err := outcomeobserve.Start(ctx, r.GetApi(ctx), args.ReviewDigest, args.TermsDigest); err != nil {
		return "", err
	}
	return model.IntentExecutionUnconfirmed, nil
}

func (r *SchemaResolver) StopOutcomeExecution(ctx context.Context, args struct{ ReviewDigest string }) (bool, error) {
	if _, err := fleetCaller(ctx, auth.DeviceWrite); err != nil {
		return false, err
	}
	err := r.GetApi(ctx).StopOutcomeExecution(ctx, args.ReviewDigest)
	return err == nil, err
}
