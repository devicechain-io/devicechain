// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"errors"
	"slices"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/rdb"
	w "github.com/devicechain-io/dc-microservice/solutionwire"
	"gorm.io/gorm"
)

type exportResult struct {
	rules         []exportRule
	file, refusal *string
}

type exportRule struct {
	rule   *model.DetectionRule
	reason w.ExportReason
}

func (e exportResult) Rules() []exportRule { return e.rules }
func (e exportResult) FileJson() *string   { return e.file }
func (e exportResult) Refusal() *string    { return e.refusal }
func (e exportRule) RuleToken() string     { return e.rule.Token }
func (e exportRule) Name() *string         { return nullStringPtr(e.rule.Name) }
func (e exportRule) Exportable() bool      { return e.reason == "" }
func (e exportRule) Reason() *string       { return optional(string(e.reason)) }

func (r *SchemaResolver) ExportAutomationPackage(ctx context.Context, args struct {
	ProfileToken, Label string
	Version, Revision   int32
	RuleTokens          []string
}) (*exportResult, error) {
	api := r.GetApi(ctx)
	if !api.AutomationPackages {
		return nil, model.AutomationPackagesRefusal(ctx, auth.DeviceRead)
	}
	src, err := api.AutomationPackageSource(ctx, args.ProfileToken, args.Version, args.RuleTokens)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &exportResult{refusal: optional("PROFILE_UNAVAILABLE")}, nil
	}
	if errors.As(err, new(*model.InvalidArgumentError)) {
		code := "INVALID_FILE"
		if len(args.RuleTokens) > w.MaxRules {
			code = "TOO_MANY"
		}
		return &exportResult{refusal: optional(code)}, nil
	}
	if err != nil {
		return nil, err
	}
	in := w.ExportRequest{VerdictsOnly: true} // Verdicts name no file.
	if len(args.RuleTokens) != 0 {
		in = w.ExportRequest{Label: args.Label, Revision: int(args.Revision)}
	}
	for _, m := range src.Metrics {
		in.Metrics = append(in.Metrics, w.SourceMetric{Key: m.MetricKey, DataType: m.DataType, Unit: m.Unit.String, Calculated: m.Calculated()})
	}
	out := &exportResult{}
	for batch := range slices.Chunk(src.Rules, w.MaxRules) {
		in.Rules = nil
		for _, rule := range batch {
			in.Rules = append(in.Rules, w.SourceRule{Name: rule.Name.String, Definition: rule.Definition, Enabled: rule.Enabled, GroupScoped: rule.GroupScoped()})
		}
		res := api.PackageClient.Export(ctx, in)
		if res.Refusal != "" && len(res.Reasons) == 0 {
			return &exportResult{refusal: optional(string(res.Refusal))}, nil
		}
		if len(res.Reasons) != len(batch) || (!in.VerdictsOnly && res.Refusal == "" && res.FileJSON == "") {
			return &exportResult{refusal: optional("CHECK_UNAVAILABLE")}, nil
		}
		for i, rule := range batch {
			out.rules = append(out.rules, exportRule{rule, res.Reasons[i]})
		}
		out.refusal = optional(string(res.Refusal))
		if !in.VerdictsOnly && res.Refusal == "" {
			out.file = optional(res.FileJSON)
		}
	}
	return out, nil
}

type packageChoices struct {
	ProfileToken *string
	Metrics      []struct{ PackageKey, MetricKey string }
	Rules        []struct{ AlarmKey, RuleToken string }
}

type planArgs struct {
	PackageJson string
	Bindings    packageChoices
}

type packageReview struct {
	answer w.PlanAnswer
	alarms []alarmPlan
}

type alarmPlan struct {
	p      w.RulePlan
	change *model.PackageChange
}

func (r *SchemaResolver) PlanAutomationPackage(ctx context.Context, args planArgs) (*packageReview, error) {
	api := r.GetApi(ctx)
	if !api.AutomationPackages {
		return nil, model.AutomationPackagesRefusal(ctx, auth.DeviceRead)
	}
	b := w.PackageBindings{Metrics: map[string]string{}, Tokens: map[string]string{}}
	if args.Bindings.ProfileToken != nil {
		b.Profile = *args.Bindings.ProfileToken
	}
	var over w.Refusal
	switch {
	case len(args.PackageJson) > w.MaxFileBytes:
		over = "TOO_LARGE"
	case len(args.Bindings.Metrics) > w.MaxMetrics || len(args.Bindings.Rules) > w.MaxRules:
		over = "TOO_MANY"
	}
	if over != "" {
		b.Profile = "" // Check the caller's rights, but read nothing.
	}
	target, err := api.AutomationPackageTarget(ctx, b.Profile)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &packageReview{answer: w.PlanAnswer{Refusal: "PROFILE_UNAVAILABLE"}}, nil
	}
	if err != nil {
		return nil, err
	}
	if over != "" {
		return &packageReview{answer: w.PlanAnswer{Refusal: over}}, nil
	}
	for _, m := range args.Bindings.Metrics {
		b.Metrics[m.PackageKey] = m.MetricKey
	}
	for _, rule := range args.Bindings.Rules {
		b.Tokens[rule.AlarmKey] = rule.RuleToken
	}
	if len(b.Metrics) != len(args.Bindings.Metrics) || len(b.Tokens) != len(args.Bindings.Rules) {
		return &packageReview{answer: w.PlanAnswer{Refusal: "INVALID_FILE"}}, nil
	}
	out := &packageReview{answer: api.PackageClient.Plan(ctx, w.PlanRequest{PackageJSON: args.PackageJson, Bindings: b, Target: target.Snapshot(b.Tokens)})}
	if out.answer.Refusal != "" {
		return out, nil
	}
	for _, p := range out.answer.Alarms {
		if p.Alarm.Threshold == nil || (p.Create != nil && (target == nil || p.Measurement != b.Metrics[p.Alarm.Metric] || p.Create.Token != b.Tokens[p.Alarm.Key])) {
			return &packageReview{answer: w.PlanAnswer{Refusal: "CHECK_UNAVAILABLE"}}, nil
		}
		if target != nil && target.RuleLimit {
			p.Refusals = append(p.Refusals, "RULE_LIMIT")
		}
		a := alarmPlan{p: p}
		if p.Create != nil && len(p.Missing) == 0 && len(p.Refusals) == 0 {
			a.change, err = target.Change(args.PackageJson, p)
			if err != nil {
				return nil, err
			}
		}
		out.alarms = append(out.alarms, a)
	}
	return out, nil
}

type appliedRule struct {
	profile string
	result  *model.PackageResult
}

func (r *SchemaResolver) ApplyAutomationPackageRule(ctx context.Context, args struct {
	RequestId, PackageJson, AlarmKey, ReviewedDigest string
	Bindings                                         packageChoices
}) (*appliedRule, error) {
	api := r.GetApi(ctx)
	if !api.AutomationPackages {
		return nil, model.AutomationPackagesRefusal(ctx, auth.DeviceWrite)
	}
	profile := ""
	if args.Bindings.ProfileToken != nil {
		profile = *args.Bindings.ProfileToken
	}
	prior, err := api.ReplayPackageRule(ctx, args.RequestId, args.PackageJson, args.ReviewedDigest, profile)
	if err != nil || prior != nil {
		return &appliedRule{profile, prior}, err
	}
	plan, err := r.PlanAutomationPackage(ctx, planArgs{args.PackageJson, args.Bindings})
	if err != nil {
		return nil, err
	}
	switch code := string(plan.answer.Refusal); code {
	case "UPGRADE_IN_PROGRESS", "BUSY", "CHECK_UNAVAILABLE":
		return nil, actiongate.Refusal(code, code, false)
	}
	for _, alarm := range plan.alarms {
		change := alarm.change
		if alarm.AlarmKey() == args.AlarmKey && change != nil && actiongate.DigestEqual(change.Reviewed, args.ReviewedDigest) {
			result, err := api.ApplyPackageRule(ctx, args.RequestId, *change)
			if errors.As(err, new(*rdb.StaleWriteError)) || errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, model.ErrPackageRequestChanged
			}
			return &appliedRule{profile, result}, err
		}
	}
	return nil, model.ErrPackageRequestChanged
}

func (a appliedRule) ProfileToken() string { return a.profile }
func (a appliedRule) RuleToken() string    { return a.result.EntityToken }
func (a appliedRule) Replayed() bool       { return a.result.Replayed }
func (a appliedRule) Drifted() bool        { return a.result.Drifted }

type packageMetric struct{ m w.Reading }
type packageCheck struct{ c w.Check }

func (r packageReview) Label() *string { return optional(r.answer.Label) }
func (r packageReview) Revision() *int32 {
	if r.answer.Refusal != "" {
		return nil
	}
	return new(int32(r.answer.Revision))
}
func (r packageReview) Refusal() *string    { return optional(string(r.answer.Refusal)) }
func (r packageReview) Alarms() []alarmPlan { return r.alarms }
func (r packageReview) Metrics() (out []packageMetric) {
	for _, m := range r.answer.Metrics {
		out = append(out, packageMetric{m})
	}
	return out
}
func (m packageMetric) Key() string              { return m.m.Key }
func (m packageMetric) Unit() string             { return m.m.Unit }
func (m packageMetric) DataType() string         { return m.m.DataType }
func (a alarmPlan) AlarmKey() string             { return a.p.Alarm.Key }
func (a alarmPlan) Metric() string               { return a.p.Alarm.Metric }
func (a alarmPlan) Op() string                   { return a.p.Alarm.Op }
func (a alarmPlan) Threshold() float64           { return *a.p.Alarm.Threshold }
func (a alarmPlan) ForSeconds() int32            { return int32(a.p.Alarm.ForSeconds) }
func (a alarmPlan) Severity() string             { return a.p.Alarm.Severity }
func (a alarmPlan) BoundMetric() *string         { return optional(a.p.Measurement) }
func (a alarmPlan) Missing() []w.Missing         { return a.p.Missing }
func (a alarmPlan) Refusals() []w.RuleRefusal    { return a.p.Refusals }
func (a alarmPlan) ExistingRuleTokens() []string { return a.p.Existing }
func (a alarmPlan) AlreadyPresent() bool         { return a.p.Identical }
func (a alarmPlan) Checks() (out []packageCheck) {
	for _, c := range a.p.Checks {
		out = append(out, packageCheck{c})
	}
	return out
}
func (a alarmPlan) ProposedDefinition() *string {
	if a.change == nil {
		return nil
	}
	return new(string(a.change.Rule.Definition))
}
func (a alarmPlan) ReviewedDigest() *string {
	if a.change == nil {
		return nil
	}
	return &a.change.Reviewed
}
func (c packageCheck) Expect() string { return c.c.Expect }
func (c packageCheck) Value() float64 { return c.c.Value }
func (c packageCheck) Seconds() int32 { return int32(c.c.Seconds) }
func (c packageCheck) Passed() bool   { return c.c.Passed }
