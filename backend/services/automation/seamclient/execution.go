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

type executionWire struct {
	State          *string `json:"state"`
	TermsDigest    *string `json:"termsDigest"`
	ApprovalDigest *string `json:"approvalDigest"`
	ApprovalRound  *int32  `json:"approvalRound"`
}

func (w executionWire) state(doc Document) (*model.ExecutionState, error) {
	if w.State == nil || w.TermsDigest == nil || w.ApprovalDigest == nil || w.ApprovalRound == nil {
		return nil, malformed(doc, "a field is missing")
	}
	return &model.ExecutionState{State: *w.State, TermsDigest: *w.TermsDigest, ApprovalDigest: *w.ApprovalDigest,
		ApprovalRound: *w.ApprovalRound}, nil
}

// Execution asks which permission device-management holds for the intent. Null is "none", an answer.
func (c *Client) Execution(ctx context.Context, token string) (*model.ExecutionState, error) {
	var w executionWire
	var out *model.ExecutionState
	err := c.query(ctx, executionDocument, map[string]any{"intentToken": token}, &w, func(present bool) (bool, error) {
		if !present {
			return false, nil
		}
		var err error
		out, err = w.state(executionDocument)
		return false, err
	})
	return out, err
}

// OfferExecution hands over the terms of a finished review. It lets nothing act.
func (c *Client) OfferExecution(ctx context.Context, o model.ExecutionOffer) (*model.ExecutionState, error) {
	var w executionWire
	var out *model.ExecutionState
	err := c.query(ctx, offerDocument, map[string]any{"input": map[string]any{
		"intentId": strconv.FormatInt(o.IntentID, 10), "intentToken": o.Token, "version": o.Version, "epoch": strconv.FormatInt(o.Epoch, 10),
		"compilerBuild": o.CompilerBuild, "spec": o.Spec, "specDigest": o.SpecDigest, "approvalDigest": o.ApprovalDigest,
		"approvalRound": o.ApprovalRound, "expiresAt": o.ExpiresAt.UTC().Format(time.RFC3339Nano),
		"members": base64.StdEncoding.EncodeToString(o.Members),
	}}, &w, func(bool) (bool, error) {
		var err error
		out, err = w.state(offerDocument)
		return false, err
	})
	return out, err
}

// RunWave asks for the next bulk change of an acting intent.
func (c *Client) RunWave(ctx context.Context, r model.ExecutionWave) (string, error) {
	var w struct {
		Code *string `json:"code"`
	}
	err := c.query(ctx, waveDocument, map[string]any{"input": map[string]any{
		"intentId": strconv.FormatInt(r.IntentID, 10), "intentToken": r.Token, "version": r.Version, "epoch": strconv.FormatInt(r.Epoch, 10),
		"specDigest": r.SpecDigest, "approvalDigest": r.ApprovalDigest, "approvalRound": r.ApprovalRound, "standing": r.Standing,
	}}, &w, func(present bool) (bool, error) {
		if !present {
			return false, malformed(waveDocument, "the field is null or absent")
		}
		return false, nil
	})
	if err != nil || w.Code == nil {
		return "", err
	}
	return *w.Code, nil
}
