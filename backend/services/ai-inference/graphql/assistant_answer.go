// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"math"

	"github.com/devicechain-io/dc-ai-inference/consoleread"
	"github.com/devicechain-io/dc-microservice/callerread"
)

// AskAssistant answers one question of a member of the tenant. Every gate is in
// askAssistantModel, before the provider and the first read.
func (r *SchemaResolver) AskAssistant(ctx context.Context, args struct {
	Question string
	Locale   *string
}) (*AssistantAnswerResolver, error) {
	question := assistantQuestion{text: args.Question}
	if args.Locale != nil {
		question.locale = *args.Locale
	}
	answer, err := r.answerQuestion(ctx, question, assistantTurnTimeout)
	if err != nil {
		return nil, err
	}
	return &AssistantAnswerResolver{answer}, nil
}

// AssistantAnswerResolver resolves AssistantAnswer.
type AssistantAnswerResolver struct{ a *assistantAnswer }

func (r *AssistantAnswerResolver) Outcome() string { return string(r.a.outcome) }
func (r *AssistantAnswerResolver) Parts() []*AssistantPartResolver {
	out := make([]*AssistantPartResolver, 0, len(r.a.parts))
	for i := range r.a.parts {
		out = append(out, &AssistantPartResolver{&r.a.parts[i]})
	}
	return out
}

// AssistantPartResolver resolves AssistantPart.
type AssistantPartResolver struct{ p *assistantPart }

func (r *AssistantPartResolver) Read() string          { return string(r.p.step.Kind) }
func (r *AssistantPartResolver) Device() *string       { return orNull(r.p.step.Device) }
func (r *AssistantPartResolver) NameContains() *string { return orNull(r.p.step.NameContains) }
func (r *AssistantPartResolver) DeviceType() *string   { return orNull(r.p.step.DeviceType) }
func (r *AssistantPartResolver) Rule() *string         { return orNull(r.p.step.Rule) }
func (r *AssistantPartResolver) Profile() *string      { return orNull(r.p.step.Profile) }
func (r *AssistantPartResolver) Absent() bool          { return r.p.absent }
func (r *AssistantPartResolver) Known() bool {
	return r.p.absent || r.p.status != nil || r.p.devices.Known || r.p.alarms.Known || r.p.rules.Known
}
func (r *AssistantPartResolver) Status() *AssistantStatusCardResolver {
	if r.p.status == nil {
		return nil
	}
	return &AssistantStatusCardResolver{r.p.status}
}
func (r *AssistantPartResolver) Devices() *deviceSection { return sectionOf(r.p.devices, newDevice) }
func (r *AssistantPartResolver) Alarms() *alarmSection   { return sectionOf(r.p.alarms, newAlarm) }
func (r *AssistantPartResolver) Rules() *ruleSection     { return sectionOf(r.p.rules, newRule) }

// SectionResolver resolves a list with how many there are in all. An unknown section is null,
// so a client cannot read it as empty.
type SectionResolver[R any] struct {
	rows  []R
	total int
}

type (
	deviceSection  = SectionResolver[*AssistantDeviceResolver]
	alarmSection   = SectionResolver[*AssistantAlarmResolver]
	readingSection = SectionResolver[*AssistantReadingResolver]
	ruleSection    = SectionResolver[*AssistantRuleResolver]
)

func sectionOf[C, R any](s consoleread.Section[C], card func(C) R) *SectionResolver[R] {
	if !s.Known {
		return nil
	}
	rows := make([]R, 0, len(s.Rows))
	for _, c := range s.Rows {
		rows = append(rows, card(c))
	}
	return &SectionResolver[R]{rows, s.Total}
}

func (s *SectionResolver[R]) Rows() []R    { return s.rows }
func (s *SectionResolver[R]) Total() int32 { return int32(min(s.total, math.MaxInt32)) }

// AssistantTextResolver resolves AssistantText.
type AssistantTextResolver struct{ t consoleread.Text }

func (r *AssistantTextResolver) Value() string  { return r.t.Value }
func (r *AssistantTextResolver) Source() string { return string(r.t.Source) }

// text is null for an empty one.
func text(t consoleread.Text) *AssistantTextResolver {
	if t.Value == "" {
		return nil
	}
	return &AssistantTextResolver{t}
}

func orNull(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func int32OrNull(n *int) *int32 {
	if n == nil {
		return nil
	}
	v := int32(min(*n, math.MaxInt32))
	return &v
}

// AssistantDeviceResolver resolves AssistantDevice.
type AssistantDeviceResolver struct{ c consoleread.DeviceCard }

func newDevice(c consoleread.DeviceCard) *AssistantDeviceResolver { return &AssistantDeviceResolver{c} }

func (r *AssistantDeviceResolver) Token() string                       { return r.c.Token }
func (r *AssistantDeviceResolver) DeviceType() *string                 { return orNull(r.c.DeviceType) }
func (r *AssistantDeviceResolver) Name() *AssistantTextResolver        { return text(r.c.Name) }
func (r *AssistantDeviceResolver) Description() *AssistantTextResolver { return text(r.c.Description) }
func (r *AssistantDeviceResolver) ExternalId() *AssistantTextResolver  { return text(r.c.ExternalID) }

// AssistantStatusCardResolver resolves AssistantDeviceStatus.
type AssistantStatusCardResolver struct{ s *consoleread.DeviceStatus }

func (r *AssistantStatusCardResolver) Device() *AssistantDeviceResolver { return newDevice(r.s.Device) }
func (r *AssistantStatusCardResolver) StateKnown() bool                 { return r.s.State.Known }
func (r *AssistantStatusCardResolver) State() *AssistantStateResolver {
	if len(r.s.State.Rows) == 0 {
		return nil
	}
	return &AssistantStateResolver{r.s.State.Rows[0]}
}
func (r *AssistantStatusCardResolver) Readings() *readingSection {
	return sectionOf(r.s.Readings, newReading)
}
func (r *AssistantStatusCardResolver) Alarms() *alarmSection { return sectionOf(r.s.Alarms, newAlarm) }

// AssistantStateResolver resolves AssistantDeviceState.
type AssistantStateResolver struct{ s callerread.DeviceState }

func (r *AssistantStateResolver) Active() bool                { return r.s.Active }
func (r *AssistantStateResolver) PresenceSource() string      { return r.s.PresenceSource }
func (r *AssistantStateResolver) LastConnectTime() *string    { return orNull(r.s.LastConnectTime) }
func (r *AssistantStateResolver) LastDisconnectTime() *string { return orNull(r.s.LastDisconnectTime) }
func (r *AssistantStateResolver) LastActivityTime() *string   { return orNull(r.s.LastActivityTime) }

// AssistantReadingResolver resolves AssistantReading.
type AssistantReadingResolver struct{ c consoleread.ReadingCard }

func newReading(c consoleread.ReadingCard) *AssistantReadingResolver {
	return &AssistantReadingResolver{c}
}

func (r *AssistantReadingResolver) Name() *AssistantTextResolver { return text(r.c.Name) }
func (r *AssistantReadingResolver) Unit() *AssistantTextResolver { return text(r.c.Unit) }
func (r *AssistantReadingResolver) Value() *float64              { return r.c.Value }
func (r *AssistantReadingResolver) OccurredTime() string         { return r.c.OccurredTime }

// TextValue is not null for an empty text, which is a reading too.
func (r *AssistantReadingResolver) TextValue() *AssistantTextResolver {
	if r.c.TextValue == nil {
		return nil
	}
	return &AssistantTextResolver{*r.c.TextValue}
}

// AssistantAlarmResolver resolves AssistantAlarm.
type AssistantAlarmResolver struct{ c consoleread.AlarmCard }

func newAlarm(c consoleread.AlarmCard) *AssistantAlarmResolver { return &AssistantAlarmResolver{c} }

func (r *AssistantAlarmResolver) Token() string                  { return r.c.Token }
func (r *AssistantAlarmResolver) Device() *string                { return orNull(r.c.Device) }
func (r *AssistantAlarmResolver) State() string                  { return r.c.State }
func (r *AssistantAlarmResolver) Severity() string               { return r.c.Severity }
func (r *AssistantAlarmResolver) Acknowledged() bool             { return r.c.Acknowledged }
func (r *AssistantAlarmResolver) RaisedTime() *string            { return orNull(r.c.RaisedTime) }
func (r *AssistantAlarmResolver) Key() *AssistantTextResolver    { return text(r.c.Key) }
func (r *AssistantAlarmResolver) Metric() *AssistantTextResolver { return text(r.c.Metric) }
func (r *AssistantAlarmResolver) LastValue() *float64            { return r.c.LastValue }
func (r *AssistantAlarmResolver) HoldKnown() bool                { return r.c.HoldKnown }
func (r *AssistantAlarmResolver) HeldUntil() *string             { return orNull(r.c.HeldUntil) }

// AssistantRuleResolver resolves AssistantDraftRule.
type AssistantRuleResolver struct{ c consoleread.DraftRuleCard }

func newRule(c consoleread.DraftRuleCard) *AssistantRuleResolver { return &AssistantRuleResolver{c} }

func (r *AssistantRuleResolver) Token() string                       { return r.c.Token }
func (r *AssistantRuleResolver) Profile() string                     { return r.c.Profile }
func (r *AssistantRuleResolver) Name() *AssistantTextResolver        { return text(r.c.Name) }
func (r *AssistantRuleResolver) Description() *AssistantTextResolver { return text(r.c.Description) }
func (r *AssistantRuleResolver) Definition() *AssistantTextResolver  { return text(r.c.Definition) }
func (r *AssistantRuleResolver) EnabledInDraft() bool                { return r.c.EnabledInDraft }
func (r *AssistantRuleResolver) Publication() string                 { return string(r.c.Publication) }
func (r *AssistantRuleResolver) ActiveVersion() *int32               { return int32OrNull(r.c.ActiveVersion) }
func (r *AssistantRuleResolver) UpdatedAt() *string                  { return orNull(r.c.UpdatedAt) }
func (r *AssistantRuleResolver) Group() *string                      { return orNull(r.c.Group) }
func (r *AssistantRuleResolver) GroupVersion() *int32                { return int32OrNull(r.c.GroupVersion) }
