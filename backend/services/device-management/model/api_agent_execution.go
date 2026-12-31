// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	lockTimeout      = 3 * time.Second
	statementTimeout = 8 * time.Second
)

// executeAlarmProposal consumes the final approval and its effects atomically. willRetry says the
// caller decides again on NOT_PENDING (another decision moved the row first); that attempt is not
// an execution and is not counted, so a final approval is counted once, by the attempt that ends it.
func (api *Api) executeAlarmProposal(ctx context.Context, approver actiongate.Approver, p *AgentProposal, next []actiongate.Approval, preRequired int, willRetry bool) (result *AgentProposal, resultErr error) {
	started := time.Now()
	// committed is the outcome once it is durable, so a failed read-back after COMMIT is not
	// counted as an execution that could not complete.
	var committed string
	defer func() {
		if willRetry && committed == "" && errors.Is(resultErr, actiongate.ErrNotPending) {
			return
		}
		res := committed
		if res == "" {
			res = executionResult(result, resultErr)
		}
		api.AgentMetrics.execution(actiongate.Kind(p.Kind), res, time.Since(started))
	}()
	return api.executeAlarmProposalAttempt(ctx, approver, p, next, preRequired, false, &committed)
}

func (api *Api) executeAlarmProposalAttempt(ctx context.Context, approver actiongate.Approver, p *AgentProposal, next []actiongate.Approval, preRequired int, retried bool, committed *string) (*AgentProposal, error) {
	attrCtx := rdb.WithAgentAttribution(ctx, rdb.AgentAttribution{ClientID: p.ProposerClient, OnBehalfOf: p.ProposerSub, Proposal: p.Token})
	reenableGeneration := 0
	dependencyRefused := false
	decisionAsked := false
	err := api.RDB.DB(attrCtx).Transaction(func(tx *gorm.DB) error {
		if err := actiongate.SetExecutionTimeouts(tx, lockTimeout, statementTimeout); err != nil {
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
		p = &locked
		// Take all locks first and run every statement before the commit-point decision.
		// The tail rule requires no SQL after that decision, only in-memory checks until COMMIT.
		// ReadFenceIfEnforced explicitly reads the erasure fence before effects: their fence
		// read is memoised for this transaction, so this makes the order explicit and fails
		// closed before any effect is written. A commit-point refusal rolls everything back
		// and is recorded in a separate transaction, keeping the tail SQL-free and reading
		// the erasure fence afresh. A refusal written here would reuse the earlier clear memo.
		var targets []string
		var payload alarmProposalPayload
		var dependencies map[string]map[string]string
		if err := json.Unmarshal(p.TargetSet, &targets); err != nil {
			return err
		}
		if len(targets) == 0 {
			return errors.New("alarm proposal has no stored targets")
		}
		seen := map[string]bool{}
		for _, token := range targets {
			if token == "" || seen[token] {
				return errors.New("invalid stored alarm target set")
			}
			seen[token] = true
		}
		if err := json.Unmarshal(p.Payload, &payload); err != nil {
			return err
		}
		if payload.Action.kind() == "" || string(payload.Action.kind()) != p.Kind {
			return fmt.Errorf("unimplemented alarm proposal action %q", payload.Action)
		}
		if err := json.Unmarshal(p.Dependencies, &dependencies); err != nil {
			return err
		}
		if dependencies == nil {
			return errors.New("missing stored alarm dependencies")
		}
		raised, ok := dependencies[proposalDependencyRaisedTimes]
		if !ok || raised == nil {
			return errors.New("missing stored raisedTimes")
		}
		byToken := map[string]*Alarm{}
		// Sort a copy so every execution locks in global token order, across chunks too.
		lockTargets := slices.Clone(targets)
		sort.Strings(lockTargets)
		for start := 0; start < len(lockTargets); start += rdb.MaxLookupKeys {
			var alarms []*Alarm
			end := min(start+rdb.MaxLookupKeys, len(lockTargets))
			if err := rdb.FindByKeys(tx.Clauses(clause.Locking{Strength: "UPDATE"}).Order("token"), &alarms, "token", lockTargets[start:end]); err != nil {
				return actiongate.ExecutionLockError(err)
			}
			for _, alarm := range alarms {
				byToken[alarm.Token] = alarm
			}
		}
		refuse := func(reasons []string) error {
			raw, err := json.Marshal(actiongate.PersistedReasons(reasons))
			if err != nil {
				return err
			}
			return actiongate.Transition(tx, &AgentProposal{}, p.Token, actiongate.StateProposed, actiongate.StateRefused, now,
				map[string]any{"decided_at": now, "decided_by": approver.Principal, "reasons": datatypes.JSON(raw)})
		}

		// Compare every locked row before the first effect. A legacy proposal
		// has no occurrences and cannot prove which cycle was reviewed.
		changed := len(payload.Occurrences) != len(targets) || len(raised) != len(targets) || len(byToken) != len(targets)
		for _, token := range targets {
			alarm := byToken[token]
			if alarm == nil || raised[token] != alarm.RaisedTime.UTC().Format(time.RFC3339Nano) ||
				payload.Occurrences[token] != occurrenceOfAlarm(alarm) {
				changed = true
			}
		}
		if changed {
			dependencyRefused = true
			return refuse([]string{actiongate.ReasonDependencyChanged})
		}
		if api.beforeFenceForTest != nil {
			if err := api.beforeFenceForTest(tx); err != nil {
				return err
			}
		}
		tenant, ok := core.TenantFromContext(ctx)
		if !ok || tenant == "" {
			return errors.New("agent execution requires tenant context")
		}
		if err := rdb.ReadFenceIfEnforced(attrCtx, tx, tenant); err != nil {
			return err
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
		for _, token := range targets {
			var ev *AlarmStateChangeEvent
			switch payload.Action {
			case AlarmProposalAck:
				ev, err = ackAlarmTx(ctx, tx, byToken[token], &approver.Principal)
			case AlarmProposalClear:
				ev, err = clearAlarmTx(ctx, tx, byToken[token])
			}
			if err != nil {
				return err
			}
			if ev != nil {
				if err := queueAgentEffect(tx, p.Token, ev); err != nil {
					return err
				}
			}
		}
		now = time.Now().UTC()
		set, err := p.ExecutedSet(approver, next, preRequired, p.EffectToken, now)
		if err != nil {
			return err
		}
		if err := actiongate.Transition(tx, &AgentProposal{}, p.Token, actiongate.StateProposed, actiongate.StateExecuted, now, set); err != nil {
			return err
		}
		fresh, err := actiongate.CommitPoint(ctx, tx, func(dctx context.Context) (actiongate.ExecutionDecision, error) {
			return api.AgentDecider.Execution(dctx, p.ExecutionQuestion(actiongate.Principals(next), actiongate.ApproverSessions(next)))
		})
		decisionAsked = !errors.Is(err, actiongate.ErrCommitPointSetup)
		if api.afterDecisionForTest != nil {
			if hookErr := api.afterDecisionForTest(tx); hookErr != nil {
				return hookErr
			}
		}
		// SQL-free tail: no transaction operations may follow the commit-point decision.
		if err != nil {
			if errors.Is(err, actiongate.ErrCommitPointSetup) || errors.Is(err, auth.ErrForbidden) {
				return err
			}
			return actiongate.ErrPolicyUnavailable
		}
		if err := p.CheckFinal(fresh, approver, next, preRequired, time.Now().UTC()); err != nil {
			return err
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
	})
	// Postgres terminated the idle transaction before the decision could commit.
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
		return api.executeAlarmProposalAttempt(ctx, approver, p, next, preRequired, true, committed)
	}
	var refused *actiongate.RefusedByPolicy
	if errors.As(err, &refused) {
		ended, err := api.agentBook().End(attrCtx, p.Token, actiongate.StateRefused, approver.Principal, nil, refused.Reasons, time.Now().UTC())
		if err == nil {
			*committed = "policy_refused"
		}
		return ended, err
	}
	if err != nil {
		return nil, err
	}
	if dependencyRefused {
		*committed = "dependency_changed"
	} else {
		*committed = "executed"
	}
	return api.AgentProposalByToken(ctx, p.Token, nil)
}
