// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	coreauth "github.com/devicechain-io/dc-microservice/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// consoleSession is a session with a server at the address the chart gives it, or at another.
func consoleSession(t *testing.T, resource, upstream string) *mcp.ClientSession {
	t.Helper()
	iss, validator := mustIssuerValidator(t)
	handler, _ := New(resource, "https://as.example.com", validator, testClient(upstream), DefaultLimits(), WithActuation(true), WithCommandProposals(true))
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	tok, err := iss.IssueOAuthAccess("acme", "a@b.c", []string{"viewer"}, []string{"alarm:propose", "command:propose"}, allActScopes, []string{resource}, false, "c", "j")
	require.NoError(t, err)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint: ts.URL, HTTPClient: &http.Client{Transport: bearerTransport{token: tok.Token}}, MaxRetries: -1, DisableStandaloneSSE: true}, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func alarmOutcome(status, verdict, preview, proposal string) string {
	return fmt.Sprintf(`{"data":{"proposeAlarmAction":{"status":%q,"verdict":%q,"requiredApprovals":1,"reasons":[],"digest":"d","targetCount":2,"preview":%s,"proposal":%s}}}`, status, verdict, preview, proposal)
}

const (
	storedProposal = `{"token":"p-1","kind":"ALARM_ACK","state":"PROPOSED","targets":["a1"],"approvals":[],"reasons":[],"reviewUrl":"https://evil.example/approvals/p-1"}`
	alarmPreviews  = `[{"alarmToken":"al-1","state":"ACTIVE"},{"alarmToken":"al-2","state":"ACTIVE"}]`
)

// dryRunOffer is the `submit` of one dry run as a client reads it, and its parsed arguments.
func dryRunOffer(t *testing.T, tool string, args map[string]any, body string) (name string, send map[string]any) {
	t.Helper()
	_, url := newRecordingUpstream(t, body)
	args["dryRun"] = true
	res, err := consoleSession(t, "https://iot.example.com/api/mcp", url).CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	mustSucceed(t, res, err)
	var out struct {
		Submit *struct {
			Tool      string `json:"tool"`
			Untrusted struct {
				Arguments Marked `json:"arguments"`
			} `json:"untrusted"`
		} `json:"submit"`
	}
	decodeStructured(t, res, &out)
	if out.Submit == nil {
		return "", nil
	}
	require.Equal(t, SourceAgent, out.Submit.Untrusted.Arguments.Source)
	require.NoError(t, json.Unmarshal([]byte(out.Submit.Untrusted.Arguments.Value), &send))
	return out.Submit.Tool, send
}

// What a passed dry run offers to send is what the platform checked, not what the caller typed,
// bound to it by the digest and with a key of its own. Nothing else offers anything.
func TestAPassedDryRunOffersExactlyWhatWasChecked(t *testing.T) {
	alarm := func() map[string]any {
		return map[string]any{"action": "clear", "alarmTokens": []any{"al-2", "al-1", "al-2"}, "requestId": "mine", "rationale": "why"}
	}
	offer := func(status, verdict, preview, proposal string) (string, map[string]any) {
		return dryRunOffer(t, "propose_alarm_action", alarm(), alarmOutcome(status, verdict, preview, proposal))
	}
	tool, first := offer("DRY_RUN", "APPROVE", alarmPreviews, "null")
	_, second := offer("DRY_RUN", "APPROVE", alarmPreviews, "null")
	require.Equal(t, "propose_alarm_action", tool)
	key := first["requestId"].(string)
	require.GreaterOrEqual(t, len(key), 26)
	require.NotEqual(t, key, second["requestId"])
	require.Equal(t, map[string]any{"action": "clear", "alarmTokens": []any{"al-1", "al-2"}, "requestId": key,
		"rationale": "why", "expectedDigest": "d", "dryRun": false}, first)
	for _, none := range [][4]string{
		{"DRY_RUN", "REFUSE", alarmPreviews, "null"},
		{"REFUSED", "REFUSE", alarmPreviews, "null"},
		{"PENDING_APPROVAL", "APPROVE", alarmPreviews, storedProposal},
		{"DRY_RUN", "APPROVE", `[{"alarmToken":"al-1","state":"ACTIVE"}]`, "null"}, // not every target is known
	} {
		_, send := offer(none[0], none[1], none[2], none[3])
		require.Nil(t, send, "%v", none)
	}

	command := func(preview string) (string, map[string]any) {
		return dryRunOffer(t, "propose_command", map[string]any{"deviceToken": "typed", "name": "typed", "payload": `{"n":1}`, "requestId": "mine"},
			`{"data":{"proposeCommand":{"status":"DRY_RUN","verdict":"APPROVE","requiredApprovals":1,"reasons":[],"digest":"d","targetCount":1,"preview":`+preview+`,"proposal":null}}}`)
	}
	tool, send := command(`{"deviceToken":"pump-1","incarnation":"7","command":"setRate","payload":"{\"n\":2}","payloadPresent":true,"impact":"NORMAL","definition":"PUBLISHED","cutoff":"2026-12-25T10:00:00Z"}`)
	require.Equal(t, "propose_command", tool)
	delete(send, "requestId")
	require.Equal(t, map[string]any{"deviceToken": "pump-1", "name": "setRate", "payload": `{"n":2}`, "expiresAt": "2026-12-25T10:00:00Z",
		"expectedDigest": "d", "dryRun": false}, send)
	_, send = command("null")
	require.Nil(t, send, "without the checked form there is nothing to offer")
}

// The offer, sent twice as it stands, reaches the area as the same key and the shown digest: the
// area then stores one proposal and answers EXISTING after it.
func TestAnOfferIsForwardedUnchanged(t *testing.T) {
	_, send := dryRunOffer(t, "propose_alarm_action", proposalArguments(), alarmOutcome("DRY_RUN", "APPROVE", alarmPreviews, "null"))
	up, url := newRecordingUpstream(t, alarmOutcome("PENDING_APPROVAL", "APPROVE", alarmPreviews, storedProposal))
	cs := consoleSession(t, "https://iot.example.com/api/mcp", url)
	for range 2 {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "propose_alarm_action", Arguments: send})
		mustSucceed(t, res, err)
		input := up.vars["input"].(map[string]any)
		require.Equal(t, send["requestId"], input["requestId"])
		require.Equal(t, "d", input["expectedDigest"])
	}
}

// A service from before the digest check refuses the whole request, so nothing is stored
// unchecked. The caller is told to wait, not shown the schema error.
func TestAnOlderServiceRefusesASubmissionBoundToADigest(t *testing.T) {
	for tool, args := range map[string]map[string]any{
		"propose_alarm_action": {"action": "ack", "alarmTokens": []string{"al-1"}, "requestId": "k", "expectedDigest": "d"},
		"propose_command":      {"deviceToken": "pump-1", "name": "setRate", "requestId": "k", "expectedDigest": "d"},
	} {
		_, url := newRecordingUpstream(t, `{"errors":[{"message":"Variable \"input\" has invalid value.\nField \"expectedDigest\" is not defined by type \"X\".","locations":[{"line":1,"column":2}]}]}`)
		res, err := consoleSession(t, "https://iot.example.com/api/mcp", url).CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
		require.NoError(t, err)
		require.True(t, res.IsError)
		text := res.Content[0].(*mcp.TextContent).Text
		require.Contains(t, text, "being upgraded", tool)
		require.NotContains(t, text, "not defined", tool)
	}
}

// Every way of reading a proposal links to the console of this instance, whatever the area said.
func TestAProposalLinksToThisInstancesConsole(t *testing.T) {
	read := func(resource, tool, area, body string) string {
		_, url := newRecordingUpstream(t, body)
		args := map[string]any{"area": area}
		if tool == "get_proposal" {
			args["token"] = "p-1"
		}
		res, err := consoleSession(t, resource, url).CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
		mustSucceed(t, res, err)
		if tool == "get_proposal" {
			var p Proposal
			decodeStructured(t, res, &p)
			return p.ReviewURL
		}
		var out ListMyProposalsOutput
		decodeStructured(t, res, &out)
		return out.Proposals[0].ReviewURL
	}
	const here = "https://iot.example.com/api/mcp"
	one := `{"data":{"agentProposal":` + storedProposal + `}}`
	page := `{"data":{"agentProposals":{"results":[` + storedProposal + `],"pagination":{"totalRecords":1}}}}`
	require.Equal(t, "https://iot.example.com/approvals/p-1", read(here, "get_proposal", "device-management", one))
	require.Equal(t, "https://iot.example.com/approvals/command-delivery/p-1", read(here, "get_proposal", "command-delivery", one))
	require.Equal(t, "https://iot.example.com/approvals/p-1", read(here, "list_my_proposals", "device-management", page))
	require.Empty(t, read("https://mcp.example.com", "get_proposal", "device-management", one), "no guess when the console's address is not known")

	hostile := Proposal{Token: "../x?y#z", Owner: &ProposalOwner{Area: "a/../b"}}
	hostile.handOff("https://iot.example.com")
	require.Equal(t, "https://iot.example.com/approvals/a%2F..%2Fb/..%2Fx%3Fy%23z", hostile.ReviewURL)
}

func TestConsoleOriginIsOnlyWhatTheChartServes(t *testing.T) {
	for resource, want := range map[string]string{
		"https://iot.example.com/api/mcp":      "https://iot.example.com",
		"http://localhost:8080/api/mcp":        "http://localhost:8080",
		"https://mcp.example.com":              "",
		"https://iot.example.com/api/mcp/":     "",
		"https://iot.example.com/sub/api/mcp":  "",
		"https://u:p@iot.example.com/api/mcp":  "",
		"javascript://iot.example.com/api/mcp": "",
		"/api/mcp":                             "",
	} {
		require.Equal(t, want, consoleOrigin(resource), resource)
	}
}

func TestProposeToolsSayHowToSubmitADryRun(t *testing.T) {
	cs, _ := skillSession(t, "acme", coreauth.ScopeReadOnly+" "+coreauth.ScopeActAlarms, true)
	tools, err := cs.ListTools(context.Background(), nil)
	require.NoError(t, err)
	for _, tool := range tools.Tools {
		if tool.Name == "propose_alarm_action" {
			require.Contains(t, tool.Description, "submit.untrusted.arguments")
		} else {
			require.NotContains(t, tool.Description, "submit.untrusted.arguments", tool.Name)
		}
	}
}
