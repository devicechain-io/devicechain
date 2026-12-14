// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/approval"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type delegatedAlarmAuthorityStub struct {
	grant DelegatedAlarmGrant
	err   error
}

func (s *delegatedAlarmAuthorityStub) AuthorizeDelegatedAlarm(context.Context, string) (DelegatedAlarmGrant, error) {
	return s.grant, s.err
}

type delegatedAlarmRig struct {
	api       *Api
	db        *gorm.DB
	authority *delegatedAlarmAuthorityStub
	ctx       context.Context
	operator  context.Context
	alarm     Alarm
	device    uint
	relType   uint
	req       DelegatedAlarmACKRequest
}

func delegatedAlarmContext(tenant string) context.Context {
	return auth.WithClaims(core.WithTenant(context.Background(), tenant), &auth.Claims{
		Tenant: tenant, TokenType: auth.TokenTypeAccess, Username: "proposer@example.com", SessionID: "login",
		ScopeAnchors: []string{"customer:acme", "customer:globex"},
		// Only a test can hold the staged grant: no role can carry it in this build.
		Authorities: []string{string(auth.AlarmDelegatedAckPropose), string(auth.AlarmRead)},
	})
}

func newDelegatedAlarmRig(t *testing.T) delegatedAlarmRig {
	t.Helper()
	return newDelegatedAlarmRigOn(t, sqlitetest.OpenMemory(t, nil))
}

func newDelegatedAlarmRigOn(t *testing.T, db *gorm.DB) delegatedAlarmRig {
	t.Helper()
	require.NoError(t, db.AutoMigrate(&Alarm{}, &Device{}, &EntityRelationship{}, &EntityRelationshipType{}, &PendingAlarmEvent{}))
	require.NoError(t, schema.NewDelegatedAlarmProposalsSchema().Migrate(db))
	require.NoError(t, schema.NewDelegatedAlarmDecisionsSchema().Migrate(db))
	require.NoError(t, schema.NewAgentProposalsSchema().Migrate(db))
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, RegisterPositionWithholding(db))
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	api := NewApi(&rdb.RdbManager{Database: db})
	authority := testDelegatedAlarmAuthority()
	api.DelegatedAlarmAuthority = authority
	const tenant = "tenant"
	operator := core.WithTenant(context.Background(), tenant)
	relType := seedRelType(t, api, operator, tenant, "tracked", true)
	device := seedAnchorDevice(t, api, operator, tenant, "pump")
	seedEdge(t, api, operator, tenant, "acme-edge", device, relType, "customer", "acme")
	seedEdge(t, api, operator, tenant, "globex-edge", device, relType, "customer", "globex")
	alarm := Alarm{
		OriginatorType: "device", OriginatorId: device, RaisedTime: time.Now().UTC().Truncate(time.Microsecond),
		ScopeAnchors: rdb.Anchors{"customer:acme", "customer:globex"}, PositionDerived: new(bool),
	}
	alarm.Token = "alarm-one"
	require.NoError(t, api.RDB.DB(operator).Create(&alarm).Error)
	return delegatedAlarmRig{
		api: api, db: db, authority: authority, ctx: delegatedAlarmContext(tenant), operator: operator,
		alarm: alarm, device: device, relType: relType,
		req: DelegatedAlarmACKRequest{Customer: "acme", AlarmTokens: []string{alarm.Token}},
	}
}

func testDelegatedAlarmAuthority() *delegatedAlarmAuthorityStub {
	return &delegatedAlarmAuthorityStub{grant: DelegatedAlarmGrant{
		Membership: "member", TTLSeconds: 900, ProposalsPerHour: 10, ProofExpiresAt: time.Now().Add(24 * time.Hour),
		Review: approval.Approvers{
			Required: 1, Authorities: []string{"test-reviewer"}, StepUpMaxAgeSeconds: 300,
			SelfRule: approval.SelfNever, Policy: approval.Policy{Source: "test", Version: "1"},
		},
	}}
}

func (r delegatedAlarmRig) preview(t *testing.T, req DelegatedAlarmACKRequest) *DelegatedAlarmPreview {
	t.Helper()
	result, err := r.api.PreviewDelegatedAlarmACK(r.ctx, req)
	require.NoError(t, err)
	return result
}

func (r delegatedAlarmRig) submit(t *testing.T, req DelegatedAlarmACKRequest, id string) *DelegatedAlarmProposal {
	t.Helper()
	row, err := r.api.SubmitDelegatedAlarmACK(r.ctx, req, id, r.preview(t, req).Digest)
	require.NoError(t, err)
	return row
}

func TestDelegatedAlarmSubmitEnforcesOpenCapBeforeHourlyCap(t *testing.T) {
	r := newDelegatedAlarmRig(t)
	r.authority.grant.ProposalsPerHour = actiongate.DefaultOpenPerClient + 2
	var first *DelegatedAlarmProposal
	for i := range actiongate.DefaultOpenPerClient {
		row := r.submit(t, r.req, "open-"+strconv.Itoa(i))
		if i == 0 {
			first = row
		}
	}
	digest := r.preview(t, r.req).Digest
	row, err := r.api.SubmitDelegatedAlarmACK(r.ctx, r.req, "one-more", digest)
	require.ErrorContains(t, err, actiongate.ReasonTooManyOpen)
	require.Nil(t, row)

	require.NoError(t, r.db.WithContext(r.operator).Model(first).Update("expires_at", first.CreatedAt).Error)
	row, err = r.api.SubmitDelegatedAlarmACK(r.ctx, r.req, "one-more", digest)
	require.NoError(t, err)
	require.Equal(t, "one-more", row.RequestId)
}

func TestDelegatedAlarmSubmitRefusesWhenCounterLockFails(t *testing.T) {
	r := newDelegatedAlarmRig(t)
	digest := r.preview(t, r.req).Digest
	// Route the PostgreSQL-only lock to a controlled failure in the unit gate.
	// The integration test exercises the actual lock on separate connections.
	r.db.Config.Dialector = permitTestDialect{r.db.Dialector}
	lockUnavailable := errors.New("counter lock unavailable")
	require.NoError(t, r.db.Callback().Raw().Before("gorm:raw").Register("test:refuse_counter_lock", func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "pg_advisory_xact_lock") {
			tx.AddError(lockUnavailable)
		}
	}))
	row, err := r.api.SubmitDelegatedAlarmACK(r.ctx, r.req, "lock-failed", digest)
	require.ErrorIs(t, err, lockUnavailable)
	require.Nil(t, row)
	var total int64
	require.NoError(t, r.api.RDB.DB(r.operator).Model(&DelegatedAlarmProposal{}).Count(&total).Error)
	require.Zero(t, total)
}

func TestDelegatedAlarmPreviewBindsReviewedFacts(t *testing.T) {
	r := newDelegatedAlarmRig(t)
	second := r.alarm
	second.ID, second.Token = 0, "alarm-two"
	require.NoError(t, r.api.RDB.DB(r.operator).Create(&second).Error)

	both := r.req
	both.AlarmTokens = []string{second.Token, r.alarm.Token, second.Token}
	preview := r.preview(t, both)
	require.Len(t, preview.Terms.Targets, 2)
	require.Equal(t, r.alarm.Token, preview.Terms.Targets[0].AlarmToken)
	require.Equal(t, second.Token, preview.Terms.Targets[1].AlarmToken)
	both.AlarmTokens = []string{r.alarm.Token, second.Token}
	require.Equal(t, preview.Digest, r.preview(t, both).Digest)
	require.NotEqual(t, preview.Digest, r.preview(t, r.req).Digest)

	var total int64
	require.NoError(t, r.api.RDB.DB(r.operator).Model(&DelegatedAlarmProposal{}).Count(&total).Error)
	require.Zero(t, total, "preview must leave no receipt")
	before := r.preview(t, r.req).Digest
	other := r.req
	other.Customer = "globex"
	require.NotEqual(t, before, r.preview(t, other).Digest)
	r.authority.grant.Review.Required++
	require.NotEqual(t, before, r.preview(t, r.req).Digest)
	r.authority.grant.Review.Required--
	r.authority.grant.Review.Policy.Version = "2"
	require.NotEqual(t, before, r.preview(t, r.req).Digest)
	r.authority.grant.Review.Policy.Version = "1"

	require.NoError(t, r.api.RDB.DB(r.operator).Model(&r.alarm).Update("raised_time", r.alarm.RaisedTime.Add(time.Minute)).Error)
	afterCycle := r.preview(t, r.req).Digest
	require.NotEqual(t, before, afterCycle)
	row, err := r.api.SubmitDelegatedAlarmACK(r.ctx, r.req, "stale-cycle", before)
	require.ErrorIs(t, err, errDelegatedAlarmDigest)
	require.Nil(t, row)

	require.NoError(t, r.api.RDB.DB(r.operator).Delete(&Device{Model: gorm.Model{ID: r.device}}).Error)
	replacement := seedAnchorDevice(t, r.api, r.operator, "tenant", "pump")
	seedEdge(t, r.api, r.operator, "tenant", "replacement-edge", replacement, r.relType, "customer", "acme")
	require.NoError(t, r.api.RDB.DB(r.operator).Model(&r.alarm).Update("originator_id", replacement).Error)
	require.NotEqual(t, afterCycle, r.preview(t, r.req).Digest)
	row, err = r.api.SubmitDelegatedAlarmACK(r.ctx, r.req, "stale-device", afterCycle)
	require.ErrorIs(t, err, errDelegatedAlarmDigest)
	require.Nil(t, row)
}

func TestDelegatedAlarmDigestBindsTheCycleAndTheSession(t *testing.T) {
	r := newDelegatedAlarmRig(t)
	before := r.preview(t, r.req).Digest
	committed := r.submit(t, r.req, "lost-response")

	// A reactivation on the same row with the same event time is still a fresh cycle.
	require.NoError(t, r.api.RDB.DB(r.operator).Model(&r.alarm).
		Update("contributor_version", r.alarm.ContributorVersion+1).Error)
	require.NotEqual(t, before, r.preview(t, r.req).Digest)
	retry, err := r.api.SubmitDelegatedAlarmACK(r.ctx, r.req, committed.RequestId, before)
	require.NoError(t, err)
	require.Equal(t, committed, retry)
	row, err := r.api.SubmitDelegatedAlarmACK(r.ctx, r.req, "same-raise-time", before)
	require.ErrorIs(t, err, errDelegatedAlarmDigest)
	require.Nil(t, row)

	// A digest previewed in one console session does not submit from another.
	current := r.preview(t, r.req).Digest
	claims, _ := auth.ClaimsFromContext(r.ctx)
	other := *claims
	other.SessionID = "another-login"
	row, err = r.api.SubmitDelegatedAlarmACK(auth.WithClaims(r.ctx, &other), r.req, committed.RequestId, before)
	require.Error(t, err)
	require.Nil(t, row)
	row, err = r.api.SubmitDelegatedAlarmACK(auth.WithClaims(r.ctx, &other), r.req, "other-session", current)
	require.ErrorIs(t, err, errDelegatedAlarmDigest)
	require.Nil(t, row)
}

func TestDelegatedAlarmRetryAfterInitialReceiptMiss(t *testing.T) {
	for _, change := range []string{"reactivation", "transfer"} {
		t.Run(change, func(t *testing.T) {
			r := newDelegatedAlarmRig(t)
			digest := r.preview(t, r.req).Digest
			var committed *DelegatedAlarmProposal
			// Let the original submission commit and the target change after the
			// retry's first lookup misses, before it can read the alarm.
			missed := false
			require.NoError(t, r.db.Callback().Query().After("gorm:query").Register("test:commit_after_miss", func(tx *gorm.DB) {
				if missed || tx.Statement.Table != "delegated_alarm_proposals" || !errors.Is(tx.Error, gorm.ErrRecordNotFound) {
					return
				}
				missed = true
				committed = r.submit(t, r.req, "retry")
				db := r.api.RDB.DB(r.operator)
				if change == "reactivation" {
					require.NoError(t, db.Model(&r.alarm).Update("contributor_version", r.alarm.ContributorVersion+1).Error)
				} else {
					require.NoError(t, db.Where("token = ?", "acme-edge").Delete(&EntityRelationship{}).Error)
				}
			}))

			retry, err := r.api.SubmitDelegatedAlarmACK(r.ctx, r.req, "retry", digest)
			require.NotNil(t, committed)
			require.NoError(t, err)
			require.Equal(t, committed, retry)
			var total int64
			require.NoError(t, r.api.RDB.DB(r.operator).Model(&DelegatedAlarmProposal{}).Count(&total).Error)
			require.EqualValues(t, 1, total)
		})
	}
}

func TestDelegatedAlarmRequestIDConflictIsNotMaskedByTheBudget(t *testing.T) {
	r := newDelegatedAlarmRig(t)
	r.authority.grant.ProposalsPerHour = 1
	r.submit(t, r.req, "shared-request")
	globex := r.req
	globex.Customer = "globex"
	row, err := r.api.SubmitDelegatedAlarmACK(r.ctx, globex, "shared-request", r.preview(t, globex).Digest)
	require.ErrorIs(t, err, errDelegatedAlarmRequestUsed, "a spent budget hid the request-ID conflict")
	require.Nil(t, row)
}

func TestDelegatedAlarmPreviewChecksAllTargetsUnderOneCustomer(t *testing.T) {
	r := newDelegatedAlarmRig(t)
	modify := func(column string, value any) {
		t.Helper()
		require.NoError(t, r.api.RDB.DB(r.operator).Model(&Alarm{}).
			Where("id = ?", r.alarm.ID).Update(column, value).Error)
	}
	refused := func(req DelegatedAlarmACKRequest) {
		t.Helper()
		out, err := r.api.PreviewDelegatedAlarmACK(r.ctx, req)
		require.ErrorIs(t, err, errDelegatedAlarmTarget)
		require.Nil(t, out)
	}
	first := r.preview(t, r.req)
	mixed := r.req
	mixed.AlarmTokens = []string{r.alarm.Token, "unknown"}
	refused(mixed)
	// Another anchor held by the same member does not supply the selected stamp.
	modify("scope_anchors", rdb.Anchors{"customer:globex"})
	refused(r.req)
	modify("scope_anchors", r.alarm.ScopeAnchors)
	modify("position_derived", true)
	refused(r.req)
	modify("position_derived", false)
	require.Equal(t, first.Digest, r.preview(t, r.req).Digest)
	// The alarm keeps its historical stamp and the device still belongs to Globex.
	require.NoError(t, r.api.RDB.DB(r.operator).Where("token = ?", "acme-edge").Delete(&EntityRelationship{}).Error)
	refused(r.req)
	row, err := r.api.SubmitDelegatedAlarmACK(r.ctx, r.req, "moved", first.Digest)
	require.ErrorIs(t, err, errDelegatedAlarmTarget)
	require.Nil(t, row)
	other := r.req
	other.Customer = "globex"
	r.preview(t, other)

	oversize := r.req
	oversize.AlarmTokens = make([]string, MaxProposalAlarms+1)
	for i := range oversize.AlarmTokens {
		oversize.AlarmTokens[i] = r.alarm.Token
	}
	out, err := r.api.PreviewDelegatedAlarmACK(r.ctx, oversize)
	require.ErrorContains(t, err, "names 1 to")
	require.Nil(t, out)
}

func TestDelegatedAlarmPreviewRequiresACustomerConsoleSession(t *testing.T) {
	r := newDelegatedAlarmRig(t)
	r.preview(t, r.req)
	claims, _ := auth.ClaimsFromContext(r.ctx)
	for _, tc := range []struct {
		name string
		edit func(*auth.Claims)
	}{
		{"tenant mismatch", func(c *auth.Claims) { c.Tenant = "other" }},
		{"no selected anchor", func(c *auth.Claims) { c.ScopeAnchors = []string{"customer:globex"} }},
		{"service token", func(c *auth.Claims) { c.TokenType = auth.TokenTypeService }},
		{"service account", func(c *auth.Claims) { c.Username = auth.ServiceAccountSubject("bot") }},
		{"OAuth client", func(c *auth.Claims) { c.ClientId = "oauth-client" }},
		{"superuser", func(c *auth.Claims) { c.ActingAsSuperuser = true }},
		{"missing session", func(c *auth.Claims) { c.SessionID = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			other := *claims
			tc.edit(&other)
			out, err := r.api.PreviewDelegatedAlarmACK(auth.WithClaims(r.ctx, &other), r.req)
			require.ErrorIs(t, err, auth.ErrForbidden)
			require.Nil(t, out)
		})
	}
	r.authority.grant.Review.SelfRule = approval.SelfSoleAdminCoolingOff
	out, err := r.api.PreviewDelegatedAlarmACK(r.ctx, r.req)
	require.ErrorIs(t, err, actiongate.ErrPolicyUnavailable)
	require.Nil(t, out)
}

func TestDelegatedAlarmSubmitReauthorizesAndReusesReceipt(t *testing.T) {
	r := newDelegatedAlarmRig(t)
	r.authority.grant.ProposalsPerHour = 1
	digest := r.preview(t, r.req).Digest
	row, err := r.api.SubmitDelegatedAlarmACK(r.ctx, r.req, "retry", "")
	require.ErrorIs(t, err, errDelegatedAlarmDigest)
	require.Nil(t, row)

	type outcome struct {
		row *DelegatedAlarmProposal
		err error
	}
	results := make(chan outcome, 2)
	start := make(chan struct{})
	for range 2 {
		go func() {
			<-start
			row, err := r.api.SubmitDelegatedAlarmACK(r.ctx, r.req, "retry", digest)
			results <- outcome{row, err}
		}()
	}
	close(start)
	first, retry := <-results, <-results
	require.NoError(t, first.err)
	require.NoError(t, retry.err, "the retry must succeed at the proposal limit")
	require.NotEmpty(t, first.row.Token)
	require.Equal(t, first.row, retry.row)
	require.Equal(t, digest, first.row.Digest)
	row, err = r.api.SubmitDelegatedAlarmACK(r.ctx, r.req, "over-limit", digest)
	require.ErrorContains(t, err, actiongate.ReasonClientRateExceeded)
	require.Nil(t, row)

	var receiptReads int
	require.NoError(t, r.db.Callback().Query().Before("gorm:query").Register("test:receipt-read", func(tx *gorm.DB) {
		if tx.Statement.Table == "delegated_alarm_proposals" {
			receiptReads++
		}
	}))
	for _, refusal := range []error{auth.ErrForbidden, actiongate.ErrPolicyUnavailable} {
		r.authority.err = refusal
		row, err := r.api.SubmitDelegatedAlarmACK(r.ctx, r.req, "retry", digest)
		require.ErrorIs(t, err, refusal)
		require.Nil(t, row)
	}
	require.Zero(t, receiptReads)
	r.authority.err = nil
	r.api.DelegatedAlarmAuthority = nil
	row, err = r.api.SubmitDelegatedAlarmACK(r.ctx, r.req, "retry", digest)
	require.ErrorIs(t, err, actiongate.ErrPolicyUnavailable)
	require.Nil(t, row)
	require.Zero(t, receiptReads)

	var total int64
	require.NoError(t, r.api.RDB.DB(r.operator).Model(&DelegatedAlarmProposal{}).Count(&total).Error)
	require.EqualValues(t, 1, total)
	require.NoError(t, r.api.RDB.DB(r.operator).Model(&PendingAlarmEvent{}).Count(&total).Error)
	require.Zero(t, total)
	var unchanged Alarm
	require.NoError(t, r.api.RDB.DB(r.operator).First(&unchanged, r.alarm.ID).Error)
	require.False(t, unchanged.Acknowledged)
}

func TestDelegatedAlarmLedgerScopesCollisionsBeforePaging(t *testing.T) {
	r := newDelegatedAlarmRig(t)
	first := r.submit(t, r.req, "colliding-request")
	old := r.submit(t, r.req, "older-page-member")
	seed := func(tenant, customer, member, id, token string) {
		t.Helper()
		row := *first
		row.ID, row.TenantId, row.Customer, row.Membership = 0, tenant, customer, member
		row.RequestId, row.Token = id, token
		require.NoError(t, r.api.RDB.DB(core.WithTenant(context.Background(), tenant)).Create(&row).Error)
	}
	seed("other", "acme", "member", first.RequestId, first.Token)
	seed("other", "acme", "member", "foreign-request", "foreign-token")
	seed("tenant", "globex", "member", "customer-request", "customer-token")
	seed("tenant", "acme", "another-member", first.RequestId, "member-token")
	for _, token := range []string{"foreign-token", "customer-token", "member-token", "unknown"} {
		row, err := r.api.DelegatedAlarmProposalByToken(r.ctx, "acme", token)
		require.ErrorIs(t, err, gorm.ErrRecordNotFound, token)
		require.Nil(t, row)
	}
	row, err := r.api.DelegatedAlarmProposalByToken(r.ctx, "acme", first.Token)
	require.NoError(t, err)
	require.Equal(t, first.ID, row.ID)
	for i, expected := range []*DelegatedAlarmProposal{old, first} {
		rows, page, err := r.api.ListDelegatedAlarmProposals(r.ctx, "acme", rdb.Pagination{PageNumber: int32(i + 1), PageSize: 1})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, expected.Token, rows[0].Token)
		require.EqualValues(t, 2, page.TotalRecords)
		require.EqualValues(t, i+1, page.PageStart)
		require.EqualValues(t, i+1, page.PageEnd)
	}
	require.Equal(t, first.ID, r.submit(t, r.req, first.RequestId).ID)
	changed := r.req
	changed.Rationale = "revised terms"
	again, err := r.api.SubmitDelegatedAlarmACK(r.ctx, changed, first.RequestId, r.preview(t, changed).Digest)
	require.ErrorIs(t, err, errDelegatedAlarmRequestUsed)
	require.Nil(t, again)
	changed.Customer = "globex"
	again, err = r.api.SubmitDelegatedAlarmACK(r.ctx, changed, first.RequestId, r.preview(t, changed).Digest)
	require.ErrorIs(t, err, errDelegatedAlarmRequestUsed)
	require.Nil(t, again)

	legacy, err := r.api.AgentProposalByToken(r.operator, first.Token, nil)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.Nil(t, legacy, "the legacy reader never addresses a delegated row")
}

func TestDelegatedAlarmRequiresTheStagedProposeGrant(t *testing.T) {
	r := newDelegatedAlarmRig(t)
	receipt := r.submit(t, r.req, "granted")
	digest := r.preview(t, r.req).Digest

	// The grant is staged: no role, service token or mint ceiling can carry it, so a real
	// caller never reaches the policy seam or the ledger.
	require.False(t, auth.ValidAuthority(string(auth.AlarmDelegatedAckPropose)))
	require.False(t, auth.ValidServiceAuthority(string(auth.AlarmDelegatedAckPropose)))

	var ledgerReads int
	require.NoError(t, r.db.Callback().Query().Before("gorm:query").Register("test:staged-grant-read", func(tx *gorm.DB) {
		if tx.Statement.Table == "delegated_alarm_proposals" {
			ledgerReads++
		}
	}))
	claims, _ := auth.ClaimsFromContext(r.ctx)
	for _, tc := range []struct {
		name        string
		authorities []string
		edit        func(*auth.Claims)
	}{
		{"no grant", nil, nil},
		{"every authority", []string{string(auth.AuthorityAll)}, nil},
		{"review grant only", []string{string(auth.AlarmDelegatedAckReview)}, nil},
		{"raw alarm write", []string{string(auth.AlarmWrite), string(auth.AlarmRead)}, nil},
		{"grant on an agent token", []string{string(auth.AlarmDelegatedAckPropose)}, func(c *auth.Claims) {
			c.Audience = []string{"mcp"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			other := *claims
			other.Authorities = tc.authorities
			if tc.edit != nil {
				tc.edit(&other)
			}
			ctx := auth.WithClaims(r.ctx, &other)
			preview, err := r.api.PreviewDelegatedAlarmACK(ctx, r.req)
			require.ErrorIs(t, err, auth.ErrForbidden)
			require.Nil(t, preview)
			row, err := r.api.SubmitDelegatedAlarmACK(ctx, r.req, "granted", digest)
			require.ErrorIs(t, err, auth.ErrForbidden)
			require.Nil(t, row)
			read, err := r.api.DelegatedAlarmProposalByToken(ctx, "acme", receipt.Token)
			require.ErrorIs(t, err, auth.ErrForbidden)
			require.Nil(t, read)
			rows, _, err := r.api.ListDelegatedAlarmProposals(ctx, "acme", rdb.Pagination{PageNumber: 1, PageSize: 10})
			require.ErrorIs(t, err, auth.ErrForbidden)
			require.Nil(t, rows)
		})
	}
	require.Zero(t, ledgerReads, "a caller without the staged grant reached the ledger")

	// The grant is checked before the policy seam, so an unset seam cannot mask it.
	r.api.DelegatedAlarmAuthority = nil
	other := *claims
	other.Authorities = nil
	_, err := r.api.SubmitDelegatedAlarmACK(auth.WithClaims(r.ctx, &other), r.req, "granted", digest)
	require.ErrorIs(t, err, auth.ErrForbidden)
}

func TestDelegatedAlarmReceiptReadsReapplyTargetVisibility(t *testing.T) {
	r := newDelegatedAlarmRig(t)
	valve := seedAnchorDevice(t, r.api, r.operator, "tenant", "valve")
	seedEdge(t, r.api, r.operator, "tenant", "valve-acme-edge", valve, r.relType, "customer", "acme")
	second := r.alarm
	second.ID, second.Token, second.OriginatorId = 0, "alarm-two", valve
	require.NoError(t, r.api.RDB.DB(r.operator).Create(&second).Error)
	both := r.req
	both.AlarmTokens = []string{r.alarm.Token, second.Token}
	both.Rationale = "pump alarm-one and valve alarm-two are a planned outage"
	submitted := r.submit(t, both, "visibility")

	read := func() (*DelegatedAlarmReceipt, DelegatedAlarmReceipt) {
		t.Helper()
		byToken, err := r.api.DelegatedAlarmProposalByToken(r.ctx, "acme", submitted.Token)
		require.NoError(t, err)
		rows, page, err := r.api.ListDelegatedAlarmProposals(r.ctx, "acme", rdb.Pagination{PageNumber: 1, PageSize: 10})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.EqualValues(t, 1, page.TotalRecords, "visibility narrows a receipt, never the count")
		require.Equal(t, *byToken, rows[0], "the two readers disagree")
		return byToken, rows[0]
	}
	tokens := func(receipt *DelegatedAlarmReceipt) []string {
		out := []string{}
		for _, target := range receipt.Terms.Targets {
			out = append(out, target.AlarmToken)
		}
		return out
	}
	whole, _ := read()
	require.Equal(t, []string{r.alarm.Token, second.Token}, tokens(whole))
	require.False(t, whole.TargetsWithheld)
	require.Equal(t, submitted.Digest, whole.Digest)
	require.Equal(t, "visibility", whole.RequestId)
	require.Equal(t, both.Rationale, whole.Terms.Rationale)
	require.Equal(t, "acme", whole.Terms.Customer)

	// The pump moves to Globex alone: its alarm keeps the historical Acme stamp, but the
	// former customer no longer sees its target.
	require.NoError(t, r.api.RDB.DB(r.operator).Where("token = ?", "acme-edge").Delete(&EntityRelationship{}).Error)
	moved, _ := read()
	require.Equal(t, []string{second.Token}, tokens(moved))
	require.True(t, moved.TargetsWithheld)
	require.Empty(t, moved.Digest, "the digest covers a withheld target")
	require.Empty(t, moved.RequestId, "the request ID may quote a withheld target")
	require.Empty(t, moved.Terms.Rationale, "the rationale may quote a withheld target")
	seedEdge(t, r.api, r.operator, "tenant", "acme-edge-back", r.device, r.relType, "customer", "acme")
	whole, _ = read()
	require.False(t, whole.TargetsWithheld)

	setAlarm := func(id uint, column string, value any) {
		t.Helper()
		require.NoError(t, r.api.RDB.DB(r.operator).Model(&Alarm{}).Where("id = ?", id).Update(column, value).Error)
	}
	// A cycle no longer stamped for Acme.
	setAlarm(second.ID, "scope_anchors", rdb.Anchors{"customer:globex"})
	restamped, _ := read()
	require.Equal(t, []string{r.alarm.Token}, tokens(restamped))
	setAlarm(second.ID, "scope_anchors", second.ScopeAnchors)
	// A position the caller may no longer see.
	setAlarm(r.alarm.ID, "position_derived", true)
	withheld, _ := read()
	require.Equal(t, []string{second.Token}, tokens(withheld))
	setAlarm(r.alarm.ID, "position_derived", false)
	// The same token on a recreated alarm is not the target that was submitted.
	require.NoError(t, r.api.RDB.DB(r.operator).Unscoped().Delete(&Alarm{}, second.ID).Error)
	recreated := second
	recreated.ID = 0
	require.NoError(t, r.api.RDB.DB(r.operator).Create(&recreated).Error)
	replaced, _ := read()
	require.Equal(t, []string{r.alarm.Token}, tokens(replaced))
	require.True(t, replaced.TargetsWithheld)

	// Losing the selected customer's anchor refuses the read outright.
	claims, _ := auth.ClaimsFromContext(r.ctx)
	narrowed := *claims
	narrowed.ScopeAnchors = []string{"customer:globex"}
	out, err := r.api.DelegatedAlarmProposalByToken(auth.WithClaims(r.ctx, &narrowed), "acme", submitted.Token)
	require.ErrorIs(t, err, auth.ErrForbidden)
	require.Nil(t, out)
}

func TestDelegatedAlarmReceiptReadsRequireAlarmRead(t *testing.T) {
	r := newDelegatedAlarmRig(t)
	req := r.req
	req.Rationale = "alarm-one on the pump is a planned outage"
	submitted := r.submit(t, req, "needs-alarm-read")

	// The same membership's fresh claims, with alarm:read alone gone: the propose grant and
	// the customer anchor are still held.
	claims, _ := auth.ClaimsFromContext(r.ctx)
	noRead := *claims
	noRead.Authorities = []string{string(auth.AlarmDelegatedAckPropose)}
	ctx := auth.WithClaims(r.ctx, &noRead)

	byToken, err := r.api.DelegatedAlarmProposalByToken(ctx, "acme", submitted.Token)
	require.NoError(t, err)
	rows, page, err := r.api.ListDelegatedAlarmProposals(ctx, "acme", rdb.Pagination{PageNumber: 1, PageSize: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.EqualValues(t, 1, page.TotalRecords)
	for name, receipt := range map[string]DelegatedAlarmReceipt{"by token": *byToken, "list": rows[0]} {
		require.Empty(t, receipt.Terms.Targets, name)
		require.True(t, receipt.TargetsWithheld, name)
		require.Empty(t, receipt.Digest, name)
		require.Empty(t, receipt.RequestId, name)
		require.Empty(t, receipt.Terms.Rationale, name)
	}
	preview, err := r.api.PreviewDelegatedAlarmACK(ctx, r.req)
	require.ErrorIs(t, err, errDelegatedAlarmTarget)
	require.Nil(t, preview)

	// Positive control: the same read with alarm:read back returns the whole receipt.
	whole, err := r.api.DelegatedAlarmProposalByToken(r.ctx, "acme", submitted.Token)
	require.NoError(t, err)
	require.Len(t, whole.Terms.Targets, 1)
	require.Equal(t, submitted.Digest, whole.Digest)
}

func TestDelegatedAlarmReceiptReadsWithholdChangedSourceDevices(t *testing.T) {
	for _, name := range []string{"same-token replacement", "renamed device"} {
		t.Run(name, func(t *testing.T) {
			r := newDelegatedAlarmRig(t)
			req := r.req
			req.Rationale = "planned outage on pump"
			submitted := r.submit(t, req, "pump-outage")
			original := r.preview(t, req).Terms.Targets[0]
			db := r.api.RDB.DB(r.operator)
			deviceID, deviceToken := original.DeviceID, original.DeviceToken
			if name == "same-token replacement" {
				require.NoError(t, db.Unscoped().Delete(&Device{}, deviceID).Error)
				deviceID = seedAnchorDevice(t, r.api, r.operator, r.alarm.TenantId, deviceToken)
				require.NotEqual(t, original.DeviceID, deviceID)
				seedEdge(t, r.api, r.operator, r.alarm.TenantId, "replacement-edge", deviceID, r.relType, "customer", "acme")
				require.NoError(t, db.Model(&Alarm{}).Where("id = ?", original.AlarmID).Update("originator_id", deviceID).Error)
			} else {
				deviceToken = "renamed-pump"
				require.NoError(t, db.Model(&Device{}).Where("id = ?", deviceID).Update("token", deviceToken).Error)
			}

			// A fresh preview still sees the same alarm row for Acme, with only the source identity changed.
			current := r.preview(t, req).Terms.Targets
			want := original
			want.DeviceID, want.DeviceToken = deviceID, deviceToken
			require.Equal(t, []delegatedAlarmTarget{want}, current)

			byToken, err := r.api.DelegatedAlarmProposalByToken(r.ctx, req.Customer, submitted.Token)
			require.NoError(t, err)
			require.NotNil(t, byToken)
			rows, page, err := r.api.ListDelegatedAlarmProposals(r.ctx, req.Customer, rdb.Pagination{PageNumber: 1, PageSize: 10})
			require.NoError(t, err)
			require.EqualValues(t, 1, page.TotalRecords)
			require.Equal(t, []DelegatedAlarmReceipt{*byToken}, rows)
			require.Equal(t, submitted.Token, byToken.Token)
			require.True(t, byToken.TargetsWithheld)
			require.Empty(t, byToken.Terms.Targets)
			require.Empty(t, byToken.Terms.Rationale)
			require.Empty(t, byToken.Digest)
			require.Empty(t, byToken.RequestId)
		})
	}
}

func TestDelegatedAlarmReceiptReadsRejectWrongStoredProtocol(t *testing.T) {
	r := newDelegatedAlarmRig(t)
	submitted := r.submit(t, r.req, "wrong-protocol")
	var terms delegatedAlarmTerms
	require.NoError(t, json.Unmarshal(submitted.Terms, &terms))
	terms.Protocol = "another-protocol"
	encoded, err := json.Marshal(terms)
	require.NoError(t, err)
	ledger := r.api.RDB.DB(r.operator).Model(submitted)
	require.NoError(t, ledger.Update("terms", string(encoded)).Error)

	want := "delegated ACK receipt " + submitted.Token + ": stored terms do not match the ledger row"
	byToken, err := r.api.DelegatedAlarmProposalByToken(r.ctx, r.req.Customer, submitted.Token)
	require.EqualError(t, err, want)
	require.Nil(t, byToken)
	rows, page, err := r.api.ListDelegatedAlarmProposals(r.ctx, r.req.Customer, rdb.Pagination{PageNumber: 1, PageSize: 10})
	require.EqualError(t, err, want)
	require.Nil(t, rows)
	require.Empty(t, page)
}

// TestDelegatedAlarmHourlyLimitSpansCustomers pins the published contract: the hourly limit is
// the proposing membership's, counted across every customer it proposes for, not per customer.
func TestDelegatedAlarmHourlyLimitSpansCustomers(t *testing.T) {
	r := newDelegatedAlarmRig(t)
	r.authority.grant.ProposalsPerHour = 1
	acme := r.req
	row, err := r.api.SubmitDelegatedAlarmACK(r.ctx, acme, "acme-first", r.preview(t, acme).Digest)
	require.NoError(t, err)
	require.NotNil(t, row)

	globex := r.req
	globex.Customer = "globex"
	row, err = r.api.SubmitDelegatedAlarmACK(r.ctx, globex, "globex-first", r.preview(t, globex).Digest)
	require.ErrorContains(t, err, actiongate.ReasonClientRateExceeded)
	require.Nil(t, row)
}
