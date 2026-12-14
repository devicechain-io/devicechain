// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	umgraphql "github.com/devicechain-io/dc-user-management/graphql"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/identity"
	"github.com/stretchr/testify/require"
)

const delegatedProposalQuery = `query($customer: String!) {
	delegatedAlarmAckProposalAuthority(customer: $customer) {
		protocol customer principal session membership proposerProof ttlSeconds proposalsPerHour
		review { required authorities stepUpMaxAgeSeconds selfRule policySource policyVersion }
	}
}`

const delegatedReviewQuery = `query($input: DelegatedAlarmAckReviewInput!) {
	delegatedAlarmAckReviewAuthority(input: $input)
}`

type delegatedAckWire struct {
	identity.DelegatedAckWireFixture
	http.Handler
}

func newDelegatedAckWire(t *testing.T) delegatedAckWire {
	t.Helper()
	f := identity.NewDelegatedAckWireFixture(t)
	gate := core.NewReadinessGate()
	require.True(t, gate.MarkReady(f.Manager.Validator()))
	schema := gqlcore.MustParseSchema(umgraphql.SchemaContent, &umgraphql.SchemaResolver{})
	return delegatedAckWire{f, gqlcore.NewHttpHandler(schema, map[gqlcore.ContextKey]any{umgraphql.ContextIdentityKey: f.Manager}, gate)}
}

func (w delegatedAckWire) query(t *testing.T, bearer, query string, vars map[string]any) reply {
	t.Helper()
	body, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/graphql", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bearer)
	rec := httptest.NewRecorder()
	w.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out reply
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

func (w delegatedAckWire) proposal(t *testing.T, customer string) reply {
	t.Helper()
	return w.query(t, w.ProposerBearer, delegatedProposalQuery, map[string]any{"customer": customer})
}

func (w delegatedAckWire) review(t *testing.T, bearer string, input map[string]any) reply {
	t.Helper()
	return w.query(t, bearer, delegatedReviewQuery, map[string]any{"input": input})
}

func (w delegatedAckWire) validBinding(t *testing.T) map[string]any {
	t.Helper()
	var proposal struct {
		Protocol, Customer, Principal, Session, Membership, ProposerProof string
		TTLSeconds, ProposalsPerHour                                      int
		Review                                                            struct {
			Required, StepUpMaxAgeSeconds         int
			Authorities                           []string
			SelfRule, PolicySource, PolicyVersion string
		}
	}
	w.proposal(t, "customer-a").field(t, "delegatedAlarmAckProposalAuthority", &proposal)
	require.Equal(t, "delegated-alarm-ack/v1", proposal.Protocol)
	require.Equal(t, "customer-a", proposal.Customer)
	require.Equal(t, w.Proposer.Username, proposal.Principal)
	require.Equal(t, string(w.Proposer.SessionID), proposal.Session)
	require.NotEmpty(t, proposal.Membership)
	require.NotEmpty(t, proposal.ProposerProof)
	require.Equal(t, 3600, proposal.TTLSeconds)
	require.Equal(t, 10, proposal.ProposalsPerHour)
	require.Equal(t, 1, proposal.Review.Required)
	require.Equal(t, 900, proposal.Review.StepUpMaxAgeSeconds)
	require.Equal(t, []string{string(auth.AlarmDelegatedAckReview)}, proposal.Review.Authorities)
	require.Equal(t, "NEVER", proposal.Review.SelfRule)
	require.Equal(t, "customer-delegated-alarm-ack", proposal.Review.PolicySource)
	require.Equal(t, "1", proposal.Review.PolicyVersion)
	return map[string]any{
		"customer": proposal.Customer, "principal": proposal.Principal, "session": proposal.Session,
		"membership": proposal.Membership, "policyVersion": proposal.Review.PolicyVersion,
		"proposerProof": proposal.ProposerProof,
	}
}

func (w delegatedAckWire) assertReviewAllowed(t *testing.T, input map[string]any) {
	t.Helper()
	var protocol string
	w.review(t, w.ReviewerBearer, input).field(t, "delegatedAlarmAckReviewAuthority", &protocol)
	require.Equal(t, "delegated-alarm-ack/v1", protocol)
}

func assertDelegatedDenial(t *testing.T, out reply, field string, wantError bool) {
	t.Helper()
	if wantError {
		require.NotEmpty(t, out.Errors)
	} else {
		require.Empty(t, out.Errors)
		require.Contains(t, out.Data, field)
	}
	if data, ok := out.Data[field]; ok {
		require.JSONEq(t, "null", string(data), "a refusal must never carry a positive decision")
	}
}

func TestDelegatedAlarmAckRolloutOverHTTP(t *testing.T) {
	w := newDelegatedAckWire(t)
	assertDelegatedDenial(t, w.proposal(t, "customer-a"), "delegatedAlarmAckProposalAuthority", false)
	w.Manager.SetDelegatedAlarmAck(true)
	input := w.validBinding(t)
	w.assertReviewAllowed(t, input)
	w.Manager.SetDelegatedAlarmAck(false)
	assertDelegatedDenial(t, w.review(t, w.ReviewerBearer, input), "delegatedAlarmAckReviewAuthority", false)
}

func (w delegatedAckWire) membership(t *testing.T, claims *auth.Claims) iam.Membership {
	t.Helper()
	id, err := w.Store.IdentityByEmail(t.Context(), claims.Username)
	require.NoError(t, err)
	require.Len(t, id.Memberships, 1)
	return id.Memberships[0]
}

func TestDelegatedAlarmAckLiveRefusalsOverHTTP(t *testing.T) {
	for _, tc := range []struct {
		name      string
		change    func(*testing.T, delegatedAckWire)
		wantError bool
	}{
		{name: "revoked membership", change: func(t *testing.T, w delegatedAckWire) {
			mem := w.membership(t, w.Proposer)
			require.NoError(t, w.Store.SetMembershipEnabled(t.Context(), &mem, false))
			assertDelegatedDenial(t, w.proposal(t, "customer-a"), "delegatedAlarmAckProposalAuthority", false)
		}},
		{name: "replaced membership", change: func(t *testing.T, w delegatedAckWire) {
			mem := w.membership(t, w.Proposer)
			roles := slices.Clone(mem.TenantRoles)
			require.NoError(t, w.Store.RemoveMembership(t.Context(), &mem))
			replacement, err := w.Store.AddScopedMembership(t.Context(), mem.IdentityID, mem.TenantId, roles, mem.Scope, true)
			require.NoError(t, err)
			require.NotEqual(t, mem.ID, replacement.ID)
			w.assertReviewAllowed(t, w.validBinding(t))
		}},
		{name: "disabled tenant", change: func(t *testing.T, w delegatedAckWire) {
			tenant, err := w.Store.TenantByToken(t.Context(), w.Proposer.Tenant)
			require.NoError(t, err)
			require.NoError(t, w.Store.SetTenantEnabled(t.Context(), tenant, false))
			assertDelegatedDenial(t, w.proposal(t, "customer-a"), "delegatedAlarmAckProposalAuthority", false)
		}},
		{name: "rotated session", change: func(t *testing.T, w delegatedAckWire) {
			id, err := w.Store.IdentityByEmail(t.Context(), w.Proposer.Username)
			require.NoError(t, err)
			require.NoError(t, w.Store.RotateSessionEpoch(t.Context(), id))
		}},
		{name: "wrong live customer", change: func(t *testing.T, w delegatedAckWire) {
			mem := w.membership(t, w.Reviewer)
			require.NoError(t, w.Store.SetMembershipScope(t.Context(), &mem, []string{"customer:other"}))
		}},
		{name: "stale live reviewer MFA", change: func(_ *testing.T, w delegatedAckWire) { w.StaleLiveMFA() }},
		{name: "session store unavailable", wantError: true, change: func(_ *testing.T, w delegatedAckWire) { w.FailSessionStore() }},
		{name: "proposer session store unavailable", wantError: true, change: func(_ *testing.T, w delegatedAckWire) { w.FailProposerSessionStore() }},
		{name: "IAM store unavailable", wantError: true, change: func(t *testing.T, w delegatedAckWire) {
			w.FailIAMStore()
			assertDelegatedDenial(t, w.proposal(t, "customer-a"), "delegatedAlarmAckProposalAuthority", true)
		}},
		{name: "expired proof", wantError: true, change: func(_ *testing.T, w delegatedAckWire) { w.AdvanceClock(time.Hour) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newDelegatedAckWire(t)
			w.Manager.SetDelegatedAlarmAck(true)
			input := w.validBinding(t)
			w.assertReviewAllowed(t, input)
			tc.change(t, w)
			assertDelegatedDenial(t, w.review(t, w.ReviewerBearer, input), "delegatedAlarmAckReviewAuthority", tc.wantError)
		})
	}
}

func TestDelegatedAlarmAckRejectsLegacyAndMalformedRequestsOverHTTP(t *testing.T) {
	w := newDelegatedAckWire(t)
	w.Manager.SetDelegatedAlarmAck(true)
	input := w.validBinding(t)
	w.assertReviewAllowed(t, input)
	proposer := w.membership(t, w.Proposer)
	require.NoError(t, w.Store.SetMembershipScope(t.Context(), &proposer, []string{"customer:customer-a", "customer:other"}))
	assertDelegatedDenial(t, w.proposal(t, "other"), "delegatedAlarmAckProposalAuthority", true)
	assertDelegatedDenial(t, w.review(t, w.StaleSignedMFA(), input), "delegatedAlarmAckReviewAuthority", false)
	assertDelegatedDenial(t, w.review(t, w.ProposerBearer, input), "delegatedAlarmAckReviewAuthority", true)

	proof := input["proposerProof"].(string)
	parts := strings.Split(proof, ".")
	require.Len(t, parts, 3)
	first := "A"
	if strings.HasPrefix(parts[2], first) {
		first = "B"
	}
	parts[2] = first + parts[2][1:]
	for _, tc := range []struct {
		name, field, value string
	}{
		{"wrong recorded principal", "principal", w.Reviewer.Username},
		{"wrong recorded session", "session", string(w.Reviewer.SessionID)},
		{"legacy policy version", "policyVersion", "0"},
		{"empty proof", "proposerProof", ""},
		{"bearer in place of proof", "proposerProof", w.ProposerBearer},
		{"malformed proof", "proposerProof", "a.b.c"},
		{"forged proof", "proposerProof", strings.Join(parts, ".")},
		{"raw session id in place of proof", "proposerProof", string(w.Proposer.SessionID)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trial := maps.Clone(input)
			trial[tc.field] = tc.value
			assertDelegatedDenial(t, w.review(t, w.ReviewerBearer, trial), "delegatedAlarmAckReviewAuthority", true)
		})
	}
	delete(input, "proposerProof")
	assertDelegatedDenial(t, w.review(t, w.ReviewerBearer, input), "delegatedAlarmAckReviewAuthority", true)
	req := httptest.NewRequest(http.MethodPost, "/graphql", strings.NewReader(`{"query":"{ping}"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+proof)
	rec := httptest.NewRecorder()
	w.ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())
}
