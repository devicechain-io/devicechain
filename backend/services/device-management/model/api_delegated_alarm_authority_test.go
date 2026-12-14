// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/base64"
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

const delegatedAlarmAuthorityTemplate = `{"data":{"delegatedAlarmAckProposalAuthority":{
  "protocol":"delegated-alarm-ack/v1","customer":"acme","principal":"proposer@example.com",
  "session":"login","membership":"42","ttlSeconds":3600,"proposalsPerHour":10,"proposerProof":"preview-proof",
  "review":{"required":1,"authorities":["alarm:review-delegated-ack"],"stepUpMaxAgeSeconds":900,
    "selfRule":"NEVER","policySource":"customer-delegated-alarm-ack","policyVersion":"1"}
}}}`

// wellFormedTestProof is shaped like user-management's proof: a compact JWS naming RS256 and a
// key, with a 2048-bit signature. Its bytes are not a real signature; device-management checks
// the shape and user-management the signature.
func wellFormedTestProof(label string) string {
	return testProofExpiring(label, time.Now().Add(24*time.Hour))
}

func testProofExpiring(label string, exp time.Time) string {
	return testProofWithPayload(`{"aud":"delegated-alarm-ack","label":"` + label + `","exp":` +
		strconv.FormatInt(exp.Unix(), 10) + `}`)
}

func testProofWithPayload(payload string) string {
	enc := base64.RawURLEncoding
	return enc.EncodeToString([]byte(`{"alg":"RS256","kid":"test-key","typ":"JWT"}`)) + "." +
		enc.EncodeToString([]byte(payload)) + "." +
		enc.EncodeToString(bytes.Repeat([]byte{0x5a}, 256))
}

var (
	previewProof              = wellFormedTestProof("preview")
	submissionProof           = wellFormedTestProof("submission")
	delegatedAlarmAuthorityOK = strings.Replace(delegatedAlarmAuthorityTemplate, "preview-proof", previewProof, 1)
)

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
			body = strings.Replace(body, previewProof, submissionProof, 1)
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
	require.Equal(t, submissionProof, terms.ProposerProof)
	require.NotContains(t, string(saved.Terms), "proposer's-console-bearer")

	receipt, err := r.api.DelegatedAlarmProposalByToken(r.ctx, r.req.Customer, row.Token)
	require.NoError(t, err)
	require.Equal(t, preview.Terms, receipt.Terms)
	readback, err := json.Marshal(receipt)
	require.NoError(t, err)
	require.NotContains(t, string(readback), submissionProof)
	require.EqualValues(t, 3, calls.Load())

	// The proof is kept for review and never handed back, by the submit nor by an identical retry.
	require.NotContains(t, string(row.Terms), submissionProof)
	var returned delegatedAlarmTerms
	require.NoError(t, json.Unmarshal(row.Terms, &returned))
	require.Equal(t, preview.Terms, returned)
	retry, err := r.api.SubmitDelegatedAlarmACK(r.ctx, r.req, "live-authority", preview.Digest)
	require.NoError(t, err)
	require.Equal(t, row.Token, retry.Token)
	require.NotContains(t, string(retry.Terms), submissionProof)
	retryJSON, err := json.Marshal(retry)
	require.NoError(t, err)
	require.NotContains(t, string(retryJSON), submissionProof)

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
	_, proofBody, _ := strings.Cut(previewProof, ".")
	emptyKeyIDProof := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","kid":"","typ":"JWT"}`)) + "." + proofBody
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
		{name: "missing proposer proof", body: change(`,"proposerProof":"`+previewProof+`"`, ""), want: unavailable},
		{name: "oversized proposer proof", body: change(previewProof, strings.Repeat("a", 4097)), want: unavailable},
		{name: "short proposer proof", body: change(previewProof, "proof"), want: unavailable},
		{name: "unsigned proposer proof", body: change(previewProof, unsignedProof()), want: unavailable},
		{name: "proof naming another algorithm", body: change(previewProof, otherAlgorithmProof()), want: unavailable},
		{name: "proof with an empty key ID", body: change(previewProof, emptyKeyIDProof), want: unavailable},
		{name: "truncated proof signature", body: change(previewProof, previewProof[:len(previewProof)-8]), want: unavailable},
		{name: "repeated session member", body: change(`"session":"login"`, `"session":"rotated","session":"login"`), want: unavailable},
		// encoding/json matches member names to fields case-insensitively, so these land in one field.
		{name: "case-variant session member", body: change(`"session":"login"`, `"session":"rotated","Session":"login"`), want: unavailable},
		{name: "long-s session member", body: change(`"session":"login"`, `"session":"rotated","ſession":"login"`), want: unavailable},
		{name: "proposer proof without expiry", body: change(previewProof, testProofWithPayload(`{"aud":"delegated-alarm-ack"}`)), want: unavailable},
		{name: "expired proposer proof", body: change(previewProof, testProofExpiring("expired", time.Now().Add(-time.Minute))), want: unavailable},
		{name: "repeated answer member", body: change(`{"delegatedAlarmAckProposalAuthority":{`, `{"delegatedAlarmAckProposalAuthority":null,"delegatedAlarmAckProposalAuthority":{`), want: unavailable},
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

// TestDelegatedAlarmReceiptEndsWithItsProof pins the receipt's expiry to the proof's when the
// proof lapses first: the proof's lifetime started when user-management signed it, before the
// submit waited for its lock, and a receipt open past it could never be reviewed.
func TestDelegatedAlarmReceiptEndsWithItsProof(t *testing.T) {
	r := newDelegatedAlarmRig(t)
	proofExpiry := time.Now().Add(10 * time.Minute).Truncate(time.Second)
	shortProof := testProofExpiring("short", proofExpiry)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.WriteString(w, strings.Replace(delegatedAlarmAuthorityOK, previewProof, shortProof, 1))
	}))
	defer server.Close()
	r.api.DelegatedAlarmAuthority = NewCallerDelegatedAlarmAuthority(server.URL + "/graphql")
	r.ctx = auth.WithBearer(r.ctx, "proposer's-console-bearer")
	preview := r.preview(t, r.req)
	row, err := r.api.SubmitDelegatedAlarmACK(r.ctx, r.req, "short-proof", preview.Digest)
	require.NoError(t, err)
	assert.True(t, row.ExpiresAt.Equal(proofExpiry), "receipt expires %v, proof %v", row.ExpiresAt, proofExpiry)
	var saved DelegatedAlarmProposal
	require.NoError(t, r.api.RDB.DB(r.operator).First(&saved, row.ID).Error)
	assert.True(t, saved.ExpiresAt.Equal(proofExpiry), "stored receipt expires %v, proof %v", saved.ExpiresAt, proofExpiry)
}

func unsignedProof() string {
	enc := base64.RawURLEncoding
	return enc.EncodeToString([]byte(`{"alg":"none","kid":"test-key"}`)) + "." +
		enc.EncodeToString([]byte(`{"aud":"delegated-alarm-ack"}`)) + "."
}

// otherAlgorithmProof is well formed in every respect but the algorithm its header names.
func otherAlgorithmProof() string {
	enc := base64.RawURLEncoding
	return enc.EncodeToString([]byte(`{"alg":"HS256","kid":"test-key"}`)) + "." +
		enc.EncodeToString([]byte(`{"aud":"delegated-alarm-ack"}`)) + "." +
		enc.EncodeToString(bytes.Repeat([]byte{0x5a}, 256))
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

// A caller who lost alarm:read is refused at preview and submit before user-management is asked.
func TestDelegatedAlarmAuthorityIsNotAskedWithoutAlarmRead(t *testing.T) {
	r := newDelegatedAlarmRig(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, delegatedAlarmAuthorityOK)
	}))
	defer server.Close()
	r.api.DelegatedAlarmAuthority = NewCallerDelegatedAlarmAuthority(server.URL + "/graphql")
	claims, _ := auth.ClaimsFromContext(r.ctx)
	noRead := *claims
	noRead.Authorities = []string{string(auth.AlarmDelegatedAckPropose)}
	ctx := auth.WithBearer(auth.WithClaims(r.ctx, &noRead), "proposer's-console-bearer")

	preview, err := r.api.PreviewDelegatedAlarmACK(ctx, r.req)
	require.ErrorIs(t, err, errDelegatedAlarmTarget)
	require.Nil(t, preview)
	row, err := r.api.SubmitDelegatedAlarmACK(ctx, r.req, "no-alarm-read", "sha256:unused")
	require.ErrorIs(t, err, errDelegatedAlarmTarget)
	require.Nil(t, row)
	require.Zero(t, calls.Load(), "user-management was asked for a caller who cannot read the targets")
}

// 🔴 ROLLING UPGRADE: old and new pods read each other's receipts. A receipt written before the
// proof existed reads back on this release, and this release's stored terms read back through
// the previous release's reader, which decodes into delegatedAlarmTerms and ignores the proof.
func TestDelegatedAlarmReceiptsReadAcrossReleases(t *testing.T) {
	r := newDelegatedAlarmRig(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.WriteString(w, delegatedAlarmAuthorityOK)
	}))
	defer server.Close()
	r.api.DelegatedAlarmAuthority = NewCallerDelegatedAlarmAuthority(server.URL + "/graphql")
	r.ctx = auth.WithBearer(r.ctx, "proposer's-console-bearer")
	preview := r.preview(t, r.req)
	row, err := r.api.SubmitDelegatedAlarmACK(r.ctx, r.req, "across-releases", preview.Digest)
	require.NoError(t, err)

	var saved DelegatedAlarmProposal
	require.NoError(t, r.api.RDB.DB(r.operator).First(&saved, row.ID).Error)
	require.Contains(t, string(saved.Terms), previewProof)
	var oldReader delegatedAlarmTerms // the previous release's reader
	require.NoError(t, json.Unmarshal(saved.Terms, &oldReader))
	require.Equal(t, preview.Terms, oldReader)

	// The previous release's writer stored the terms alone.
	oldWritten, err := actiongate.Canonical(preview.Terms)
	require.NoError(t, err)
	require.NoError(t, r.api.RDB.DB(r.operator).Model(&DelegatedAlarmProposal{}).Where("id = ?", row.ID).
		Update("terms", string(oldWritten)).Error)
	receipt, err := r.api.DelegatedAlarmProposalByToken(r.ctx, r.req.Customer, row.Token)
	require.NoError(t, err)
	require.Equal(t, preview.Terms, receipt.Terms)
	retry, err := r.api.SubmitDelegatedAlarmACK(r.ctx, r.req, "across-releases", preview.Digest)
	require.NoError(t, err)
	require.Equal(t, row.Token, retry.Token)
}
