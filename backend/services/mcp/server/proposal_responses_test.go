// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

func TestStoredProposalRequiresNonemptyToken(t *testing.T) {
	for tool, field := range map[string]string{"propose_alarm_action": "proposeAlarmAction", "propose_command": "proposeCommand"} {
		for _, status := range []string{"PENDING_APPROVAL", "EXISTING"} {
			for _, tc := range []struct{ name, stored, token string }{
				{"missing", `{}`, ""},
				{"empty", `{"token":""}`, ""},
				{"valid", `{"token":"p1"}`, "p1"},
			} {
				t.Run(tool+"/"+status+"/"+tc.name, func(t *testing.T) {
					body := `{"data":{"` + field + `":{"status":"` + status + `","verdict":"APPROVE","proposal":` + tc.stored + `}}}`
					_, url := newRecordingUpstream(t, body)
					cs, args := proposalAuditSession(t, tool, url)
					buf := captureLog(t)
					res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
					require.NoError(t, err)
					if tc.token == "" {
						require.True(t, res.IsError)
						require.Nil(t, res.StructuredContent)
						requireProposalAudit(t, onlyAuditLine(t, buf), "", "")
						return
					}
					mustSucceed(t, res, err)
					var out ProposalOutcome
					decodeStructured(t, res, &out)
					require.NotNil(t, out.Proposal)
					require.Equal(t, tc.token, out.Proposal.Token)
					requireProposalAudit(t, onlyAuditLine(t, buf), tc.token, "APPROVE")
				})
			}
		}
	}
}

func TestListMyProposalsRejectsIncompletePage(t *testing.T) {
	for _, area := range []string{"device-management", "command-delivery"} {
		t.Run(area, func(t *testing.T) {
			req := authedReq("caller")
			req.Extra.TokenInfo.Scopes = []string{"act:commands"}
			in := ListMyProposalsInput{Area: area}
			for _, body := range []string{
				`{}`, `{"data":null}`, `{"data":{}}`, `{"data":{"agentProposals":null}}`,
				`{"data":{"agentProposals":{"pagination":{"totalRecords":0}}}}`,
				`{"data":{"agentProposals":{"results":null,"pagination":{"totalRecords":0}}}}`,
				`{"data":{"agentProposals":{"results":[{"token":"p1"}]}}}`,
				`{"data":{"agentProposals":{"results":[],"pagination":null}}}`,
				`{"data":{"agentProposals":{"results":[],"pagination":{}}}}`,
				`{"data":{"agentProposals":{"results":[],"pagination":{"totalRecords":null}}}}`,
			} {
				_, url := newRecordingUpstream(t, body)
				res, out, err := NewTools(testClient(url)).ListMyProposals(t.Context(), req, in)
				if err == nil || res != nil || len(out.Proposals) != 0 {
					t.Errorf("accepted incomplete page %s: result=%v err=%v", body, res != nil, err)
				}
			}
			_, url := newRecordingUpstream(t, `{"data":{"agentProposals":{"results":[],"pagination":{"totalRecords":0}}}}`)
			res, out, err := NewTools(testClient(url)).ListMyProposals(t.Context(), req, in)
			require.NoError(t, err)
			require.NotNil(t, res)
			require.Equal(t, ListMyProposalsOutput{Proposals: []Proposal{}}, out)
		})
	}
}

func TestGetProposalRejectsMismatchedToken(t *testing.T) {
	for _, area := range []string{"device-management", "command-delivery"} {
		t.Run(area, func(t *testing.T) {
			req := authedReq("caller")
			req.Extra.TokenInfo.Scopes = []string{"act:commands"}
			in := GetProposalInput{Area: area, Token: "p1"}
			for _, token := range []string{"p2", "p1"} {
				body := `{"data":{"agentProposal":{"token":"` + token + `","state":"EXECUTED","resultRef":"c1"}}}`
				up, url := newRecordingUpstream(t, body)
				res, out, err := NewTools(testClient(url)).GetProposal(t.Context(), req, in)
				require.Equal(t, in.Token, up.vars["token"])
				if token != in.Token {
					require.Error(t, err)
					require.Nil(t, res)
					require.Zero(t, out)
					continue
				}
				require.NoError(t, err)
				require.Equal(t, in.Token, out.Token)
				if area == "command-delivery" {
					require.NotNil(t, out.ResultRef)
					require.Equal(t, "c1", *out.ResultRef)
				}
			}
		})
	}
}

func TestProposeCommandLostReplyThenExplicitRetry(t *testing.T) {
	client := NewGraphQLClient()
	attempts := 0
	client.http.Transport = memoryRoundTripper(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		attempts++
		var body struct {
			Query     string
			Variables map[string]any
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, "Bearer caller", r.Header.Get("Authorization"))
		require.Equal(t, proposeCommandMutation.text, body.Query)
		require.Equal(t, map[string]any{"input": commandArguments()}, body.Variables)
		if attempts == 1 {
			return nil, io.ErrUnexpectedEOF // Stored p1, but the reply never arrived.
		}
		const reply = `{"data":{"proposeCommand":{"status":"EXISTING","verdict":"APPROVE","proposal":{"token":"p1"}}}}`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(reply))}, nil
	})
	tools := NewTools(client)
	req := authedReq("caller")
	req.Extra.TokenInfo.Scopes = []string{"act:commands"}
	raw, err := json.Marshal(commandArguments())
	require.NoError(t, err)
	var in ProposeCommandInput
	require.NoError(t, json.Unmarshal(raw, &in))

	var first, retry proposalAuditDecision
	res, out, err := tools.ProposeCommand(context.WithValue(t.Context(), proposalAuditKey{}, &first), req, in)
	require.Equal(t, 1, attempts)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	require.Nil(t, res)
	require.Zero(t, out)
	require.Zero(t, first)

	res, out, err = tools.ProposeCommand(context.WithValue(t.Context(), proposalAuditKey{}, &retry), req, in)
	require.Equal(t, 2, attempts)
	mustSucceed(t, res, err)
	require.Equal(t, "EXISTING", out.Status)
	require.NotNil(t, out.Proposal)
	require.Equal(t, "p1", out.Proposal.Token)
	require.Equal(t, proposalAuditDecision{proposal: "p1", verdict: "APPROVE"}, retry)
}
