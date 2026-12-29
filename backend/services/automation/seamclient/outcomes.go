// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package seamclient

import (
	"context"
	"encoding/json"
	"reflect"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-microservice/outcome"
)

const inspectQuery = `query InspectOutcomeTarget($spec: String!) {
  inspectOutcomeTarget(spec: $spec)
}`

var inspectDocument = Document{Op: OpOutcomes, Field: "inspectOutcomeTarget", Text: inspectQuery}

func (c *Client) InspectOutcomeTarget(ctx context.Context, spec string) (x outcome.Inspection, err error) {
	var wire string
	err = c.query(ctx, inspectDocument, map[string]any{"spec": spec}, &wire, func(present bool) (bool, error) {
		if !present || !outcome.Decode(wire, &x) || x.ActingAvailable != (len(x.Reasons) == 0) || x.ActingAvailable && !x.TrialAllowed {
			return false, malformed(inspectDocument, "invalid outcome inspection")
		}
		return !x.TrialAllowed, nil
	})
	return x, err
}

const outcomesQuery = `query IntentSeamOutcomes($request: String!) {
  observeOutcomes(request: $request)
}`

var outcomesDocument = Document{Op: OpOutcomes, Field: "observeOutcomes", Text: outcomesQuery}

// ObserveOutcomes preserves model.ErrSeamUnserved from query during rolling upgrades.
func (c *Client) ObserveOutcomes(ctx context.Context, b outcome.Batch) (outcome.Answer, error) {
	request, err := json.Marshal(b)
	if err != nil {
		return outcome.Answer{}, err
	}
	var wire string
	var a outcome.Answer
	err = c.query(ctx, outcomesDocument, map[string]any{"request": string(request)}, &wire, func(present bool) (bool, error) {
		bad := malformed(outcomesDocument, "missing or inconsistent outcome batch")
		if !present || !outcome.Decode(wire, &a) || !b.ValidSize() {
			return false, bad
		}
		if !a.Complete {
			switch a.Reason {
			case outcome.Unavailable, outcome.ResetRequired:
				if len(a.Rows) == 0 && a.Position == b.After {
					return true, nil
				}
			}
			return false, bad
		}
		p := a.Position
		if a.Reason != "" || len(a.Rows) != len(b.Targets) || p.Subject == "" || p.Generation.IsZero() || !p.Epoch.Equal(b.Epoch) ||
			b.After.Subject != "" && (p.Subject != b.After.Subject || !p.Generation.Equal(b.After.Generation) || p.Sequence < b.After.Sequence) {
			return false, bad
		}
		for i, r := range a.Rows {
			t := b.Targets[i]
			if r.Token != t.Token || r.Version != t.Version {
				return false, bad
			}
			if (r.Reason == outcome.TargetChanged || r.Reason == outcome.Unavailable) &&
				reflect.DeepEqual(r, outcome.Result{Token: t.Token, Version: t.Version, Reason: r.Reason}) {
				continue
			}
			if r.Incarnation != t.Incarnation || r.Generation != t.Generation {
				return false, bad
			}
			if r.Reason == outcome.BaselineChanged && r.Device != "" && r.Revision > 0 && r.KeyGeneration > 0 && reflect.DeepEqual(r.Window, outcome.Window{}) {
				continue
			}
			if r.Reason != "" || r.Window.Binding == "" || !r.Window.ValidSize() {
				return false, bad
			}
		}
		return false, nil
	})
	if err != nil {
		return outcome.Answer{}, err
	}
	return a, nil
}

const offerOutcomeMutation = `mutation OfferOutcomeExecution($request: String!) {
  offerOutcomeExecution(request: $request) { state termsDigest }
}`
const revokeOutcomeMutation = `mutation RevokeOutcomeOffer($reviewDigest: String!) {
  revokeOutcomeOffer(reviewDigest: $reviewDigest)
}`

var offerOutcomeDocument = Document{Op: OpOffer, Field: "offerOutcomeExecution", Text: offerOutcomeMutation}
var revokeOutcomeDocument = Document{Op: OpWithdraw, Field: "revokeOutcomeOffer", Text: revokeOutcomeMutation}

func (c *Client) OfferOutcomeExecution(ctx context.Context, o outcome.Offer) (*model.ExecutionState, error) {
	request, err := json.Marshal(o)
	if err != nil {
		return nil, err
	}
	want, err := o.TermsDigest()
	if err != nil {
		return nil, err
	}
	var w model.ExecutionState
	err = c.query(ctx, offerOutcomeDocument, map[string]any{"request": string(request)}, &w, func(present bool) (bool, error) {
		if !present || w.State != "OFFERED" || w.TermsDigest != want {
			return false, malformed(offerOutcomeDocument, "unconfirmed outcome terms")
		}
		return false, nil
	})
	if err != nil {
		return nil, err
	}
	return &w, nil
}

func (c *Client) RevokeOutcomeOffer(ctx context.Context, digest string) error {
	var done bool
	err := c.query(ctx, revokeOutcomeDocument, map[string]any{"reviewDigest": digest}, &done, required(revokeOutcomeDocument))
	if err == nil && !done {
		return malformed(revokeOutcomeDocument, "revocation not acknowledged")
	}
	return err
}

const outcomePermitsQuery = `query OutcomePermits($after: String!) {
  outcomePermits(after: $after) { rows { permitId reviewDigest termsDigest } next }
}`
const confirmOutcomeMutation = `mutation ConfirmOutcomePermit($permitId: String!, $reviewDigest: String!, $termsDigest: String!, $reason: String!) {
  confirmOutcomePermit(permitId: $permitId, reviewDigest: $reviewDigest, termsDigest: $termsDigest, reason: $reason)
}`

var outcomePermitsDocument = Document{Op: OpPermits, Field: "outcomePermits", Text: outcomePermitsQuery}
var confirmOutcomeDocument = Document{Op: OpPermits, Field: "confirmOutcomePermit", Text: confirmOutcomeMutation}

func (c *Client) OutcomePermits(ctx context.Context, after string) ([]model.OutcomePermit, string, error) {
	var page struct {
		Rows []model.OutcomePermit
		Next *string
	}
	doc := outcomePermitsDocument
	if err := c.query(ctx, doc, map[string]any{"after": after}, &page, required(doc)); err != nil {
		return nil, "", err
	}
	if page.Rows == nil || page.Next == nil || *page.Next != "" && *page.Next == after {
		return nil, "", malformed(doc, "invalid permit page")
	}
	for _, p := range page.Rows {
		if p.PermitID == "" || p.ReviewDigest == "" || p.TermsDigest == "" {
			return nil, "", malformed(doc, "incomplete permit")
		}
	}
	return page.Rows, *page.Next, nil
}

func (c *Client) ConfirmOutcomePermit(ctx context.Context, p model.OutcomePermit, reason string) error {
	var done bool
	doc := confirmOutcomeDocument
	err := c.query(ctx, doc, map[string]any{"permitId": p.PermitID, "reviewDigest": p.ReviewDigest,
		"termsDigest": p.TermsDigest, "reason": reason}, &done, required(doc))
	if err == nil && !done {
		return malformed(doc, "confirmation not acknowledged")
	}
	return err
}
