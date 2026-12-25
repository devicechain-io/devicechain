// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package contract

import (
	"encoding/json"
	"fmt"
)

// WindowedMetricsToken is the token of the one entry of a DetectionRulesPublishedEvent that is not
// a detection rule: the version's calculated metrics whose formulas use a time function
// (`window.avg(temp, "10m")`). They need the recent past, so event-processing computes them, and
// they travel with the rules because they are published, stored, reconciled and retired exactly
// as the rules are. `~` is outside the token grammar, so no rule can have this token.
//
// An event-processing that predates them cannot decode the entry as a rule: it logs that and runs
// the rest.
const WindowedMetricsToken = "~windowed-metrics"

// windowedMetricsType marks the definition, which a rule decoder reads as an unknown type.
const windowedMetricsType = "windowedMetrics"

// WindowedMetrics is the definition carried under WindowedMetricsToken.
type WindowedMetrics struct {
	Type string `json:"type"`
	// Inputs are the metrics the formulas read, and only those.
	Inputs  []WindowedMetricInput `json:"inputs"`
	Metrics []WindowedMetric      `json:"metrics"`
}

// WindowedMetricInput is one metric a formula reads.
type WindowedMetricInput struct {
	Key      string `json:"key"`
	DataType string `json:"dataType"`
}

// WindowedMetric is one calculated metric: its formula and what its values are stamped with.
type WindowedMetric struct {
	Key        string   `json:"key"`
	Expression string   `json:"expression"`
	DataType   string   `json:"dataType"`
	Min        *float64 `json:"min,omitempty"`
	Max        *float64 `json:"max,omitempty"`
	Unit       *string  `json:"unit,omitempty"`
	Classifier uint64   `json:"classifier"`
}

// PublishedRule is the entry that carries w.
func (w WindowedMetrics) PublishedRule() (PublishedDetectionRule, error) {
	w.Type = windowedMetricsType
	def, err := json.Marshal(w)
	if err != nil {
		return PublishedDetectionRule{}, err
	}
	return PublishedDetectionRule{Token: WindowedMetricsToken, Definition: string(def)}, nil
}

// ParseWindowedMetrics reads the definition carried under WindowedMetricsToken.
func ParseWindowedMetrics(definition string) (*WindowedMetrics, error) {
	var w WindowedMetrics
	if err := json.Unmarshal([]byte(definition), &w); err != nil {
		return nil, fmt.Errorf("the windowed calculated metrics do not parse: %w", err)
	}
	if w.Type != windowedMetricsType {
		return nil, fmt.Errorf("the windowed calculated metrics have type %q, not %q", w.Type, windowedMetricsType)
	}
	return &w, nil
}
