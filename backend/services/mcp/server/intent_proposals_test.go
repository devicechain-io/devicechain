// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

func intentArguments() map[string]any {
	return map[string]any{"token": "dim-quay", "name": "Dim the quay", "requestId": "r1", "spec": map[string]any{
		"target": map[string]any{"groupToken": "quay", "groupVersion": 3}, "point": map[string]any{"configKey": "dim"},
		"value": map[string]any{"valueType": "LONG", "value": "40"}, "class": "SCHEDULE", "ceiling": map[string]any{"maxDevices": 100},
		"reconcile": map[string]any{"minIntervalSeconds": 60, "maxLinesPerReconcile": 50, "maxActuationsPerDevicePerDay": 4, "manualDwellSeconds": 0}}}
}

const storedIntentProposal = `{"token":"agp_1","kind":"INTENT_PUBLISH","state":"PROPOSED","targets":["quay:3"],"resultRef":null,
 "intent":{"token":"dim-quay","name":"Dim the quay","description":null,"spec":"{\"class\":\"SCHEDULE\"}","specDigest":"sha256:s"}}`

// The tool forwards the document under the caller's own token, answers what the platform
// observed, and returns the agent's own words only as marked text.
func TestProposeIntentForwardsUnderTheCallersToken(t *testing.T) {
	up, url := newRecordingUpstream(t, `{"data":{"proposeIntent":{"status":"PENDING_APPROVAL","verdict":"APPROVE","requiredApprovals":1,"reasons":[],"digest":"sha256:p","targetCount":12,
 "preview":{"eligibility":"ELIGIBLE","memberCount":12,"presentCount":3,"declarations":[{"declaredValueType":"LONG","count":12}]},"proposal":`+storedIntentProposal+`}}}`)
	cs, token := commandProposalSession(t, url, true, false, "read-only act:intents")
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "propose_intent", Arguments: intentArguments()})
	mustSucceed(t, res, err)
	var out IntentProposalOutcome
	decodeStructured(t, res, &out)
	require.Equal(t, 12, *out.Preview.MemberCount)
	require.Equal(t, "dim-quay", out.Proposal.Intent.Token)
	require.Equal(t, []string{"quay:3"}, out.Proposal.Targets)
	require.Equal(t, SourceAgent, out.Proposal.Untrusted.Spec.Source)
	require.Equal(t, "automation", out.Proposal.Owner.Area)

	require.Equal(t, "Bearer "+token, up.auth)
	sent := up.vars["input"].(map[string]any)
	require.JSONEq(t, `{"target":{"groupToken":"quay","groupVersion":3},"point":{"configKey":"dim"},"value":{"valueType":"LONG","value":"40"},
 "class":"SCHEDULE","ceiling":{"maxDevices":100},"reconcile":{"minIntervalSeconds":60,"maxLinesPerReconcile":50,"maxActuationsPerDevicePerDay":4,"manualDwellSeconds":0}}`, sent["spec"].(string))
}

// A passed dry run offers the same intent bound to what the platform observed, with a new key.
func TestAnIntentDryRunOffersWhatItPreviewed(t *testing.T) {
	answer := func(preview string) string {
		return `{"data":{"proposeIntent":{"status":"DRY_RUN","verdict":"APPROVE","requiredApprovals":1,"reasons":[],"digest":"sha256:p","targetCount":12,"preview":` + preview + `,"proposal":null}}}`
	}
	dry := func(preview string) (*mcp.ClientSession, *recordingUpstream, *ProposalSubmit) {
		up, url := newRecordingUpstream(t, answer(preview))
		cs, _ := commandProposalSession(t, url, true, false, "read-only act:intents")
		args := intentArguments()
		args["dryRun"] = true
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "propose_intent", Arguments: args})
		mustSucceed(t, res, err)
		var out IntentProposalOutcome
		decodeStructured(t, res, &out)
		return cs, up, out.Submit
	}
	_, _, none := dry("null")
	require.Nil(t, none)
	cs, up, submit := dry(`{"eligibility":"ELIGIBLE","memberCount":12}`)
	require.NotNil(t, submit)
	require.Equal(t, "propose_intent", submit.Tool)
	checked := up.vars["input"].(map[string]any)
	var send map[string]any
	require.NoError(t, json.Unmarshal([]byte(submit.Untrusted.Arguments.Value), &send))
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: submit.Tool, Arguments: send})
	mustSucceed(t, res, err)
	sent := up.vars["input"].(map[string]any)
	require.Equal(t, "sha256:p", sent["expectedDigest"])
	require.Equal(t, false, sent["dryRun"])
	require.NotEqual(t, "r1", sent["requestId"])
	require.JSONEq(t, checked["spec"].(string), sent["spec"].(string))
	require.Equal(t, checked["token"], sent["token"])
}

// The tool and its area's ledger open only to act:intents.
func TestIntentProposalsNeedTheirOwnScope(t *testing.T) {
	for scope, want := range map[string]bool{"act:alarms act:commands act:bulk-changes": false, "act:intents": true} {
		_, url := newRecordingUpstream(t, `{"data":{"agentProposal":`+storedIntentProposal+`}}`)
		cs, _ := commandProposalSession(t, url, true, true, "read-only "+scope)
		list, err := cs.ListTools(context.Background(), nil)
		require.NoError(t, err)
		require.Equal(t, want, containsName(toolNames(list.Tools), "propose_intent"), scope)
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_proposal", Arguments: map[string]any{"token": "agp_1", "area": "automation"}})
		require.NoError(t, err)
		require.Equal(t, want, !res.IsError, scope)
	}
}
