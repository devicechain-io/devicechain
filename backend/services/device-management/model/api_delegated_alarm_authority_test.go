// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/approval"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const delegatedAlarmAuthorityOK = `{"data":{"delegatedAlarmAckProposalAuthority":{
  "protocol":"delegated-alarm-ack/v1","customer":"acme","principal":"proposer@example.com",
  "session":"login","membership":"42","ttlSeconds":3600,"proposalsPerHour":10,"proposerProof":"preview-proof",
  "review":{"required":1,"authorities":["alarm:review-delegated-ack"],"stepUpMaxAgeSeconds":900,
    "selfRule":"NEVER","policySource":"customer-delegated-alarm-ack","policyVersion":"1"}
}}}`

func checkDelegatedAlarmAuthorityRequest(t *testing.T, req *http.Request) {
	t.Helper()
	assert.Equal(t, http.MethodPost, req.Method)
	assert.Equal(t, "/graphql", req.URL.Path)
	assert.Equal(t, "application/json", req.Header.Get("Content-Type"))
	assert.Equal(t, "Bearer proposer's-console-bearer", req.Header.Get("Authorization"))
	assert.Empty(t, req.Header.Get(auth.ServiceTenantHeader))
	var body struct {
		Query     string
		Variables map[string]string
	}
	if assert.NoError(t, json.NewDecoder(req.Body).Decode(&body)) {
		assert.Contains(t, body.Query, "delegatedAlarmAckProposalAuthority(customer: $customer)")
		assert.Contains(t, body.Query, "proposerProof")
		assert.Equal(t, map[string]string{"customer": "acme"}, body.Variables)
	}
}

func TestDelegatedAlarmAuthoritySubmitsOnlyReceipt(t *testing.T) {
	r := newDelegatedAlarmRig(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		checkDelegatedAlarmAuthorityRequest(t, req)
		body := delegatedAlarmAuthorityOK
		if calls.Add(1) > 1 {
			body = strings.Replace(body, "preview-proof", "submission-proof", 1)
		}
		_, _ = io.WriteString(w, body)
	}))
	defer server.Close()
	r.api.DelegatedAlarmAuthority = NewCallerDelegatedAlarmAuthority(server.URL + "/graphql")
	r.ctx = auth.WithBearer(r.ctx, "proposer's-console-bearer")

	var before Alarm
	require.NoError(t, r.api.RDB.DB(r.operator).First(&before, r.alarm.ID).Error)
	preview := r.preview(t, r.req)
	require.Equal(t, "42", preview.Terms.Membership)
	require.EqualValues(t, 3600, preview.Terms.TTLSeconds)
	require.Equal(t, 10, preview.Terms.ProposalsPerHour)
	require.Equal(t, approval.Approvers{
		Required: 1, Authorities: []string{"alarm:review-delegated-ack"}, StepUpMaxAgeSeconds: 900,
		SelfRule: approval.SelfNever, Policy: approval.Policy{Source: "customer-delegated-alarm-ack", Version: "1"},
	}, preview.Terms.Review)
	row, err := r.api.SubmitDelegatedAlarmACK(r.ctx, r.req, "live-authority", preview.Digest)
	require.NoError(t, err)
	require.Equal(t, time.Hour, row.ExpiresAt.Sub(row.CreatedAt))
	require.Equal(t, preview.Digest, row.Digest)
	var saved DelegatedAlarmProposal
	require.NoError(t, r.api.RDB.DB(r.operator).First(&saved, row.ID).Error)
	var terms delegatedAlarmStoredTerms
	require.NoError(t, json.Unmarshal(saved.Terms, &terms))
	require.Equal(t, preview.Terms, terms.delegatedAlarmTerms)
	require.Equal(t, "submission-proof", terms.ProposerProof)
	require.NotContains(t, string(saved.Terms), "proposer's-console-bearer")

	receipt, err := r.api.DelegatedAlarmProposalByToken(r.ctx, r.req.Customer, row.Token)
	require.NoError(t, err)
	require.Equal(t, preview.Terms, receipt.Terms)
	readback, err := json.Marshal(receipt)
	require.NoError(t, err)
	require.NotContains(t, string(readback), "submission-proof")
	require.EqualValues(t, 3, calls.Load())

	var after Alarm
	require.NoError(t, r.api.RDB.DB(r.operator).First(&after, r.alarm.ID).Error)
	assert.Equal(t, before, after)
	var count int64
	require.NoError(t, r.api.RDB.DB(r.operator).Model(&PendingAlarmEvent{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestDelegatedAlarmAuthoritySubmitFailsClosed(t *testing.T) {
	change := func(old, replacement string) string {
		return strings.Replace(delegatedAlarmAuthorityOK, old, replacement, 1)
	}
	withErrors := func(errors string) string {
		return strings.TrimSuffix(delegatedAlarmAuthorityOK, "}") + `,"errors":` + errors + "}"
	}
	unavailable := actiongate.ErrPolicyUnavailable
	cases := []struct {
		name        string
		body        string
		status      int
		unreachable bool
		partialRead bool
		want        error
	}{
		{name: "switch off or live standing lost", body: `{"data":{"delegatedAlarmAckProposalAuthority":null}}`, want: auth.ErrForbidden},
		{name: "old GraphQL schema", body: `{"errors":[{"message":"Cannot query field delegatedAlarmAckProposalAuthority"}]}`, want: unavailable},
		{name: "old HTTP route", body: delegatedAlarmAuthorityOK, status: http.StatusNotFound, want: unavailable},
		{name: "unreachable peer", unreachable: true, want: unavailable},
		{name: "HTTP refusal", body: delegatedAlarmAuthorityOK, status: http.StatusForbidden, want: unavailable},
		{name: "HTTP incomplete body", body: delegatedAlarmAuthorityOK, partialRead: true, want: unavailable},
		{name: "oversized response", body: delegatedAlarmAuthorityOK + strings.Repeat(" ", 64<<10), want: unavailable},
		{name: "legacy decision", body: change("delegated-alarm-ack/v1", "APPROVE"), want: unavailable},
		{name: "malformed response", body: withErrors("true"), want: unavailable},
		{name: "GraphQL refusal with partial data", body: withErrors(`[{"message":"forbidden","extensions":{"code":"FORBIDDEN"}}]`), want: unavailable},
		{name: "wrong customer", body: change(`"acme"`, `"globex"`), want: unavailable},
		{name: "wrong principal", body: change(`"proposer@example.com"`, `"other@example.com"`), want: unavailable},
		{name: "wrong session", body: change(`"login"`, `"rotated"`), want: unavailable},
		{name: "missing proposer proof", body: change(`,"proposerProof":"preview-proof"`, ""), want: unavailable},
		{name: "oversized proposer proof", body: change("preview-proof", strings.Repeat("a", 4097)), want: unavailable},
		{name: "legacy reviewer grant", body: change("alarm:review-delegated-ack", "alarm:write"), want: unavailable},
		{name: "missing policy version", body: change(`,"policyVersion":"1"`, ""), want: unavailable},
		{name: "missing membership", body: change(`"membership":"42",`, ""), want: unavailable},
		{name: "missing expiry", body: change(`"ttlSeconds":3600,`, ""), want: unavailable},
		{name: "missing hourly limit", body: change(`"proposalsPerHour":10,`, ""), want: unavailable},
		{name: "missing review terms", body: change(`"required":1,`, ""), want: unavailable},
		{name: "membership replaced after preview", body: change(`"membership":"42"`, `"membership":"43"`), want: errDelegatedAlarmDigest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newDelegatedAlarmRig(t)
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				checkDelegatedAlarmAuthorityRequest(t, req)
				if calls.Add(1) == 1 {
					_, _ = io.WriteString(w, delegatedAlarmAuthorityOK)
					return
				}
				if tc.partialRead {
					w.Header().Set("Content-Length", strconv.Itoa(len(tc.body)+1))
				}
				if tc.status != 0 {
					w.WriteHeader(tc.status)
				}
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			r.api.DelegatedAlarmAuthority = NewCallerDelegatedAlarmAuthority(server.URL + "/graphql")
			r.ctx = auth.WithBearer(r.ctx, "proposer's-console-bearer")
			preview := r.preview(t, r.req)
			if tc.unreachable {
				server.Close()
			}
			row, err := r.api.SubmitDelegatedAlarmACK(r.ctx, r.req, "refused", preview.Digest)
			assert.ErrorIs(t, err, tc.want)
			assert.Nil(t, row)
			var count int64
			require.NoError(t, r.api.RDB.DB(r.operator).Model(&DelegatedAlarmProposal{}).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestDelegatedAlarmAuthorityRequiresCallerBearer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		t.Error("user-management must not be contacted without the caller's bearer")
		_, _ = io.WriteString(w, delegatedAlarmAuthorityOK)
	}))
	defer server.Close()
	client := NewCallerDelegatedAlarmAuthority(server.URL)
	_, err := client.AuthorizeDelegatedAlarm(delegatedAlarmContext("tenant"), "acme")
	require.ErrorIs(t, err, auth.ErrForbidden)
}

func TestDelegatedAlarmAuthorityDoesNotFollowRedirect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/redirected" {
			t.Error("user-management redirect was followed")
			_, _ = io.WriteString(w, delegatedAlarmAuthorityOK)
			return
		}
		http.Redirect(w, req, "/redirected", http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	ctx := auth.WithBearer(delegatedAlarmContext("tenant"), "proposer's-console-bearer")
	client := NewCallerDelegatedAlarmAuthority(server.URL)
	_, err := client.AuthorizeDelegatedAlarm(ctx, "acme")
	require.ErrorIs(t, err, actiongate.ErrPolicyUnavailable)
}
