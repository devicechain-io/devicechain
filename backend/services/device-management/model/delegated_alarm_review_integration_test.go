// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// DC_IT_PGHOST=127.0.0.1. Probe the actual locks from a different pool
// while the first replica is waiting for the final live verdict.
func TestDelegatedAlarmReviewPostgres(t *testing.T) {
	r, proposer := newDelegatedAlarmPGRig(t)
	grant := &r.api.DelegatedAlarmAuthority.(*delegatedAlarmAuthorityStub).grant
	grant.ProposerProof = submissionProof
	grant.Review.Authorities = []string{string(auth.AlarmDelegatedAckReview)}
	ctx := auth.WithClaims(r.operator, &auth.Claims{
		Tenant: r.tenant, TokenType: auth.TokenTypeAccess, Username: "reviewer", SessionID: "review-login",
		ScopeAnchors: []string{"customer:acme"},
		Authorities:  []string{string(auth.AlarmDelegatedAckReview), string(auth.AlarmRead)},
	})
	at := time.Now().UTC().Truncate(time.Microsecond)
	r.raiseWithToken(t, "acme-pump", "hot", "hot", at)
	r.raiseWithToken(t, "acme-pump", "low", "low", at)
	submit := func(id string) *DelegatedAlarmProposal {
		req := DelegatedAlarmACKRequest{Customer: "acme", AlarmTokens: []string{"low", "hot"}}
		preview, err := r.api.PreviewDelegatedAlarmACK(proposer, req)
		require.NoError(t, err)
		row, err := r.api.SubmitDelegatedAlarmACK(proposer, req, id, preview.Digest)
		require.NoError(t, err)
		return row
	}
	db := r.api.RDB.DB(r.operator)
	events := func() int64 {
		var count int64
		require.NoError(t, db.Model(&PendingAlarmEvent{}).Count(&count).Error)
		return count
	}
	stale := submit("first")
	r.resolve(t, "acme-pump", "hot", at.Add(time.Second))
	// A delayed raise from a different rule starts a new cycle at the old time.
	require.NoError(t, r.api.ApplyAlarmContributorEdge(core.WithTenant(context.Background(), r.tenant),
		r.devices["acme-pump"], "hot", "temp", "other-rule", AlarmEdgeRaised, string(AlarmSeverityMajor), nil, at, new(bool)))
	require.True(t, at.Equal(r.alarm(t, "hot").RaisedTime))
	before := events()
	other := NewApi(newPostgresRdbManager(t))
	other.DelegatedAlarmReviewAuthority = reviewAuthorityFunc(func(context.Context, *DelegatedAlarmProposal) error { return nil })
	_, err := other.ApproveDelegatedAlarmACK(ctx, "acme", stale.Token, stale.Digest)
	require.ErrorIs(t, err, errDelegatedAlarmDigest)
	require.False(t, r.alarm(t, "hot").Acknowledged)
	require.False(t, r.alarm(t, "low").Acknowledged)
	require.Equal(t, before, events())

	row := submit("second")
	probed := false
	r.api.DelegatedAlarmReviewAuthority = reviewAuthorityFunc(func(check context.Context, stored *DelegatedAlarmProposal) error {
		if _, final := check.Deadline(); !final {
			return nil
		}
		for _, probe := range []struct {
			model any
			token string
		}{
			{&DelegatedAlarmProposal{}, row.Token},
			{&Device{}, "acme-pump"},
			{&EntityRelationship{}, "acme-pump-to-acme"},
			{&EntityRelationshipType{}, AssignmentRelationshipType},
			{&Alarm{}, "low"},
		} {
			err := other.RDB.DB(r.operator).Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).
				Where("token = ?", probe.token).Take(probe.model).Error
			var pg *pgconn.PgError
			require.ErrorAs(t, err, &pg)
			require.Equal(t, "55P03", pg.Code, "unlocked %T", probe.model)
		}
		probed = true
		return nil
	})
	_, err = r.api.ApproveDelegatedAlarmACK(ctx, "acme", row.Token, row.Digest)
	require.NoError(t, err)
	require.True(t, probed)
	require.Equal(t, before+2, events())
	require.True(t, r.alarm(t, "hot").Acknowledged)
	require.True(t, r.alarm(t, "low").Acknowledged)
	var acknowledged []string
	require.NoError(t, db.Raw(`SELECT a.token FROM "device-management".alarms a
		JOIN "device-management".alarm_cycle_owners o ON o.tenant_id = a.tenant_id AND o.alarm_id = a.id
		JOIN "device-management".alarm_cycle_milestones m ON m.tenant_id = o.tenant_id AND m.cycle_id = o.current_cycle_id
		WHERE a.tenant_id = ? AND m.kind = 'ACK' AND m.acknowledged_by = a.acknowledged_by
		AND m.occurred_at = a.acknowledged_time`, r.tenant).Scan(&acknowledged).Error)
	require.ElementsMatch(t, []string{"hot", "low"}, acknowledged)
	_, err = other.ApproveDelegatedAlarmACK(ctx, "acme", row.Token, row.Digest)
	require.ErrorIs(t, err, actiongate.ErrNotPending)
	require.Equal(t, before+2, events())
}

// reviewerRig is the PG rig with a reviewer session and a review authority that always admits.
func reviewerRig(t *testing.T) (scopeAlarmRig, context.Context, context.Context) {
	t.Helper()
	r, proposer := newDelegatedAlarmPGRig(t)
	grant := &r.api.DelegatedAlarmAuthority.(*delegatedAlarmAuthorityStub).grant
	grant.ProposerProof = submissionProof
	grant.Review.Authorities = []string{string(auth.AlarmDelegatedAckReview)}
	r.api.DelegatedAlarmReviewAuthority = reviewAuthorityFunc(func(context.Context, *DelegatedAlarmProposal) error { return nil })
	reviewer := auth.WithClaims(r.operator, &auth.Claims{
		Tenant: r.tenant, TokenType: auth.TokenTypeAccess, Username: "reviewer", SessionID: "review-login",
		ScopeAnchors: []string{"customer:acme"},
		Authorities:  []string{string(auth.AlarmDelegatedAckReview), string(auth.AlarmRead)},
	})
	return r, proposer, reviewer
}

// waitForLockWait returns once some session in the database is waiting on a row lock.
func waitForLockWait(t *testing.T, db *gorm.DB) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		var waiting int64
		require.NoError(t, db.Raw("SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'").Scan(&waiting).Error)
		if waiting > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the approval never waited on a lock")
}

// A review must take the customer's ownership edges in ascending edge ID, the order customer
// and device deletion take them (removeRelationshipsWithGenerationTx). Here the device with
// the LOWER row ID holds the HIGHER edge ID. A deletion holds the lower edge and is about to
// take the higher; the waiting review must not already hold the higher one, or the two
// transactions deadlock.
func TestDelegatedAlarmReviewOwnershipLockOrderMatchesDeletion(t *testing.T) {
	r, proposer, reviewer := reviewerRig(t)
	z, err := r.api.CreateDevice(r.operator, &DeviceCreateRequest{Token: "z-pump", DeviceTypeToken: "pump"})
	require.NoError(t, err)
	r.devices["z-pump"] = z.ID
	require.Less(t, r.devices["acme-pump"], z.ID)
	r.assign(t, "z-pump", "acme")
	_, err = r.api.RemoveEntityRelationship(r.operator, "acme-pump-to-acme")
	require.NoError(t, err)
	r.assign(t, "acme-pump", "acme")
	db := r.api.RDB.DB(r.operator)
	var low, high EntityRelationship
	require.NoError(t, db.Where("token = ?", "z-pump-to-acme").Take(&low).Error)
	require.NoError(t, db.Where("token = ?", "acme-pump-to-acme").Take(&high).Error)
	require.Less(t, low.ID, high.ID)

	at := time.Now().UTC().Truncate(time.Microsecond)
	r.raiseWithToken(t, "acme-pump", "a", "a-alarm", at)
	r.raiseWithToken(t, "z-pump", "z", "z-alarm", at)
	req := DelegatedAlarmACKRequest{Customer: "acme", AlarmTokens: []string{"a-alarm", "z-alarm"}}
	preview, err := r.api.PreviewDelegatedAlarmACK(proposer, req)
	require.NoError(t, err)
	row, err := r.api.SubmitDelegatedAlarmACK(proposer, req, "order", preview.Digest)
	require.NoError(t, err)

	other := NewApi(newPostgresRdbManager(t))
	deletion := other.RDB.DB(r.operator).Begin()
	require.NoError(t, deletion.Error)
	defer deletion.Rollback()
	require.NoError(t, deletion.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", low.ID).Take(&EntityRelationship{}).Error)

	done := make(chan error, 1)
	go func() {
		_, err := r.api.ApproveDelegatedAlarmACK(reviewer, "acme", row.Token, row.Digest)
		done <- err
	}()
	waitForLockWait(t, other.RDB.DB(r.operator))
	err = deletion.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).Where("id = ?", high.ID).Take(&EntityRelationship{}).Error
	require.NoError(t, err, "the waiting review already holds the higher edge: deletion would deadlock")
	require.NoError(t, deletion.Rollback().Error)
	require.NoError(t, <-done)
	require.True(t, r.alarm(t, "a").Acknowledged)
	require.True(t, r.alarm(t, "z").Acknowledged)
}

// The targets are judged after their alarm rows are held. A contributor change that commits
// while the approval waits for the alarm lock must refuse the approval with nothing written.
func TestDelegatedAlarmReviewJudgesTargetsAfterTheAlarmLock(t *testing.T) {
	r, proposer, reviewer := reviewerRig(t)
	at := time.Now().UTC().Truncate(time.Microsecond)
	r.raiseWithToken(t, "acme-pump", "hot", "hot", at)
	req := DelegatedAlarmACKRequest{Customer: "acme", AlarmTokens: []string{"hot"}}
	preview, err := r.api.PreviewDelegatedAlarmACK(proposer, req)
	require.NoError(t, err)
	row, err := r.api.SubmitDelegatedAlarmACK(proposer, req, "wait", preview.Digest)
	require.NoError(t, err)
	db := r.api.RDB.DB(r.operator)
	var events, decisions int64
	require.NoError(t, db.Model(&PendingAlarmEvent{}).Count(&events).Error)

	other := NewApi(newPostgresRdbManager(t))
	writer := other.RDB.DB(r.operator).Begin()
	require.NoError(t, writer.Error)
	defer writer.Rollback()
	var held Alarm
	require.NoError(t, writer.Clauses(clause.Locking{Strength: "UPDATE"}).Where("token = ?", "hot").Take(&held).Error)

	done := make(chan error, 1)
	go func() {
		_, err := r.api.ApproveDelegatedAlarmACK(reviewer, "acme", row.Token, row.Digest)
		done <- err
	}()
	waitForLockWait(t, other.RDB.DB(r.operator))
	require.NoError(t, writer.Model(&Alarm{}).Where("id = ?", held.ID).
		Update("contributor_version", gorm.Expr("contributor_version + 1")).Error)
	require.NoError(t, writer.Commit().Error)
	require.ErrorIs(t, <-done, errDelegatedAlarmDigest)
	require.False(t, r.alarm(t, "hot").Acknowledged)
	var after int64
	require.NoError(t, db.Model(&PendingAlarmEvent{}).Count(&after).Error)
	require.Equal(t, events, after)
	require.NoError(t, db.Model(&DelegatedAlarmDecision{}).Count(&decisions).Error)
	require.Zero(t, decisions)
}
