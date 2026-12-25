// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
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

func alarmOutcome(status, verdict, proposal string) string {
	return fmt.Sprintf(`{"data":{"proposeAlarmAction":{"status":%q,"verdict":%q,"requiredApprovals":1,"reasons":[],"digest":"d","targetCount":1,"preview":[],"proposal":%s}}}`, status, verdict, proposal)
}

const storedProposal = `{"token":"p-1","kind":"ALARM_ACK","state":"PROPOSED","targets":["a1"],"approvals":[],"reasons":[],"reviewUrl":"https://evil.example/approvals/p-1"}`

// Only a dry run that passed offers a submission, with a new key each time, and with the tool
// that made it. The key is this server's, never one the area or the caller sent.
func TestOnlyAPassedDryRunOffersASubmission(t *testing.T) {
	args := proposalArguments()
	args["dryRun"] = true
	offer := func(body string) *ProposalSubmit {
		_, url := newRecordingUpstream(t, body)
		res, err := consoleSession(t, "https://iot.example.com/api/mcp", url).CallTool(context.Background(), &mcp.CallToolParams{Name: "propose_alarm_action", Arguments: args})
		mustSucceed(t, res, err)
		var out ProposalOutcome
		decodeStructured(t, res, &out)
		return out.Submit
	}
	first, second := offer(alarmOutcome("DRY_RUN", "APPROVE", "null")), offer(alarmOutcome("DRY_RUN", "APPROVE", "null"))
	require.Equal(t, "propose_alarm_action", first.Tool)
	require.GreaterOrEqual(t, len(first.RequestID), 26)
	require.NotEqual(t, first.RequestID, second.RequestID)
	require.NotEqual(t, args["requestId"], first.RequestID)
	require.Nil(t, offer(alarmOutcome("DRY_RUN", "REFUSE", "null")))
	require.Nil(t, offer(alarmOutcome("REFUSED", "REFUSE", "null")))
	require.Nil(t, offer(alarmOutcome("PENDING_APPROVAL", "APPROVE", storedProposal)))
	require.Equal(t, "propose_command", (func() *ProposalSubmit {
		o := CommandProposalOutcome{Status: "DRY_RUN", Verdict: "APPROVE"}
		o.handOff("propose_command", "")
		return o.Submit
	})().Tool)
}

// The offered key, sent twice with the same arguments, reaches the area as the same key: the
// area then answers EXISTING. That is the whole of the idempotency this server adds.
func TestAnOfferedKeyIsForwardedUnchanged(t *testing.T) {
	up, url := newRecordingUpstream(t, alarmOutcome("PENDING_APPROVAL", "APPROVE", storedProposal))
	cs := consoleSession(t, "https://iot.example.com/api/mcp", url)
	args := proposalArguments()
	args["requestId"] = newProposalSubmit("propose_alarm_action", "DRY_RUN", "APPROVE").RequestID
	for range 2 {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "propose_alarm_action", Arguments: args})
		mustSucceed(t, res, err)
		require.Equal(t, args["requestId"], up.vars["input"].(map[string]any)["requestId"])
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
	hostile.handOff("", "https://iot.example.com")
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
			require.Contains(t, tool.Description, "submit.requestId")
		} else {
			require.NotContains(t, tool.Description, "submit.requestId", tool.Name)
		}
	}
}
