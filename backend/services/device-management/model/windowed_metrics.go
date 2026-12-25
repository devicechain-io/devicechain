// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-microservice/calcfield"
	"gorm.io/datatypes"
)

// publishedRules is everything a version's published-rule fact carries: its enabled detection
// rules, and, when a formula uses a time function, the one entry event-processing computes such
// metrics from. The fact and the reconcile door both build it here, so they cannot disagree. The
// rule ceiling counts enabledSnapshotRulesStrict instead: a calculated metric is not a rule.
func publishedRules(snapshot datatypes.JSON) ([]PublishedDetectionRule, error) {
	rules, err := enabledSnapshotRulesStrict(snapshot)
	if err != nil {
		return nil, err
	}
	snap, err := parseProfileSnapshot(snapshot)
	if err != nil {
		return nil, err
	}
	w := NewProfileResolution(ProfileScope{}, snap.Metrics).windowedMetrics()
	if w == nil {
		return rules, nil
	}
	entry, err := w.PublishedRule()
	if err != nil {
		return nil, fmt.Errorf("the windowed calculated metrics cannot be published: %w", err)
	}
	return append(rules, entry), nil
}

// WindowedKeys names the version's runnable calculated metrics whose formula uses a time function.
func (r ProfileResolution) WindowedKeys() []string {
	w := r.windowedMetrics()
	if w == nil {
		return nil
	}
	keys := make([]string, 0, len(w.Metrics))
	for _, m := range w.Metrics {
		keys = append(keys, m.Key)
	}
	return keys
}

// windowedMetrics describes the version's runnable formulas that use a time function, in
// evaluation order, or nil when it has none.
func (r ProfileResolution) windowedMetrics() *contract.WindowedMetrics {
	if r.calc == nil || r.calc.plan == nil {
		return nil
	}
	var w contract.WindowedMetrics
	var reads []string
	for i, meta := range r.calc.metas {
		if !meta.windowed {
			continue
		}
		f := r.calc.plan.Step(i).Formula
		reads = append(reads, f.Reads()...)
		lo, hi := f.Bounds()
		w.Metrics = append(w.Metrics, contract.WindowedMetric{Key: meta.key, Expression: f.Expression(),
			DataType: meta.dataType, Min: lo, Max: hi, Unit: meta.unit, Classifier: meta.classifier})
	}
	if len(w.Metrics) == 0 {
		return nil
	}
	for _, in := range r.calc.plan.Env().Inputs() {
		if slices.Contains(reads, in.Key) {
			w.Inputs = append(w.Inputs, contract.WindowedMetricInput{Key: in.Key, DataType: in.Type.String()})
		}
	}
	return &w
}

// windowed reports whether key is a calculated metric of this version that event-processing
// computes.
func (r ProfileResolution) windowed(key string) bool {
	return r.calc != nil && slices.ContainsFunc(r.calc.metas, func(m calcMeta) bool { return m.windowed && m.key == key })
}

// useWindows names the time functions f uses in the result, and gives each the value typed for it.
// One with no value is a missing input, as an empty window is.
func (result *MetricFormulaTestResult) useWindows(f *calcfield.Formula, typed []MetricValueInput) ([]calcfield.Constant, error) {
	byText := map[string]calcfield.WindowRead{}
	for _, r := range f.Windows() {
		byText[r.String()] = r
		result.Windows = append(result.Windows, r.String())
	}
	if len(byText) > 0 {
		result.Warnings = append(result.Warnings, "the formula uses a time function: its value appears "+
			"a few seconds after the reading, once an earlier reading can no longer arrive, and a window "+
			"starts empty when the profile is published")
	}
	var out []calcfield.Constant
	seen := map[string]bool{}
	for _, v := range typed {
		if seen[v.Key] {
			return nil, &InvalidArgumentError{Msg: fmt.Sprintf("windows name %q more than once", v.Key)}
		}
		seen[v.Key] = true
		r, ok := byText[v.Key]
		if !ok {
			result.Warnings = append(result.Warnings, fmt.Sprintf("the window value for %q is ignored: the formula does not use it", v.Key))
			continue
		}
		n, err := strconv.ParseFloat(v.Value, 64)
		if err != nil {
			return nil, &InvalidArgumentError{Msg: fmt.Sprintf("the window value for %q must be a number", v.Key)}
		}
		out = append(out, r.Value(n))
	}
	return out, nil
}
