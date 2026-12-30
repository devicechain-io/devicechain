// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

// scriptedDecider stands in for user-management: it is the only source of verdicts here.
type scriptedDecider struct {
	required int
	hourly   int      // the tenant's actions per hour; 0 leaves the platform's
	refuse   []string // what the final questions answer, when set
	askedFor []actiongate.ActuationRequest
	finals   int
	atFinal  func(n int)
}

func (d *scriptedDecider) Actuation(_ context.Context, q actiongate.ActuationRequest) (actiongate.ActuationDecision, error) {
	d.askedFor = append(d.askedFor, q)
	return actiongate.ActuationDecision{Verdict: actiongate.VerdictApprove, RequiredApprovals: d.required, PolicyVersion: 4,
		Reasons: []string{}, Expiry: time.Hour, ActionsPerHour: d.hourly}, nil
}

func (d *scriptedDecider) Execution(_ context.Context, q actiongate.ExecutionRequest) (actiongate.ExecutionDecision, error) {
	d.finals++
	if d.atFinal != nil {
		d.atFinal(d.finals)
	}
	out := actiongate.ExecutionDecision{ActuationGeneration: 3, Verdict: actiongate.VerdictApprove, RequiredApprovals: d.required,
		StepUp: auth.StepUp{MaxAge: 15 * time.Minute}, AllowSelfConfirm: d.required == 1, PolicyVersion: 4}
	for _, s := range q.ApproverSessions {
		out.ValidApprovers = append(out.ValidApprovers, s.Principal)
	}
	if d.refuse != nil {
		out.Verdict, out.Reasons = actiongate.VerdictRefuse, d.refuse
	}
	return out, nil
}

var askingAgent = actiongate.Proposer{Tenant: tenantA, Principal: "ana@acme.test", Client: "agent-desktop", Sid: "sid-1"}

func approving(name string) actiongate.Approver {
	now := time.Now()
	c := &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: tenantA, Username: name, SessionID: auth.SessionID(name + "-sid"),
		Authorities: []string{string(auth.IntentWrite)}, Amr: auth.AmrPasswordOTP(), MfaTime: jwt.NewNumericDate(now)}
	return actiongate.Approver{Sid: name + "-sid", Principal: name, Amr: c.Amr, MfaTime: &now, Claims: c}
}

func agentIntents(t *testing.T, st storage) {
	seam := newStoreSeam()
	api := st.api(seam)
	d := &scriptedDecider{required: 1}
	api.AgentDecider = d
	ctx := tenantCtx(tenantA)
	jane := approving(person)

	ask := func(token, request string) IntentProposalRequest {
		return IntentProposalRequest{Intent: CreateRequest{Token: token, Name: "Dim " + token, Spec: string(doc(spec{group: token}))}, RequestId: request}
	}
	propose := func(in IntentProposalRequest) *IntentProposalOutcome {
		t.Helper()
		out, err := api.ProposeIntent(ctx, askingAgent, in)
		require.NoError(t, err)
		return out
	}
	noIntent := func(token string) {
		t.Helper()
		used, err := api.intentTokenUsed(ctx, tenantA, token)
		require.NoError(t, err)
		require.False(t, used, "%s must not exist", token)
	}

	// A dry run answers and stores nothing; a proposal waits and creates no intent.
	dry := ask("p1", "r1")
	dry.DryRun = true
	checked := propose(dry)
	require.Nil(t, checked.Proposal)
	// Naming the dry run's digest stores exactly what it showed, or nothing.
	named := ask("p1", "r1")
	named.ExpectedDigest = &checked.Digest
	seam.mu.Lock()
	seam.state = 7
	seam.mu.Unlock()
	_, err := api.ProposeIntent(ctx, askingAgent, named)
	require.True(t, actiongate.IsCode(err, actiongate.ReasonDependencyChanged), "got %v", err)
	seam.mu.Lock()
	seam.state = 0
	seam.mu.Unlock()
	out := propose(named)
	require.Equal(t, checked.Digest, out.Proposal.Digest)
	require.Equal(t, actiongate.StatusPending, out.Status)
	require.Equal(t, Eligible, out.Preview.Eligibility)
	require.Equal(t, 5, out.Proposal.TargetCount)
	require.Equal(t, actiongate.KindIntentPublish, d.askedFor[0].Kind)
	noIntent("p1")

	// The same request again is the same proposal; another intent under its key is a conflict.
	again := propose(ask("p1", "r1"))
	require.Equal(t, actiongate.StatusExisting, again.Status)
	require.Equal(t, out.Proposal.Token, again.Proposal.Token)
	_, err = api.ProposeIntent(ctx, askingAgent, ask("p1x", "r1"))
	require.Error(t, err)

	// Another digest approves nothing. The shown one creates and publishes the intent, in SHADOW,
	// and names both people who stand behind it.
	_, err = api.ApproveAgentProposal(ctx, jane, out.Proposal.Token, "sha256:other")
	require.Error(t, err)
	noIntent("p1")
	done, err := api.ApproveAgentProposal(ctx, jane, out.Proposal.Token, out.Proposal.Digest)
	require.NoError(t, err)
	require.Equal(t, string(actiongate.StateExecuted), done.State)
	require.Equal(t, "p1", *done.ResultRef)
	in, err := api.IntentByToken(ctx, "p1")
	require.NoError(t, err)
	require.Equal(t, "SHADOW", string(in.Lifecycle))
	require.Equal(t, int32(1), in.PublishedVersion.Int32)
	require.Equal(t, person, in.Owner)
	require.Len(t, versionsOf(t, api, tenantA, "p1"), 1)
	var v intentAuthorship
	require.NoError(t, api.RDB.DB(ctx).Where("intent_id = ? AND version = 1", in.ID).First(&v).Error)
	require.JSONEq(t, `["`+person+`","`+askingAgent.Principal+`"]`, v.Authors.String)
	_, err = api.ApproveAgentProposal(ctx, jane, out.Proposal.Token, out.Proposal.Digest)
	require.Error(t, err, "an executed proposal cannot be approved again")

	// A token the tenant has used is refused before anybody is asked.
	refused := propose(ask("p1", "r2"))
	require.Contains(t, refused.Reasons, ReasonTokenInUse)
	// The refusal says nothing of the devices, in the answer or in the stored proposal.
	require.Nil(t, refused.Preview)
	require.Zero(t, refused.TargetCount)
	require.Zero(t, refused.Proposal.TargetCount)
	d.hourly = 1
	limited := propose(ask("p1l", "r2l"))
	d.hourly = 0
	require.Equal(t, []string{actiongate.ReasonClientRateExceeded}, limited.Reasons)
	require.Zero(t, limited.TargetCount)

	// The devices changed after the proposal: the approval is void and leaves no draft.
	moved := propose(ask("p2", "r3"))
	seam.mu.Lock()
	seam.state = 1
	seam.mu.Unlock()
	ended, err := api.ApproveAgentProposal(ctx, jane, moved.Proposal.Token, moved.Proposal.Digest)
	require.NoError(t, err)
	require.Equal(t, string(actiongate.StateRefused), ended.State)
	require.Contains(t, string(ended.Reasons), actiongate.ReasonDependencyChanged)
	noIntent("p2")

	// A large value replaced by another of the same length is a change too: its digest line only
	// says how long it is.
	large := func(v string) { seam.mu.Lock(); defer seam.mu.Unlock(); seam.large = v }
	large("aaaa")
	// What moves between the two reads was not observed: nothing is stored or ended, and asking
	// again may succeed. B of two large values shrinks and A stays; the last one shrinks; the group
	// outgrows the limit of the first read.
	between := func(f func(*storeSeam)) { seam.mu.Lock(); defer seam.mu.Unlock(); seam.between = f }
	restore := func() {
		seam.mu.Lock()
		defer seam.mu.Unlock()
		seam.between, seam.state, seam.large, seam.members = nil, 1, "aaaa", map[string]int64{}
	}
	for name, change := range map[string]func(*storeSeam){
		"one of two shrinks": func(s *storeSeam) { s.state = 2 },
		"the last shrinks":   func(s *storeSeam) { s.large = "" },
		"the group outgrows": func(s *storeSeam) { s.members["p2s"] = 50_000 },
	} {
		incomplete := func(err error) {
			t.Helper()
			var refusal *Error
			require.ErrorAs(t, err, &refusal, name)
			require.Equal(t, CodeDependencyUnavailable, refusal.Code, name)
		}
		between(change)
		_, err = api.ProposeIntent(ctx, askingAgent, ask("p2s", "r3s"+name))
		incomplete(err)
		restore()
		waits := propose(ask("p2s", "r3s"+name))
		require.Equal(t, actiongate.StatusPending, waits.Status, name)
		between(change)
		_, err = api.ApproveAgentProposal(ctx, jane, waits.Proposal.Token, waits.Proposal.Digest)
		incomplete(err)
		restore()
	}
	kept, swapped := propose(ask("p2k", "r3k")), propose(ask("p2l", "r3l"))
	require.Equal(t, actiongate.StatusPending, swapped.Status)
	ended, err = api.ApproveAgentProposal(ctx, jane, kept.Proposal.Token, kept.Proposal.Digest)
	require.NoError(t, err)
	require.Equal(t, string(actiongate.StateExecuted), ended.State, "control: nothing changed")
	large("bbbb")
	ended, err = api.ApproveAgentProposal(ctx, jane, swapped.Proposal.Token, swapped.Proposal.Digest)
	require.NoError(t, err)
	require.Equal(t, string(actiongate.StateRefused), ended.State)
	noIntent("p2l")
	large("")

	// The same when somebody took the token between the last check and the write.
	taken := propose(ask("p3", "r4"))
	d.finals, d.atFinal = 0, func(n int) {
		if n == 2 {
			create(t, api, tenantA, "p3", spec{group: "other"})
		}
	}
	_, err = api.ApproveAgentProposal(ctx, jane, taken.Proposal.Token, taken.Proposal.Digest)
	require.Error(t, err)
	d.atFinal = nil
	left, err := api.IntentByToken(ctx, "p3")
	require.NoError(t, err)
	require.Equal(t, "DRAFT", string(left.Lifecycle), "the person's own draft is untouched")
	ended, err = api.ApproveAgentProposal(ctx, jane, taken.Proposal.Token, taken.Proposal.Digest)
	require.NoError(t, err)
	require.Equal(t, string(actiongate.StateRefused), ended.State)

	// A refusal that arrives at the last question (the kill switch) publishes nothing.
	killed := propose(ask("p4", "r5"))
	d.finals, d.atFinal = 0, func(n int) {
		if n == 2 {
			d.refuse = []string{"KILLED"}
		}
	}
	ended, err = api.ApproveAgentProposal(ctx, jane, killed.Proposal.Token, killed.Proposal.Digest)
	require.NoError(t, err)
	require.Equal(t, string(actiongate.StateRefused), ended.State)
	require.Equal(t, 2, d.finals)
	noIntent("p4")
	d.refuse, d.atFinal = nil, nil

	// A second factor that runs out while the write waits for the tenant's lock counts no longer.
	stale := propose(ask("p4s", "r5s"))
	tired := approving(person)
	old := time.Now().Add(2*time.Second - 15*time.Minute)
	tired.MfaTime, tired.Claims.MfaTime = &old, jwt.NewNumericDate(old)
	api.betweenPhases = func() { time.Sleep(3 * time.Second) }
	_, err = api.ApproveAgentProposal(ctx, tired, stale.Proposal.Token, stale.Proposal.Digest)
	require.True(t, actiongate.IsCode(err, actiongate.CodeStepUpRequired), "got %v", err)
	api.betweenPhases = nil
	noIntent("p4s")

	// Nor does a decision older than its bound when the transaction ends: nothing is published, the
	// proposal still waits, and a fresh decision carries it out.
	slow := propose(ask("p4o", "r5o"))
	api.betweenPhases = func() { time.Sleep(actiongate.CommitPointIdleBound) }
	_, err = api.ApproveAgentProposal(ctx, jane, slow.Proposal.Token, slow.Proposal.Digest)
	require.ErrorIs(t, err, actiongate.ErrPolicyUnavailable)
	api.betweenPhases = nil
	noIntent("p4o")
	done, err = api.ApproveAgentProposal(ctx, jane, slow.Proposal.Token, slow.Proposal.Digest)
	require.NoError(t, err)
	require.Equal(t, string(actiongate.StateExecuted), done.State)

	// Two people: the first approval changes nothing but the count.
	d.required = 2
	pair := propose(ask("p5", "r6"))
	half, err := api.ApproveAgentProposal(ctx, jane, pair.Proposal.Token, pair.Proposal.Digest)
	require.NoError(t, err)
	require.Equal(t, string(actiongate.StateProposed), half.State)
	noIntent("p5")
	raj := approving("raj@acme.test")
	_, err = api.ApproveAgentProposal(ctx, raj, pair.Proposal.Token, pair.Proposal.Digest)
	require.True(t, actiongate.IsCode(err, actiongate.CodeConcurrentApproval), "the final approver was not shown the first approval: %v", err)
	noIntent("p5")
	one := 1
	raj.ApprovalsSeen = &one
	done, err = api.ApproveAgentProposal(ctx, raj, pair.Proposal.Token, pair.Proposal.Digest)
	require.NoError(t, err)
	require.Equal(t, string(actiongate.StateExecuted), done.State)
	d.required = 1

	// Rejected and expired proposals publish nothing.
	no := propose(ask("p6", "r7"))
	note := "not before the audit"
	ended, err = api.RejectAgentProposal(ctx, jane, no.Proposal.Token, &note)
	require.NoError(t, err)
	require.Equal(t, string(actiongate.StateRejected), ended.State)
	_, err = api.ApproveAgentProposal(ctx, jane, no.Proposal.Token, no.Proposal.Digest)
	require.Error(t, err)
	late := propose(ask("p7", "r8"))
	require.NoError(t, st.raw("UPDATE agent_proposals SET expires_at = ? WHERE token = ?", time.Now().Add(-time.Minute).UTC(), late.Proposal.Token))
	_, err = api.ApproveAgentProposal(ctx, jane, late.Proposal.Token, late.Proposal.Digest)
	require.Error(t, err)
	require.NoError(t, api.ExpireAgentProposals(context.Background()))
	gone, err := api.AgentProposalByToken(ctx, late.Proposal.Token, nil)
	require.NoError(t, err)
	require.Equal(t, string(actiongate.StateExpired), gone.State)
	noIntent("p6")
	noIntent("p7")

	// The ledger: a person sees every proposal, another agent none, another tenant none.
	page := rdb.Pagination{PageNumber: 1, PageSize: 50}
	all, err := api.AgentProposals(ctx, page, actiongate.Search{Kinds: []string{string(actiongate.KindIntentPublish)}}, nil)
	require.NoError(t, err)
	require.True(t, slices.ContainsFunc(all.Results, func(p AgentProposal) bool { return p.Token == no.Proposal.Token }))
	other := askingAgent
	other.Client = "another-agent"
	mine, err := api.AgentProposals(ctx, page, actiongate.Search{Kinds: []string{string(actiongate.KindIntentPublish)}}, &other)
	require.NoError(t, err)
	require.Empty(t, mine.Results)
	_, err = api.AgentProposalByToken(tenantCtx(tenantB), no.Proposal.Token, nil)
	require.Error(t, err)
}
