// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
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
