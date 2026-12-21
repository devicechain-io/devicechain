// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

func TestIntentToolCoverageInDiscovery(t *testing.T) {
	cs, _ := servedToolSessionWithScopes(t, NewGraphQLClient(), "read-only intents", []string{"intent:read", "device:read"})
	list, err := cs.ListTools(t.Context(), nil)
	require.NoError(t, err)
	descriptions := make(map[string]string)
	for _, tool := range list.Tools {
		descriptions[tool.Name] = tool.Description
	}
	for name, preview := range map[string]bool{
		"list_intent_plans":               false,
		"get_intent_configuration_counts": false,
		"list_intent_events":              false,
		"list_intents":                    false,
		"get_intent":                      false,
		"get_intent_versions":             false,
		"get_intent_shadow_report":        false,
	} {
		t.Run(name, func(t *testing.T) {
			require.NotEmpty(t, descriptions[name], "missing tool description")
			require.Equal(t, preview, strings.HasPrefix(descriptions[name], "Preview."))
		})
	}
}

func TestIntentToolsReachAutomationAsTheCaller(t *testing.T) {
	const summary = `"token":"weather","lifecycle":"SHADOW","publishedVersion":2,"name":"Weather policy"`
	const version = `"version":2,"spec":"{\"key\":\"reporting\"}","publishedBy":"owner"`
	for _, tc := range []struct {
		name      string
		field     string
		args      map[string]any
		variables map[string]any
		body      string
		want      map[string]any
	}{
		{
			name: "list_intents", field: "intents",
			args: map[string]any{"pageNumber": 3, "pageSize": 110, "lifecycle": "SHADOW"},
			variables: map[string]any{"criteria": map[string]any{
				"pageNumber": float64(3), "pageSize": float64(100), "lifecycle": "SHADOW",
			}},
			body: `{"data":{"intents":{"results":[{` + summary + `}],"pagination":{"totalRecords":201}}}}`,
			want: map[string]any{"totalRecords": float64(201), "intents": []any{map[string]any{
				"token": "weather", "lifecycle": "SHADOW", "publishedVersion": float64(2),
				"untrusted": map[string]any{"name": map[string]any{"source": "operator", "value": "Weather policy"}},
			}}},
		},
		{
			name: "get_intent", field: "intent",
			args:      map[string]any{"token": "weather"},
			variables: map[string]any{"token": "weather"},
			body:      `{"data":{"intent":{` + summary + `,"draftSpec":"{}","epoch":4}}}`,
			want: map[string]any{"intent": map[string]any{
				"token": "weather", "lifecycle": "SHADOW", "publishedVersion": float64(2), "epoch": float64(4),
				"untrusted": map[string]any{
					"name":      map[string]any{"source": "operator", "value": "Weather policy"},
					"draftSpec": map[string]any{"source": "operator", "value": "{}"},
				},
			}},
		},
		{
			name: "list_intent_events", field: "intentEvents",
			args:      map[string]any{"token": "weather", "after": "saved"},
			variables: map[string]any{"token": "weather", "after": "saved", "first": float64(25)},
			body:      `{"data":{"intentEvents":{"edges":[],"nextCursor":"next","hasMore":false,"coverageFrom":"2026-11-28T00:00:00Z","expiresAt":"2026-12-06T00:00:00Z"}}}`,
			want: map[string]any{
				"edges": []any{}, "nextCursor": "next", "hasMore": false,
				"coverageFrom": "2026-11-28T00:00:00Z", "expiresAt": "2026-12-06T00:00:00Z",
			},
		},
		{
			name: "get_intent_versions", field: "intentVersions",
			args: map[string]any{"token": "weather"},
			variables: map[string]any{"token": "weather", "criteria": map[string]any{
				"pageNumber": float64(1), "pageSize": float64(25),
			}},
			body: `{"data":{"intentVersions":{"results":[{` + version + `}],"pagination":{"totalRecords":2}}}}`,
			want: map[string]any{"totalRecords": float64(2), "versions": []any{map[string]any{
				"version": float64(2), "untrusted": map[string]any{
					"spec":        map[string]any{"source": "operator", "value": `{"key":"reporting"}`},
					"publishedBy": map[string]any{"source": "operator", "value": "owner"},
				},
			}}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			up, url := newRecordingUpstream(t, tc.body)
			gql := NewGraphQLClient()
			gql.baseURL = func(area string) string {
				if area == "automation" {
					return url + "/graphql"
				}
				return ":wrong-area"
			}
			cs, token := servedToolSessionWithScopes(t, gql, "read-only intents", []string{"intent:read"})
			buf := captureLog(t)
			res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tc.name, Arguments: tc.args})
			mustSucceed(t, res, err)
			require.Equal(t, 1, up.hits)
			require.True(t, up.auth == "Bearer "+token, "automation did not receive the caller's original bearer token")
			require.Contains(t, up.query, "\n  "+tc.field+"(")
			require.Equal(t, tc.variables, up.vars)
			var out map[string]any
			decodeStructured(t, res, &out)
			require.Equal(t, tc.want, out)
			audit := onlyAuditLine(t, buf)
			require.Equal(t, tc.name, audit["tool"])
			require.Equal(t, "ok", audit["outcome"])
		})
	}
}

func TestIntentToolsExplainWhenAutomationIsNotEnabled(t *testing.T) {
	gql := NewGraphQLClient()
	gql.http.Transport = memoryRoundTripper(func(req *http.Request) (*http.Response, error) {
		return nil, &net.DNSError{Name: req.URL.Hostname(), IsNotFound: true}
	})
	cs, _ := servedToolSessionWithScopes(t, gql, "read-only intents", []string{"intent:read"})
	for _, name := range []string{"list_intents", "get_intent", "get_intent_versions", "list_intent_plans", "get_intent_shadow_report", "list_intent_events"} {
		t.Run(name, func(t *testing.T) {
			args := map[string]any{}
			if name != "list_intents" {
				args["token"] = "weather"
			}
			if name == "get_intent_shadow_report" {
				args["from"] = "2026-08-01T00:00:00Z"
			}
			res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
			require.NoError(t, err)
			require.True(t, res.IsError)
			require.Contains(t, contentText(res), "automation area is not enabled")
		})
	}
}

func TestIntentEventToolReportsAnOldPod(t *testing.T) {
	_, url := newRecordingUpstream(t, `{"errors":[{"message":"Cannot query field intentEvents on type Query.","locations":[{"line":2,"column":3}]}]}`)
	cs, _ := servedToolSessionWithScopes(t, testClient(url), "read-only intents", []string{"intent:read"})
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
		Name: "list_intent_events", Arguments: map[string]any{"token": "weather", "after": "saved"},
	})
	require.NoError(t, err)
	require.True(t, res.IsError)
	require.Contains(t, contentText(res), "intent event feed is unavailable")
}

func TestIntentToolPreservesAutomationErrors(t *testing.T) {
	_, url := newRecordingUpstream(t, `{"data":null,"errors":[{"message":"not authorized","path":["intent"],"extensions":{"code":"FORBIDDEN"}}]}`)
	cs, _ := servedToolSessionWithScopes(t, testClient(url), "read-only", []string{"device:read"})
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
		Name: "get_intent", Arguments: map[string]any{"token": "weather"},
	})
	require.NoError(t, err)
	require.True(t, res.IsError)
	msg := contentText(res)
	require.Contains(t, msg, `"untrusted"`)
	require.Contains(t, msg, "not authorized")
	require.NotContains(t, msg, "not enabled")
}
