// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package solution

import (
	"context"
	"reflect"
	"time"

	"github.com/devicechain-io/dc-event-processing/internal/rules"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/solutionwire"
)

type rulePlan struct {
	*solutionwire.RulePlan
	required Metric
	bound    Alarm
}

// PlanPackage compares the file with one snapshot supplied by device-management.
// The caller's authenticated context alone determines the evaluation tenant.
func PlanPackage(ctx context.Context, in solutionwire.PlanRequest, lateness time.Duration) solutionwire.PlanAnswer {
	tenant, ok := core.TenantFromContext(ctx)
	b, t := in.Bindings, in.Target
	if len(b.Metrics) > solutionwire.MaxMetrics || len(b.Tokens) > solutionwire.MaxRules {
		return solutionwire.PlanAnswer{Refusal: CodeTooMany}
	}
	file, refusal := CompilePackage(in.PackageJSON)
	if refusal != "" {
		return solutionwire.PlanAnswer{Refusal: refusal}
	}
	if !ok || tenant == "" || (b.Profile != "" && !validTarget(t, tenant, b.Profile)) {
		return solutionwire.PlanAnswer{Refusal: "PROFILE_UNAVAILABLE"}
	}
	out := solutionwire.PlanAnswer{Label: file.Recipe.Name, Revision: file.Revision, Metrics: file.Recipe.Metrics}
	inputs := map[string]Metric{}
	for _, m := range out.Metrics {
		inputs[m.Key] = m
	}
	for _, a := range file.Recipe.Alarms {
		p := rulePlan{&solutionwire.RulePlan{Alarm: solutionwire.Alarm(a), Measurement: b.Metrics[a.Metric]}, inputs[a.Metric], a}
		token := b.Tokens[a.Key]
		if b.Profile == "" {
			p.Missing = append(p.Missing, "PROFILE")
		}
		if p.Measurement == "" {
			p.Missing = append(p.Missing, "MEASUREMENT")
		}
		if token == "" {
			p.Missing = append(p.Missing, "RULE_TOKEN")
		}
		if b.Profile != "" {
			p.checkTarget(t, token, b.Tokens)
		}
		if len(p.Missing) == 0 && len(p.Refusals) == 0 {
			p.preview(ctx, tenant, token, lateness)
		}
		out.Alarms = append(out.Alarms, *p.RulePlan)
	}
	return out
}

func validTarget(t *solutionwire.PackageTarget, tenant, profile string) bool {
	if core.ValidateToken(profile) != nil || t == nil || t.Tenant != tenant || t.Profile != profile || t.ProfileID == 0 {
		return false
	}
	for _, m := range t.Metrics {
		if m == nil || m.Tenant != tenant || m.ProfileID != t.ProfileID {
			return false
		}
	}
	for _, r := range t.Rules {
		if r == nil || r.Tenant != tenant || r.ProfileID != t.ProfileID {
			return false
		}
	}
	return true
}

func (p *rulePlan) checkTarget(t *solutionwire.PackageTarget, token string, tokens map[string]string) {
	if t.Version < 1 {
		p.Refusals = append(p.Refusals, "NOT_PUBLISHED")
	}
	if !t.Protected {
		p.Refusals = append(p.Refusals, "NOT_PROTECTED")
	}
	if !t.Clean {
		p.Refusals = append(p.Refusals, "DRAFT_NOT_CLEAN")
	}
	if !t.RaiseAlarm {
		p.Refusals = append(p.Refusals, "ALARMS_NOT_ALLOWED")
	}
	if token != "" {
		if core.ValidateToken(token) != nil {
			p.Refusals = append(p.Refusals, "INVALID_TOKEN")
		}
		if t.TakenTokens == nil || t.TakenTokens[token] {
			p.Refusals = append(p.Refusals, "TOKEN_TAKEN")
		}
		for key, other := range tokens {
			if key != p.bound.Key && other == token {
				p.Refusals = append(p.Refusals, "TOKEN_REPEATED")
				break
			}
		}
	}
	before := len(p.Refusals)
	if p.Measurement != "" {
		p.checkMeasurement(t.Metrics)
	}
	fits := len(p.Refusals) == before
	for _, r := range t.Rules {
		if r.Name == p.bound.Name || r.Token == token {
			p.Existing = append(p.Existing, r.Token)
		}
		if r.Token == token && !t.TakenTokens[token] && t.TakenTokens != nil {
			p.Refusals = append(p.Refusals, "TOKEN_TAKEN")
		}
		def, err := rules.Decode(r.Definition)
		if err != nil {
			p.Refusals = append(p.Refusals, "EXISTING_RULE_UNREADABLE")
			continue
		}
		for _, action := range def.Actions {
			if action.Type != rules.ActionRaiseAlarm {
				continue
			}
			raise := action.RaiseAlarm
			if raise == nil || raise.AlarmKeyTemplate != "" {
				p.Refusals = append(p.Refusals, "ALARM_KEY_UNPREDICTABLE")
				continue
			}
			key := raise.AlarmKey
			if key == "" {
				key = r.Token
			}
			if key == p.bound.Key {
				want := p.bound.rule()
				want.ID, want.Name, want.Description = def.ID, def.Name, def.Description
				if r.Token != token && r.Name != p.bound.Name {
					p.Existing = append(p.Existing, r.Token)
				}
				// The same limit on a measurement of another unit or type is another alarm.
				p.Identical = p.Identical || (fits && r.Enabled && r.ProfileWide && reflect.DeepEqual(def, want))
				p.Refusals = append(p.Refusals, "ALARM_KEY_IN_USE")
			}
		}
	}
}

func (p *rulePlan) checkMeasurement(metrics []*solutionwire.TargetMetric) {
	var found *solutionwire.TargetMetric
	for _, m := range metrics {
		if m.Metric.Key == p.Measurement {
			if found != nil {
				p.Refusals = append(p.Refusals, "METRIC_AMBIGUOUS")
				return
			}
			found = m
		}
	}
	if found == nil {
		p.Refusals = append(p.Refusals, "METRIC_MISSING")
		return
	}
	if !found.Measured {
		p.Refusals = append(p.Refusals, "METRIC_CALCULATED")
	}
	if found.Metric.DataType != p.required.DataType {
		p.Refusals = append(p.Refusals, "METRIC_TYPE_DIFFERS")
	}
	if found.Metric.Unit != p.required.Unit {
		p.Refusals = append(p.Refusals, "METRIC_UNIT_DIFFERS")
	}
	p.bound.Metric = found.Metric.Key
}

func (p *rulePlan) preview(ctx context.Context, tenant, token string, lateness time.Duration) {
	m := p.required
	m.Key = p.Measurement
	r := Recipe{Version: RecipeVersion, Name: p.bound.Name, Token: "package", Dashboard: "alarms",
		Metrics: []Metric{m}, Alarms: []Alarm{p.bound}}
	c, diags := r.compile()
	if len(diags) != 0 {
		p.Refusals = append(p.Refusals, "CHECK_FAILED")
		return
	}
	checks, err := c.RunChecks(ctx, tenant, lateness)
	if err != nil || len(checks) == 0 || ctx.Err() != nil {
		p.Refusals = append(p.Refusals, "CHECK_UNAVAILABLE")
		return
	}
	p.Checks = checks
	for _, check := range checks {
		if !check.Passed {
			p.Refusals = append(p.Refusals, "CHECK_FAILED")
			return
		}
	}
	p.Create = &c.Bundle.Rules[0]
	p.Create.Token = token
}
