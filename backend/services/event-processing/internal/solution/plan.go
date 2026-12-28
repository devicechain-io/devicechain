// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package solution

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"time"

	"github.com/devicechain-io/dc-event-processing/internal/rules"
	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/solutionwire"
)

// PackageBindings maps local metric keys to measured keys and alarm keys to
// proposed new rule tokens. Version 1 fixes the alarm key and action.
type PackageBindings struct {
	Profile string
	Metrics map[string]string
	Tokens  map[string]string
}

// PackageTarget is one consistent read of the active profile, effective policy
// and draft. Clean requires equality with publication and no pending policy
// change. TakenTokens covers the tenant, including rules on other profiles.
type PackageTarget struct {
	Tenant, Profile              string
	ProfileID                    uint
	Version                      int32
	Protected, Clean, RaiseAlarm bool
	Metrics                      []*TargetMetric
	Rules                        []*TargetRule
	TakenTokens                  map[string]bool
}

type TargetMetric struct {
	Metric
	Tenant    string
	ProfileID uint
	Measured  bool
}

type TargetRule struct {
	Tenant, Token, Name  string
	ProfileID            uint
	Enabled, ProfileWide bool
	Definition           []byte
}

// TargetReader must return complete catalogs scoped to tenant and profile,
// or an error. Only the server supplies this dependency.
type TargetReader interface {
	ReadTarget(ctx context.Context, tenant, profile string) (*PackageTarget, error)
}

// RulePlan describes one independent draft. Create is absent for every
// incomplete or refused proposal, including an identical existing alarm.
type RulePlan struct {
	Alarm             Alarm
	Required          Metric
	Measurement       string
	Missing, Refusals []string
	Existing          []string // local tokens for comparison, including matching names
	Identical         bool
	Checks            []Check
	Create            *solutionwire.Rule
}

// PlanPackage compares a file with the caller's tenant. A refused file or
// unavailable snapshot stops the comparison before any proposal is returned.
func PlanPackage(ctx context.Context, reader TargetReader, text string, b PackageBindings, lateness time.Duration) ([]RulePlan, error) {
	person, err := actiongate.AuthorizeApprover(ctx, auth.DeviceRead)
	if err != nil {
		return nil, err
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || tenant != person.Claims.Tenant ||
		strings.HasPrefix(person.Claims.Username, auth.ServiceAccountSubjectPrefix) ||
		strings.HasPrefix(person.Claims.Subject, auth.ServiceAccountSubjectPrefix) {
		return nil, auth.ErrForbidden
	}
	if len(b.Metrics) > solutionwire.MaxMetrics || len(b.Tokens) > solutionwire.MaxRules {
		return nil, errors.New("too many measurement or rule bindings")
	}
	file, err := CompilePackage(text)
	if err != nil {
		return nil, err
	}
	inputs := map[string]Metric{}
	for _, m := range file.Recipe.Metrics {
		inputs[m.Key] = m
	}
	plans := make([]RulePlan, len(file.Recipe.Alarms))
	for i, a := range file.Recipe.Alarms {
		p := &plans[i]
		p.Alarm, p.Required, p.Measurement = a, inputs[a.Metric], b.Metrics[a.Metric]
		if b.Profile == "" {
			p.Missing = append(p.Missing, "profile")
		}
		if p.Measurement == "" {
			p.Missing = append(p.Missing, "measurement")
		}
		if b.Tokens[a.Key] == "" {
			p.Missing = append(p.Missing, "rule token")
		}
	}
	if b.Profile == "" {
		return plans, nil
	}
	if core.ValidateToken(b.Profile) != nil {
		return nil, errors.New("choose a valid profile token")
	}
	t, err := reader.ReadTarget(ctx, tenant, b.Profile)
	if err != nil || t == nil || t.Tenant != tenant || t.Profile != b.Profile || t.ProfileID == 0 {
		return nil, errors.New("the selected profile is unavailable in this tenant")
	}
	for _, m := range t.Metrics {
		if m == nil || m.Tenant != t.Tenant || m.ProfileID != t.ProfileID {
			return nil, errors.New("the profile measurements could not be verified")
		}
	}
	for _, r := range t.Rules {
		if r == nil || r.Tenant != t.Tenant || r.ProfileID != t.ProfileID {
			return nil, errors.New("the profile rules could not be verified")
		}
	}
	for i := range plans {
		p := &plans[i]
		token := b.Tokens[p.Alarm.Key]
		p.checkTarget(t, token, b.Tokens)
		if len(p.Missing) == 0 && len(p.Refusals) == 0 {
			p.preview(ctx, tenant, token, lateness)
		}
	}
	return plans, nil
}

func (p *RulePlan) checkTarget(t *PackageTarget, token string, tokens map[string]string) {
	if t.Version < 1 {
		p.Refusals = append(p.Refusals, "Publish this profile first.")
	}
	if !t.Protected {
		p.Refusals = append(p.Refusals, "Enable automation protection first.")
	}
	if !t.Clean {
		p.Refusals = append(p.Refusals, "Resolve draft edits and pending policy changes first.")
	}
	if !t.RaiseAlarm {
		p.Refusals = append(p.Refusals, "This profile cannot raise alarms.")
	}
	if token != "" {
		if core.ValidateToken(token) != nil {
			p.Refusals = append(p.Refusals, "Choose a valid rule token.")
		}
		if t.TakenTokens == nil || t.TakenTokens[token] {
			p.Refusals = append(p.Refusals, "A fresh rule token could not be confirmed.")
		}
		for key, other := range tokens {
			if key != p.Alarm.Key && other == token {
				p.Refusals = append(p.Refusals, "Choose a different token for each rule.")
				break
			}
		}
	}
	if p.Measurement != "" {
		p.checkMeasurement(t.Metrics)
	}
	for _, r := range t.Rules {
		if r.Name == p.Alarm.Name || r.Token == token {
			p.Existing = append(p.Existing, r.Token)
		}
		if r.Token == token {
			p.Refusals = append(p.Refusals, "The profile already has this rule token.")
		}
		def, err := rules.Decode(r.Definition)
		if err != nil {
			p.Refusals = append(p.Refusals, "An existing rule could not be checked.")
			continue
		}
		for _, action := range def.Actions {
			if action.Type != rules.ActionRaiseAlarm {
				continue
			}
			raise := action.RaiseAlarm
			if raise == nil || raise.AlarmKeyTemplate != "" {
				p.Refusals = append(p.Refusals, "An existing alarm key cannot be predicted.")
				continue
			}
			key := raise.AlarmKey
			if key == "" {
				key = r.Token
			}
			if key == p.Alarm.Key {
				want := p.Alarm.rule()
				want.ID, want.Name, want.Description = def.ID, def.Name, def.Description
				if r.Token != token && r.Name != p.Alarm.Name {
					p.Existing = append(p.Existing, r.Token)
				}
				p.Identical = p.Identical || (r.Enabled && r.ProfileWide && reflect.DeepEqual(def, want))
				p.Refusals = append(p.Refusals, "This alarm key is already in use.")
			}
		}
	}
}

func (p *RulePlan) checkMeasurement(metrics []*TargetMetric) {
	var found *TargetMetric
	for _, m := range metrics {
		if m.Key == p.Measurement {
			if found != nil {
				p.Refusals = append(p.Refusals, "Multiple measurements have this key.")
				return
			}
			found = m
		}
	}
	if found == nil {
		p.Refusals = append(p.Refusals, "This measurement is missing from the profile.")
		return
	}
	if !found.Measured {
		p.Refusals = append(p.Refusals, "Choose a measured input instead of a calculated one.")
	}
	if found.DataType != p.Required.DataType {
		p.Refusals = append(p.Refusals, "The measurement type does not match.")
	}
	if found.Unit != p.Required.Unit {
		p.Refusals = append(p.Refusals, "The measurement unit does not match.")
	}
	p.Alarm.Metric = found.Key
}

func (p *RulePlan) preview(ctx context.Context, tenant, token string, lateness time.Duration) {
	m := p.Required
	m.Key = p.Measurement
	r := Recipe{Version: RecipeVersion, Name: p.Alarm.Name, Token: "package", Dashboard: "alarms",
		Metrics: []Metric{m}, Alarms: []Alarm{p.Alarm}}
	c, diags := r.compile()
	if len(diags) != 0 {
		p.Refusals = append(p.Refusals, "The bound alarm could not be compiled.")
		return
	}
	checks, err := c.RunChecks(ctx, tenant, lateness)
	if err != nil || len(checks) == 0 || ctx.Err() != nil {
		p.Refusals = append(p.Refusals, "Alarm checks are unavailable.")
		return
	}
	p.Checks = checks
	for _, check := range checks {
		if !check.Passed {
			p.Refusals = append(p.Refusals, "The alarm failed its test.")
			return
		}
	}
	p.Create = &c.Bundle.Rules[0]
	p.Create.Token = token
}
