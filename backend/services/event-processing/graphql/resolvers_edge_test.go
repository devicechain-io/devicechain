// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-event-processing/internal/nightshift"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/stretchr/testify/require"
)

func TestExplainEdgeRulesServiceOnly(t *testing.T) {
	s := evalSchema(t, &SchemaResolver{EvaluationLateness: time.Second})
	call := func(c *auth.Claims, text string) contract.EdgeAnswer {
		t.Helper()
		resp := s.Exec(compareContext(c), `query($r:String!) { explainEdgeRules(requestJson:$r) }`, "", map[string]any{"r": text})
		if c.TokenType == auth.TokenTypeAccess {
			require.NotEmpty(t, resp.Errors)
			require.Contains(t, resp.Errors[0].Message, auth.ErrForbidden.Error())
			return contract.EdgeAnswer{}
		}
		require.Empty(t, resp.Errors)
		var data map[string]string
		require.NoError(t, json.Unmarshal(resp.Data, &data))
		out, err := contract.DecodeEdge[contract.EdgeAnswer](data["explainEdgeRules"])
		require.NoError(t, err)
		return out
	}
	pair := contract.EdgePair{Child: "probe", Rule: "hot"}
	rule := contract.EdgeRule{Enabled: true, Definition: `{"name":"Fixture","type":"threshold","when":{"metric":"heat","op":"gt","threshold":10},"severity":"major","actions":[{"type":"raiseAlarm","raiseAlarm":{}}]}`}
	profile := contract.EdgeProfile{Tenant: nightshift.Tenant, ProfileVersionToken: "demo@2",
		Rules: map[string]contract.EdgeRule{"hot": rule}, Metrics: map[string]contract.EdgeMetric{"heat": {Double: true}}}
	in := contract.EdgeRequest{Pairs: []contract.EdgePair{pair}, Profiles: map[string]contract.EdgeProfile{"probe": profile}}
	raw, err := json.Marshal(in)
	require.NoError(t, err)
	person := compareServiceClaims()
	person.TokenType = auth.TokenTypeAccess
	call(person, string(raw))
	ok := call(compareServiceClaims(), string(raw))
	require.Len(t, ok.Definitions, 1)
	require.Equal(t, rule.Definition, ok.Definitions[0].RuleJSON)
	require.Equal(t, time.Second, ok.Definitions[0].Lateness)

	in.Pairs = append(in.Pairs, contract.EdgePair{Child: "probe", Rule: "missing"})
	profile.Metrics["heat"] = contract.EdgeMetric{Double: true, Calculated: true}
	mixed, err := json.Marshal(in)
	require.NoError(t, err)
	no := call(compareServiceClaims(), string(mixed))
	require.Empty(t, no.Definitions)
	require.Equal(t, "calculated_metric", no.Pairs[0].Reason)
	require.Equal(t, "rule_missing", no.Pairs[1].Reason)

	large, err := json.Marshal(contract.EdgeRequest{Pairs: make([]contract.EdgePair, contract.MaxEdgePairs+1), Profiles: in.Profiles})
	require.NoError(t, err)
	for _, bad := range []string{string(large), string(raw) + "{}",
		strings.Replace(string(raw), "Fixture", strings.Repeat("x", contract.MaxEdgeRequestBytes), 1),
		strings.Replace(string(raw), "Enabled", "Unknown", 1), strings.Replace(string(raw), "Enabled", "Enabled\":false,\"Enabled", 1),
		strings.ReplaceAll(string(raw), nightshift.Tenant, "other")} {
		_, err := (&SchemaResolver{}).ExplainEdgeRules(compareContext(compareServiceClaims()), struct{ RequestJson string }{bad})
		require.Error(t, err)
	}
}
