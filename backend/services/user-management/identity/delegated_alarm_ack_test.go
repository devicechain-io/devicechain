// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

const (
	delegatedTenant   = "delegation-tenant"
	delegatedCustomer = "customer-a"
	delegatedAnchor   = "customer:" + delegatedCustomer
)

type delegatedAckEnv struct {
	*mintTestEnv
	proposer *auth.Claims
	reviewer *auth.Claims
}

func newDelegatedAckEnv(t *testing.T, db *rdb.RdbManager) *delegatedAckEnv {
	t.Helper()
	e := &delegatedAckEnv{mintTestEnv: newMintTestEnvOn(t, db)}
	e.m.refreshKV = &refreshKVStub{}
	e.seedTenant(t, delegatedTenant)
	e.proposer = e.member(t, delegatedTenant, "proposer@example.invalid", auth.AlarmDelegatedAckPropose, false)
	e.reviewer = e.member(t, delegatedTenant, "reviewer@example.invalid", auth.AlarmDelegatedAckReview, true)
	return e
}

func (e *delegatedAckEnv) member(t *testing.T, tenant, email string, authority auth.Authority, mfa bool) *auth.Claims {
	t.Helper()
	ctx := context.Background()
	role := &iam.Role{Scope: iam.ScopeTenant, TenantID: &tenant, Token: strings.TrimPrefix(string(authority), "alarm:"), Authorities: []string{string(authority)}}
	require.NoError(t, e.store.CreateRole(ctx, role))
	id := &iam.Identity{Email: email, Enabled: true}
	require.NoError(t, e.store.CreateIdentity(ctx, id))
	_, err := e.store.AddScopedMembership(ctx, id.ID, tenant, []iam.Role{*role}, []string{delegatedAnchor, "group:another-anchor"}, true)
	require.NoError(t, err)
	return e.consoleClaims(t, tenant, email, mfa)
}

func (e *delegatedAckEnv) consoleClaims(t *testing.T, tenant, email string, mfa bool) *auth.Claims {
	t.Helper()
	ctx := context.Background()
	id, err := e.store.IdentityByEmail(ctx, email)
	require.NoError(t, err)
	amr := auth.AmrPasswordOnly()
	if mfa {
		amr = auth.AmrPasswordOTP()
	}
	sid, err := e.m.startSession(email, id.SessionEpoch, amr)
	require.NoError(t, err)
	roles, grants, scope, proof, err := e.m.resolveTenantGrant(ctx, sid, id, tenant, findMembership(id.Memberships, tenant), false)
	require.NoError(t, err)
	pair, err := e.m.issueTenantTokens(tenant, email, auth.SessionEpoch(id.SessionEpoch), sid, roles, grants, scope, false, proof)
	require.NoError(t, err)
	claims, err := e.validator.Validate(pair.AccessToken)
	require.NoError(t, err)
	return claims
}

func (e *delegatedAckEnv) membership(t *testing.T, claims *auth.Claims) *iam.Membership {
	t.Helper()
	id, err := e.store.IdentityByEmail(context.Background(), claims.Username)
	require.NoError(t, err)
	mem := findMembership(id.Memberships, claims.Tenant)
	require.NotNil(t, mem)
	return mem
}

func assertDelegatedAckMemberships(t *testing.T, db *rdb.RdbManager) {
	t.Helper()
	ctx := context.Background()
	e := newDelegatedAckEnv(t, db)
	for _, claims := range []*auth.Claims{e.proposer, e.reviewer} {
		t.Run(claims.Username, func(t *testing.T) {
			d, err := e.m.decideDelegatedAlarmAck(ctx, e.proposer, e.reviewer, delegatedCustomer)
			require.NoError(t, err)
			require.True(t, d.allows())
			require.False(t, claims.HasAuthority(auth.AlarmWrite))
			mem := e.membership(t, claims)
			require.NoError(t, e.store.SetMembershipEnabled(ctx, mem, false))
			d, err = e.m.decideDelegatedAlarmAck(ctx, e.proposer, e.reviewer, delegatedCustomer)
			require.NoError(t, err)
			require.False(t, d.allows(), "a signed grant must lose standing when its membership is disabled")
			require.NoError(t, e.store.SetMembershipEnabled(ctx, mem, true))
		})
	}
}

func TestDelegatedAlarmAckLiveMemberships(t *testing.T) {
	assertDelegatedAckMemberships(t, nil)
}

func TestDelegatedAlarmAckUsesOneSnapshot(t *testing.T) {
	e := newDelegatedAckEnv(t, nil)
	assertDecisionTransaction(t, e.m.db.Database, func() {
		d, err := e.m.decideDelegatedAlarmAck(context.Background(), e.proposer, e.reviewer, delegatedCustomer)
		require.NoError(t, err)
		require.True(t, d.allows())
	})
}

func TestDelegatedAlarmAckCountsPeopleNotSessions(t *testing.T) {
	ctx := context.Background()
	e := newDelegatedAckEnv(t, nil)
	mem := e.membership(t, e.proposer)
	reviewRole := e.membership(t, e.reviewer).TenantRoles[0]
	require.NoError(t, e.store.ReplaceMembershipRoles(ctx, mem, append(mem.TenantRoles, reviewRole)))
	otherLogin := e.consoleClaims(t, delegatedTenant, e.proposer.Username, true)
	require.NotEqual(t, e.proposer.SessionID, otherLogin.SessionID)
	require.True(t, otherLogin.HasAuthority(auth.AlarmDelegatedAckReview))
	d, err := e.m.decideDelegatedAlarmAck(ctx, e.proposer, otherLogin, delegatedCustomer)
	require.NoError(t, err)
	require.False(t, d.allows())
}

func TestDelegatedAlarmAckCredentialBindings(t *testing.T) {
	e := newDelegatedAckEnv(t, nil)
	otherTenant := "other-tenant"
	e.seedTenant(t, otherTenant)
	ctx := context.Background()
	reviewRole := &iam.Role{Scope: iam.ScopeTenant, TenantID: &otherTenant, Token: "reviewer", Authorities: []string{string(auth.AlarmDelegatedAckReview)}}
	require.NoError(t, e.store.CreateRole(ctx, reviewRole))
	_, err := e.store.AddScopedMembership(ctx, e.membership(t, e.reviewer).IdentityID, otherTenant, []iam.Role{*reviewRole}, []string{delegatedAnchor}, true)
	require.NoError(t, err)
	otherReviewer := e.consoleClaims(t, otherTenant, e.reviewer.Username, true)
	for _, tc := range []struct {
		name   string
		change func(*auth.Claims, *auth.Claims)
	}{
		{"other tenant same customer", func(_, r *auth.Claims) { *r = *otherReviewer }},
		{"scope does not name customer", func(_, r *auth.Claims) { r.ScopeAnchors = []string{"customer:other"} }},
		{"service token", func(p, _ *auth.Claims) { p.TokenType = auth.TokenTypeService }},
		{"identity token", func(p, _ *auth.Claims) { p.TokenType = auth.TokenTypeIdentity }},
		{"service account", func(_, r *auth.Claims) { r.Subject = auth.ServiceAccountSubject("ci") }},
		{"OAuth client", func(p, _ *auth.Claims) { p.ClientId = "third-party-client" }},
		{"operator", func(p, _ *auth.Claims) { p.ActingAsSuperuser = true }},
		{"wildcard", func(_, r *auth.Claims) { r.Authorities = []string{"*"} }},
		{"raw write", func(p, _ *auth.Claims) { p.Authorities = []string{string(auth.AlarmWrite)} }},
		{"no session id", func(p, _ *auth.Claims) { p.SessionID = "" }},
		{"other person's session id", func(p, r *auth.Claims) { p.SessionID = r.SessionID }},
		{"stale signed MFA", func(_, r *auth.Claims) { r.MfaTime = jwt.NewNumericDate(time.Now().Add(-time.Hour)) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, r := *e.proposer, *e.reviewer
			tc.change(&p, &r)
			d, err := e.m.decideDelegatedAlarmAck(context.Background(), &p, &r, delegatedCustomer)
			if err != nil {
				require.ErrorIs(t, err, auth.ErrForbidden)
			}
			require.False(t, d.allows())
		})
	}
	d, err := e.m.decideDelegatedAlarmAck(ctx, e.proposer, e.reviewer, "another-anchor")
	require.ErrorIs(t, err, auth.ErrForbidden)
	require.False(t, d.allows(), "the shared group anchor grants no delegated alarm eligibility")
}

func TestOAuthDoesNotDeriveDelegatedAlarmAckOrLegacyActuation(t *testing.T) {
	e := newAgentEnv(t, string(auth.AlarmDelegatedAckPropose), string(auth.AlarmDelegatedAckReview))
	e.publish(t, openPolicyJS)
	tokens, err := e.grantAct(t, auth.ScopeReadOnly+" "+auth.ScopeActAlarms)
	require.NoError(t, err)
	claims := e.claimsOf(t, tokens.AccessToken)
	require.Contains(t, claims.Authorities, string(auth.AlarmRead))
	for _, forbidden := range []auth.Authority{auth.AlarmDelegatedAckPropose, auth.AlarmDelegatedAckReview, auth.AlarmWrite, auth.AlarmPropose} {
		require.NotContains(t, claims.Authorities, string(forbidden))
	}
}

func TestDelegatedAlarmAckRechecksLiveGrant(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		change func(*testing.T, *delegatedAckEnv)
	}{
		{"scope revoked", func(t *testing.T, e *delegatedAckEnv) {
			require.NoError(t, e.store.SetMembershipScope(ctx, e.membership(t, e.proposer), []string{"customer:other"}))
		}},
		{"grant replaced by wildcard", func(t *testing.T, e *delegatedAckEnv) {
			role := e.membership(t, e.reviewer).TenantRoles[0]
			role.Authorities = []string{"*"}
			require.NoError(t, e.store.UpdateRole(ctx, &role))
		}},
		{"catalogue role", func(t *testing.T, e *delegatedAckEnv) {
			role := &iam.Role{Scope: iam.ScopeTenant, Token: "catalogue-ack-review", Authorities: []string{string(auth.AlarmDelegatedAckReview)}}
			require.NoError(t, e.store.CreateRole(ctx, role))
			require.NoError(t, e.store.ReplaceMembershipRoles(ctx, e.membership(t, e.reviewer), []iam.Role{*role}))
		}},
		{"tenant disabled", func(t *testing.T, e *delegatedAckEnv) {
			tenant, err := e.store.TenantByToken(ctx, delegatedTenant)
			require.NoError(t, err)
			require.NoError(t, e.store.SetTenantEnabled(ctx, tenant, false))
		}},
		{"session epoch rotated", func(t *testing.T, e *delegatedAckEnv) {
			id, err := e.store.IdentityByEmail(ctx, e.reviewer.Username)
			require.NoError(t, err)
			require.NoError(t, e.store.UpdateIdentityFields(ctx, id, map[string]any{"session_epoch": iam.NewSessionEpoch()}))
		}},
		{"sign-out", func(t *testing.T, e *delegatedAckEnv) {
			require.NoError(t, e.m.refreshKV.Delete(sessionKey(e.proposer.SessionID)))
		}},
		{"stale live MFA", func(t *testing.T, e *delegatedAckEnv) {
			sid := e.reviewer.SessionID
			rec, err := e.m.loadSession(sid, e.reviewer.Username)
			require.NoError(t, err)
			stale := time.Now().Add(-time.Hour)
			rec.MfaAt = &stale
			data, err := json.Marshal(rec)
			require.NoError(t, err)
			_, err = e.m.refreshKV.Put(sessionKey(sid), data)
			require.NoError(t, err)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newDelegatedAckEnv(t, nil)
			tc.change(t, e)
			d, err := e.m.decideDelegatedAlarmAck(ctx, e.proposer, e.reviewer, delegatedCustomer)
			require.NoError(t, err)
			require.False(t, d.allows())
		})
	}
}

func TestDelegatedAlarmAckReviewRequiresBothMFAProofsWithinFifteenMinutes(t *testing.T) {
	e := newDelegatedAckEnv(t, nil)
	now := e.m.clock().Truncate(time.Second)
	e.m.now = func() time.Time { return now }
	sid := e.reviewer.SessionID
	record, err := e.m.loadSession(sid, e.reviewer.Username)
	require.NoError(t, err)
	for _, tc := range []struct {
		name          string
		signedMinutes int
		liveMinutes   int
		allowed       bool
	}{
		{"both fresh", 14, 14, true},
		{"signed proof stale", 16, 14, false},
		{"live proof stale", 14, 16, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reviewer := *e.reviewer
			reviewer.MfaTime = jwt.NewNumericDate(now.Add(-time.Duration(tc.signedMinutes) * time.Minute))
			record.MfaAt = new(now.Add(-time.Duration(tc.liveMinutes) * time.Minute))
			data, err := json.Marshal(record)
			require.NoError(t, err)
			_, err = e.m.refreshKV.Put(sessionKey(sid), data)
			require.NoError(t, err)

			decision, err := e.m.decideDelegatedAlarmAck(t.Context(), e.proposer, &reviewer, delegatedCustomer)
			require.NoError(t, err)
			require.Equal(t, tc.allowed, decision.allows())
		})
	}
}

func TestDelegatedAlarmAckStoreFailureAndOlderIAM(t *testing.T) {
	e := newDelegatedAckEnv(t, nil)
	fault := errors.New("session store unavailable")
	e.m.refreshKV = &sessionCountingKV{KeyValue: e.m.refreshKV, key: sessionKey(e.reviewer.SessionID), fault: fault}
	d, err := e.m.decideDelegatedAlarmAck(context.Background(), e.proposer, e.reviewer, delegatedCustomer)
	require.ErrorIs(t, err, fault)
	require.False(t, d.allows())
	for _, response := range []string{`{}`, `{"verdict":"APPROVE","validApprovers":["reviewer@example.invalid"]}`, `{"protocol":"delegated-alarm-ack/v2"}`} {
		var old delegatedAlarmAckDecision
		require.NoError(t, json.Unmarshal([]byte(response), &old))
		require.False(t, old.allows(), response)
	}
}

// A sid is bound to the person who signed in with it. The third member here is an eligible
// proposer in their own right (the control), so only the session-owner check stands between
// the proposer's token carrying their sid and an allowed decision.
func TestDelegatedAlarmAckBindsTheSessionToItsOwner(t *testing.T) {
	ctx := context.Background()
	e := newDelegatedAckEnv(t, nil)
	proposeRole := e.membership(t, e.proposer).TenantRoles[0]
	third := &iam.Identity{Email: "third@example.invalid", Enabled: true}
	require.NoError(t, e.store.CreateIdentity(ctx, third))
	_, err := e.store.AddScopedMembership(ctx, third.ID, delegatedTenant, []iam.Role{proposeRole}, []string{delegatedAnchor}, true)
	require.NoError(t, err)
	thirdClaims := e.consoleClaims(t, delegatedTenant, third.Email, false)
	d, err := e.m.decideDelegatedAlarmAck(ctx, thirdClaims, e.reviewer, delegatedCustomer)
	require.NoError(t, err)
	require.True(t, d.allows(), "control: the third member is an eligible proposer")

	borrowed := *e.proposer
	borrowed.SessionID = thirdClaims.SessionID
	d, err = e.m.decideDelegatedAlarmAck(ctx, &borrowed, e.reviewer, delegatedCustomer)
	if err != nil {
		require.ErrorIs(t, err, auth.ErrForbidden)
	}
	require.False(t, d.allows(), "a token presenting another person's sid is not that sign-in")
}
