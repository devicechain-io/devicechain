// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestDelegatedAlarmDecisionReleasesOnlyOpenBudget(t *testing.T) {
	r := newDelegatedAlarmRig(t)
	r.authority.grant.ProposalsPerHour = actiongate.DefaultOpenPerClient + 1
	first := r.submit(t, r.req, "first")
	for i := 1; i < actiongate.DefaultOpenPerClient; i++ {
		r.submit(t, r.req, strconv.Itoa(i))
	}
	db := r.api.RDB.DB(r.operator)
	var original DelegatedAlarmProposal
	require.NoError(t, db.First(&original, first.ID).Error)
	// The same token in a second tenant must affect neither status nor budget.
	other := original
	other.ID, other.TenantId = 0, "other"
	foreign := r.api.RDB.DB(core.WithTenant(context.Background(), "other"))
	require.NoError(t, foreign.Create(&other).Error)
	now := time.Now().UTC()
	require.NoError(t, insertDelegatedAlarmDecision(foreign, &other, "APPROVED", "other", "ack", now))
	receipt, err := r.api.DelegatedAlarmProposalByToken(r.ctx, "acme", first.Token)
	require.NoError(t, err)
	require.Equal(t, "PENDING", receipt.Status)
	_, err = r.api.SubmitDelegatedAlarmACK(r.ctx, r.req, "extra", first.Digest)
	require.ErrorContains(t, err, actiongate.ReasonTooManyOpen)

	require.NoError(t, insertDelegatedAlarmDecision(db, &original, "REJECTED", "reviewer", "", now))
	require.Equal(t, first.ID, r.submit(t, r.req, "first").ID)
	var unchanged DelegatedAlarmProposal
	require.NoError(t, db.First(&unchanged, first.ID).Error)
	require.Equal(t, original, unchanged)
	receipt, err = r.api.DelegatedAlarmProposalByToken(r.ctx, "acme", first.Token)
	require.NoError(t, err)
	require.Equal(t, "REJECTED", receipt.Status)
	rows, _, err := r.api.ListDelegatedAlarmProposals(r.ctx, "acme", rdb.Pagination{PageNumber: 1, PageSize: 50})
	require.NoError(t, err)
	require.Len(t, rows, actiongate.DefaultOpenPerClient)
	require.Equal(t, *receipt, rows[len(rows)-1])
	extra := r.submit(t, r.req, "extra")
	decidedAt := time.Now().UTC().Truncate(time.Microsecond)
	require.NoError(t, insertDelegatedAlarmDecision(db, extra, "APPROVED", "reviewer", "ack", decidedAt))
	var approval DelegatedAlarmDecision
	require.NoError(t, db.Where("proposal_token = ?", extra.Token).Take(&approval).Error)
	require.Equal(t, DelegatedAlarmDecision{
		TenantId: extra.TenantId, ProposalToken: extra.Token, Decision: "APPROVED",
		Actor: "reviewer", Digest: extra.Digest, DecidedAt: decidedAt, EffectRef: "ack",
	}, approval)
	_, err = r.api.SubmitDelegatedAlarmACK(r.ctx, r.req, "over-hour", first.Digest)
	require.ErrorContains(t, err, actiongate.ReasonClientRateExceeded)
}

func TestDelegatedAlarmDecisionExpiry(t *testing.T) {
	r := newDelegatedAlarmRig(t)
	row := r.submit(t, r.req, "expiry")
	read := delegatedAlarmReceiptRow{DelegatedAlarmProposal: *row}
	status, err := read.status(row.ExpiresAt)
	require.NoError(t, err)
	require.Equal(t, "EXPIRED", status)
	db := r.api.RDB.DB(r.operator)
	require.Error(t, insertDelegatedAlarmDecision(db, row, "REJECTED", "actor", "", row.ExpiresAt))
	require.Error(t, insertDelegatedAlarmDecision(db, row, "PENDING", "actor", "", row.CreatedAt))
	require.Error(t, insertDelegatedAlarmDecision(db, row, "APPROVED", "actor", "", row.CreatedAt))
	require.Error(t, insertDelegatedAlarmDecision(db, row, "REJECTED", "actor", "ack", row.CreatedAt))
	approved := "APPROVED"
	read.Decision = &approved
	status, err = read.status(row.ExpiresAt)
	require.NoError(t, err)
	require.Equal(t, "APPROVED", status)
}

func TestDelegatedAlarmConcurrentDecisions(t *testing.T) {
	// Independent pools contend on the same database in the ordinary gate.
	dsn := filepath.Join(t.TempDir(), "decisions.db") + "?_pragma=busy_timeout(5000)"
	r := newDelegatedAlarmRigOn(t, sqlitetest.OpenDSN(t, dsn, nil))
	other := sqlitetest.OpenDSN(t, dsn, nil)
	require.NoError(t, rdb.RegisterTenantScoping(other))
	row := r.submit(t, r.req, "race")
	raceDelegatedAlarmDecisions(t, r.api.RDB.DB(r.operator), other.WithContext(r.operator), row)
}

func raceDelegatedAlarmDecisions(t *testing.T, first, second *gorm.DB, row *DelegatedAlarmProposal) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Microsecond)
	start := make(chan struct{})
	done := make(chan error, 2)
	go func() {
		<-start
		done <- insertDelegatedAlarmDecision(first, row, "APPROVED", "alice", "ack", now)
	}()
	go func() {
		<-start
		done <- insertDelegatedAlarmDecision(second, row, "REJECTED", "bob", "", now)
	}()
	close(start)
	a, b := <-done, <-done
	require.NotEqual(t, a == nil, b == nil, "exactly one insert must succeed (got %v, %v)", a, b)
	var rows []DelegatedAlarmDecision
	require.NoError(t, first.Where("proposal_token = ?", row.Token).Find(&rows).Error)
	require.Len(t, rows, 1)
	got := rows[0]
	require.Equal(t, row.TenantId, got.TenantId)
	require.Equal(t, row.Digest, got.Digest)
	require.True(t, got.DecidedAt.Equal(now))
	if got.Decision == "APPROVED" {
		require.Equal(t, "alice", got.Actor)
		require.Equal(t, "ack", got.EffectRef)
	} else {
		require.Equal(t, "REJECTED", got.Decision)
		require.Equal(t, "bob", got.Actor)
		require.Empty(t, got.EffectRef)
	}
	require.Error(t, insertDelegatedAlarmDecision(first, row, "REJECTED", "third", "", now))
}

func TestDelegatedAlarmReviewerAuthority(t *testing.T) {
	r := newDelegatedAlarmRig(t)
	legacy := r.submit(t, r.req, "legacy")
	var proofless DelegatedAlarmProposal
	require.NoError(t, r.api.RDB.DB(r.operator).First(&proofless, legacy.ID).Error)
	r.authority.grant.ProposerProof = submissionProof
	r.authority.grant.Review.Policy.Version = "version-at-submit"
	submitted := r.submit(t, r.req, "signed")
	var stored DelegatedAlarmProposal
	require.NoError(t, r.api.RDB.DB(r.operator).First(&stored, submitted.ID).Error)
	r.authority.grant.Review.Policy.Version = "changed"
	reviewer := auth.WithClaims(r.operator, &auth.Claims{
		Tenant: stored.TenantId, TokenType: auth.TokenTypeAccess, Username: "reviewer", SessionID: "review-session",
		ScopeAnchors: []string{"customer:acme"}, Authorities: []string{string(auth.AlarmDelegatedAckReview)},
	})
	ctx := auth.WithBearer(reviewer, "reviewer-console")
	const success = `{"data":{"delegatedAlarmAckReviewAuthority":"delegated-alarm-ack/v1"}}`
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		assert.Equal(t, "Bearer reviewer-console", req.Header.Get("Authorization"))
		assert.Empty(t, req.Header.Get(auth.ServiceTenantHeader))
		var body struct {
			Query     string
			Variables map[string]map[string]string
		}
		if assert.NoError(t, json.NewDecoder(req.Body).Decode(&body)) {
			assert.Contains(t, body.Query, "$input: DelegatedAlarmAckReviewInput!")
			assert.Contains(t, body.Query, "delegatedAlarmAckReviewAuthority(input: $input)")
			assert.Equal(t, map[string]map[string]string{"input": {
				"customer": "acme", "principal": "proposer@example.com", "session": "login",
				"membership": "member", "policyVersion": "version-at-submit", "proposerProof": submissionProof,
			}}, body.Variables)
		}
		_, _ = io.WriteString(w, success)
	}))
	defer server.Close()
	r.api.DelegatedAlarmReviewAuthority = NewCallerDelegatedAlarmAuthority(server.URL)
	check := r.api.DelegatedAlarmReviewAuthority.AuthorizeDelegatedAlarmReview
	require.ErrorIs(t, check(ctx, &proofless), auth.ErrForbidden)
	require.ErrorIs(t, check(ctx, submitted), auth.ErrForbidden, "the sanitized receipt lacks proof")
	require.ErrorIs(t, check(reviewer, &stored), auth.ErrForbidden)
	mismatch := stored
	mismatch.SessionId = "different"
	require.ErrorIs(t, check(ctx, &mismatch), actiongate.ErrPolicyUnavailable)
	require.ErrorIs(t, check(core.WithTenant(ctx, "other"), &stored), auth.ErrForbidden)
	require.Zero(t, calls.Load())
	require.NoError(t, check(ctx, &stored))
	require.EqualValues(t, 1, calls.Load())
	server.Close()
	require.ErrorIs(t, check(ctx, &stored), actiongate.ErrPolicyUnavailable)

	unavailable := actiongate.ErrPolicyUnavailable
	for _, tc := range []struct {
		name string
		body string
		want error
	}{
		{"null", `{"data":{"delegatedAlarmAckReviewAuthority":null}}`, auth.ErrForbidden},
		{"wrong protocol", strings.Replace(success, "v1", "v2", 1), unavailable},
		{"wrong field", strings.Replace(success, "Review", "Proposal", 1), unavailable},
		{"wrong type", `{"data":{"delegatedAlarmAckReviewAuthority":true}}`, unavailable},
		{"missing", `{"data":{}}`, unavailable},
		{"partial", strings.Replace(success, `{"data"`, `{"errors":[{"message":"denied"}],"data"`, 1), unavailable},
		{"duplicate", strings.Replace(success, `{"data"`, `{"data":null,"data"`, 1), unavailable},
		{"trailing", success + "{}", unavailable},
		{"oversize", success + strings.Repeat(" ", maxDelegatedAlarmAuthorityResponse), unavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				_, _ = io.WriteString(w, tc.body)
			}))
			defer peer.Close()
			client := NewCallerDelegatedAlarmAuthority(peer.URL)
			require.ErrorIs(t, client.AuthorizeDelegatedAlarmReview(ctx, &stored), tc.want)
		})
	}
}
