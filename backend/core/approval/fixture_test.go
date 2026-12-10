// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package approval

import (
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/ledger"
)

var t0 = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

func i64(v int64) *int64            { return &v }
func str(v string) *string          { return &v }
func at(d time.Duration) *time.Time { x := t0.Add(d); return &x }
func intp(v int) *int               { return &v }

// stepTerms is a valid EXECUTOR_STEP envelope: one routine upgrade of one instance.
func stepTerms() Terms {
	return Terms{
		Token:          "env-1",
		Tenant:         "provider-a",
		Area:           "fleet-manager",
		Kind:           KindExecutorStep,
		Version:        1,
		Subject:        Subject{Ref: "op-123/step-1", Digest: "sha256:aa"},
		Proposer:       Proposer{Principal: "ada@example.com", Class: ProposerPerson},
		Impact:         ImpactRoutine,
		OriginClassMax: control.ClassManual,
		Scope: Scope{
			Target: Target{Kind: TargetSingle, Ref: "instance/prod-1"},
			Count:  1,
			Points: []string{"release"},
		},
		Bounds: Bounds{
			Kinds:                []string{"instance.upgrade"},
			Values:               map[string]ValueBound{"release": {Enum: []string{"1.16.0"}}},
			Safety:               ledger.Safety{SettleDeadlineSeconds: 600},
			MaxLinesPerOperation: 1,
			MaxOperationsOpen:    1,
		},
		Expiry: Expiry{
			RequestedAt: t0,
			ApproveBy:   t0.Add(24 * time.Hour),
			ExpiresAt:   t0.Add(24 * time.Hour),
		},
		Approvers: Approvers{
			Required:            1,
			Authorities:         []string{"cluster:approve"},
			StepUpMaxAgeSeconds: 300,
			SelfRule:            SelfNever,
			Policy:              Policy{Source: "platform", Version: "1"},
		},
		Conditions: []Condition{{Name: "enrollment-verified", MaxAgeSeconds: 60}},
		Evidence:   Evidence{Required: []string{"plan"}, ShownDigest: "sha256:bb"},
	}
}

// intentTerms is a valid STANDING envelope over 50 devices.
func intentTerms() Terms {
	t := stepTerms()
	t.Kind = KindIntentStanding
	t.Area = "device-management"
	t.Subject = Subject{Ref: "lights@4", Digest: "sha256:cc"}
	t.OriginClassMax = control.ClassSchedule
	t.Scope = Scope{
		Target:     Target{Kind: TargetGroup, Ref: "lobby@3", MemberDigest: "sha256:dd"},
		Count:      50,
		MaxDevices: 50,
		Points:     []string{"brightness", "mode"},
	}
	t.Bounds = Bounds{
		Kinds: []string{"config.set"},
		Values: map[string]ValueBound{
			"brightness": {Min: str("0"), Max: str("80.5")},
			"mode":       {Enum: []string{"auto", "night"}},
		},
		Safety:               ledger.Safety{MaxPostsPerSecond: i64(50), SettleDeadlineSeconds: 900},
		MaxLinesPerOperation: 50,
		MaxOperationsOpen:    2,
	}
	t.Rate = &Rate{PeriodSeconds: 3600, MaxLinesPerPeriod: i64(500), MaxOperationsPerPeriod: i64(10)}
	t.Expiry.ExpiresAt = t0.Add(30 * 24 * time.Hour)
	t.Approvers.StepUpMaxAgeSeconds = 900
	t.Approvers.Authorities = []string{"intent:approve"}
	return t
}

// approvalBy is a valid approval by principal, given at t0+d, with a second factor a minute
// earlier.
func approvalBy(principal, sid string, d time.Duration) Approval {
	return Approval{Principal: principal, Class: ProposerPerson, Sid: sid, Incarnation: "inc-" + principal,
		StepUpAt: at(d - time.Minute), At: t0.Add(d)}
}

// allYes answers every approval and condition of env as standing, observed at obs.
func allYes(env Envelope, obs time.Time, lease time.Time) Answers {
	a := Answers{Approvers: map[ApproverKey]Truth{}, Grantee: Yes, FenceOpen: Yes, TargetsInScope: Yes,
		Conditions: map[string]ConditionAnswer{}, LeaseDeadline: lease}
	for _, ap := range env.Approvals {
		a.Approvers[ApproverKey{ap.Principal, ap.Sid}] = Yes
	}
	for _, c := range env.Terms.Conditions {
		a.Conditions[c.Name] = ConditionAnswer{Holds: Yes, ObservedAt: obs}
	}
	return a
}

// evaluate stamps every approval that names no terms digest with the digest of env's terms, as an
// area does when it records an approval, then evaluates.
func evaluate(env Envelope, req Request, ans Answers, now time.Time) Decision {
	if d, err := Digest(env.Terms); err == nil {
		env.Approvals = append([]Approval(nil), env.Approvals...)
		for i := range env.Approvals {
			if env.Approvals[i].TermsDigest == "" {
				env.Approvals[i].TermsDigest = d
			}
		}
	}
	return Evaluate(env, req, ans, now)
}

func devices(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("d%03d", i)
	}
	return out
}

func stepRequest() Request {
	return Request{EffectKind: "instance.upgrade", OriginClass: control.ClassManual, Lines: 1,
		Targets: []string{"instance/prod-1"},
		Values:  map[string]string{"release": "1.16.0"}, OpenOperations: 1}
}
