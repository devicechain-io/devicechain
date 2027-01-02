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
	"github.com/stretchr/testify/require"
	"gorm.io/gorm/clause"
)

func takeRequest(t *testing.T, api *Api, ctx context.Context, a *Alarm) AlarmAssignmentRequest {
	t.Helper()
	rows, err := api.AlarmAssignmentsFor(ctx, []uint{a.ID})
	require.NoError(t, err)
	require.NotEmpty(t, rows[a.ID].CycleID)
	require.Zero(t, rows[a.ID].Revision)
	require.Nil(t, rows[a.ID].MembershipID)
	actor := int64(11)
	return AlarmAssignmentRequest{Token: a.Token, CycleID: rows[a.ID].CycleID, ActorMembershipID: actor, TargetMembershipID: &actor}
}

func TestAlarmAssignmentTwoTakersPG(t *testing.T) {
	api, ctx := newPostgresIntegrationApi(t)
	a := alarmOutboxSeed(t, api, ctx, "hot")
	req := takeRequest(t, api, ctx, a)
	results := make(chan error, 2)
	start := make(chan struct{})
	for _, member := range []int64{11, 22} {
		go func(req AlarmAssignmentRequest) {
			req.ActorMembershipID = member
			req.TargetMembershipID = &member
			<-start
			_, err := api.SetAlarmAssignment(ctx, req)
			results <- err
		}(req)
	}
	close(start)
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	require.NoError(t, first)
	require.ErrorIs(t, second, ErrAlarmAssignmentMoved)
	rows, err := api.AlarmAssignmentsFor(ctx, []uint{a.ID})
	require.NoError(t, err)
	require.EqualValues(t, 1, rows[a.ID].Revision)
	require.Contains(t, []int64{11, 22}, *rows[a.ID].MembershipID)
}

func TestAlarmAssignmentClearAgainstTakePG(t *testing.T) {
	api, ctx := newPostgresIntegrationApi(t)
	a := alarmOutboxSeed(t, api, ctx, "hot")
	req := takeRequest(t, api, ctx, a)
	db := api.RDB.DB(ctx)
	tx := db.Begin()
	defer tx.Rollback()
	require.NoError(t, tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&Alarm{}, a.ID).Error)
	done := make(chan error, 1)
	go func() {
		_, err := api.SetAlarmAssignment(ctx, req)
		done <- err
	}()
	waitForLockWait(t, db)
	_, err := clearAlarmTx(ctx, tx, a)
	require.NoError(t, err)
	require.NoError(t, tx.Commit().Error)
	require.ErrorIs(t, <-done, ErrAlarmAssignmentMoved)
	var count int64
	require.NoError(t, db.Model(&alarmAssignmentChange{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestAlarmAssignmentEqualTimeReraisePG(t *testing.T) {
	r := newScopeAlarmRig(t)
	at := time.Now().UTC().Truncate(time.Microsecond)
	r.raise(t, "acme-pump", "hot", at)
	a := r.alarm(t, "hot")
	req := takeRequest(t, r.api, r.operator, a)
	_, err := r.api.SetAlarmAssignment(r.operator, req)
	require.NoError(t, err)
	r.resolve(t, "acme-pump", "hot", at.Add(time.Second))
	require.NoError(t, r.api.ApplyAlarmContributorEdge(core.WithTenant(t.Context(), r.tenant),
		r.devices["acme-pump"], "hot", "temp", "other-rule", AlarmEdgeRaised, string(AlarmSeverityMajor), nil, at, new(bool)))
	require.True(t, at.Equal(r.alarm(t, "hot").RaisedTime))
	fresh := takeRequest(t, r.api, r.operator, a)
	require.NotEqual(t, req.CycleID, fresh.CycleID)
	_, err = r.api.SetAlarmAssignment(r.operator, req)
	require.ErrorIs(t, err, ErrAlarmAssignmentMoved)
}

func handOverPending(t *testing.T, api *Api, ctx context.Context, a *Alarm) (cycle string) {
	t.Helper()
	req := takeRequest(t, api, ctx, a)
	rev, err := api.SetAlarmAssignment(ctx, req)
	require.NoError(t, err)
	next := int64(22)
	req.TargetMembershipID = &next
	req.ExpectedRevision = rev
	_, err = api.SetAlarmAssignment(ctx, req)
	require.NoError(t, err)
	var fresh Alarm
	require.NoError(t, api.RDB.DB(ctx).First(&fresh, a.ID).Error)
	require.Equal(t, a.ContributorVersion, fresh.ContributorVersion)
	require.False(t, fresh.Acknowledged)
	return req.CycleID
}

func requireHandedOver(t *testing.T, api *Api, ctx context.Context, a *Alarm, cycle string) {
	t.Helper()
	rows, err := api.AlarmAssignmentsFor(ctx, []uint{a.ID})
	require.NoError(t, err)
	require.Equal(t, cycle, rows[a.ID].CycleID)
	require.EqualValues(t, 2, rows[a.ID].Revision)
	require.NotNil(t, rows[a.ID].MembershipID)
	require.EqualValues(t, 22, *rows[a.ID].MembershipID)
}

func TestAlarmAssignmentPendingAgentPG(t *testing.T) {
	api, ctx := newPostgresIntegrationApi(t)
	api.KillFeed = NewKillFeed(0, nil)
	api.KillFeed.Beat(api.KillFeed.Now())
	api.AgentDecider = &fixedExecutionDecider{fakeDecider: fakeDecider{act: approveOne(), exec: execApprove(1, "boss")}}
	a := alarmOutboxSeed(t, api, ctx, "execute")
	out, err := api.ProposeAlarmAction(ctx, rigAgent, AlarmProposalRequest{
		Action: AlarmProposalAck, AlarmTokens: []string{a.Token}, RequestId: "execute",
	})
	require.NoError(t, err)
	cycle := handOverPending(t, api, ctx, a)
	person := approver("boss", time.Now())
	got, err := api.ApproveAgentProposal(auth.WithClaims(ctx, person.Claims), person, out.Proposal.Token, out.Digest)
	require.NoError(t, err)
	require.Equal(t, string(actiongate.StateExecuted), got.State)
	require.NoError(t, api.RDB.DB(ctx).First(a, a.ID).Error)
	require.True(t, a.Acknowledged)
	requireHandedOver(t, api, ctx, a, cycle)
}

func TestAlarmAssignmentPendingDelegatedPG(t *testing.T) {
	r, proposer, reviewer := reviewerRig(t)
	r.raiseWithToken(t, "acme-pump", "hot", "hot", time.Now())
	req := DelegatedAlarmACKRequest{Customer: "acme", AlarmTokens: []string{"hot"}}
	preview, err := r.api.PreviewDelegatedAlarmACK(proposer, req)
	require.NoError(t, err)
	row, err := r.api.SubmitDelegatedAlarmACK(proposer, req, "pending", preview.Digest)
	require.NoError(t, err)
	cycle := handOverPending(t, r.api, r.operator, r.alarm(t, "hot"))
	_, err = r.api.ApproveDelegatedAlarmACK(reviewer, "acme", row.Token, row.Digest)
	require.NoError(t, err)
	require.True(t, r.alarm(t, "hot").Acknowledged)
	requireHandedOver(t, r.api, r.operator, r.alarm(t, "hot"), cycle)
}
