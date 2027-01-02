// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package edgerules evaluates a pinned threshold with the cloud detection engine.
// The caller supplies already resolved measurements and owns durable delivery.
package edgerules

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-event-processing/internal/detect/core"
	"github.com/devicechain-io/dc-event-processing/internal/rules"
	"github.com/devicechain-io/dc-event-processing/internal/runtime"
	"github.com/devicechain-io/dc-microservice/calcfield"
	platform "github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
)

// SemanticsV1 identifies the structured, literal threshold evaluator.
const SemanticsV1 = 1

// Definition pins one child and one published rule. RuleJSON is the structured
// definition from the published profile. The caller selects eligible pairs and
// supplies the same lateness budget as the cloud.
type Definition struct {
	Semantics           int
	Tenant              string
	Device              string
	ProfileVersionToken string
	RuleToken           string
	RuleJSON            string
	Lateness            time.Duration
}

// Message is one ordered capture. Each sample carries its own bounded time.
// Received and Stored are the original receipt and append times and are required.
type Message struct {
	Seq      uint64
	Occurred time.Time
	Received time.Time
	Stored   time.Time
	Samples  []resolvedevent.ResolvedMeasurementsEntry
}

// Transition is one emitted threshold edge. Value is present on raises.
type Transition struct {
	RuleID   string
	Device   string
	At       time.Time
	Raised   bool
	Value    float64
	HasValue bool
}

// Engine belongs to a single ordered reader. Compile once per activation.
type Engine struct {
	definition Definition
	metric     string
	registry   *runtime.RuleRegistry
	engine     *core.Engine
}

// Compile rejects an unsupported definition before creating any live state.
func Compile(d Definition) (*Engine, error) {
	compiled, err := compileThreshold(d)
	if err != nil {
		return nil, err
	}
	registry := runtime.NewRuleRegistry([]runtime.ScopedRule{{
		Tenant:              d.Tenant,
		ProfileVersionToken: d.ProfileVersionToken,
		Compiled:            compiled,
	}})
	return &Engine{
		definition: d,
		metric:     compiled.GateMetric,
		registry:   registry,
		engine:     core.NewEngine(registry.Cores(), d.Lateness),
	}, nil
}

// Eligibility and activation must agree on the exact subset the agent runs.
func compileThreshold(d Definition) (*rules.CompiledRule, error) {
	if len(d.RuleJSON) > maxDefinitionBytes {
		return nil, refusal("rule_too_large")
	}
	id := runtime.PublishedRuleID(d.Tenant, d.ProfileVersionToken, d.RuleToken)
	profile, _, ok := runtime.ProfileAndRuleToken(id)
	_, version, _ := strings.Cut(d.ProfileVersionToken, "@")
	n, err := strconv.ParseInt(version, 10, 32)
	if d.Semantics != SemanticsV1 || d.Lateness < 0 || !ok || err != nil || n < 1 || strconv.FormatInt(n, 10) != version {
		return nil, errors.New("invalid threshold semantics, lateness or profile version")
	}
	for _, token := range []string{d.Tenant, d.Device, profile, d.RuleToken} {
		if err := platform.ValidateToken(token); err != nil {
			return nil, err
		}
	}
	r, err := rules.Decode([]byte(d.RuleJSON))
	if err != nil {
		return nil, err
	}
	switch {
	case r.Type != rules.TypeThreshold:
		return nil, refusal("unsupported_kind")
	case r.When.CEL != "":
		return nil, refusal("raw_expression")
	case r.When.ThresholdAttr != "":
		return nil, refusal("attribute_bound")
	case r.When.Threshold == nil:
		return nil, refusal("missing_literal")
	case len(r.Actions) != 1:
		return nil, refusal("action_count")
	case r.Actions[0].Type != rules.ActionRaiseAlarm || r.Actions[0].RaiseAlarm == nil:
		return nil, refusal("unsupported_action")
	case r.Actions[0].Guard != "":
		return nil, refusal("guard")
	case r.Actions[0].RaiseAlarm.AlarmKeyTemplate != "":
		return nil, refusal("key_template")
	}
	r.ID = id
	return rules.Compile(r, rules.DefaultLimits())
}

// Process evaluates the whole message in entry order under one sequence.
// ProcessReceived owns replay suppression, watermark advancement and stale samples.
func (e *Engine) Process(m Message) ([]Transition, error) {
	if m.Seq == 0 || m.Occurred.IsZero() || m.Received.IsZero() || m.Stored.IsZero() || len(m.Samples) == 0 {
		return nil, errors.New("expected a sequenced, timestamped measurement batch")
	}
	for i, sample := range m.Samples {
		if sample.OccurredTime.IsZero() {
			return nil, fmt.Errorf("sample %d has no occurrence time", i)
		}
		// Resolution rejects the entire event on one bad declared reading.
		// The pinned double is known even before capture fills in the types.
		for _, entry := range sample.Entries {
			kind := calcfield.Double
			if entry.Name != e.metric {
				if entry.DataType == nil {
					continue
				}
				kind, _ = calcfield.ParseType(*entry.DataType)
			}
			var v float64
			var err error
			switch kind {
			case calcfield.Double:
				v, err = strconv.ParseFloat(entry.Value, 64)
			case calcfield.Integer:
				var n int64
				n, err = strconv.ParseInt(entry.Value, 10, 64)
				v = float64(n)
			default:
				continue
			}
			if err != nil || math.IsNaN(v) || math.Abs(v) >= calcfield.StoredMagnitude {
				return nil, nil
			}
		}
	}
	d := e.definition
	ev := &resolvedevent.ResolvedEvent{
		SourceDeviceToken:   d.Device,
		ProfileVersionToken: d.ProfileVersionToken,
		OccurredTime:        m.Occurred,
		ProcessedTime:       m.Received,
		Payload:             &resolvedevent.ResolvedMeasurementsPayload{Entries: m.Samples},
	}
	// Plan owns the metric gate and BuildEvent. Even a message that feeds no
	// rule must advance the engine's sequence and frontier.
	plan := e.registry.Plan(m.Seq, d.Tenant, ev, m.Occurred, nil, nil)
	if plan.EvalErrors != 0 {
		return nil, fmt.Errorf("threshold evaluation failed for %d samples", plan.EvalErrors)
	}
	e.engine.ProcessReceived(m.Seq, m.Occurred, runtime.ReceiptOf(ev, m.Stored), plan.Events)
	edges := e.engine.Drain()
	out := make([]Transition, len(edges))
	for i, edge := range edges {
		out[i] = Transition{
			RuleID:   edge.RuleID,
			Device:   edge.Series,
			At:       edge.At,
			Raised:   edge.Edge == core.EdgeRaised,
			Value:    edge.Value,
			HasValue: edge.HasValue,
		}
	}
	return out, nil
}

type snapshot struct {
	Definition Definition
	State      []byte
}

// Snapshot returns the drained engine state. Commit it alongside the returned
// transitions and capture cursor. The snapshot alone cannot replay drained edges.
func (e *Engine) Snapshot() ([]byte, error) {
	state, err := e.engine.Snapshot()
	if err != nil {
		return nil, err
	}
	return json.Marshal(snapshot{Definition: e.definition, State: state})
}

// Restore reopens a snapshot for the exact pinned definition. The checkpoint
// owner verifies integrity, device incarnation and stream epoch before restore.
func Restore(d Definition, data []byte) (*Engine, error) {
	var s snapshot
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, err
	}
	if s.Definition != d || len(s.State) == 0 {
		return nil, errors.New("missing threshold state or mismatched definition")
	}
	e, err := Compile(d)
	if err != nil {
		return nil, err
	}
	e.engine, err = core.Restore(e.registry.Cores(), d.Lateness, s.State)
	if err != nil {
		return nil, err
	}
	return e, nil
}
