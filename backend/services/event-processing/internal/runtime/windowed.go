// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package runtime

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-event-processing/internal/detect/core"
	"github.com/devicechain-io/dc-event-processing/internal/rules"
	"github.com/devicechain-io/dc-microservice/calcfield"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/rs/zerolog/log"
)

// A profile version's calculated metrics that use a time function run here as ONE rule of kind
// core.Derive (dmcontract.WindowedMetricsToken). The engine keeps the windows and hands back every
// reading with what they held; the publisher evaluates the formulas and writes the values to
// resolved-events as a measurement event of the same device and instant, so storage, the live
// projection and every detection rule take them exactly as they take a value device-management
// computed. Nothing here holds state: the values are a function of the detection.

// windowedType is the rule's Type. It is no authored rule type and is never served.
const windowedType rules.RuleType = "windowedMetrics"

// Windowed is a version's compiled windowed metrics.
type Windowed struct {
	plan    *calcfield.Plan
	metas   map[string]dmcontract.WindowedMetric
	windows *calcfield.Windows
	// inputs is every metric the formulas read, within the reading or through a window.
	inputs map[string]struct{}
}

// compileWindowed lowers the version's windowed metrics to the rule that runs them.
func compileWindowed(tenant, versionToken, id, definition string) (ScopedRule, error) {
	def, err := dmcontract.ParseWindowedMetrics(definition)
	if err != nil {
		return ScopedRule{}, err
	}
	w := &Windowed{metas: map[string]dmcontract.WindowedMetric{}, inputs: map[string]struct{}{}}
	inputs := make([]calcfield.Input, 0, len(def.Inputs))
	for _, in := range def.Inputs {
		t, ok := calcfield.ParseType(in.DataType)
		if !ok {
			return ScopedRule{}, fmt.Errorf("the metric %q has data type %s, which a formula cannot read", in.Key, in.DataType)
		}
		inputs = append(inputs, calcfield.Input{Key: in.Key, Type: t})
		w.inputs[in.Key] = struct{}{}
	}
	defs := make([]calcfield.Definition, 0, len(def.Metrics))
	for _, m := range def.Metrics {
		t, ok := calcfield.ParseType(m.DataType)
		if !ok {
			return ScopedRule{}, fmt.Errorf("the metric %q has data type %s, which cannot be calculated", m.Key, m.DataType)
		}
		defs = append(defs, calcfield.Definition{Key: m.Key, Expression: m.Expression, Type: t, Min: m.Min, Max: m.Max})
		w.metas[m.Key] = m
	}
	if w.plan, err = calcfield.NewPlan(inputs, defs); err != nil {
		return ScopedRule{}, err
	}
	if problems := w.plan.Problems(); len(problems) > 0 {
		return ScopedRule{}, problems[0]
	}
	if err := calcfield.CheckProfileWindows(w.plan.Formulas()); err != nil {
		return ScopedRule{}, err
	}
	var reads []calcfield.WindowRead
	for _, f := range w.plan.Formulas() {
		reads = append(reads, f.Windows()...)
	}
	w.windows = calcfield.NewWindows(reads)
	return ScopedRule{Tenant: tenant, ProfileVersionToken: versionToken, Definition: definition, Windowed: w,
		Compiled: &rules.CompiledRule{ID: id, Type: windowedType,
			Core: core.Rule{ID: id, Kind: core.Derive, Reads: core.EncodeReads(reads)}}}, nil
}

// onlyDerived reports whether the sample carries calculated values alone: one of the events
// written here. A sample's calculated values follow its measured ones, so the first says it.
func onlyDerived(sample resolvedevent.ResolvedMeasurementsEntry) bool {
	return len(sample.Entries) > 0 && sample.Entries[0].Derived
}

// planWindowed feeds each sample that carries a metric the formulas read. The event's own fields
// travel with it, because the output is written as an event of the same device, long after ev.
func (res *PlanResult) planWindowed(seq uint64, ev *resolvedevent.ResolvedEvent, sr *ScopedRule, unit *core.SourceUnit) {
	p, ok := ev.Payload.(*resolvedevent.ResolvedMeasurementsPayload)
	if !ok {
		return
	}
	var origin []byte
	for _, sample := range p.Entries {
		if onlyDerived(sample) {
			continue
		}
		var readings []core.DeriveReading
		for _, mx := range sample.Entries {
			if _, reads := sr.Windowed.inputs[mx.Name]; reads {
				readings = append(readings, core.DeriveReading{Key: mx.Name, Value: mx.Value})
			}
		}
		if len(readings) == 0 {
			continue
		}
		if origin == nil {
			env := *ev
			env.Payload = &resolvedevent.ResolvedMeasurementsPayload{}
			env.AltId = nil // the producer's own duplicate key names the reading, not a value computed from it
			var err error
			if origin, err = resolvedevent.MarshalResolvedEvent(&env); err != nil {
				res.EvalErrors++
				return
			}
		}
		res.Events = append(res.Events, core.Event{Seq: seq, Time: sample.OccurredTime, Unit: unit,
			Key:    core.SeriesKey{Rule: sr.Compiled.ID, Series: ev.SourceDeviceToken},
			Derive: &core.DeriveSample{Readings: readings, Origin: origin}})
	}
}

// resolvedPatience is how long resolved-events may refuse every windowed value before they are
// dropped instead of retried, and then how long until one is tried again. A failed publish holds
// back the checkpoint, and with it every tenant's detections: worth it for a broker that is
// restarting, not for one that never accepts these (an upgrade that left out the broker's new
// permissions).
const resolvedPatience = 30 * time.Second

// resolvedOutage tracks that. Sends are concurrent.
type resolvedOutage struct {
	mu           sync.Mutex
	since, until time.Time
}

// dropping reports whether a value is dropped untried.
func (o *resolvedOutage) dropping(now time.Time) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return now.Before(o.until)
}

// failed records a failed publish and reports whether to give its value up.
func (o *resolvedOutage) failed(now time.Time) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.since.IsZero() {
		o.since = now
	}
	if now.Sub(o.since) < resolvedPatience {
		return false
	}
	o.until = now.Add(resolvedPatience)
	return true
}

func (o *resolvedOutage) succeeded() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.since, o.until = time.Time{}, time.Time{}
}

// sendResolved writes calculated values to resolved-events. An error means retry; a value that is
// dropped is counted and is no error.
func (p *Publisher) sendResolved(ctx context.Context, msg messaging.Message) error {
	if p.resolved == nil {
		return errors.New("no resolved-events writer for calculated values")
	}
	if p.outage.dropping(time.Now()) {
		p.metrics.RecordDerivedRejected(RejectUnpublished)
		return nil
	}
	err := p.resolved.WriteMessages(ctx, msg)
	switch {
	case err == nil:
		p.outage.succeeded()
	case errors.Is(err, messaging.ErrStreamBackpressure):
		p.metrics.RecordDerivedRejected(RejectBackpressure)
		return nil
	case ctx.Err() == nil && p.outage.failed(time.Now()):
		log.Error().Err(err).Msg("Dropping the values of calculated metrics with a time function: resolved-events accepts none. " +
			"If this follows an upgrade, run it again with the instance infrastructure included.")
		p.metrics.RecordDerivedRejected(RejectUnpublished)
		return nil
	}
	return err
}

// Outcomes of a windowed metric for one reading (Metrics.RecordWindowedMetric), beside
// calcfield's skip reasons.
const WindowedComputed = "computed"

// values evaluates the formulas for one detection.
func (w *Windowed) values(d *core.DeriveResult, record func(outcome string)) []resolvedevent.ResolvedMeasurementEntry {
	sample := w.plan.Env().Sample()
	defer sample.Release()
	for _, r := range d.Readings {
		_, _ = sample.Set(r.Key, r.Value) // a refused value is recorded on the sample
	}
	if len(d.Windows) == len(w.windows.Reads) {
		sample.UseWindows(w.windows.Constants(d.Windows))
	}
	var out []resolvedevent.ResolvedMeasurementEntry
	for i := 0; i < w.plan.Len(); i++ {
		if !w.plan.Applicable(sample, i) {
			continue
		}
		v := w.plan.Eval(sample, i)
		if !v.OK() {
			record(string(v.Skip))
			continue
		}
		record(WindowedComputed)
		m := w.metas[w.plan.Step(i).Key]
		out = append(out, resolvedevent.ResolvedMeasurementEntry{Name: m.Key, Value: v.Value,
			Classifier: &m.Classifier, Unit: m.Unit, DataType: &m.DataType, Derived: true})
	}
	return out
}

// prepareWindowed builds the measurement event a Derive detection becomes. ok is false when no
// formula produced a value, or the event cannot be written.
//
// Its identity is the device and the instant (event identity leaves calculated values out), so a
// replay's copy is stored once. ProcessedTime is the time of the input that decided the value,
// not of this write: a rule judges how fresh a reading is by it, and after an outage a value
// computed from hours-old readings must not pass for a new one.
func (p *Publisher) prepareWindowed(det core.Detection, sr *ScopedRule, triggeredAt time.Time) (PreparedOutput, bool) {
	if det.Derive == nil {
		return PreparedOutput{}, false
	}
	entries := sr.Windowed.values(det.Derive, p.metrics.RecordWindowedMetric)
	if len(entries) == 0 {
		return PreparedOutput{}, false
	}
	ev, err := resolvedevent.UnmarshalResolvedEvent(det.Derive.Origin)
	var payload []byte
	if err == nil {
		ev.EventType = eventtype.Measurement
		ev.OccurredTime, ev.ProcessedTime = det.At, triggeredAt
		ev.Payload = &resolvedevent.ResolvedMeasurementsPayload{
			Entries: []resolvedevent.ResolvedMeasurementsEntry{{Entries: entries, OccurredTime: det.At}}}
		payload, err = resolvedevent.MarshalResolvedEvent(ev)
	}
	if err != nil {
		log.Error().Err(err).Str("rule", det.RuleID).Msg("Dropping calculated values whose event could not be written.")
		p.metrics.RecordDerivedRejected(RejectMarshal)
		return PreparedOutput{}, false
	}
	return PreparedOutput{Tenant: sr.Tenant, RuleID: det.RuleID, Series: det.Series, At: det.At, Payload: payload,
		DedupID:  DerivedEvent{RuleID: det.RuleID, Tenant: sr.Tenant, Kind: string(windowedType), Series: det.Series, OccurredTime: det.At}.DedupID(),
		resolved: true}, true
}
