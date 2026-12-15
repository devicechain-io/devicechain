// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

func TestIntentConfigurationCountToolRequiresBothAuthoritiesAndForwardsBearer(t *testing.T) {
	const answer = `{"data":{"intentConfigurationCounts":{
		"intentToken":"weather","intentVersion":1,"groupToken":"stations","groupVersion":3,
		"profileToken":"outdoors","availability":"UNKNOWN","reason":"EXPIRED","snapshot":null,
		"lastGoodSnapshot":{"observedAt":"2026-12-05T12:00:00Z","memberCount":1,"quiet":1,
		"desiredRecord":{"inSync":1,"drifted":0,"keyUndeclared":0,"declaredTypeMismatch":0},
		"reported":{"neverReported":0,"confirmed":1,"rejected":0,"pending":0,"unverified":0}}
	}}}`
	params := &mcp.CallToolParams{Name: "get_intent_configuration_counts", Arguments: map[string]any{"token": "weather", "profileToken": "outdoors"}}
	for _, tc := range []struct {
		name        string
		scope       string
		authorities []string
		allowed     bool
	}{
		{"missing device read", "read-only intents", []string{"intent:read"}, false},
		{"missing intent read", "read-only intents", []string{"device:read"}, false},
		{"missing OAuth scope", "read-only", []string{"intent:read", "device:read"}, false},
		{"caller", "read-only intents", []string{"intent:read", "device:read"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			up, url := newRecordingUpstream(t, answer)
			cs, token := servedToolSessionWithScopes(t, testClient(url), tc.scope, tc.authorities)
			res, err := cs.CallTool(t.Context(), params)
			require.NoError(t, err)
			if !tc.allowed {
				require.True(t, res.IsError)
				require.Zero(t, up.hits)
				return
			}
			mustSucceed(t, res, err)
			require.Equal(t, 1, up.hits)
			require.True(t, up.auth == "Bearer "+token, "automation must receive the caller's bearer")
			require.Equal(t, params.Arguments, up.vars)
			var out map[string]any
			decodeStructured(t, res, &out)
			require.Equal(t, "UNKNOWN", out["availability"])
			require.Equal(t, "EXPIRED", out["reason"])
			require.Nil(t, out["snapshot"])
			require.NotNil(t, out["lastGoodSnapshot"])
		})
	}
}

func TestConfigurationCountsDistinguishesOldPodFromResolverFailure(t *testing.T) {
	const missing = `{"message":"Cannot query field \"intentConfigurationCounts\" on type \"Query\".","locations":[{"line":2,"column":3}]}`
	const other = `{"message":"Unknown type \"IntentConfigurationCountSnapshot\".","locations":[{"line":8,"column":44}]}`
	const resolver = `{"message":"Cannot query field \"intentConfigurationCounts\" for this caller","path":["intentConfigurationCounts"],"extensions":{"code":"FORBIDDEN"}}`
	const upgrade = "intent configuration counts are unavailable on this automation version"
	for _, tc := range []struct {
		name, entries, want string
	}{
		{"old pod", missing, upgrade},
		{"field reported second", other + "," + missing, upgrade},
		{"other validation", other, "Unknown type"},
		{"resolver", resolver, "for this caller"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, url := newRecordingUpstream(t, `{"errors":[`+tc.entries+`]}`)
			cs, _ := servedToolSessionWithScopes(t, testClient(url), "read-only intents", []string{"intent:read", "device:read"})
			res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "get_intent_configuration_counts", Arguments: map[string]any{"token": "weather"}})
			require.NoError(t, err)
			require.True(t, res.IsError)
			require.Len(t, res.Content, 1)
			message := res.Content[0].(*mcp.TextContent).Text
			require.Contains(t, message, tc.want)
			if tc.want != upgrade {
				require.NotContains(t, message, upgrade)
			}
		})
	}
}

func TestConfigurationCountReasonRejectsUpstreamText(t *testing.T) {
	var out GetIntentConfigurationCountsOutput
	require.ErrorContains(t, json.Unmarshal([]byte(`{"reason":"a free-text upstream error"}`), &out), "unrecognized configuration count reason")
	require.NoError(t, json.Unmarshal([]byte(`{"reason":"SEAM_BUSY"}`), &out))
	require.NotNil(t, out.Reason)
	require.Equal(t, configurationCountReason("SEAM_BUSY"), *out.Reason)
}
