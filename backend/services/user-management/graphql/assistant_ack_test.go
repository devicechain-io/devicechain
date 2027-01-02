// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type ackPeer func(*http.Request) (*http.Response, error)

func (f ackPeer) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestAssistantAck(t *testing.T) {
	const status = `{"assistantStatus":{"instanceEnabled":true,"tenantEnabled":true}}`
	const approved = `{"proposeAlarmAction":{"status":"DRY_RUN","verdict":"APPROVE","reasons":[],"requiredApprovals":1,
		"digest":"reviewed","targetCount":1,"expiresAt":"2026-12-10T13:34:00Z","preview":[{"alarmToken":"a1","deviceId":"42","raisedTime":"2026-12-10T12:34:00Z",
		"severity":"MAJOR","state":"ACTIVE","acknowledged":false}]}}`
	const doc = `mutation($dry:Boolean!, $digest:String) {
		proposeAssistantAlarmAck(alarmToken:"a1", requestId:"r1", dryRun:$dry, expectedDigest:$digest) {
			status verdict reasons digest requiredApprovals expiresAt proposalToken proposalState
			preview { alarmToken raisedTime severity state acknowledged deviceName deviceToken }
		}
	}`
	for _, tc := range []struct {
		name, code string
		calls      []string
	}{
		{"off", "ASSISTANT_DISABLED", nil},
		{"scoped", "FORBIDDEN", nil},
		{"agent", "FORBIDDEN", nil},
		{"noAI", "FORBIDDEN", nil},
		{"noRead", "FORBIDDEN", nil},
		{"noWrite", "FORBIDDEN", nil},
		{"missingDigest", "BAD_USER_INPUT", nil},
		{"blankDigest", "BAD_USER_INPUT", nil},
		{"digestOnPreview", "BAD_USER_INPUT", nil},
		{"tenantOff", "ASSISTANT_DISABLED", []string{"status"}},
		{"instanceOff", "ASSISTANT_DISABLED", []string{"status"}},
		{"unreachable", "ASSISTANT_UNAVAILABLE", []string{"status"}},
		{"missing", "ASSISTANT_UNAVAILABLE", []string{"status"}},
		{"denied", "FORBIDDEN", []string{"status", "mint"}},
		{"policy", "POLICY_UNAVAILABLE", []string{"status", "mint", "ack"}},
		{"echo", "ASSISTANT_UNAVAILABLE", []string{"status", "mint", "ack"}},
		{"oldPod", "ASSISTANT_UNAVAILABLE", []string{"status", "mint", "ack"}},
		{"noDeviceRead", "", []string{"status", "mint", "ack"}},
		{"lookupFailed", "", []string{"status", "mint", "ack", "name"}},
		{"member", "", []string{"status", "mint", "ack", "name"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := accessClaims(string(auth.AIAssistant), string(auth.AlarmRead), string(auth.AlarmWrite), string(auth.DeviceRead))
			c.Email, c.SessionID = c.Username, "sid"
			switch tc.name {
			case "scoped":
				c.ScopeAnchors = []string{"customer:one"}
			case "agent":
				c.ClientId = "other"
			case "noAI", "noRead", "noWrite", "noDeviceRead":
				index := map[string]int{"noAI": 0, "noRead": 1, "noWrite": 2, "noDeviceRead": 3}
				c.Authorities[index[tc.name]] = "other"
			}
			ctx := auth.WithBearer(core.WithTenant(auth.WithClaims(t.Context(), c), c.Tenant), "member")
			var calls []string
			mint := func(ctx context.Context, token string) (string, error) {
				calls = append(calls, "mint")
				require.Equal(t, "member", token)
				if tc.name == "denied" {
					return "", errors.New("private-grant")
				}
				return "private-grant", nil
			}
			peer := ackPeer(func(req *http.Request) (*http.Response, error) {
				var body struct {
					Query     string
					Variables map[string]any
				}
				require.NoError(t, json.NewDecoder(req.Body).Decode(&body))
				bearer := req.Header.Get("Authorization")
				var data string
				switch {
				case strings.Contains(body.Query, "assistantStatus"):
					calls = append(calls, "status")
					require.Equal(t, "ai-inference", req.URL.Hostname())
					require.Equal(t, "Bearer member", bearer)
					require.Contains(t, body.Query, "tenantEnabled")
					require.Contains(t, body.Query, "instanceEnabled")
					data = status
					switch tc.name {
					case "tenantOff":
						data = strings.Replace(status, "tenantEnabled\":true", "tenantEnabled\":false", 1)
					case "instanceOff":
						data = strings.Replace(status, "instanceEnabled\":true", "instanceEnabled\":false", 1)
					case "unreachable":
						return nil, errors.New("offline")
					case "missing":
						data = "null"
					}
				case strings.Contains(body.Query, "proposeAlarmAction"):
					calls = append(calls, "ack")
					require.Equal(t, "device-management", req.URL.Hostname())
					require.Equal(t, "Bearer private-grant", bearer)
					require.Equal(t, map[string]any{"action": "ACK", "alarmTokens": []any{"a1"}, "requestId": "r1", "dryRun": true}, body.Variables["input"])
					data = approved
					if tc.name == "policy" {
						return ackResponse(`{"errors":[{"message":"private-grant","extensions":{"code":"POLICY_UNAVAILABLE"}}]}`), nil
					}
					if tc.name == "echo" {
						data = strings.Replace(data, "reviewed", "private-grant", 1)
					}
					if tc.name == "oldPod" {
						data = strings.Replace(data, "raisedTime", "obsolete", 1)
					}
				case strings.Contains(body.Query, "devicesById"):
					calls = append(calls, "name")
					require.Equal(t, "device-management", req.URL.Hostname())
					assert.Equal(t, "Bearer member", bearer)
					require.Equal(t, []any{"42"}, body.Variables["ids"])
					if tc.name == "lookupFailed" {
						return nil, errors.New("offline")
					}
					data = `{"devicesById":[{"id":"42","token":"pump","name":"East"}]}`
				default:
					t.Error("unexpected document")
				}
				return ackResponse(`{"data":` + data + `}`), nil
			})
			r := &SchemaResolver{}
			if tc.name != "off" {
				r.AssistantProposals = NewAssistantProposals(mint)
				r.AssistantProposals.client.Transport = peer
			}
			schema := gqlcore.MustParseSchema(SchemaContent, r)
			vars := map[string]any{"dry": tc.name != "missingDigest" && tc.name != "blankDigest"}
			if tc.name == "digestOnPreview" {
				vars["digest"] = "reviewed"
			} else if tc.name == "blankDigest" {
				vars["digest"] = "  \t"
			}
			res := schema.Exec(ctx, doc, "", vars)
			require.Equal(t, tc.calls, calls)
			require.NotContains(t, string(res.Data), "private-grant")
			if tc.code != "" {
				require.Len(t, res.Errors, 1)
				require.Equal(t, tc.code, res.Errors[0].Extensions["code"])
				require.NotContains(t, res.Errors[0].Message, "private-grant")
				if tc.name == "missingDigest" || tc.name == "blankDigest" {
					require.Contains(t, res.Errors[0].Message, "expectedDigest")
				}
				// The same local, AI and issuance gates precede either call.
				if tc.code != "BAD_USER_INPUT" && len(calls) < 3 {
					calls = nil
					res = schema.Exec(ctx, doc, "", map[string]any{"dry": false, "digest": "reviewed"})
					require.Equal(t, tc.calls, calls)
					require.Len(t, res.Errors, 1)
					require.Equal(t, tc.code, res.Errors[0].Extensions["code"])
					require.NotContains(t, res.Errors[0].Message, "private-grant")
				}
				return
			}
			require.Empty(t, res.Errors)
			require.Contains(t, string(res.Data), `"raisedTime":"2026-12-10T12:34:00Z"`)
			if tc.name == "member" {
				require.Contains(t, string(res.Data), `"deviceName":"East"`)
			} else {
				require.Contains(t, string(res.Data), `"deviceName":null`)
			}
		})
	}
}

func ackResponse(body string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}
}

func TestAssistantAckSubmit(t *testing.T) {
	const doc = `mutation($digest:String) {
		proposeAssistantAlarmAck(alarmToken:"a1", requestId:"original", dryRun:false, expectedDigest:$digest) {
			status verdict reasons digest requiredApprovals expiresAt proposalToken proposalState
			preview { alarmToken }
		}
	}`
	const pending = `{"status":"PENDING_APPROVAL","verdict":"APPROVE","reasons":[],"requiredApprovals":2,
		"digest":"reviewed","targetCount":1,"expiresAt":"2026-12-10T13:34:00Z","proposal":{"token":"p1","state":"PROPOSED"}}`
	const existing = `{"status":"EXISTING","verdict":"APPROVE","reasons":[],"requiredApprovals":2,
		"digest":"reviewed","targetCount":1,"expiresAt":null,"proposal":{"token":"p1","state":"EXECUTED"}}`
	const refused = `{"status":"REFUSED","verdict":"REFUSE","reasons":["CLIENT_RATE_EXCEEDED"],"requiredApprovals":0,
		"digest":"reviewed","targetCount":1,"expiresAt":null,"proposal":null}`
	for _, tc := range []struct{ name, code string }{
		{"pending", ""},
		{"rateLimit", ""},
		{"lostReply", "OUTCOME_UNKNOWN"},
		{"timeout", "OUTCOME_UNKNOWN"},
		{"truncated", "OUTCOME_UNKNOWN"},
		{"empty", "OUTCOME_UNKNOWN"},
		{"serverError", "OUTCOME_UNKNOWN"},
		{"echo", "OUTCOME_UNKNOWN"},
		{"refused", "DEPENDENCY_CHANGED"},
		{"conflict", "CONFLICT"},
		{"policy", "POLICY_UNAVAILABLE"},
		{"unauthorized", "ASSISTANT_UNAVAILABLE"},
		{"dial", "ASSISTANT_UNAVAILABLE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := accessClaims(string(auth.AIAssistant), string(auth.AlarmRead), string(auth.AlarmWrite), string(auth.DeviceRead))
			c.Email, c.SessionID = c.Username, "sid"
			ctx := auth.WithBearer(core.WithTenant(auth.WithClaims(t.Context(), c), c.Tenant), "member")
			var calls []string
			a := NewAssistantProposals(func(ctx context.Context, member string) (string, error) {
				require.Equal(t, "member", member)
				calls = append(calls, "mint")
				return "private-grant", nil
			})
			stored := false
			a.client.Transport = ackPeer(func(req *http.Request) (*http.Response, error) {
				if req.URL.Hostname() == "ai-inference" {
					calls = append(calls, "status")
					require.Equal(t, "Bearer member", req.Header.Get("Authorization"))
					return ackResponse(`{"data":{"assistantStatus":{"instanceEnabled":true,"tenantEnabled":true}}}`), nil
				}
				calls = append(calls, "ack")
				require.Equal(t, "device-management", req.URL.Hostname())
				require.Equal(t, "Bearer private-grant", req.Header.Get("Authorization"))
				var body struct {
					Query     string
					Variables map[string]any
				}
				require.NoError(t, json.NewDecoder(req.Body).Decode(&body))
				require.Contains(t, body.Query, "proposeAlarmAction")
				require.Contains(t, body.Query, "proposal { token state }")
				require.NotContains(t, body.Query, "preview")
				require.Equal(t, map[string]any{"action": "ACK", "alarmTokens": []any{"a1"}, "requestId": "original",
					"dryRun": false, "expectedDigest": "reviewed"}, body.Variables["input"])
				reply := pending
				switch tc.name {
				case "lostReply":
					if !stored {
						stored = true // committed, then executed before the member retries
						return nil, errors.New("lost reply private-grant")
					}
					reply = existing
				case "rateLimit":
					reply = refused
				case "timeout":
					return nil, context.DeadlineExceeded
				case "truncated":
					return ackResponse(`{"data":`), nil
				case "empty":
					return ackResponse(`{"data":null}`), nil
				case "unauthorized", "serverError":
					resp := ackResponse("private-grant")
					resp.StatusCode = http.StatusUnauthorized
					if tc.name == "serverError" {
						resp.StatusCode = http.StatusBadGateway
					}
					return resp, nil
				case "dial":
					return nil, &net.OpError{Op: "dial", Err: errors.New("private-grant")}
				case "echo":
					reply = strings.Replace(pending, "p1", "private-grant", 1)
				case "refused", "conflict", "policy":
					return ackResponse(`{"errors":[{"message":"private-grant","extensions":{"code":"` + tc.code + `","detail":"private-grant"}}]}`), nil
				}
				return ackResponse(`{"data":{"proposeAlarmAction":` + reply + `}}`), nil
			})
			schema := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{AssistantProposals: a})
			vars := map[string]any{"digest": "reviewed"}
			res := schema.Exec(ctx, doc, "", vars)
			require.Equal(t, []string{"status", "mint", "ack"}, calls)
			raw, err := json.Marshal(res)
			require.NoError(t, err)
			require.NotContains(t, string(raw), "private-grant")
			if tc.code != "" {
				require.Len(t, res.Errors, 1)
				require.Equal(t, tc.code, res.Errors[0].Extensions["code"])
				if tc.code == "OUTCOME_UNKNOWN" {
					require.Contains(t, res.Errors[0].Message, "same request ID")
				}
				if tc.name != "lostReply" {
					return
				}
				calls = nil
				res = schema.Exec(ctx, doc, "", vars)
				require.Equal(t, []string{"status", "mint", "ack"}, calls)
			}
			require.Empty(t, res.Errors)
			switch tc.name {
			case "lostReply":
				require.JSONEq(t, `{"proposeAssistantAlarmAck":{"status":"EXISTING","verdict":"APPROVE","reasons":[],"digest":"reviewed",
					"requiredApprovals":2,"expiresAt":null,"proposalToken":"p1","proposalState":"EXECUTED","preview":null}}`, string(res.Data))
			case "rateLimit":
				require.JSONEq(t, `{"proposeAssistantAlarmAck":{"status":"REFUSED","verdict":"REFUSE","reasons":["CLIENT_RATE_EXCEEDED"],
					"digest":"reviewed","requiredApprovals":0,"expiresAt":null,"proposalToken":null,"proposalState":null,"preview":null}}`, string(res.Data))
			default:
				require.JSONEq(t, `{"proposeAssistantAlarmAck":{"status":"PENDING_APPROVAL","verdict":"APPROVE","reasons":[],"digest":"reviewed",
					"requiredApprovals":2,"expiresAt":"2026-12-10T13:34:00Z","proposalToken":"p1","proposalState":"PROPOSED","preview":null}}`, string(res.Data))
			}
		})
	}
}
