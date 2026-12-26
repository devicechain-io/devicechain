// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package runtime

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-event-processing/internal/rules"
	"github.com/devicechain-io/dc-microservice/calcfield"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
)

// A profile version's calculated metrics that use a time function (dmcontract.WindowedMetricsToken).
// They are compiled once per version, like a rule, and run by WindowStore.

// windowedType is the entry's Type. It is no authored rule type and is never served.
const windowedType rules.RuleType = "windowedMetrics"

// Windowed is a version's compiled windowed metrics.
type Windowed struct {
	plan    *calcfield.Plan
	metas   map[string]dmcontract.WindowedMetric
	windows *calcfield.Windows
	// inputs is every metric the formulas read, within the reading or through a window.
	inputs map[string]struct{}
	// digest identifies the definition, however its JSON was written: windows kept for another
	// definition are not these.
	digest string
}

// compileWindowed compiles the version's windowed metrics.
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
	canonical, err := json.Marshal(def)
	if err != nil {
		return ScopedRule{}, err
	}
	sum := sha256.Sum256(canonical)
	w.digest = base64.RawStdEncoding.EncodeToString(sum[:9])
	return ScopedRule{Tenant: tenant, ProfileVersionToken: versionToken, Definition: definition, Windowed: w,
		Compiled: &rules.CompiledRule{ID: id, Type: windowedType}}, nil
}

// reads reports whether the sample carries a metric a formula reads, directly or through a window.
func (w *Windowed) reads(sample resolvedevent.ResolvedMeasurementsEntry) bool {
	for _, m := range sample.Entries {
		if _, ok := w.inputs[m.Name]; ok {
			return true
		}
	}
	return false
}

// WindowedComputed is the outcome of a windowed metric that got a value, beside calcfield's
// reasons for giving none.
const WindowedComputed = "computed"

// values evaluates the formulas for one reading and what its windows hold.
func (w *Windowed) values(reading []resolvedevent.ResolvedMeasurementEntry, windows []*float64, record func(outcome string)) []resolvedevent.ResolvedMeasurementEntry {
	sample := w.plan.Env().Sample()
	defer sample.Release()
	for _, r := range reading {
		if _, reads := w.inputs[r.Name]; reads {
			_, _ = sample.Set(r.Name, r.Value) // a refused value is recorded on the sample
		}
	}
	sample.UseWindows(w.windows.Constants(windows))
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
