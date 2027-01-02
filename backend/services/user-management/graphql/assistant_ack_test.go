// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"errors"
	"io"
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
		{"submit", "BAD_USER_INPUT", nil},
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
			vars := map[string]any{"dry": tc.name != "submit"}
			if tc.name == "digestOnPreview" || tc.name == "submit" {
				vars["digest"] = "reviewed"
			}
			res := schema.Exec(ctx, doc, "", vars)
			require.Equal(t, tc.calls, calls)
			require.NotContains(t, string(res.Data), "private-grant")
			if tc.code != "" {
				require.Len(t, res.Errors, 1)
				require.Equal(t, tc.code, res.Errors[0].Extensions["code"])
				require.NotContains(t, res.Errors[0].Message, "private-grant")
				if tc.name == "submit" {
					require.Contains(t, res.Errors[0].Message, "nothing was stored")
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
