// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/stretchr/testify/require"
)

type fakeDecider struct{ decided []cj.PublisherDecision }

func (f *fakeDecider) Blocked(_ context.Context, after string) ([]claimreadiness.PublisherBlock, string, error) {
	if after != "" {
		return nil, "", nil
	}
	return []claimreadiness.PublisherBlock{{Cause: claimreadiness.PublisherPodGone, BlockedPublisher: cj.BlockedPublisher{
		ShadowBoot: cj.ShadowBoot{BootID: "b", PodName: "cd", PodUID: "u"}, NodeName: "n", ScopeHash: h.Digest{31: 1}, Sends: 3,
		Scopes: []cj.PublisherScope{{Tenant: "acme", Incarnation: 7, Workload: "command-delivery", Sends: 3}}}}}, "b", nil
}

func (f *fakeDecider) Decide(ctx context.Context, d cj.PublisherDecision, standing func(context.Context) error) (cj.DecidedPublisher, error) {
	if err := standing(ctx); err != nil {
		return cj.DecidedPublisher{}, err
	}
	f.decided = append(f.decided, d)
	return cj.DecidedPublisher{State: cj.DecisionPending, Tenant: "acme", Refusal: "again"}, nil
}

func TestPublisherDecisionWire(t *testing.T) {
	e, schema := newStandingEnv(t), gqlcore.MustParseSchema(AdminSchemaContent, &AdminResolver{})
	hash := strings.Repeat("0", 63) + "1"
	const query = `{blockedCommandPublishers{nextCursor publishers{bootId podName podUid nodeName cause scopeHash openSends tenants{tenant incarnation sender openSends}}}}`
	decide := `mutation{assumeCommandPublisherSends(request:{decisionId:"one",bootId:"b",podUid:"u",scopeHash:"` + hash +
		`",podOrNodeStoppedOrIsolated:true,reason:"why",incident:"INC",evidenceChecked:"power"}){state tenant reason}}`
	f := &fakeDecider{}
	call := func(doc string, c auth.Claims, on bool) (string, string) {
		ctx := context.WithValue(auth.WithClaims(t.Context(), &c), ContextAdminSsoKey, e.mgr)
		if on {
			ctx = context.WithValue(ctx, ContextPublisherDecisionsKey, f)
		}
		res := schema.Exec(ctx, doc, "", nil)
		if len(res.Errors) != 0 {
			return "", res.Errors[0].Message
		}
		return string(res.Data), ""
	}
	operator := auth.Claims{TokenType: auth.TokenTypeIdentity, Username: "person@example.invalid", SessionID: auth.SessionID(e.live),
		Authorities: []string{string(auth.TenantRead), string(auth.TenantWrite)}}

	data, msg := call(query, operator, true)
	require.Empty(t, msg)
	require.JSONEq(t, `{"blockedCommandPublishers":{"nextCursor":"b","publishers":[{"bootId":"b","podName":"cd","podUid":"u","nodeName":"n","cause":"POD_GONE",
		"scopeHash":"`+hash+`","openSends":3,
		"tenants":[{"tenant":"acme","incarnation":"7","sender":"command-delivery","openSends":3}]}]}}`, data)
	data, msg = call(strings.Replace(query, "Publishers{", `Publishers(after:"b"){`, 1), operator, true)
	require.Empty(t, msg)
	require.JSONEq(t, `{"blockedCommandPublishers":{"nextCursor":null,"publishers":[]}}`, data, "nothing more is blocked")
	data, msg = call(decide, operator, true)
	require.Empty(t, msg)
	require.JSONEq(t, `{"assumeCommandPublisherSends":{"state":"PENDING","tenant":"acme","reason":"again"}}`, data)
	require.Equal(t, []cj.PublisherDecision{{DecisionID: "one", Boot: cj.ShadowBoot{BootID: "b", PodUID: "u"}, ScopeHash: h.Digest{31: 1},
		StoppedOrIsolated: true, Actor: operator.Username, Reason: "why", Incident: "INC", EvidenceChecked: "power"}}, f.decided)

	f.decided = nil
	for name, change := range map[string]func(*auth.Claims){
		"tenant user":  func(c *auth.Claims) { c.TokenType, c.Tenant = auth.TokenTypeAccess, "acme" },
		"service":      func(c *auth.Claims) { c.TokenType = auth.TokenTypeService },
		"agent":        func(c *auth.Claims) { c.ClientId = "client" },
		"reader":       func(c *auth.Claims) { c.Authorities = c.Authorities[:1] },
		"signed out":   func(c *auth.Claims) { c.SessionID = auth.SessionID(e.stale) },
		"no sign-in":   func(c *auth.Claims) { c.SessionID = "" },
		"other person": func(c *auth.Claims) { c.Username = "peer@example.invalid" },
	} {
		c := operator
		change(&c)
		_, msg := call(decide, c, true)
		require.Contains(t, msg, auth.ErrForbidden.Error(), name)
	}
	_, msg = call(strings.Replace(decide, hash, "00", 1), operator, true)
	require.Contains(t, msg, "invalid scope hash")
	require.Empty(t, f.decided)
	for _, doc := range []string{query, decide} {
		_, msg = call(doc, operator, false)
		require.Contains(t, msg, "does not enforce claims")
	}
}
