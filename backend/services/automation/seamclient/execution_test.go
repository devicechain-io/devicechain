// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package seamclient_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-automation/seamclient/seamtest"
	"github.com/devicechain-io/dc-microservice/outcome"
)

func TestTheExecutionCallsCarryTheExactTerms(t *testing.T) {
	wave := seamtest.Data("runIntentWave", `{"code":null}`)
	dm := seamtest.NewDeviceManagement(t, func(r seamtest.Request) seamtest.Reply {
		switch r.Field() {
		case "intentPermits":
			return seamtest.Data("intentPermits", `[{"permitId":"7","intentToken":"lights","approvalDigest":"a","approvalRound":2}]`)
		case "offerIntentExecution":
			return seamtest.Data("offerIntentExecution", `{"state":"OFFERED","termsDigest":"t"}`)
		}
		return wave
	})
	c := newClient(t, dm)
	permits, err := c.Permits(tenantCtx(t))
	require.NoError(t, err)
	require.Equal(t, []model.ExecutionPermit{{ID: "7", Token: "lights", ApprovalDigest: "a", ApprovalRound: 2}}, permits)

	got, err := c.OfferExecution(tenantCtx(t), model.ExecutionOffer{IntentID: 9, Token: "lights", Version: 3, Epoch: 4, CompilerBuild: "b",
		Spec: "{}", SpecDigest: "s", ApprovalDigest: "a", ApprovalRound: 2, ExpiresAt: time.Unix(0, 0), Members: []byte{1, 2},
		Reviewers: []model.PromotionReviewer{{Principal: "rae", Incarnation: "i"}}})
	require.NoError(t, err)
	require.Equal(t, &model.ExecutionState{State: "OFFERED", TermsDigest: "t"}, got)

	code, err := c.RunWave(tenantCtx(t), "7", "")
	require.NoError(t, err)
	require.Empty(t, code)
	wave = seamtest.Data("runIntentWave", `{"code":"PLAN_CHANGED"}`)
	code, err = c.RunWave(tenantCtx(t), "7", "PLAN_CHANGED")
	require.NoError(t, err)
	require.Equal(t, "PLAN_CHANGED", code)

	wave = seamtest.Data("withdrawIntentPermits", "true")
	require.NoError(t, c.WithdrawPermits(tenantCtx(t), []string{"7", "8"}))

	reqs := dm.Requests()
	require.Len(t, reqs, 5)
	require.Equal(t, map[string]any{"permitIds": []any{"7", "8"}}, reqs[4].Variables)
	require.Equal(t, map[string]any{"input": map[string]any{"intentId": "9", "intentToken": "lights", "version": float64(3), "epoch": "4",
		"compilerBuild": "b", "spec": "{}", "specDigest": "s", "approvalDigest": "a", "approvalRound": float64(2),
		"expiresAt": "1970-01-01T00:00:00Z", "members": "AQI=", "reviewers": []any{map[string]any{"principal": "rae", "incarnation": "i"}}}}, reqs[1].Variables)
	require.Equal(t, map[string]any{"permitId": "7"}, reqs[2].Variables)
	require.Equal(t, map[string]any{"permitId": "7", "stopCode": "PLAN_CHANGED"}, reqs[3].Variables)
}

func TestAnIncompleteExecutionAnswerIsNoAnswer(t *testing.T) {
	var reply seamtest.Reply
	dm := seamtest.NewDeviceManagement(t, func(seamtest.Request) seamtest.Reply { return reply })
	c := newClient(t, dm)
	for _, body := range []string{"null", `[{"permitId":"7","intentToken":"lights","approvalDigest":null}]`} {
		reply = seamtest.Data("intentPermits", body)
		_, err := c.Permits(tenantCtx(t))
		require.Error(t, err)
	}
	reply = seamtest.Data("offerIntentExecution", `{"state":"OFFERED","termsDigest":null}`)
	_, err := c.OfferExecution(tenantCtx(t), model.ExecutionOffer{})
	require.Error(t, err)
	reply = seamtest.Data("runIntentWave", "null")
	_, err = c.RunWave(tenantCtx(t), "7", "")
	require.Error(t, err)
	for _, body := range []string{"null", "false"} {
		reply = seamtest.Data("withdrawIntentPermits", body)
		require.Error(t, c.WithdrawPermits(tenantCtx(t), []string{"7"}))
	}
}

func TestOutcomeOfferReply(t *testing.T) {
	reply := seamtest.Errors("", `Cannot query field "offerOutcomeExecution" on type "Mutation".`)
	c := newClient(t, seamtest.NewDeviceManagement(t, func(seamtest.Request) seamtest.Reply { return reply }))
	o := outcome.Offer{Review: "canonical", ReviewDigest: "digest"}
	want, err := o.TermsDigest()
	require.NoError(t, err)
	state, err := c.OfferOutcomeExecution(tenantCtx(t), o)
	require.ErrorIs(t, err, model.ErrSeamUnserved)
	require.Nil(t, state)
	reply = seamtest.Data("offerOutcomeExecution", `{"state":"OFFERED","termsDigest":"wrong"}`)
	_, err = c.OfferOutcomeExecution(tenantCtx(t), o)
	require.Error(t, err)
	reply = seamtest.Data("offerOutcomeExecution", `{"state":"OFFERED","termsDigest":"`+want+`"}`)
	state, err = c.OfferOutcomeExecution(tenantCtx(t), o)
	require.NoError(t, err)
	require.Equal(t, &model.ExecutionState{State: "OFFERED", TermsDigest: want}, state)
	reply = seamtest.Data("revokeOutcomeOffer", "false")
	require.Error(t, c.RevokeOutcomeOffer(tenantCtx(t), o.ReviewDigest))
}

func TestOutcomeConfirmationWire(t *testing.T) {
	reply := seamtest.Errors("", `Cannot query field "outcomePermits" on type "Query".`)
	dm := seamtest.NewDeviceManagement(t, func(seamtest.Request) seamtest.Reply { return reply })
	c := newClient(t, dm)
	_, _, err := c.OutcomePermits(tenantCtx(t), "")
	require.ErrorIs(t, err, model.ErrSeamUnserved)
	reply = seamtest.Data("outcomePermits", `{"rows":[{"permitId":"7","reviewDigest":"r","termsDigest":"t"}],"next":""}`)
	rows, _, err := c.OutcomePermits(tenantCtx(t), "")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	reply = seamtest.Data("confirmOutcomePermit", "true")
	require.NoError(t, c.ConfirmOutcomePermit(tenantCtx(t), rows[0], ""))
	require.Equal(t, map[string]any{"permitId": "7", "reviewDigest": "r", "termsDigest": "t", "reason": ""}, dm.Requests()[2].Variables)
}
