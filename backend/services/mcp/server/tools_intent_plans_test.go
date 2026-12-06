// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

func automationOnlyClient(url string) *GraphQLClient {
	gql := NewGraphQLClient()
	gql.baseURL = func(area string) string {
		if area == "automation" {
			return url + "/graphql"
		}
		return ":wrong-area"
	}
	return gql
}

// The plans tool reads intentPlans under the caller's own token, clamps the page, and
// returns every recorded plan as served: a null count stays null (not read, so unknown),
// never a zero that would read as "no device drifted".
func TestIntentPlansReturnRecordedPlansAsTheCaller(t *testing.T) {
	const plans = `[
		{"version":2,"epoch":5,"shadow":true,"evaluatedAt":"2026-11-30T10:00:00Z","targetRejectedCode":null,"ceilingExceeded":false,
		 "memberCount":12,"inSyncCount":9,"driftedCount":3,"keyUndeclaredCount":0,"declaredTypeMismatchCount":0,"plannedLines":3,
		 "joinedCount":1,"leftCount":0,"backlogReconciles":1,"bulkChangeReady":true},
		{"version":1,"epoch":3,"shadow":true,"evaluatedAt":"2026-11-29T10:00:00Z","targetRejectedCode":"GROUP_NOT_FOUND","ceilingExceeded":false,
		 "memberCount":null,"inSyncCount":null,"driftedCount":null,"keyUndeclaredCount":null,"declaredTypeMismatchCount":null,"plannedLines":null,
		 "joinedCount":null,"leftCount":null,"backlogReconciles":null,"bulkChangeReady":null}
	]`
	up, url := newRecordingUpstream(t, `{"data":{"intentPlans":{"results":`+plans+`,"pagination":{"totalRecords":41}}}}`)
	cs, token := servedToolSessionWithScopes(t, automationOnlyClient(url), "read-only intents", []string{"intent:read"})
	buf := captureLog(t)
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "list_intent_plans", Arguments: map[string]any{
		"token": "weather", "pageNumber": 2, "pageSize": 500,
	}})
	mustSucceed(t, res, err)
	require.Equal(t, 1, up.hits)
	require.True(t, up.auth == "Bearer "+token, "automation did not receive the caller's original bearer token")
	require.Contains(t, up.query, "intentPlans(token: $token, criteria: $criteria)")
	require.Equal(t, map[string]any{"token": "weather", "criteria": map[string]any{
		"pageNumber": float64(2), "pageSize": float64(100),
	}}, up.vars)

	var got map[string]any
	decodeStructured(t, res, &got)
	var want []any
	require.NoError(t, json.Unmarshal([]byte(plans), &want))
	require.Equal(t, want, got["plans"], "every plan field, nulls included, is returned as automation served it")
	require.Equal(t, float64(41), got["totalRecords"])
	const phrase = "Counted from the desired record: the configuration DeviceChain holds for each device, not what the device has reported."
	require.Contains(t, got["countBasis"], phrase)
	require.Contains(t, got["countBasis"], "never zero")
	require.Contains(t, contentText(res), phrase)

	audit := onlyAuditLine(t, buf)
	require.Equal(t, "list_intent_plans", audit["tool"])
	require.Equal(t, "ok", audit["outcome"])
	require.Equal(t, []any{"read-only", "intents"}, audit["scopes"])
}

func TestIntentPlansReturnAnEmptyArrayForAnEmptyPage(t *testing.T) {
	_, url := newRecordingUpstream(t, `{"data":{"intentPlans":{"results":[],"pagination":{"totalRecords":0}}}}`)
	cs, _ := servedToolSessionWithScopes(t, automationOnlyClient(url), "read-only intents", []string{"intent:read"})
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "list_intent_plans", Arguments: map[string]any{"token": "weather"}})
	mustSucceed(t, res, err)

	var got map[string]any
	decodeStructured(t, res, &got)
	require.Equal(t, []any{}, got["plans"])
	require.Equal(t, float64(0), got["totalRecords"])
}

// A caller automation refuses (no intent:read: the intents scope was not consented to,
// or the member is limited to part of the tenant) gets the refusal, not an empty page.
// The control in the same test is the same tool answering a page, so a tool that turned
// every error into an empty result would fail one half or the other.
func TestIntentPlansPassOnAutomationsRefusal(t *testing.T) {
	_, url := newRecordingUpstream(t, `{"data":null,"errors":[{"message":"not authorized","path":["intentPlans"],"extensions":{"code":"FORBIDDEN"}}]}`)
	cs, _ := servedToolSessionWithScopes(t, automationOnlyClient(url), "read-only", []string{"device:read"})
	buf := captureLog(t)
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "list_intent_plans", Arguments: map[string]any{"token": "weather"}})
	require.NoError(t, err)
	require.True(t, res.IsError, "a refusal must be a tool error: %s", contentText(res))
	msg := contentText(res)
	require.Contains(t, msg, "not authorized")
	require.NotContains(t, msg, "not enabled")
	require.NotContains(t, msg, `"plans"`)
	require.Equal(t, "error", onlyAuditLine(t, buf)["outcome"])
}

// An answer with no intentPlans at all is an error, never an empty page of plans.
func TestIntentPlansRefuseAMissingAnswer(t *testing.T) {
	_, url := newRecordingUpstream(t, `{"data":{"intentPlans":null}}`)
	cs, _ := servedToolSessionWithScopes(t, automationOnlyClient(url), "read-only intents", []string{"intent:read"})
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "list_intent_plans", Arguments: map[string]any{"token": "weather"}})
	require.NoError(t, err)
	require.True(t, res.IsError)
	require.Contains(t, contentText(res), "no intent plan data")
}
