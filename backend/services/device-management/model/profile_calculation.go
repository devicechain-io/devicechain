// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"slices"
	"sort"

	"github.com/devicechain-io/dc-microservice/calcfield"
	"github.com/rs/zerolog/log"
	"gorm.io/datatypes"
)

// Calculated metrics at resolve (ADR-082 decision 4): the compiled formulas of one published
// profile version, held by its ProfileResolution and run by the resolver against every
// sample entry of a measurement event.
//
// They are compiled in freeze, so once per cache fill (a decode included) and never per
// event, and they are as immutable as the rest of the resolution: a calcfield.Formula and
// its Env are safe for concurrent use, and the plan is written only while freeze builds it.
//
// 🔴 NO STATE, AND THAT IS A RED LINE. Nothing here, and nothing the resolver does with it,
// keeps a value between samples, devices or events: a formula is a pure function of ONE
// sample (every measurement of one message at one instant) and of the profile version named
// on the event. A request for "the previous
// reading", "since the last value" or "the other message" is a request for a windowed
// derivation stage in event-processing, never for a cache here — a cache would make the
// stored value depend on which replica resolved the event and in what order, which is
// exactly what replay correctness rules out.

// calcPlan is a version's calculated metrics, compiled. nil on a resolution with none.
type calcPlan struct {
	// plan holds the formulas compiled together over the version's MEASURED metrics (the same
	// inputs, by the same rule, as the publish gate's) and the other calculated metrics they
	// read, in the order they are evaluated: topological, so a formula follows the ones it
	// reads, and by key otherwise. nil when the measured metrics could not be declared, in
	// which case every metric below is broken (planErr).
	plan    *calcfield.Plan
	planErr error
	// metas are the calculated metrics in plan order (sorted by key when plan is nil), so
	// the values are appended in (and the skips reported in) an order that does not depend on
	// declaration order.
	metas []calcMeta
	// Window steps travel in plan order, once per event, and never run here.
	windows []int
	// untyped are the calculated metrics whose data type no formula can produce: not in the
	// plan, skipped loudly on every sample like a metric that does not compile.
	untyped []calcMeta
	// constKeys are the device constants the version's formulas read, together: sorted,
	// distinct. nil for a version none of whose formulas reads one, which is what makes a
	// device's metadata untouched on the resolver's path for every such profile.
	constKeys []string
}

// calcMeta is what one calculated metric's value is stamped with.
type calcMeta struct {
	key        string
	classifier uint64
	unit       *string
	dataType   string
	windowed   bool
}

// buildCalcPlan compiles the calculated metrics among metrics, and marks on each measured
// metric a formula reads its input slot. It runs inside freeze, before the resolution is
// shared, and is the only writer of inputSlot.
//
// A metric that cannot run — it does not compile here, it is in a cycle, it ends a chain deeper
// than calcfield.MaxChainDepth — is skipped loudly as SkipEvalError on every sample and never
// computed from anything else. The publish gate compiled the version with the same package,
// so this is a backstop (a release that tightened the language under an already-published
// version).
func buildCalcPlan(scope ProfileScope, metrics []ResolvedMetric) *calcPlan {
	var defs []calcfield.Definition
	byKey := map[string]*ResolvedMetric{}
	for i := range metrics {
		m := &metrics[i]
		if !m.Calculated() {
			continue
		}
		if _, dup := byKey[m.m.MetricKey]; dup {
			continue // the first declaration of a key is the metric; a repeat is refused at publish
		}
		byKey[m.m.MetricKey] = m
		t, ok := calcfield.ParseType(m.m.DataType)
		if !ok {
			log.Error().Str("profileVersion", scope.ProfileVersionToken).Str("metric", m.m.MetricKey).
				Msg("A published calculated metric has a data type that cannot be calculated; it will produce no value for any reading of this version")
			t = 0 // NewPlan does not declare it; the metric is reported broken below
		}
		defs = append(defs, calcfield.Definition{Key: m.m.MetricKey, Expression: *m.m.Expression, Type: t,
			Min: m.m.MinValue, Max: m.m.MaxValue})
	}
	if len(defs) == 0 {
		return nil
	}
	cp := &calcPlan{}
	plan, err := calcfield.NewPlan(resolvedFormulaInputs(metrics), defs)
	if err != nil {
		cp.planErr = fmt.Errorf("the version's measured metrics cannot be declared as formula inputs: %w", err)
		log.Error().Err(cp.planErr).Str("profileVersion", scope.ProfileVersionToken).
			Msg("A published version's calculated metrics cannot be compiled; they will produce no value for any reading of this version")
		keys := make([]string, 0, len(byKey))
		for k := range byKey {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			cp.metas = append(cp.metas, metaOf(byKey[k]))
		}
		return cp
	}
	cp.plan = plan
	for i := 0; i < plan.Len(); i++ {
		st := plan.Step(i)
		cp.metas = append(cp.metas, metaOf(byKey[st.Key]))
		if st.Formula != nil {
			if _, ok := st.Formula.Window(); ok {
				cp.metas[i].windowed = true
				cp.windows = append(cp.windows, i)
			}
			cp.constKeys = append(cp.constKeys, st.Formula.ConstantKeys()...)
			continue
		}
		log.Error().Err(st.Err).Str("profileVersion", scope.ProfileVersionToken).Str("metric", st.Key).
			Msg("A published calculated metric does not compile; it will produce no value for any reading of this version")
	}
	// A metric whose type no formula can produce is not in the plan at all.
	if len(cp.metas) < len(byKey) {
		have := make(map[string]bool, len(cp.metas))
		for _, m := range cp.metas {
			have[m.key] = true
		}
		for _, m := range byKey {
			if !have[m.m.MetricKey] {
				cp.untyped = append(cp.untyped, metaOf(m))
			}
		}
		sort.Slice(cp.untyped, func(a, b int) bool { return cp.untyped[a].key < cp.untyped[b].key })
	}
	if len(cp.constKeys) > 0 {
		sort.Strings(cp.constKeys)
		cp.constKeys = slices.Compact(cp.constKeys)
	}

	for i := 0; i < plan.Len(); i++ {
		f := plan.Step(i).Formula
		if f == nil {
			continue
		}
		for _, key := range f.InputKeys() {
			pos, _ := plan.Env().Index(key)
			// Every declaration of the key: the resolver reads a key's LAST one (byKey),
			// and marking all of them keeps that true whichever it is. A calculated metric's
			// value reaches the formulas that read it through the plan, not through a slot.
			for j := range metrics {
				if metrics[j].m.MetricKey == key && !metrics[j].Calculated() {
					metrics[j].inputSlot = pos + 1
				}
			}
		}
	}
	return cp
}

// WindowAverages freezes the definitions for event-processing from the same published
// version as the readings. Another input alone cannot advance the averaged series.
func (r ProfileResolution) WindowAverages(payload *resolvedevent.ResolvedMeasurementsPayload) []*resolvedevent.PWindowAverage {
	if r.calc == nil || len(r.calc.windows) == 0 {
		return nil
	}
	var out []*resolvedevent.PWindowAverage
	for _, i := range r.calc.windows {
		f := r.calc.plan.Step(i).Formula
		avg, _ := f.Window()
		reading := readingOf(payload, avg.Metric)
		if reading == nil {
			continue
		}
		m := r.byKey[f.Key()].m
		a := &resolvedevent.PWindowAverage{
			Key: f.Key(), Expression: f.Expression(), DataType: m.DataType, Classifier: uint64(m.ID),
		}
		if m.Unit != nil {
			a.Unit = new(*m.Unit)
		}
		if m.MinValue != nil {
			a.Min = new(*m.MinValue)
		}
		if m.MaxValue != nil {
			a.Max = new(*m.MaxValue)
		}
		// The unit stamped on the reading from its own version. A draft does not say one.
		if reading.Unit != nil {
			a.MetricUnit = new(*reading.Unit)
		}
		for _, key := range f.InputKeys() {
			a.Inputs = append(a.Inputs, &resolvedevent.PWindowAverage_Input{Key: key, DataType: r.byKey[key].DataType()})
		}
		// calcfield refuses direct device constants in a window formula.
		out = append(out, a)
	}
	return out
}

// readingOf is the payload's first reading of a metric, or nil.
func readingOf(payload *resolvedevent.ResolvedMeasurementsPayload, key string) *resolvedevent.ResolvedMeasurementEntry {
	for i := range payload.Entries {
		for j := range payload.Entries[i].Entries {
			if entry := &payload.Entries[i].Entries[j]; entry.Name == key {
				return entry
			}
		}
	}
	return nil
}

func metaOf(m *ResolvedMetric) calcMeta {
	return calcMeta{key: m.m.MetricKey, classifier: uint64(m.m.ID), unit: m.m.Unit, dataType: m.m.DataType}
}

// resolvedFormulaInputs is formulaInputs over a resolution's projection: the measured
// metrics a formula may read, the first declaration of each key, in declaration order.
func resolvedFormulaInputs(metrics []ResolvedMetric) []calcfield.Input {
	inputs := make([]calcfield.Input, 0, len(metrics))
	seen := make(map[string]bool, len(metrics))
	for i := range metrics {
		m := &metrics[i].m
		if metrics[i].Calculated() || m.MetricKey == "" || seen[m.MetricKey] {
			continue
		}
		t, ok := calcfield.ParseType(m.DataType)
		if !ok {
			continue
		}
		seen[m.MetricKey] = true
		inputs = append(inputs, calcfield.Input{Key: m.MetricKey, Type: t})
	}
	return inputs
}

// CalculatedCount is how many calculated metrics the version declares. Zero — every
// profile without formulas — is the resolver's whole cost for the feature: one compare.
func (r ProfileResolution) CalculatedCount() int {
	if r.calc == nil {
		return 0
	}
	return len(r.calc.metas) + len(r.calc.untyped)
}

// DeviceConstants reads, from a device's metadata, the numeric constants this version's
// formulas read as `device.name` (ADR-082, per-device constants). Call it once per EVENT, with
// the metadata of the device record the resolver already holds, and hand the result to
// BeginCalculation for every sample entry of the event.
//
// 🔴 It returns nil WITHOUT TOUCHING the metadata when the version reads no constant, which is
// every version that has no formulas and every one whose formulas read only measurements: the
// whole cost of the feature on those profiles is this one compare. The resolution caches
// nothing per device (the per-type cache is unchanged); the values come from the device
// record's own cache, evicted on every device write, and are frozen into each computed value
// when it is computed.
//
// Strict by construction, one outcome per name the formulas read: a JSON number is a constant;
// a key the metadata lacks is absent (a formula reading it is skipped as missing_input); a
// value that is not a finite number — a string, a boolean, an object, an array, null, or a
// number out of range — is present but unusable (invalid_input), never read as zero and never
// coerced from text. Of a key repeated in the document the last wins, as JSON decoders do.
// Metadata that is not a JSON object has no constants.
func (r ProfileResolution) DeviceConstants(metadata *datatypes.JSON) []calcfield.Constant {
	if r.calc == nil || len(r.calc.constKeys) == 0 || metadata == nil {
		return nil
	}
	return readConstants(*metadata, r.calc.constKeys)
}

// ReadsDeviceConstants reports whether this version's formulas read any device constant:
// ConstantKeys without the copy, for the resolver's per-event check.
func (r ProfileResolution) ReadsDeviceConstants() bool {
	return r.calc != nil && len(r.calc.constKeys) > 0
}

// ConstantKeys returns the device constants this version's formulas read, sorted; empty when
// none. A copy.
func (r ProfileResolution) ConstantKeys() []string {
	if r.calc == nil {
		return nil
	}
	return slices.Clone(r.calc.constKeys)
}

// Calculation is one sample's evaluation of a version's calculated metrics: take one
// with BeginCalculation, Set each measured value the entry carries, Append the computed
// values, Release it. It is not safe for concurrent use; one resolver uses one at a time.
//
// It shares the resolution's compiled plan, which is immutable, and owns a pooled sample
// that nothing else holds, so it hands out nothing of the resolution that could be written.
type Calculation struct {
	plan   *calcPlan
	sample *calcfield.Sample
}

// BeginCalculation takes an empty Calculation for one sample entry. Call it only when
// CalculatedCount is not zero; on a resolution with none it returns one that appends
// nothing.
//
// constants are the device's (DeviceConstants), shared by every entry of the event and not
// copied: the caller must leave the slice alone until the last Release.
func (r ProfileResolution) BeginCalculation(constants []calcfield.Constant) Calculation {
	c := Calculation{plan: r.calc}
	if r.calc != nil && r.calc.plan != nil {
		c.sample = r.calc.plan.Env().Sample()
		c.sample.UseConstants(constants)
	}
	return c
}

// Set records the raw value the sample entry carries for m, when a formula reads it. It is
// parsed once, as m's declared type; a value that does not parse makes the formulas that
// read it skip as invalid_input, never read as zero.
func (c Calculation) Set(m *ResolvedMetric, raw string) {
	if m.inputSlot == 0 || c.sample == nil {
		return
	}
	_ = c.sample.SetAt(m.inputSlot-1, raw) // a refused value is recorded on the sample
}

// CalculationObserver is told the outcome of every calculated metric of every sample.
type CalculationObserver interface {
	// Computed is a value produced and appended.
	Computed(key string)
	// Skipped is a metric that produced no value for the sample, and why. err is the
	// underlying error, when there is one, for a log line.
	Skipped(key string, reason calcfield.SkipReason, err error)
}

// Append evaluates every calculated metric against the values Set so far, in dependency
// order, and appends each one that produced a value to dst as a Derived entry, stamped with its
// definition's classifier, unit and data type exactly as a device-sent value of it would have
// been. A metric that produced nothing is reported to obs and appends nothing: one missing
// value, never a plausible one and never a failed reading.
//
// A metric whose measured inputs (directly, or through the calculated metrics it reads) are
// ALL absent from the sample is not applicable to it: nothing is evaluated and nothing is
// reported, because that is a device sending its inputs in separate messages, not a failure.
// A sample carrying some of the inputs but not one the formula requires is a skip
// (missing_input). A formula that requires no measured input and no such gated calculated
// metric (every input has()-guarded) is evaluated on every sample, as before.
//
// A formula that reads another calculated metric reads the value this appended for it — the
// string the resolved event carries, parsed as the metric's declared type — and, when that metric
// produced none, finds it absent: it skips as missing_input unless it guards the read with
// has(). So a chain's values are a function of the sample alone, whatever the order they are
// appended in, and the Recalculate of a draft computes the same ones.
func (c Calculation) Append(dst []resolvedevent.ResolvedMeasurementEntry, obs CalculationObserver) []resolvedevent.ResolvedMeasurementEntry {
	if c.plan == nil {
		return dst
	}
	for i := range c.plan.untyped {
		obs.Skipped(c.plan.untyped[i].key, calcfield.SkipEvalError,
			fmt.Errorf("data type %s cannot be calculated", c.plan.untyped[i].dataType))
	}
	if c.plan.plan == nil {
		for i := range c.plan.metas {
			obs.Skipped(c.plan.metas[i].key, calcfield.SkipEvalError, c.plan.planErr)
		}
		return dst
	}
	for i := range c.plan.metas {
		cf := &c.plan.metas[i]
		if cf.windowed || !c.plan.plan.Applicable(c.sample, i) {
			continue // the sample carries none of this formula's inputs: not its sample, not a skip
		}
		out := c.plan.plan.Eval(c.sample, i)
		if !out.OK() {
			obs.Skipped(cf.key, out.Skip, out.Err)
			continue
		}
		// The entry's own copies of the stamp, in one allocation: an entry travels to every
		// consumer, so it must never point into the shared plan.
		st := &derivedStamp{classifier: cf.classifier, dataType: cf.dataType}
		entry := resolvedevent.ResolvedMeasurementEntry{Name: cf.key, Value: out.Value, Classifier: &st.classifier,
			DataType: &st.dataType, Derived: true}
		if cf.unit != nil {
			st.unit = *cf.unit
			entry.Unit = &st.unit
		}
		dst = append(dst, entry)
		obs.Computed(cf.key)
	}
	return dst
}

// derivedStamp backs a derived entry's classifier, data type and unit pointers.
type derivedStamp struct {
	classifier     uint64
	dataType, unit string
}

// Release returns the Calculation's sample to its pool. The Calculation must not be used
// afterwards.
func (c Calculation) Release() {
	if c.sample != nil {
		c.sample.Release()
	}
}
