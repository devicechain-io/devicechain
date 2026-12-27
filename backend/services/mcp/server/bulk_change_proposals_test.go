// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

func bulkArguments() map[string]any {
	return map[string]any{"name": "Move to north", "kind": "config.set", "configSet": map[string]any{"key": "site", "value": "north", "valueType": "STRING"},
		"deviceTokens": []string{"d1", "d2"}, "failureThreshold": 2, "requestId": "r1", "rationale": "the site was renamed"}
}

const storedBulkProposal = `{"token":"agp_1","kind":"BULK_CHANGE","state":"PROPOSED","targets":["d1","d2"],"resultRef":null,
 "bulkChange":{"name":"Move to north","kind":"config.set","change":"{\"key\":\"site\"}","contractDigest":"sha256:c"},"rationale":"the site was renamed"}`

// The tool forwards the change under the caller's own token, answers the platform's plan, and
// returns the agent's own words only as marked text.
func TestProposeBulkChangeForwardsUnderTheCallersToken(t *testing.T) {
	up, url := newRecordingUpstream(t, `{"data":{"proposeBulkChange":{"status":"PENDING_APPROVAL","verdict":"APPROVE","requiredApprovals":1,"reasons":[],"digest":"sha256:p","targetCount":2,
 "plan":{"admittedCount":2,"refusedCount":0,"refusals":[],"contractDigest":"sha256:c"},"proposal":`+storedBulkProposal+`}}}`)
	cs, token := commandProposalSession(t, url, true, false, "read-only act:bulk-changes")
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "propose_bulk_change", Arguments: bulkArguments()})
	mustSucceed(t, res, err)
	var out BulkChangeProposalOutcome
	decodeStructured(t, res, &out)
	require.Equal(t, 2, out.Plan.AdmittedCount)
	require.Equal(t, "sha256:c", out.Proposal.BulkChange.ContractDigest)
	require.Equal(t, "Move to north", out.Proposal.Untrusted.Name.Value)
	require.Equal(t, SourceAgent, out.Proposal.Untrusted.Change.Source)

	require.Equal(t, "Bearer "+token, up.auth)
	sent := up.vars["input"].(map[string]any)
	require.Equal(t, map[string]any{"failureThreshold": float64(2)}, sent["safety"])
	require.NotContains(t, sent, "facetsSet")
}

// A passed dry run offers the same change bound to the plan's digest and with a new key. A plan with a
// refusal, or an answer without a digest, offers nothing.
func TestABulkDryRunOffersWhatItPlanned(t *testing.T) {
	const plan = `{"admittedCount":2,"refusedCount":0,"refusals":[],"contractDigest":"sha256:c"}`
	dry := func(digest, plan string) *ProposalSubmit {
		up, url := newRecordingUpstream(t, `{"data":{"proposeBulkChange":{"status":"DRY_RUN","verdict":"APPROVE","requiredApprovals":1,"reasons":[],"digest":`+digest+`,"targetCount":2,"plan":`+plan+`,"proposal":null}}}`)
		cs, _ := commandProposalSession(t, url, true, false, "read-only act:bulk-changes")
		args := bulkArguments()
		args["dryRun"] = true
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "propose_bulk_change", Arguments: args})
		mustSucceed(t, res, err)
		var out BulkChangeProposalOutcome
		decodeStructured(t, res, &out)
		if out.Submit == nil {
			return nil
		}
		var send map[string]any
		require.NoError(t, json.Unmarshal([]byte(out.Submit.Untrusted.Arguments.Value), &send))
		// The offer reaches the area as it stands.
		res, err = cs.CallTool(context.Background(), &mcp.CallToolParams{Name: out.Submit.Tool, Arguments: send})
		mustSucceed(t, res, err)
		input := up.vars["input"].(map[string]any)
		require.Equal(t, "sha256:p", input["expectedDigest"])
		require.Equal(t, send["requestId"], input["requestId"])
		require.NotEqual(t, "r1", send["requestId"])
		require.Equal(t, false, input["dryRun"])
		delete(send, "requestId")
		require.Equal(t, map[string]any{"name": "Move to north", "kind": "config.set", "configSet": map[string]any{"key": "site", "value": "north", "valueType": "STRING"},
			"deviceTokens": []any{"d1", "d2"}, "failureThreshold": float64(2), "rationale": "the site was renamed", "expectedDigest": "sha256:p", "dryRun": false}, send)
		return out.Submit
	}
	require.NotNil(t, dry(`"sha256:p"`, plan))
	require.Nil(t, dry("null", plan))
	require.Nil(t, dry(`"sha256:p"`, "null"))
	require.Nil(t, dry(`"sha256:p"`, `{"admittedCount":1,"refusedCount":1,"refusals":[{"token":"d2","code":"TARGET_NOT_FOUND"}],"contractDigest":"sha256:c"}`))
}

// The tool is served only to a token that carries act:bulk-changes, and no other act scope opens it.
func TestProposeBulkChangeNeedsItsOwnScope(t *testing.T) {
	for scope, want := range map[string]bool{"act:alarms act:commands": false, "act:bulk-changes": true} {
		cs, _ := commandProposalSession(t, "http://unused.invalid", true, true, "read-only "+scope)
		list, err := cs.ListTools(context.Background(), nil)
		require.NoError(t, err)
		require.Equal(t, want, containsName(toolNames(list.Tools), "propose_bulk_change"), scope)
		if !want {
			_, err = cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "propose_bulk_change", Arguments: bulkArguments()})
			require.ErrorContains(t, err, "act scope")
		}
	}
}

// A caller without act:bulk-changes never sends the new fields, which a v2.0 pod does not know.
func TestProposalReadsAskForBulkFieldsOnlyWithTheScope(t *testing.T) {
	for scope, want := range map[string]bool{"act:alarms": false, "act:bulk-changes": true} {
		up, url := newRecordingUpstream(t, `{"data":{"agentProposal":`+storedBulkProposal+`}}`)
		cs, _ := commandProposalSession(t, url, true, false, "read-only "+scope)
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_proposal", Arguments: map[string]any{"token": "agp_1"}})
		mustSucceed(t, res, err)
		require.Equal(t, want, strings.Contains(up.query, "bulkChange"), scope)
	}
}
