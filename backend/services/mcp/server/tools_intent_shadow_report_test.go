// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

func TestIntentShadowReportReturnsRecordedEvidenceAsTheCaller(t *testing.T) {
	const report = `{
		"from":"2026-08-01T12:00:00Z",
		"to":"2026-08-01T12:00:30Z",
		"plansRecorded":3,
		"wouldBeBulkChanges":2,
		"wouldBeLines":17,
		"refusals":[{"code":"OWNER_NOT_QUALIFIED","count":1}],
		"statusTimes":[{"state":"CONVERGING","code":null,"seconds":19.25},{"state":"BLOCKED","code":"OWNER_NOT_QUALIFIED","seconds":8},{"state":null,"code":null,"seconds":2.75}],
		"ownerStandingChanges":[{"code":"OWNER_QUALIFIES","count":2},{"code":"OWNER_NOT_QUALIFIED","count":1}],
		"shadowDwellSeconds":123.5
	}`
	const from = "2026-08-01T06:00:00-04:00"
	const to = "2026-08-01T12:00:30Z"
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{name: "explicit end", args: map[string]any{"token": "weather", "from": from, "to": to}},
		{name: "server chooses the end", args: map[string]any{"token": "weather", "from": from}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			up, url := newRecordingUpstream(t, `{"data":{"intentShadowReport":`+report+`}}`)
			gql := NewGraphQLClient()
			gql.baseURL = func(area string) string {
				if area == "automation" {
					return url + "/graphql"
				}
				return ":wrong-area"
			}
			cs, token := servedToolSessionWithScopes(t, gql, "read-only intents", []string{"intent:read"})
			buf := captureLog(t)
			res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "get_intent_shadow_report", Arguments: tc.args})
			mustSucceed(t, res, err)
			require.Equal(t, 1, up.hits)
			require.True(t, up.auth == "Bearer "+token, "automation did not receive the caller's original bearer token")
			require.Contains(t, up.query, "intentShadowReport(token: $token, from: $from, to: $to)")
			require.Equal(t, tc.args, up.vars)

			var want, got map[string]any
			require.NoError(t, json.Unmarshal([]byte(report), &want))
			decodeStructured(t, res, &got)
			basis, ok := got["countBasis"].(string)
			require.True(t, ok, "the report must explain the source of its counts")
			const phrase = "Counted from the desired record: the configuration DeviceChain holds for each device, not what the device has reported."
			require.Contains(t, basis, phrase)
			require.Contains(t, contentText(res), phrase)
			delete(got, "countBasis")
			require.Equal(t, want, got)

			audit := onlyAuditLine(t, buf)
			require.Equal(t, "get_intent_shadow_report", audit["tool"])
			require.Equal(t, "ok", audit["outcome"])
			require.Equal(t, []any{"read-only", "intents"}, audit["scopes"])
		})
	}
}

func TestIntentShadowReportExplainsWindowRefusals(t *testing.T) {
	for _, tc := range []struct {
		code string
		to   string
		want []string
	}{
		{code: "INVALID_WINDOW", to: "", want: []string{"RFC 3339", "after from", "omit to", "before now"}},
		{code: "WINDOW_TOO_LARGE", to: "2026-08-08T00:00:00Z", want: []string{"shorter window", "20,000"}},
	} {
		t.Run(tc.code, func(t *testing.T) {
			up, url := newRecordingUpstream(t, `{"data":null,"errors":[{"message":"window refused","path":["intentShadowReport"],"extensions":{"code":"`+tc.code+`"}}]}`)
			cs, _ := servedToolSessionWithScopes(t, testClient(url), "read-only intents", []string{"intent:read"})
			buf := captureLog(t)
			args := map[string]any{"token": "weather", "from": "2026-08-01T00:00:00Z", "to": tc.to}
			res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "get_intent_shadow_report", Arguments: args})
			require.NoError(t, err)
			require.True(t, res.IsError)
			require.Equal(t, 1, up.hits)
			require.Equal(t, args, up.vars)
			msg := contentText(res)
			require.Contains(t, msg, tc.code)
			for _, fix := range tc.want {
				require.Contains(t, msg, fix)
			}
			audit := onlyAuditLine(t, buf)
			require.Equal(t, "get_intent_shadow_report", audit["tool"])
			require.Equal(t, "error", audit["outcome"])
		})
	}
}
