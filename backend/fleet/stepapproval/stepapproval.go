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
	"strings"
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

// approvers is how many approvers an impact needs, the authority they hold and the self rule.
func approvers(impact approval.Impact) (int, string, approval.SelfRule) {
	if impact == approval.ImpactDestructive {
		return 2, AuthorityApproveDestructive, approval.SelfNever
	}
	return 1, AuthorityApprove, approval.SelfSoleAdminCoolingOff
}

// RequiredAuthority returns the authority required for the action, or false for an unknown action.
func (a Action) RequiredAuthority() (string, bool) {
	impact, ok := a.impact()
	if !ok {
		return "", false
	}
	_, authority, _ := approvers(impact)
	return authority, true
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
	required, authority, self := approvers(impact)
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
// step is about to act on; anything but the approved instance is refused. The envelope must be one
// this rule would have built: one known action, that action's impact and approvers, and exactly one
// instance. A digest-valid envelope that claims a weaker rule is refused, not trusted.
//
// It is then core/approval's Evaluate over the approvals that stand under the effective settings
// now (see live): the terms carry settings-derived values, and the stricter of those and the
// effective settings is what applies, so neither terms written under looser settings nor settings
// relaxed since revive an approval. The admission's deadline is no later than the end of any live
// approval on the envelope. That bound may be earlier than the approvals actually counted need,
// never later.
func Evaluate(env approval.Envelope, instance string, ans approval.Answers, eff settings.Effective, now time.Time) approval.Decision {
	if detail := ruleMismatch(env.Terms); detail != "" {
		return approval.Decision{Outcome: approval.Refuse, Code: approval.CodeInvalidEnvelope, Detail: detail}
	}
	live, ends := live(env, eff, now)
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

// Counted returns the approvals an admission by Evaluate rests on, the same envelope, answers,
// settings and time given: core/approval's Counted over the approvals that stand under the
// effective settings. A caller that records or consumes approvals records and consumes these.
func Counted(env approval.Envelope, ans approval.Answers, eff settings.Effective, now time.Time) []approval.Approval {
	if ruleMismatch(env.Terms) != "" {
		return nil
	}
	live, _ := live(env, eff, now)
	return approval.Counted(live, ans, now)
}

// live is env with only the approvals that stand under the effective settings at now, and when
// each one ends. An approval stands for the shorter of the approval life recorded in the terms and
// the effective one, was given within the effective approval wait of the request, and rests on a
// second factor no older than the effective step-up age when it was given. Core checks the same
// against the values the terms record; these are the effective settings, which a project may
// have tightened since, and which a caller's terms cannot loosen.
func live(env approval.Envelope, eff settings.Effective, now time.Time) (approval.Envelope, []time.Time) {
	life := eff.Get(settings.ApprovalExpiry)
	if recorded := env.Terms.Expiry.ExpiresAt.Sub(env.Terms.Expiry.ApproveBy); recorded < life {
		life = recorded
	}
	approveBy := env.Terms.Expiry.RequestedAt.Add(eff.Get(settings.ApprovalWaitMax))
	stepUpAge := eff.Get(settings.StepUpMaxAge)
	out := env
	out.Approvals = nil
	var ends []time.Time
	for _, a := range env.Approvals {
		if a.At.After(approveBy) || (a.StepUpAt != nil && a.At.Sub(*a.StepUpAt) > stepUpAge) {
			continue
		}
		if end := a.At.Add(life); now.Before(end) {
			out.Approvals = append(out.Approvals, a)
			ends = append(ends, end)
		}
	}
	return out, ends
}

// ruleMismatch names the first way t differs from the terms this rule builds, or returns "" when
// it is one. The settings-derived fields (expiry, step-up age) are bounded by core's floors and
// by the approval life above; everything the rule fixes is checked here.
func ruleMismatch(t approval.Terms) string {
	if t.Kind != approval.KindExecutorStep || t.Area != Area || len(t.Bounds.Kinds) != 1 {
		return "not an executor-step approval of exactly one action"
	}
	action := Action(strings.TrimPrefix(t.Bounds.Kinds[0], "instance."))
	impact, ok := action.impact()
	if !ok || action.effectKind() != t.Bounds.Kinds[0] {
		return fmt.Sprintf("effect kind %q is not a known step action", t.Bounds.Kinds[0])
	}
	required, authority, self := approvers(impact)
	a := t.Approvers
	switch {
	case t.Impact != impact:
		return fmt.Sprintf("impact %s is not %s's %s", t.Impact, action, impact)
	case a.Required != required || a.SelfRule != self || len(a.Authorities) != 1 || a.Authorities[0] != authority:
		return fmt.Sprintf("approvers are not the rule's for %s", action)
	case t.OriginClassMax != control.ClassManual:
		// The proposer class is not checked: core lets only a person hold the sole-admin rule, and a
		// destructive step's two independent approvers stand whoever proposed it.
		return fmt.Sprintf("origin class %s is not the rule's", t.OriginClassMax)
	case t.Scope.Target.Kind != approval.TargetSingle || t.Scope.Target.Ref == "" ||
		len(t.Scope.Target.Members) != 0 || t.Scope.Count != 1:
		return "the scope is not exactly one instance"
	case t.Bounds.MaxLinesPerOperation != 1 || t.Bounds.MaxOperationsOpen != 1:
		return "the bounds are not one step"
	}
	return ""
}
