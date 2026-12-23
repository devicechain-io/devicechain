// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var errRefusedAtCommitPoint = errors.New("agent proposal refused at commit point")

// errProposalAlreadyAdmitted refuses a second admission of one proposal. It is not retryable.
var errProposalAlreadyAdmitted = actiongate.Refusal("ALREADY_ADMITTED", "this proposal's command was already admitted; it is never admitted twice", false)

var errProposalControlUnavailable = func() *actiongate.Error {
	err := actiongate.Refusal("CONTROL_ADMISSION_UNAVAILABLE", errControlDeferred.Error(), false)
	err.Retryable = true
	return err
}()

func (api *Api) executeCommandProposal(ctx context.Context, a actiongate.Approver, p *AgentProposal, next []actiongate.Approval, required int, _ bool) (*AgentProposal, error) {
	return api.executeCommandProposalAttempt(ctx, a, p, next, required, false)
}
func (api *Api) executeCommandProposalAttempt(ctx context.Context, a actiongate.Approver, p *AgentProposal, next []actiongate.Approval, required int, retried bool) (*AgentProposal, error) {
	f, err := verifyCommandProposal(p)
	if err != nil {
		return nil, err
	}
	cutoff, _ := time.Parse(time.RFC3339, f.Effective.Cutoff)
	if !api.agentNow().Before(cutoff) {
		return api.refuseCommandCutoff(ctx, p, a.Principal)
	}
	incarnation, _ := strconv.ParseUint(f.Effective.Incarnation, 10, 63)
	var unit unitswap.ResolvedUnit
	if api.Replacement != nil {
		var payload []byte
		if f.Intent.PayloadPresent {
			payload = f.Intent.Payload
		}
		unit, err = api.Replacement.ValidateUnitEnqueue(ctx, f.Intent.DeviceToken, f.Intent.Command, payload)
		if err != nil || uint64(unit.DeviceID) != incarnation {
			return nil, errProposalControlUnavailable
		}
	}
	// Ruling 3: this fresh caller-token read checks the frozen snapshot. The
	// remote read is NOT a lock: a remote republish can still overtake COMMIT.
	target, err := api.readProposalTarget(ctx, f.Intent, cutoff)
	if err != nil {
		return nil, err
	}
	if !target.Exists || target.Incarnation != incarnation || !target.Constrained || !target.Found || target.DefinitionFingerprint != f.Effective.Definition || target.Impact != f.Effective.Impact || !target.Allowed {
		return api.endProposal(ctx, p.Token, actiongate.StateRefused, a.Principal, nil, []string{actiongate.ReasonDependencyChanged}, time.Now().UTC())
	}
	if target.ScheduleRefusal != nil {
		return api.endProposal(ctx, p.Token, actiongate.StateRefused, a.Principal, nil, []string{targetRefusal(target)}, time.Now().UTC())
	}
	if api.Replacement != nil {
		validate := originalUnitValidator(api.Replacement.ValidateUnitEnqueue)
		unit, err := validate.ValidateUnitEnqueue(ctx, f.Intent.DeviceToken, f.Intent.Command, f.Intent.Payload)
		if unit.Tenant != p.TenantId || uint64(unit.DeviceID) != incarnation {
			return nil, errProposalControlUnavailable
		}
		var refusal *EnqueueRejected
		if errors.As(err, &refusal) && refusal.Code == RejectDeviceReplaced {
			return api.endProposal(ctx, p.Token, actiongate.StateRefused, a.Principal, nil, []string{string(refusal.Code)}, time.Now().UTC())
		}
		if err != nil {
			return nil, errProposalControlUnavailable
		}
	}
	// As in direct enqueue, gather remote evidence before opening the transaction and
	// validate it under the local policy and claim-floor locks before inserting.
	// Use the proposal's origin and proposer, independent of who approves it.
	const proposalClass = control.ClassOptimization
	effect := ControlEffect{Class: proposalClass, Kind: control.KindDirect, Writer: principalWriter(p.ProposerSub)}
	receipt, err := api.beginEnqueue(ctx, effect)
	if err != nil {
		return nil, errProposalControlUnavailable
	}
	if receipt != nil {
		ctx, receipt.incarnation = rdb.ObserveTenantIncarnation(ctx)
	}
	evidence := api.controlEvidenceFor(ctx, evidencePathProposal, []string{f.Intent.DeviceToken}, f.Intent.Command,
		effect, false, receipt)
	attrCtx := rdb.WithAgentAttribution(ctx, rdb.AgentAttribution{ClientID: p.ProposerClient, OnBehalfOf: p.ProposerSub, Proposal: p.Token})
	tenant, err := requireProposalTenant(ctx)
	if err != nil {
		return nil, err
	}
	var reasons []string
	reenableGeneration := 0
	decisionAsked := false
	var created *Command
	err = api.RDB.DB(attrCtx).Transaction(func(tx *gorm.DB) error {
		if err := actiongate.SetExecutionTimeouts(tx, 3*time.Second, 8*time.Second); err != nil {
			return err
		}
		var locked AgentProposal
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).Where("token = ?", p.Token).First(&locked).Error; err != nil {
			return actiongate.ExecutionLockError(err)
		}
		if locked.State != string(actiongate.StateProposed) || locked.Revision != p.Revision {
			return actiongate.ErrNotPending
		}
		now := time.Now().UTC()
		if !locked.ExpiresAt.After(now) {
			return errProposalExpired
		}
		lockedForm, err := verifyCommandProposal(&locked)
		if err != nil {
			return err
		}
		if !actiongate.DigestEqual(locked.Digest, p.Digest) {
			return ErrProposalDigestMismatch
		}
		p = &locked
		f = lockedForm
		if err := lockCommandCounters(tx, actiongate.Proposer{Tenant: tenant, Client: p.ProposerClient, Principal: p.ProposerSub}); err != nil {
			return err
		}
		if err := checkCommandExecutionBudgets(tx, p, api.agentNow()); err != nil {
			return err
		}
		if api.beforeFenceForTest != nil {
			if err := api.beforeFenceForTest(tx); err != nil {
				return err
			}
		}
		if err := rdb.ReadFenceIfEnforced(attrCtx, tx, tenant); err != nil {
			return err
		}
		if api.Replacement != nil {
			// The proposal pins the logical device but has no physical generation.
			// Take the original unit's gate before inserting any work.
			err := unitswap.AdmitResolved(tx, unitswap.ResolvedUnit{
				Tenant: tenant, DeviceID: uint(incarnation), Anchors: target.Anchors,
			})
			if errors.Is(err, unitswap.ErrBlocked) {
				reasons = []string{string(RejectDeviceReplaced)}
				return errRefusedAtCommitPoint
			}
			if err != nil {
				return errProposalControlUnavailable
			}
		}
		if api.KillFeed == nil || !api.KillFeed.Fresh(api.KillFeed.Now()) {
			return actiongate.ErrFenceUnavailable
		}
		state, err := fenceReadTx(tx)
		if err != nil {
			return err
		}
		if api.afterFenceForTest != nil {
			if err := api.afterFenceForTest(tx); err != nil {
				return err
			}
		}
		cmd := &Command{TokenReference: rdb.TokenReference{Token: p.EffectToken}, DeviceToken: f.Intent.DeviceToken, Name: f.Intent.Command, DeviceIncarnation: nullableIncarnation(incarnation), ScopeAnchors: rdb.Anchors(target.Anchors), Status: CommandQueued.String(), ExpiresAt: sql.NullTime{Time: cutoff, Valid: true}, CauseKind: sql.NullString{String: CauseKindProposal, Valid: true}, ProposalToken: sql.NullString{String: p.Token, Valid: true},
			// OPTIMIZATION, never derived from the approver: the effect is the agent's proposal.
			OriginClass:   originClassOf(proposalClass),
			ControlWriter: effect.writerValue(),
			ControlKind:   sql.NullString{String: string(effect.Kind), Valid: true}}
		stampControlEvidence(cmd, evidence)
		if f.Intent.PayloadPresent {
			payload := datatypes.JSON(append([]byte(nil), f.Intent.Payload...))
			cmd.Payload = &payload
		}
		prepared := []enqueueTarget{{Command: cmd, unit: unit, hold: target.Hold}}
		if _, err := api.admitEnqueue(tx, receipt, prepared, nil); err != nil {
			var refusal *EnqueueRejected
			if !errors.As(err, &refusal) {
				return errProposalControlUnavailable
			}
			raw, err := json.Marshal([]string{string(refusal.Code)})
			if err != nil {
				return err
			}
			now = time.Now().UTC()
			return actiongate.Transition(tx, &AgentProposal{}, p.Token, actiongate.StateProposed, actiongate.StateRefused, now,
				map[string]any{"decided_at": now, "decided_by": a.Principal, "reasons": datatypes.JSON(raw)})
		}
		cmd.QueuedTime = api.agentNow()
		created = cmd
		if err := markCommandEnqueue(tx, receipt, "direct", created.Token); err != nil {
			return errProposalControlUnavailable
		}
		if err := api.insertProposalCommandTx(attrCtx, tx, created); err != nil {
			return err
		}
		if err := api.bindCommandUnits(tx, prepared); err != nil {
			return err
		}
		raw, err := json.Marshal(next)
		if err != nil {
			return err
		}
		now = time.Now().UTC()
		if err := actiongate.Transition(tx, &AgentProposal{}, p.Token, actiongate.StateProposed, actiongate.StateExecuted, now, map[string]any{"decided_at": now, "decided_by": a.Principal, "executed_at": now, "result_ref": p.EffectToken, "approvals": datatypes.JSON(raw), "revision": p.Revision + 1, "required_approvals": required}); err != nil {
			return err
		}
		sid := ""
		if p.ProposerSid != nil {
			sid = *p.ProposerSid
		}
		fresh, err := actiongate.CommitPoint(ctx, tx, func(dctx context.Context) (actiongate.ExecutionDecision, error) {
			return api.AgentDecider.Execution(dctx, actiongate.ExecutionRequest{Command: f.Intent.Command, ProposalToken: p.Token, Kind: actiongate.KindCommandSend, Impact: p.Impact, TargetCount: 1, ProposerPrincipal: p.ProposerSub, ProposerClient: p.ProposerClient, ProposerSid: sid, Approvers: actiongate.Principals(next), ApproverSessions: actiongate.ApproverSessions(next)})
		})
		decisionAsked = !errors.Is(err, actiongate.ErrCommitPointSetup)
		if api.afterDecisionForTest != nil {
			if hookErr := api.afterDecisionForTest(tx); hookErr != nil {
				return hookErr
			}
		}
		// SQL-free tail. Refusals roll back and are recorded in a separate
		// transaction with a fresh erasure-fence read, exactly as alarms do.
		if err != nil {
			if errors.Is(err, actiongate.ErrCommitPointSetup) || errors.Is(err, auth.ErrForbidden) {
				return err
			}
			return actiongate.ErrPolicyUnavailable
		}
		reason := commandDecisionRefusal(fresh.Verdict, fresh.GroupRestriction, p.Impact, fresh.RequiredApprovals)
		if fresh.Verdict != actiongate.VerdictApprove || reason != "" {
			reasons = actiongate.PersistedReasons(fresh.Reasons)
			if reason != "" {
				reasons = append(reasons, reason)
			}
			return errRefusedAtCommitPoint
		}
		if !slices.Contains(fresh.ValidApprovers, a.Principal) {
			return errNotAnApprover
		}
		now2 := time.Now().UTC()
		if err := actiongate.CheckStepUp(a, fresh.StepUp, now2); err != nil {
			return err
		}
		if a.Principal == p.ProposerSub && (!fresh.AllowSelfConfirm || fresh.RequiredApprovals > 1 || p.Impact != "NORMAL") {
			return errSelfApproval
		}
		if fresh.RequiredApprovals < 1 || fresh.RequiredApprovals != required {
			return errConcurrentApproval
		}
		if actiongate.Tally(next, fresh.ValidApprovers, p.ProposerSub, fresh.RequiredApprovals, fresh.AllowSelfConfirm, fresh.StepUp, now2) < fresh.RequiredApprovals {
			return errConcurrentApproval
		}

		if !api.agentNow().Before(cutoff) {
			reasons = []string{"COMMAND_CUTOFF_PASSED"}
			return errRefusedAtCommitPoint
		}
		if !p.ExpiresAt.After(now2) {
			return errProposalExpired
		}
		if api.KillFeed == nil || !api.KillFeed.Fresh(api.KillFeed.Now()) {
			return actiongate.ErrFenceUnavailable
		}
		if err := fenceVerdictErr(state, fresh.ActuationGeneration); err != nil {
			if errors.Is(err, errFenceNeedsReenable) {
				reenableGeneration = fresh.ActuationGeneration
			}
			return err
		}
		return nil
	}, api.activationTx(api.RDB.DB(attrCtx))...)
	if rdb.IsIdleInTransactionTimeout(err) || (decisionAsked && actiongate.ConnectionLost(err)) {
		return nil, actiongate.ErrPolicyUnavailable
	}
	if errors.Is(err, errFenceNeedsReenable) {
		if retried {
			return nil, actiongate.ErrFenceClosed
		}
		if err := api.reenableFence(ctx, reenableGeneration); err != nil {
			return nil, err
		}
		return api.executeCommandProposalAttempt(ctx, a, p, next, required, true)
	}
	if errors.Is(err, errRefusedAtCommitPoint) {
		if slices.Contains(reasons, "COMMAND_CUTOFF_PASSED") {
			return api.refuseCommandCutoff(attrCtx, p, a.Principal)
		}
		return api.endProposal(attrCtx, p.Token, actiongate.StateRefused, a.Principal, nil, reasons, time.Now().UTC())
	}
	if err != nil {
		return nil, err
	}
	// Only the successful OUTER COMMIT permits a dispatch hint. Never nudge on
	// rollback, token collision, refusal, or a lost/ambiguous COMMIT response.
	if created != nil {
		api.nudgeDispatch(ctx, created)
		api.journalCommandEnqueue(ctx, receipt, created)
	}
	return api.AgentProposalByToken(ctx, p.Token, nil)
}

// insertProposalCommandTx deliberately uses a PLAIN Create. Direct enqueue's
// ON CONFLICT replay/adoption semantics would consume an unrelated effect token.
//
// A command already carrying this proposal's token, SOFT-DELETED ones included (gorm's
// default scope would hide those and let the insert run into the unique
// (tenant_id, proposal_token) index), means the proposal was already admitted: that is a
// terminal refusal, never a retryable error and never a second command. The caller holds
// the proposal's row lock, and only this path writes proposal_token, so the probe and the
// insert cannot be raced by another admission of the same proposal.
func (api *Api) insertProposalCommandTx(ctx context.Context, tx *gorm.DB, created *Command) error {
	if created.ProposalToken.Valid {
		var admitted int64
		if err := tx.Unscoped().Model(&Command{}).Where("proposal_token = ?", created.ProposalToken.String).Count(&admitted).Error; err != nil {
			return err
		}
		if admitted > 0 {
			return errProposalAlreadyAdmitted
		}
	}
	if err := api.checkUndeliveredCeiling(ctx, tx); err != nil {
		return err
	}
	err := tx.Create(created).Error
	if isUniqueViolation(err) {
		return actiongate.Refusal("TOKEN_IN_USE", "command token or proposal effect is already in use", false)
	}
	return err
}
func retryableCommandRefusal(code string) *actiongate.Error {
	e := actiongate.Refusal(code, "agent command execution budget is temporarily exhausted", false)
	e.Retryable = true
	return e
}
func checkCommandExecutionBudgets(tx *gorm.DB, p *AgentProposal, now time.Time) error {
	// ExecutionDecision has no actionsPerHour. Use only platform constants;
	// never carry a stale proposal-time policy allowance into execution.
	since := now.Add(-time.Hour)
	for _, limit := range []struct {
		column, value string
		cap           int
	}{{"proposer_client", p.ProposerClient, ExecutionsPerHourPerClient}, {"proposer_sub", p.ProposerSub, ExecutionsPerHourPerPrincipal}} {
		var count int64
		if err := tx.Model(&AgentProposal{}).Where("state = ? AND executed_at > ?", string(actiongate.StateExecuted), since).Where(limit.column+" = ?", limit.value).Count(&count).Error; err != nil {
			return err
		}
		if count >= int64(limit.cap) {
			return retryableCommandRefusal("EXECUTION_RATE_EXCEEDED")
		}
	}
	var count int64
	if err := tx.Model(&AgentProposal{}).Where("state = ? AND executed_at > ?", string(actiongate.StateExecuted), since).Count(&count).Error; err != nil {
		return err
	}
	if count >= TenantExecutionsPerHour {
		return retryableCommandRefusal("TENANT_EXECUTION_RATE_EXCEEDED")
	}
	return nil
}
