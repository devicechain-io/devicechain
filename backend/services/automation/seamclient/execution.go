// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package seamclient

import (
	"context"
	"encoding/base64"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-automation/model"
)

var _ model.Executor = (*Client)(nil)

// Permits lists the tenant's open permits.
func (c *Client) Permits(ctx context.Context) ([]model.ExecutionPermit, error) {
	var w []struct {
		PermitID       string `json:"permitId"`
		IntentToken    string `json:"intentToken"`
		ApprovalDigest string `json:"approvalDigest"`
		ApprovalRound  int32  `json:"approvalRound"`
	}
	err := c.query(ctx, permitsDocument, nil, &w, required(permitsDocument))
	if err != nil {
		return nil, err
	}
	out := make([]model.ExecutionPermit, len(w))
	for i, p := range w {
		if p.PermitID == "" || p.IntentToken == "" || p.ApprovalDigest == "" {
			return nil, malformed(permitsDocument, "a field is missing")
		}
		out[i] = model.ExecutionPermit{ID: p.PermitID, Token: p.IntentToken, ApprovalDigest: p.ApprovalDigest, ApprovalRound: p.ApprovalRound}
	}
	return out, nil
}

// required refuses an answer without the document's field. An absent list is not an empty one.
func required(doc Document) func(bool) (bool, error) {
	return func(present bool) (bool, error) {
		if !present {
			return false, malformed(doc, "the field is null or absent")
		}
		return false, nil
	}
}

// OfferExecution hands over the terms of a finished review. It lets nothing act.
func (c *Client) OfferExecution(ctx context.Context, o model.ExecutionOffer) (*model.ExecutionState, error) {
	var w struct{ State, TermsDigest *string }
	reviewers := make([]map[string]any, len(o.Reviewers))
	for i, p := range o.Reviewers {
		reviewers[i] = map[string]any{"principal": p.Principal, "incarnation": p.Incarnation}
	}
	err := c.query(ctx, offerDocument, map[string]any{"input": map[string]any{
		"intentId": strconv.FormatInt(o.IntentID, 10), "intentToken": o.Token, "version": o.Version, "epoch": strconv.FormatInt(o.Epoch, 10),
		"compilerBuild": o.CompilerBuild, "spec": o.Spec, "specDigest": o.SpecDigest, "approvalDigest": o.ApprovalDigest,
		"approvalRound": o.ApprovalRound, "expiresAt": o.ExpiresAt.UTC().Format(time.RFC3339Nano),
		"members": base64.StdEncoding.EncodeToString(o.Members), "reviewers": reviewers,
	}}, &w, required(offerDocument))
	if err != nil {
		return nil, err
	}
	if w.State == nil || w.TermsDigest == nil {
		return nil, malformed(offerDocument, "a field is missing")
	}
	return &model.ExecutionState{State: *w.State, TermsDigest: *w.TermsDigest}, nil
}

// RunWave confirms a permit, or closes it with stop.
func (c *Client) RunWave(ctx context.Context, permit, stop string) (string, error) {
	var w struct{ Code *string }
	vars := map[string]any{"permitId": permit}
	if stop != "" {
		vars["stopCode"] = stop
	}
	if err := c.query(ctx, waveDocument, vars, &w, required(waveDocument)); err != nil || w.Code == nil {
		return "", err
	}
	return *w.Code, nil
}

// WithdrawPermits closes the permits together. Only true is an acknowledgment.
func (c *Client) WithdrawPermits(ctx context.Context, permits []string) error {
	var done bool
	err := c.query(ctx, withdrawDocument, map[string]any{"permitIds": permits}, &done, required(withdrawDocument))
	if err == nil && !done {
		err = malformed(withdrawDocument, "the withdrawal was not acknowledged")
	}
	return err
}
