// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package seamclient_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-automation/seamclient/seamtest"
)

const executionBody = `{"state":"ACTIVE","termsDigest":"t","approvalDigest":"a","approvalRound":2}`

func TestTheExecutionCallsCarryTheExactTerms(t *testing.T) {
	wave := seamtest.Data("runIntentWave", `{"code":null}`)
	dm := seamtest.NewDeviceManagement(t, func(r seamtest.Request) seamtest.Reply {
		switch r.Field() {
		case "intentExecution":
			return seamtest.Data("intentExecution", executionBody)
		case "offerIntentExecution":
			return seamtest.Data("offerIntentExecution", executionBody)
		}
		return wave
	})
	c := newClient(t, dm)
	want := &model.ExecutionState{State: "ACTIVE", TermsDigest: "t", ApprovalDigest: "a", ApprovalRound: 2}
	got, err := c.Execution(tenantCtx(t), "lights")
	require.NoError(t, err)
	require.Equal(t, want, got)

	got, err = c.OfferExecution(tenantCtx(t), model.ExecutionOffer{IntentID: 9, Token: "lights", Version: 3, Epoch: 4, CompilerBuild: "b",
		Spec: "{}", SpecDigest: "s", ApprovalDigest: "a", ApprovalRound: 2, ExpiresAt: time.Unix(0, 0), Members: []byte{1, 2}})
	require.NoError(t, err)
	require.Equal(t, want, got)

	code, err := c.RunWave(tenantCtx(t), model.ExecutionWave{IntentID: 9, Token: "lights", Version: 3, Epoch: 4, SpecDigest: "s",
		ApprovalDigest: "a", ApprovalRound: 2})
	require.NoError(t, err)
	require.Empty(t, code)
	wave = seamtest.Data("runIntentWave", `{"code":"WAVE_NOT_DUE"}`)
	code, err = c.RunWave(tenantCtx(t), model.ExecutionWave{Token: "lights"})
	require.NoError(t, err)
	require.Equal(t, "WAVE_NOT_DUE", code)

	reqs := dm.Requests()
	require.Len(t, reqs, 4)
	require.Equal(t, map[string]any{"input": map[string]any{"intentId": "9", "intentToken": "lights", "version": float64(3), "epoch": "4",
		"compilerBuild": "b", "spec": "{}", "specDigest": "s", "approvalDigest": "a", "approvalRound": float64(2),
		"expiresAt": "1970-01-01T00:00:00Z", "members": "AQI="}}, reqs[1].Variables)
	require.Equal(t, map[string]any{"input": map[string]any{"intentId": "9", "intentToken": "lights", "version": float64(3), "epoch": "4",
		"specDigest": "s", "approvalDigest": "a", "approvalRound": float64(2), "standing": false}}, reqs[2].Variables)
}

func TestAnIncompleteExecutionAnswerIsNoAnswer(t *testing.T) {
	reply := seamtest.Data("intentExecution", "null")
	dm := seamtest.NewDeviceManagement(t, func(seamtest.Request) seamtest.Reply { return reply })
	c := newClient(t, dm)
	got, err := c.Execution(tenantCtx(t), "lights")
	require.NoError(t, err)
	require.Nil(t, got, "null is device-management saying it holds none")

	reply = seamtest.Data("intentExecution", `{"state":"ACTIVE","termsDigest":"t","approvalDigest":"a","approvalRound":null}`)
	_, err = c.Execution(tenantCtx(t), "lights")
	require.Error(t, err)
	reply = seamtest.Data("runIntentWave", "null")
	_, err = c.RunWave(tenantCtx(t), model.ExecutionWave{Token: "lights"})
	require.Error(t, err)
}
