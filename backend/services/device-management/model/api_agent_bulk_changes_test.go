// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const boss = "boss@example.invalid"

type bulkRig struct {
	*proposalRig
	ctx context.Context
}

func newBulkRig(t *testing.T) *bulkRig {
	t.Helper()
	armed(t)
	api, ctx := fleetFixture(t, 3)
	db := api.RDB.Database
	require.NoError(t, db.AutoMigrate(&AgentActuationFence{}, &rdb.AuditEvent{}))
	require.NoError(t, rdb.RegisterAuditJournal(db))
	api.DeviceSecretKey = testSecretKey
	d := &fakeDecider{act: approveOne(), exec: execApprove(1, boss)}
	api.AgentDecider, api.KillFeed = d, NewKillFeed(0, nil)
	api.KillFeed.Beat(api.KillFeed.Now())
	return &bulkRig{proposalRig: &proposalRig{api: api, db: db, decider: d}, ctx: ctx}
}

func bulkReq(id string, devices ...string) BulkChangeProposalRequest {
	return BulkChangeProposalRequest{RequestId: id, Change: *setReq("ignored", devices...)}
}

func (r *bulkRig) ask(t *testing.T, req BulkChangeProposalRequest) *BulkChangeProposalOutcome {
	t.Helper()
	out, err := r.api.ProposeBulkChange(r.ctx, rigAgent, req)
	require.NoError(t, err)
	return out
}

// shown is a, whose page showed the values p was proposed over.
func shown(a actiongate.Approver, p *AgentProposal) actiongate.Approver {
	if stored, err := ProposedBulkChangeOf(p); err == nil && stored != nil {
		a.ValuesSeen = &stored.ValuesDigest
	}
	return a
}

func (r *bulkRig) approve(p *AgentProposal) (*AgentProposal, error) {
	return r.api.ApproveAgentProposal(r.ctx, shown(approver(boss, time.Now()), p), p.Token, p.Digest)
}

func (r *bulkRig) changes(t *testing.T) []FleetOperation {
	t.Helper()
	var ops []FleetOperation
	require.NoError(t, r.api.RDB.DB(r.ctx).Order("id").Find(&ops).Error)
	return ops
}

// Proposing plans and stores; it creates no bulk change. Approving creates and starts exactly the
// stored plan, as the approving person, with the agent named in the journal.
func TestApprovedBulkProposalStartsTheStoredPlan(t *testing.T) {
	r := newBulkRig(t)
	out := r.ask(t, bulkReq("r1", "d2", "d1", "d2"))
	require.Equal(t, ProposalStatusPending, out.Status)
	require.Equal(t, 2, out.Plan.Admitted)
	require.Equal(t, 2, out.TargetCount)
	require.JSONEq(t, `["d1","d2"]`, string(out.Proposal.TargetSet))
	require.Empty(t, r.changes(t), "a proposal creates nothing")

	done, err := r.approve(out.Proposal)
	require.NoError(t, err)
	require.Equal(t, string(actiongate.StateExecuted), done.State)
	ops := r.changes(t)
	require.Len(t, ops, 1)
	require.Equal(t, FleetDispatchRunning, ops[0].Dispatch)
	require.Equal(t, out.Plan.ContractDigest, ops[0].ContractDigest)
	require.Equal(t, boss, ops[0].Grantee, "it runs under the approver's standing, never the agent's")
	require.Equal(t, boss, ops[0].Initiator)
	require.Equal(t, ops[0].Token, *done.ResultRef)
	require.Len(t, r.decider.execReqs, 2, "the policy is asked again just before the start")
	var journal rdb.AuditEvent
	require.NoError(t, r.api.RDB.DB(r.ctx).Where("proposal = ?", done.Token).First(&journal).Error)

	_, err = r.approve(out.Proposal)
	require.ErrorIs(t, err, actiongate.ErrNotPending)
	require.Len(t, r.changes(t), 1)
}

// 🔴 THE HEADLINE: an approval is for one plan. When the devices no longer resolve to it, the
// proposal ends and nothing starts.
func TestBulkProposalIsVoidWhenItsTargetsChange(t *testing.T) {
	r := newBulkRig(t)
	p := r.ask(t, bulkReq("r1", "d1", "d2")).Proposal
	require.NoError(t, r.api.RDB.DB(r.ctx).Where("token = ?", "d2").Delete(&Device{}).Error)
	done, err := r.approve(p)
	require.NoError(t, err)
	require.Equal(t, string(actiongate.StateRefused), done.State)
	require.Equal(t, []string{actiongate.ReasonDependencyChanged}, done.ReasonCodes())
	require.Empty(t, r.changes(t))
}

// 🔴 The people approve a change FROM what the devices hold. A value that moved since the proposal
// voids it, whatever its size; a value of another key or device does not.
func TestBulkProposalIsVoidWhenACurrentValueChanges(t *testing.T) {
	big := strings.Repeat("a", 40_000)
	for name, tc := range map[string]struct {
		device, key, value string
		void               bool
	}{
		"another value":            {"d1", "site", "south", true},
		"a first value":            {"d2", "site", "south", true},
		"same length, large":       {"d3", "site", "b" + big[1:], true},
		"another key":              {"d1", "zone", "south", false},
		"written again, no change": {"d1", "site", "east", false},
	} {
		t.Run(name, func(t *testing.T) {
			r := newBulkRig(t)
			hold := func(device, key, value string) {
				t.Helper()
				var d Device
				require.NoError(t, r.api.RDB.DB(r.ctx).Where("token = ?", device).First(&d).Error)
				require.NoError(t, r.api.RDB.DB(r.ctx).Where("entity_id = ? AND attr_key = ?", d.ID, key).Delete(&EntityAttribute{}).Error)
				require.NoError(t, r.api.RDB.DB(r.ctx).Create(&EntityAttribute{EntityType: "device", EntityId: d.ID, Scope: string(AttributeScopeShared),
					AttrKey: key, ValueType: "STRING", Value: sql.NullString{String: value, Valid: true}, LastUpdated: time.Now()}).Error)
			}
			hold("d1", "site", "east")
			hold("d3", "site", big)
			p := r.ask(t, bulkReq("r1", "d1", "d2", "d3")).Proposal
			require.NotContains(t, string(p.Payload), "east")
			hold(tc.device, tc.key, tc.value)
			done, err := r.approve(p)
			require.NoError(t, err)
			if !tc.void {
				require.Equal(t, string(actiongate.StateExecuted), done.State)
				return
			}
			require.Equal(t, string(actiongate.StateRefused), done.State)
			require.Equal(t, []string{actiongate.ReasonDependencyChanged}, done.ReasonCodes())
			require.Empty(t, r.changes(t))
		})
	}
}

// A dry run and the proposal it precedes carry the same digest, at any later time, and the digest
// follows what the devices hold.
func TestBulkProposalDigestIsTheDryRunDigest(t *testing.T) {
	r := newBulkRig(t)
	hold := func(value string) {
		t.Helper()
		var d Device
		require.NoError(t, r.api.RDB.DB(r.ctx).Where("token = ?", "d1").First(&d).Error)
		require.NoError(t, r.api.RDB.DB(r.ctx).Where("entity_id = ?", d.ID).Delete(&EntityAttribute{}).Error)
		require.NoError(t, r.api.RDB.DB(r.ctx).Create(&EntityAttribute{EntityType: "device", EntityId: d.ID, Scope: string(AttributeScopeShared),
			AttrKey: "site", ValueType: "STRING", Value: sql.NullString{String: value, Valid: true}, LastUpdated: time.Now()}).Error)
	}
	dry := func() string {
		q := bulkReq("r1", "d2", "d1")
		q.DryRun = true
		return r.ask(t, q).Digest
	}
	hold("east")
	first := dry()
	require.NotEmpty(t, first)
	require.Equal(t, first, dry())
	hold("west")
	require.NotEqual(t, first, dry())
	hold("east")
	// Naming the dry run's digest stores exactly what it showed, or nothing.
	hold("west")
	named := bulkReq("r1", "d1", "d2")
	named.ExpectedDigest = &first
	_, err := r.api.ProposeBulkChange(r.ctx, rigAgent, named)
	require.True(t, actiongate.IsCode(err, actiongate.ReasonDependencyChanged), "got %v", err)
	var rows int64
	require.NoError(t, r.api.RDB.DB(r.ctx).Model(&AgentProposal{}).Count(&rows).Error)
	require.Zero(t, rows)
	hold("east")
	p := r.ask(t, named).Proposal
	require.Equal(t, first, p.Digest)
	hold("west")
	require.Equal(t, ProposalStatusExisting, r.ask(t, named).Status, "a retry returns what was stored")
	// The agent sees the payload. Without the instance's key it cannot test a guess at a value.
	r.api.DeviceSecretKey = nil
	_, err = r.api.ProposeBulkChange(r.ctx, rigAgent, bulkReq("r2", "d1"))
	require.ErrorIs(t, err, errNoDeviceSecretKey)
}

// 🔴 The person whose approval starts the change was told so. Somebody who confirmed the ordinary
// prompt, while another person's approval landed, is told and asked again.
func TestBulkProposalStartsOnlyUnderAPersonToldItWould(t *testing.T) {
	const raj = "raj@example.invalid"
	two := func(t *testing.T) (*bulkRig, *AgentProposal, func(who string, seen *int) (*AgentProposal, error)) {
		r := newBulkRig(t)
		r.decider.act.RequiredApprovals, r.decider.exec = 2, execApprove(2, boss, raj)
		p := r.ask(t, bulkReq("r1", "d1")).Proposal
		return r, p, func(who string, seen *int) (*AgentProposal, error) {
			a := approver(who, time.Now())
			a.ApprovalsSeen = seen
			return r.api.ApproveAgentProposal(r.ctx, shown(a, p), p.Token, p.Digest)
		}
	}
	none, one := 0, 1
	t.Run("another approval landed first", func(t *testing.T) {
		r, _, approve := two(t)
		_, err := approve(raj, &none)
		require.NoError(t, err)
		for _, seen := range []*int{&none, nil} {
			_, err = approve(boss, seen)
			require.True(t, actiongate.IsCode(err, actiongate.CodeConcurrentApproval), "got %v", err)
			require.Empty(t, r.changes(t))
		}
		done, err := approve(boss, &one)
		require.NoError(t, err)
		require.Equal(t, string(actiongate.StateExecuted), done.State)
	})
	t.Run("the policy now asks for one", func(t *testing.T) {
		r, p, approve := two(t)
		r.decider.exec = execApprove(1, boss)
		_, err := approve(boss, &none)
		require.True(t, actiongate.IsCode(err, actiongate.CodeConcurrentApproval), "got %v", err)
		require.Empty(t, r.changes(t))
		now, err := r.api.AgentProposalByToken(r.ctx, p.Token, nil)
		require.NoError(t, err)
		require.Equal(t, 1, now.RequiredApprovals, "the reloaded review says one approval starts it")
		done, err := approve(boss, &none)
		require.NoError(t, err)
		require.Equal(t, string(actiongate.StateExecuted), done.State)
	})
}

// An ordinary start reads no proposal, so it costs the same whatever the ledger holds.
func TestAnOrdinaryStartReadsNoProposal(t *testing.T) {
	r := newBulkRig(t)
	op, err := r.api.CreateFleetOperation(r.ctx, setReq("by-hand", "d1"), boss)
	require.NoError(t, err)
	require.NoError(t, r.db.Migrator().DropTable(&AgentProposal{}))
	_, err = r.api.StartFleetOperation(r.ctx, op.Token, op.ContractDigest, FleetApprover{Name: boss})
	require.NoError(t, err)
}

// 🔴 Two people were told that two approvals are needed. The policy drops to one, the first of them is
// refused and that corrects the stored number: the second, told the same, is refused as well.
func TestBulkProposalHoldsEveryStalePageToWhatItShowed(t *testing.T) {
	const raj = "raj@example.invalid"
	r := newBulkRig(t)
	r.decider.act.RequiredApprovals, r.decider.exec = 2, execApprove(1, boss, raj)
	p := r.ask(t, bulkReq("r1", "d1")).Proposal
	approve := func(who string, seen, required int) (*AgentProposal, error) {
		a := approver(who, time.Now())
		a.ApprovalsSeen, a.RequiredSeen = &seen, &required
		return r.api.ApproveAgentProposal(r.ctx, shown(a, p), p.Token, p.Digest)
	}
	for _, who := range []string{boss, raj} {
		_, err := approve(who, 0, 2)
		require.True(t, actiongate.IsCode(err, actiongate.CodeConcurrentApproval), "%s: got %v", who, err)
		require.Empty(t, r.changes(t))
	}
	_, err := approve(raj, 1, 1)
	require.True(t, actiongate.IsCode(err, actiongate.CodeConcurrentApproval), "a count that never was: %v", err)
	done, err := approve(raj, 0, 1)
	require.NoError(t, err)
	require.Equal(t, string(actiongate.StateExecuted), done.State)
}

// 🔴 The person decides from the values on the page. A page read while a device held another value is
// refused, although the value is back by the time they approve.
func TestBulkProposalIsNotApprovedFromOtherValues(t *testing.T) {
	r := newBulkRig(t)
	var d Device
	require.NoError(t, r.api.RDB.DB(r.ctx).Where("token = ?", "d1").First(&d).Error)
	hold := func(value string) {
		t.Helper()
		require.NoError(t, r.api.RDB.DB(r.ctx).Where("entity_id = ?", d.ID).Delete(&EntityAttribute{}).Error)
		require.NoError(t, r.api.RDB.DB(r.ctx).Create(&EntityAttribute{EntityType: "device", EntityId: d.ID, Scope: string(AttributeScopeShared),
			AttrKey: "site", ValueType: "STRING", Value: sql.NullString{String: value, Valid: true}, LastUpdated: time.Now()}).Error)
	}
	hold("east")
	p := r.ask(t, bulkReq("r1", "d1")).Proposal
	hold("south")
	page, err := r.api.ProposalCurrentValues(r.ctx, p)
	require.NoError(t, err)
	require.True(t, page.Changed)
	require.Equal(t, "south", *page.Held[0].Value)
	hold("east")
	a := approver(boss, time.Now())
	for _, seen := range []*string{&page.Digest, nil} {
		a.ValuesSeen = seen
		_, err = r.api.ApproveAgentProposal(r.ctx, a, p.Token, p.Digest)
		require.True(t, actiongate.IsCode(err, actiongate.CodeDigestMismatch), "got %v", err)
		require.Empty(t, r.changes(t))
	}
	page, err = r.api.ProposalCurrentValues(r.ctx, p)
	require.NoError(t, err)
	require.False(t, page.Changed)
	a.ValuesSeen = &page.Digest
	done, err := r.api.ApproveAgentProposal(r.ctx, a, p.Token, p.Digest)
	require.NoError(t, err)
	require.Equal(t, string(actiongate.StateExecuted), done.State)
}

// The digest binds the plan, the name and the limits: a stored row edited after review no longer
// passes, because the contract it names is not the one the platform plans.
func TestBulkProposalRefusesAnEditedPayload(t *testing.T) {
	r := newBulkRig(t)
	p := r.ask(t, bulkReq("r1", "d1")).Proposal
	require.NoError(t, r.api.RDB.DB(r.ctx).Model(&AgentProposal{}).Where("token = ?", p.Token).
		Update("target_set", []byte(`["d1","d2","d3"]`)).Error)
	done, err := r.approve(p)
	require.NoError(t, err)
	require.Equal(t, string(actiongate.StateRefused), done.State)
	require.Empty(t, r.changes(t))
}

// A device the plan refuses refuses the whole proposal, with the plan's own code.
func TestBulkProposalWithAnUnknownDeviceIsRefused(t *testing.T) {
	r := newBulkRig(t)
	out := r.ask(t, bulkReq("r1", "d1", "nope"))
	require.Equal(t, ProposalStatusRefused, out.Status)
	require.Equal(t, []string{FleetLineTargetNotFound}, out.Reasons)
	_, err := r.approve(out.Proposal)
	require.ErrorIs(t, err, actiongate.ErrNotPending)
}

// The same request returns the original even after its plan would differ; another request under
// the key is a conflict.
func TestBulkProposalReplay(t *testing.T) {
	r := newBulkRig(t)
	first := r.ask(t, bulkReq("r1", "d1", "d2"))
	require.NoError(t, r.api.RDB.DB(r.ctx).Where("token = ?", "d2").Delete(&Device{}).Error)
	again := r.ask(t, bulkReq("r1", "d2", "d1"))
	require.Equal(t, ProposalStatusExisting, again.Status)
	require.Equal(t, first.Proposal.Token, again.Proposal.Token)
	_, err := r.api.ProposeBulkChange(r.ctx, rigAgent, bulkReq("r1", "d1"))
	require.True(t, conflict.Is(err), "got %v", err)
	require.Equal(t, ProposalStatusDryRun, func() string { q := bulkReq("r9", "d1"); q.DryRun = true; return r.ask(t, q).Status }())
}

// Every refusal just before the start leaves nothing running, and what can clear leaves the
// proposal waiting so the same approval can be tried again.
func TestBulkProposalStopsAtTheLastDecision(t *testing.T) {
	refuse := func() (actiongate.ExecutionDecision, error) {
		return actiongate.ExecutionDecision{Verdict: actiongate.VerdictRefuse, Reasons: []string{"ACTUATION_DISABLED"}}, nil
	}
	for name, tc := range map[string]struct {
		arrange func(r *bulkRig)
		state   actiongate.State
		code    string
	}{
		"policy now refuses": {func(r *bulkRig) { r.decider.second = refuse }, actiongate.StateRefused, ""},
		"policy unreachable": {func(r *bulkRig) {
			r.decider.second = func() (actiongate.ExecutionDecision, error) {
				return actiongate.ExecutionDecision{}, errors.New("down")
			}
		}, actiongate.StateProposed, actiongate.CodePolicyUnavailable},
		// The deadline of the call itself does not hold a policy service that ignores it.
		"policy answered too long ago": {func(r *bulkRig) {
			r.decider.second = func() (actiongate.ExecutionDecision, error) {
				time.Sleep(actiongate.CommitPointIdleBound) // sleep-ok: the late answer under test, on synctest's clock
				r.api.KillFeed.Beat(r.api.KillFeed.Now())
				return r.decider.exec, nil
			}
		}, actiongate.StateProposed, actiongate.CodePolicyUnavailable},
		"more approvers": {func(r *bulkRig) {
			r.decider.second = func() (actiongate.ExecutionDecision, error) { return execApprove(2, boss), nil }
		}, actiongate.StateProposed, actiongate.CodeConcurrentApproval},
		"kill feed is behind": {func(r *bulkRig) { r.api.KillFeed.LatchStale() }, actiongate.StateProposed, actiongate.CodeFenceUnavailable},
		"kill has landed": {func(r *bulkRig) {
			if err := applyKillEventDB(r.api.RDB.DB(r.ctx), rigTenant, actiongate.KillEvent{Tenant: rigTenant, ActuationGeneration: 3}); err != nil {
				panic(err)
			}
		}, actiongate.StateProposed, actiongate.CodeFenceClosed},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := newBulkRig(t)
				p := r.ask(t, bulkReq("r1", "d1")).Proposal
				tc.arrange(r)
				_, err := r.approve(p)
				if tc.code == "" {
					require.NoError(t, err)
				} else {
					require.True(t, actiongate.IsCode(err, tc.code), "got %v", err)
				}
				now, err := r.api.AgentProposalByToken(r.ctx, p.Token, nil)
				require.NoError(t, err)
				require.Equal(t, string(tc.state), now.State)
				ops := r.changes(t)
				require.Len(t, ops, 1)
				if tc.state == actiongate.StateRefused {
					require.NotEqual(t, FleetDispatchReady, ops[0].Dispatch, "the unstarted change is not left startable")
				} else {
					// 🔴 It waits for the approval: a person who may start bulk changes cannot start this one.
					_, err = r.api.StartFleetOperation(r.ctx, ops[0].Token, ops[0].ContractDigest, FleetApprover{Name: "operator"})
					requireFleetCode(t, err, FleetCodeIllegalTransition)
					require.Equal(t, FleetDispatchReady, r.changes(t)[0].Dispatch)
				}
				require.False(t, r.changes(t)[0].StartedAt.Valid)
			})
		})
	}
}

// 🔴 A second factor that runs out while the start waits for its locks counts no longer.
func TestBulkProposalRefusesASecondFactorThatExpiredBehindTheLock(t *testing.T) {
	r := newBulkRig(t)
	p := r.ask(t, bulkReq("r1", "d1")).Proposal
	require.NoError(t, r.db.Callback().Update().Before("gorm:update").Register("test:slow_lock", func(tx *gorm.DB) {
		if tx.Statement.Table == "fleet_operation_contracts" {
			time.Sleep(3 * time.Second)
		}
	}))
	maxAge := execApprove(1, boss).StepUp.MaxAge
	_, err := r.api.ApproveAgentProposal(r.ctx, shown(approver(boss, time.Now().Add(2*time.Second-maxAge)), p), p.Token, p.Digest)
	require.True(t, actiongate.IsCode(err, actiongate.CodeStepUpRequired), "got %v", err)
	require.Len(t, r.changes(t), 1, "control: the start was reached")
	require.False(t, r.changes(t)[0].StartedAt.Valid)
	now, err := r.api.AgentProposalByToken(r.ctx, p.Token, nil)
	require.NoError(t, err)
	require.Equal(t, string(actiongate.StateProposed), now.State)
}

// An approval interrupted after the change was created is finished by the next one, on the same
// change; a rejection ends it instead.
func TestBulkProposalResumesOrAbandonsItsChange(t *testing.T) {
	for _, reject := range []bool{false, true} {
		r := newBulkRig(t)
		p := r.ask(t, bulkReq("r1", "d1")).Proposal
		r.decider.second = func() (actiongate.ExecutionDecision, error) {
			return actiongate.ExecutionDecision{}, errors.New("down")
		}
		_, err := r.approve(p)
		require.Error(t, err)
		require.Equal(t, FleetDispatchReady, r.changes(t)[0].Dispatch)
		if reject {
			_, err = r.api.RejectAgentProposal(r.ctx, approver(boss, time.Now()), p.Token, nil)
			require.NoError(t, err)
			require.NotEqual(t, FleetDispatchReady, r.changes(t)[0].Dispatch)
			require.False(t, r.changes(t)[0].StartedAt.Valid)
			continue
		}
		done, err := r.approve(p)
		require.NoError(t, err)
		require.Equal(t, string(actiongate.StateExecuted), done.State)
		require.Len(t, r.changes(t), 1)
		require.Equal(t, FleetDispatchRunning, r.changes(t)[0].Dispatch)
	}
}

// Every kind an agent may ask for survives storage: planning it again from the stored action gives
// the contract that was reviewed. Anything else is refused at the door.
func TestStoredBulkChangePlansTheSameContract(t *testing.T) {
	r := newBulkRig(t)
	number := "007"
	for name, edit := range map[string]func(*FleetOperationCreateRequest){
		"string": func(*FleetOperationCreateRequest) {},
		"double with limits": func(q *FleetOperationCreateRequest) {
			q.ConfigSet = &FleetConfigSetIntent{Key: "site", ValueType: "DOUBLE", Value: &number}
			q.Safety = FleetSafetyRequest{MaxPostsPerSecond: ptr32(5), FailureThreshold: ptr32(2)}
		},
		"unset": func(q *FleetOperationCreateRequest) { q.ConfigSet = &FleetConfigSetIntent{Key: "site", Unset: true} },
		"disable": func(q *FleetOperationCreateRequest) {
			q.Kind, q.ConfigSet, q.DevicesSetEnabled = FleetKindDevicesSetEnabled, nil, &FleetDevicesSetEnabledIntent{}
		},
	} {
		req := bulkReq(name, "d3", "d1")
		edit(&req.Change)
		out := r.ask(t, req)
		stored, err := ProposedBulkChangeOf(out.Proposal)
		require.NoError(t, err)
		again, err := stored.request("other", []string{"d1", "d3"})
		require.NoError(t, err)
		plan, err := r.api.PlanFleetOperation(r.ctx, again)
		require.NoError(t, err, name)
		require.Equal(t, stored.ContractDigest, plan.ContractDigest, name)
		want := ProposalImpactNormal
		if name == "disable" {
			want = ProposalImpactDisruptive
		}
		require.Equal(t, want, out.Proposal.Impact)
	}
	req := bulkReq("ota", "d1")
	req.Change.Kind = FleetKindOTAAssign
	_, err := r.api.ProposeBulkChange(r.ctx, rigAgent, req)
	requireFleetCode(t, err, FleetCodeInvalidRequest)
}

func TestBulkProposalShowsWhatDevicesHoldNow(t *testing.T) {
	r := newBulkRig(t)
	var d []Device
	require.NoError(t, r.api.RDB.DB(r.ctx).Order("token").Find(&d).Error)
	for i, v := range []string{"south", "south"} {
		require.NoError(t, r.db.WithContext(r.ctx).Session(&gorm.Session{}).Exec(
			"INSERT INTO entity_attributes (tenant_id, entity_type, entity_id, scope, attr_key, value_type, value) VALUES (?, 'device', ?, 'SHARED', 'site', 'STRING', ?)",
			rigTenant, d[i].ID, v).Error)
	}
	got, err := r.api.ProposalCurrentValues(r.ctx, r.ask(t, bulkReq("r1", "d1", "d2", "d3")).Proposal)
	require.NoError(t, err)
	require.Len(t, got.Held, 2)
	require.Equal(t, "south", *got.Held[0].Value)
	require.Equal(t, 2, got.Held[0].Devices)
	require.Nil(t, got.Held[1].Value)
	require.Equal(t, 1, got.Held[1].Devices)
}
