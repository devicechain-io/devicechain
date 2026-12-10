// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package stepapproval is the approval rule for one provider-console executor step: the request to
// run one InstanceOperation action against one instance. It builds the step's approval terms on
// core/approval and evaluates them with the fleet manager's effective settings.
//
// The rule, in the terms core/approval enforces:
//
//   - One approver, independent of the requester, with a second factor no older than the effective
//     step-up age (at most five minutes). A DESTRUCTIVE action (teardown, restore) needs two.
//   - A sole administrator may approve their own non-destructive step after the one-hour cooling-off
//     period and a typed confirmation, and only while user-management counts exactly one eligible
//     approver. A destructive step is never self-approved.
//   - Each approval stands for the effective approval expiry after it is given (at most thirty
//     minutes) and is consumed by one step. A request waits at most the effective approval wait.
//
// Unserved: nothing here is part of a covered interface. The authority names are internal until the
// provider API serves an approval.
package stepapproval

import (
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/approval"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/ledger"

	"github.com/devicechain-io/dc-fleet/settings"
)

// Area is the area that owns executor-step approvals.
const Area = "fleet-manager"

// Action is the InstanceOperation action a step runs.
type Action string

const (
	ActionBootstrap  Action = "Bootstrap"
	ActionUpgrade    Action = "Upgrade"
	ActionAreaChange Action = "AreaChange"
	ActionRestore    Action = "Restore"
	ActionTeardown   Action = "Teardown"
)

// Authorities a step's approvers must hold, by impact.
const (
	AuthorityApprove            = "operations:approve"
	AuthorityApproveDestructive = "operations:approve-destructive"
)

// stepSettleDeadline is how long a step's executor has to reach a terminal verdict once it starts.
// It fills core/approval's settle deadline; the step's driver enforces it.
const stepSettleDeadline = 2 * time.Hour

// impact is the action's impact. An action this build does not know has none, and is refused.
func (a Action) impact() (approval.Impact, bool) {
	switch a {
	case ActionBootstrap, ActionUpgrade, ActionAreaChange:
		return approval.ImpactRoutine, true
	case ActionRestore, ActionTeardown:
		return approval.ImpactDestructive, true
	}
	return "", false
}

// effectKind is the approved effect kind for the action, for example "instance.upgrade".
func (a Action) effectKind() string { return "instance." + string(a) }

// Step is one executor step awaiting approval.
type Step struct {
	// Project is the provider project the step belongs to.
	Project string
	// Token and Version identify the approval envelope.
	Token   string
	Version int64
	// Operation and Ordinal name the step within its operation.
	Operation string
	Ordinal   int
	Action    Action
	// Instance names the target instance, by its UID-bearing reference.
	Instance string
	// PlanDigest is the digest of the reviewed plan the step executes; ShownDigest is the digest of
	// what approvers were shown.
	PlanDigest  string
	ShownDigest string
	// Requester is the sign-in name of the person who requested the step.
	Requester   string
	RequestedAt time.Time
}

// Terms builds the step's approval terms under the effective settings. A step with an unknown
// action, or missing any identity, is refused.
func Terms(s Step, eff settings.Effective) (approval.Terms, error) {
	impact, ok := s.Action.impact()
	if !ok {
		return approval.Terms{}, fmt.Errorf("stepapproval: unknown action %q", s.Action)
	}
	if s.Operation == "" || s.Ordinal < 1 {
		return approval.Terms{}, fmt.Errorf("stepapproval: a step needs an operation and a positive ordinal")
	}
	required, authority, self := 1, AuthorityApprove, approval.SelfSoleAdminCoolingOff
	if impact == approval.ImpactDestructive {
		required, authority, self = 2, AuthorityApproveDestructive, approval.SelfNever
	}
	approveBy := s.RequestedAt.Add(eff.Get(settings.ApprovalWaitMax))
	t := approval.Terms{
		Token:          s.Token,
		Tenant:         s.Project,
		Area:           Area,
		Kind:           approval.KindExecutorStep,
		Version:        s.Version,
		Subject:        approval.Subject{Ref: fmt.Sprintf("%s/%d", s.Operation, s.Ordinal), Digest: s.PlanDigest},
		Proposer:       approval.Proposer{Principal: s.Requester, Class: approval.ProposerPerson},
		Impact:         impact,
		OriginClassMax: control.ClassManual,
		Scope: approval.Scope{
			Target: approval.Target{Kind: approval.TargetSingle, Ref: s.Instance},
			Count:  1,
		},
		Bounds: approval.Bounds{
			Kinds:                []string{s.Action.effectKind()},
			Safety:               ledger.Safety{SettleDeadlineSeconds: int64(stepSettleDeadline / time.Second)},
			MaxLinesPerOperation: 1,
			MaxOperationsOpen:    1,
		},
		Expiry: approval.Expiry{
			RequestedAt: s.RequestedAt,
			ApproveBy:   approveBy,
			// An approval given at the last moment still gets its whole life.
			ExpiresAt: approveBy.Add(eff.Get(settings.ApprovalExpiry)),
		},
		Approvers: approval.Approvers{
			Required:            required,
			Authorities:         []string{authority},
			StepUpMaxAgeSeconds: int64(eff.Get(settings.StepUpMaxAge) / time.Second),
			SelfRule:            self,
			Policy:              approval.Policy{Source: Area, Version: "1"},
		},
		Evidence: approval.Evidence{Required: []string{"plan"}, ShownDigest: s.ShownDigest},
	}
	if err := approval.Validate(t); err != nil {
		return approval.Terms{}, err
	}
	return t, nil
}

// Evaluate decides whether the step env approves may start now against instance, the instance the
// step is about to act on; anything but the approved instance is refused. It is core/approval's Evaluate,
// with each approval standing only for the effective approval expiry after it is given (core's
// own executor-step life is the ceiling), and the admission's deadline no later than the end of
// any live approval on the envelope. That bound may be earlier than the approvals actually counted
// need, never later.
func Evaluate(env approval.Envelope, instance string, ans approval.Answers, eff settings.Effective, now time.Time) approval.Decision {
	life := eff.Get(settings.ApprovalExpiry)
	live := env
	live.Approvals = nil
	var ends []time.Time
	for _, a := range env.Approvals {
		if end := a.At.Add(life); now.Before(end) {
			live.Approvals = append(live.Approvals, a)
			ends = append(ends, end)
		}
	}
	if env.Terms.Kind != approval.KindExecutorStep || env.Terms.Area != Area || len(env.Terms.Bounds.Kinds) != 1 {
		return approval.Decision{Outcome: approval.Refuse, Code: approval.CodeInvalidEnvelope,
			Detail: "not an executor-step approval of exactly one action"}
	}
	req := approval.Request{
		EffectKind:     env.Terms.Bounds.Kinds[0],
		OriginClass:    control.ClassManual,
		Lines:          1,
		Targets:        []string{instance},
		OpenOperations: 1,
	}
	d := approval.Evaluate(live, req, ans, now)
	if d.Outcome != approval.Admit {
		return d
	}
	for _, end := range ends {
		if end.Before(d.Deadline) {
			d.Deadline = end
		}
	}
	return d
}
