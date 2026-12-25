// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"
	"slices"

	"github.com/devicechain-io/dc-device-management/contract"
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
