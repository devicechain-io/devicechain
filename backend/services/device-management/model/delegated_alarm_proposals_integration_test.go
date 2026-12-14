// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// What only a real PostgreSQL can show about the delegated alarm ACK ledger: a receipt page
// is judged in one snapshot however many lookup batches it takes, and a submit that waited
// for the budget lock records the terms as they stand under it. Run like the other
// integration tests beside it:
//
//	DC_IT_PGHOST=127.0.0.1 DC_IT_PGPORT=<port> go test -tags integration -count=1 ./model/... -run DelegatedAlarm -v
package model

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/approval"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func newDelegatedAlarmPGRig(t *testing.T) (scopeAlarmRig, context.Context) {
	t.Helper()
	r := newScopeAlarmRig(t)
	r.api.DelegatedAlarmAuthority = &delegatedAlarmAuthorityStub{grant: DelegatedAlarmGrant{
		Membership: "member", TTLSeconds: 900, ProposalsPerHour: 10, ProofExpiresAt: time.Now().Add(24 * time.Hour),
		Review: approval.Approvers{
			Required: 1, Authorities: []string{"test-reviewer"}, StepUpMaxAgeSeconds: 300,
			SelfRule: approval.SelfNever, Policy: approval.Policy{Source: "test", Version: "1"},
		},
	}}
	ctx := auth.WithClaims(core.WithTenant(context.Background(), r.tenant), &auth.Claims{
		Tenant: r.tenant, TokenType: auth.TokenTypeAccess, Username: "proposer@example.com", SessionID: "login",
		ScopeAnchors: []string{"customer:acme"},
		Authorities:  []string{string(auth.AlarmDelegatedAckPropose), string(auth.AlarmRead)},
	})
	return r, ctx
}

// raiseWithToken raises an alarm on the device and renames it, so a test can place it in
// the token order.
func (r scopeAlarmRig) raiseWithToken(t *testing.T, device, key, token string, at time.Time) {
	t.Helper()
	r.raise(t, device, key, at)
	require.NoError(t, r.api.RDB.DB(r.operator).Model(&Alarm{}).
		Where("originator_id = ? AND alarm_key = ?", r.devices[device], key).Update("token", token).Error)
}

func (r scopeAlarmRig) delegatedRows(t *testing.T) int64 {
	t.Helper()
	var n int64
	require.NoError(t, r.api.RDB.DB(r.operator).Model(&DelegatedAlarmProposal{}).Count(&n).Error)
	return n
}

// A receipt's targets split across two lookup batches are judged in one snapshot. Acme owns
// A's device when the first batch reads; a transfer then takes A's device away and gives Acme
// Z's before the second batch. Acme never saw both at one moment, so the receipt keeps A
// alone and says nothing that covers Z. One snapshot per batch would return both, with the
// digest, rationale and request ID.
func TestDelegatedAlarmReceiptPageIsOneSnapshotAcrossBatches(t *testing.T) {
	r, ctx := newDelegatedAlarmPGRig(t)
	z, err := r.api.CreateDevice(r.operator, &DeviceCreateRequest{Token: "z-pump", DeviceTypeToken: "pump"})
	require.NoError(t, err)
	r.devices["z-pump"] = z.ID
	r.assign(t, "z-pump", "acme")
	now := time.Now().UTC().Truncate(time.Microsecond)
	r.raiseWithToken(t, "acme-pump", "ka", "a-first", now)
	r.raiseWithToken(t, "z-pump", "kz", "z-last", now)

	req := DelegatedAlarmACKRequest{Customer: "acme", AlarmTokens: []string{"a-first", "z-last"}, Rationale: "both pumps"}
	preview, err := r.api.PreviewDelegatedAlarmACK(ctx, req)
	require.NoError(t, err)
	submitted, err := r.api.SubmitDelegatedAlarmACK(ctx, req, "split", preview.Digest)
	require.NoError(t, err)
	// Z leaves Acme. Its alarm keeps the historical stamp.
	_, err = r.api.RemoveEntityRelationship(r.operator, "z-pump-to-acme")
	require.NoError(t, err)

	// A second receipt whose 999 targets sort between A and Z, so the page's 1001 tokens
	// take two batches with A in the first and Z in the second.
	fillers := delegatedAlarmTerms{Protocol: delegatedAlarmAckV1, Tenant: r.tenant, Customer: "acme", Membership: "member"}
	for i := range rdb.MaxLookupKeys - 1 {
		fillers.Targets = append(fillers.Targets, delegatedAlarmTarget{AlarmToken: fmt.Sprintf("m-%04d", i)})
	}
	encoded, err := json.Marshal(fillers)
	require.NoError(t, err)
	require.NoError(t, r.api.RDB.DB(r.operator).Create(&DelegatedAlarmProposal{
		CreatedAt: now, ExpiresAt: now.Add(time.Hour), TenantId: r.tenant, Token: "dap_fillers", Membership: "member",
		Customer: "acme", RequestId: "fillers", Principal: "proposer@example.com", SessionId: "login", Digest: "x",
		Terms: datatypes.JSON(encoded),
	}).Error)

	batches := 0
	delegatedAlarmVisibilityHook = func() {
		batches++
		if batches != 1 {
			return
		}
		_, err := r.api.RemoveEntityRelationship(r.operator, "acme-pump-to-acme")
		require.NoError(t, err)
		_, err = r.api.CreateEntityRelationship(r.operator, &EntityRelationshipCreateRequest{
			Token: "z-pump-back-to-acme", SourceType: "device", Source: "z-pump",
			TargetType: "customer", Target: "acme", RelationshipType: AssignmentRelationshipType})
		require.NoError(t, err)
	}
	t.Cleanup(func() { delegatedAlarmVisibilityHook = nil })

	rows, _, err := r.api.ListDelegatedAlarmProposals(ctx, "acme", rdb.Pagination{PageNumber: 1, PageSize: 10})
	require.NoError(t, err)
	require.Equal(t, 2, batches, "the page did not take two batches")
	var split *DelegatedAlarmReceipt
	for i := range rows {
		if rows[i].Token == submitted.Token {
			split = &rows[i]
		}
	}
	require.NotNil(t, split)
	tokens := []string{}
	for _, target := range split.Terms.Targets {
		tokens = append(tokens, target.AlarmToken)
	}
	require.Equal(t, []string{"a-first"}, tokens, "the receipt combined two snapshots")
	require.True(t, split.TargetsWithheld)
	require.Empty(t, split.Digest)
	require.Empty(t, split.RequestId)
	require.Empty(t, split.Terms.Rationale)
}

// A submit that waits for the budget lock while its target clears and re-raises refuses the
// digest it brought, and records nothing.
func TestDelegatedAlarmSubmitRevalidatesTheDigestUnderTheLock(t *testing.T) {
	r, ctx := newDelegatedAlarmPGRig(t)
	at := time.Now().UTC().Truncate(time.Microsecond)
	r.raiseWithToken(t, "acme-pump", "k", "a-cycle", at)
	req := DelegatedAlarmACKRequest{Customer: "acme", AlarmTokens: []string{"a-cycle"}}
	preview, err := r.api.PreviewDelegatedAlarmACK(ctx, req)
	require.NoError(t, err)

	holder := r.api.RDB.DB(r.operator).Begin()
	require.NoError(t, holder.Error)
	defer holder.Rollback()
	require.NoError(t, actiongate.LockCounters(holder, "delegated-alarm-ack-v1", r.tenant, "member", "proposer@example.com"))
	// The wait below is recognised as a backend blocked by THIS holder, so another test's advisory
	// lock on the same server cannot satisfy it before the submit reaches the budget lock.
	var holderPID int64
	require.NoError(t, holder.Raw("SELECT pg_backend_pid()").Scan(&holderPID).Error)

	type outcome struct {
		row *DelegatedAlarmProposal
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		row, err := r.api.SubmitDelegatedAlarmACK(ctx, req, "waited", preview.Digest)
		done <- outcome{row, err}
	}()
	require.Eventually(t, func() bool {
		var waiting int64
		require.NoError(t, r.api.RDB.DB(r.operator).Raw(
			"SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND wait_event = 'advisory' "+
				"AND query LIKE '%pg_advisory_xact_lock%' AND ? = ANY(pg_blocking_pids(pid))", holderPID).
			Scan(&waiting).Error)
		return waiting > 0
	}, 10*time.Second, 20*time.Millisecond, "the submit never waited for the budget lock")

	// The alarm clears and re-raises while the submit waits: a new cycle of the same row.
	r.resolve(t, "acme-pump", "k", at.Add(time.Second))
	r.raise(t, "acme-pump", "k", at.Add(2*time.Second))
	require.NoError(t, holder.Commit().Error)

	select {
	case got := <-done:
		require.ErrorIs(t, got.err, errDelegatedAlarmDigest, "a digest taken before the wait was recorded")
		require.Nil(t, got.row)
	case <-time.After(10 * time.Second):
		t.Fatal("the submit did not finish after the lock was released")
	}
	require.Zero(t, r.delegatedRows(t))
}

func TestDelegatedAlarmSubmitKeepsOneVisibilitySnapshot(t *testing.T) {
	r, ctx := newDelegatedAlarmPGRig(t)
	r.raiseWithToken(t, "acme-pump", "k", "a-transfer", time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC))
	req := DelegatedAlarmACKRequest{Customer: "acme", AlarmTokens: []string{"a-transfer"}, Rationale: "pump alarm"}
	preview, err := r.api.PreviewDelegatedAlarmACK(ctx, req)
	require.NoError(t, err)
	require.Len(t, preview.Terms.Targets, 1)

	// Give submit just one connection. The concurrent transfer uses a separate
	// pool, so it can commit while submit still holds the counter locks.
	pool, err := r.api.RDB.Database.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	writer := r
	writer.api = NewApi(newPostgresRdbManager(t))
	queries := r.api.RDB.Database.Callback().Query()
	const hook = "test:delegated_alarm_transfer"
	alarmReads := 0
	require.NoError(t, queries.After("gorm:query").Register(hook, func(tx *gorm.DB) {
		if tx.Statement.Table != "alarms" || tx.Error != nil || tx.RowsAffected != 1 {
			return
		}
		alarmReads++
		if alarmReads == 2 {
			// Submit reads the alarm before taking the budget lock and again under it.
			// Ownership must already have been read with the locked alarm.
			removed, err := writer.api.RemoveEntityRelationship(writer.operator, "acme-pump-to-acme")
			require.NoError(t, err)
			require.True(t, removed)
			writer.assign(t, "acme-pump", "globex")
		}
	}))
	t.Cleanup(func() { _ = queries.Remove(hook) })

	submitCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	submitted, err := r.api.SubmitDelegatedAlarmACK(submitCtx, req, "transfer", preview.Digest)
	require.NoError(t, err, "locked submit lost the ownership visible when its snapshot began")
	require.Equal(t, 2, alarmReads)
	require.NotNil(t, submitted)
	require.Equal(t, preview.Digest, submitted.Digest)
	var terms delegatedAlarmTerms
	require.NoError(t, json.Unmarshal(submitted.Terms, &terms))
	require.Equal(t, preview.Terms.Targets, terms.Targets)

	receipt, err := r.api.DelegatedAlarmProposalByToken(ctx, req.Customer, submitted.Token)
	require.NoError(t, err)
	require.NotNil(t, receipt)
	require.True(t, receipt.TargetsWithheld)
	require.Empty(t, receipt.Terms.Targets)
	require.Empty(t, receipt.Terms.Rationale)
	require.Empty(t, receipt.Digest)
	require.Empty(t, receipt.RequestId)
}
