// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package ruleverify

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

func TestEdgeCompilerAnswers(t *testing.T) {
	ctx := core.WithTenant(t.Context(), "fixture")
	pairs := []contract.EdgePair{{Child: "probe", Rule: "a"}, {Child: "probe", Rule: "b"}}
	profiles := map[string]contract.EdgeProfile{"probe": {Tenant: "fixture", ProfileVersionToken: "demo@1",
		Rules: map[string]contract.EdgeRule{"a": {Definition: "{}"}, "b": {Definition: "{}"}}}}
	peer := testPeer(t)
	call := func(ctx context.Context, reply string) ([]json.RawMessage, error) {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get(auth.ServiceTenantHeader) != "fixture" {
				t.Error("missing tenant")
			}
			var body struct{ Variables map[string]string }
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Variables["request"] == "" {
				t.Error("missing selection")
			}
			if reply == "slow" {
				<-r.Context().Done()
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]string{"explainEdgeRules": reply}})
		}))
		defer s.Close()
		return NewValidator(peer, s.URL).CompileEdgeRules(ctx, pairs, profiles)
	}
	var answer contract.EdgeAnswer
	answer.Tenant = "fixture"
	for _, p := range pairs {
		answer.Pairs = append(answer.Pairs, contract.EdgeAssessment{EdgePair: p})
		answer.Definitions = append(answer.Definitions, contract.EdgeDefinition{Tenant: "fixture", Semantics: 1,
			Device: p.Child, RuleToken: p.Rule, ProfileVersionToken: "demo@1", RuleJSON: "{}"})
	}
	raw, err := json.Marshal(answer)
	require.NoError(t, err)
	defs, err := call(ctx, string(raw))
	require.NoError(t, err)
	require.Len(t, defs, 2)

	for name, change := range map[string]func(*contract.EdgeAnswer){
		"tenant":    func(a *contract.EdgeAnswer) { a.Tenant = "away" },
		"foreign":   func(a *contract.EdgeAnswer) { a.Definitions[1].Tenant = "away" },
		"missing":   func(a *contract.EdgeAnswer) { a.Pairs = a.Pairs[:1] },
		"extra":     func(a *contract.EdgeAnswer) { a.Pairs = append(a.Pairs, a.Pairs[0]) },
		"reordered": func(a *contract.EdgeAnswer) { a.Pairs[0], a.Pairs[1] = a.Pairs[1], a.Pairs[0] },
		"swapped":   func(a *contract.EdgeAnswer) { a.Definitions[0], a.Definitions[1] = a.Definitions[1], a.Definitions[0] },
		"partial":   func(a *contract.EdgeAnswer) { a.Definitions = a.Definitions[:1] },
		"stale":     func(a *contract.EdgeAnswer) { a.Definitions[1].ProfileVersionToken = "demo@2" },
		"refused":   func(a *contract.EdgeAnswer) { a.Pairs[1].Reason = "rule_disabled" },
	} {
		t.Run(name, func(t *testing.T) {
			var a contract.EdgeAnswer
			require.NoError(t, json.Unmarshal(raw, &a))
			change(&a)
			b, err := json.Marshal(a)
			require.NoError(t, err)
			got, err := call(ctx, string(b))
			require.ErrorIs(t, err, errEdgeAnswer)
			require.Nil(t, got)
		})
	}
	answer.Reason, answer.Definitions = "ineligible_pairs", nil
	answer.Pairs[0].Reason, answer.Pairs[1].Reason = "group_scope", "rule_disabled"
	no, err := json.Marshal(answer)
	require.NoError(t, err)
	_, err = call(ctx, string(no))
	var refused *EdgeRefusal
	require.ErrorAs(t, err, &refused)
	require.Equal(t, answer.Pairs, refused.Pairs)
	for _, bad := range []string{"", "null", string(raw) + "{}"} {
		_, err := call(ctx, bad)
		require.Error(t, err)
	}
	short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	_, err = call(short, "slow")
	require.ErrorIs(t, err, context.DeadlineExceeded)
}
