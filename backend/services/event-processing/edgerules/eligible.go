// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package edgerules

import (
	"encoding/json"
	"time"

	"github.com/devicechain-io/dc-device-management/contract"
)

const maxDefinitionBytes = 12 << 10

type refusal string

func (r refusal) Error() string { return string(r) }

type Assessment struct {
	contract.EdgePair
	Reason string
}

// Selection preserves request order and multiplicity. Definitions are available
// only for a complete, accepted selection. Reason covers the selection as a whole.
type Selection struct {
	Pairs       []Assessment
	Reason      string
	Definitions []Definition
}

// Explain checks the original request against the active profiles keyed by child.
// An empty request cannot authorize deployment. Disable is a separate operation.
func Explain(tenant string, pairs []contract.EdgePair, profiles map[string]contract.EdgeProfile, lateness time.Duration) Selection {
	result := Selection{Pairs: make([]Assessment, len(pairs))}
	if len(pairs) == 0 {
		return Selection{Reason: "empty_selection"}
	}
	if len(pairs) > contract.MaxEdgePairs {
		result.Reason = "too_many_pairs"
		for i, pair := range pairs {
			result.Pairs[i] = Assessment{pair, result.Reason}
		}
		return result
	}

	counts := make(map[contract.EdgePair]int)
	for _, pair := range pairs {
		counts[pair]++
	}
	defs := make([]Definition, len(pairs))
	for i, pair := range pairs {
		reason := "duplicate_pair"
		if counts[pair] == 1 {
			defs[i], reason = assess(tenant, pair, profiles[pair.Child], lateness)
		}
		result.Pairs[i] = Assessment{pair, reason}
		if reason != "" {
			result.Reason = "ineligible_pairs"
		}
	}
	if result.Reason != "" {
		return result
	}
	// Budget the serialized pins, including JSON escaping. The deployment
	// writer must also check the final plan with its owner and generation.
	data, err := json.Marshal(defs)
	if err != nil || len(data) > maxDefinitionBytes {
		result.Reason = "selection_too_large"
		return result
	}
	result.Definitions = defs
	return result
}

func assess(tenant string, pair contract.EdgePair, p contract.EdgeProfile, lateness time.Duration) (Definition, string) {
	rule, found := p.Rules[pair.Rule]
	switch {
	case p.Tenant == "" || p.Tenant != tenant:
		return Definition{}, "child_unavailable"
	case p.Disabled:
		return Definition{}, "child_disabled"
	case p.ProfileVersionToken == "":
		return Definition{}, "no_active_profile"
	case !found:
		return Definition{}, "rule_missing"
	case !rule.Enabled:
		return Definition{}, "rule_disabled"
	case rule.Scoped:
		return Definition{}, "group_scope"
	case len(rule.Definition) > maxDefinitionBytes:
		return Definition{}, "rule_too_large"
	}
	d := Definition{
		Semantics:           SemanticsV1,
		Tenant:              tenant,
		Device:              pair.Child,
		ProfileVersionToken: p.ProfileVersionToken,
		RuleToken:           pair.Rule,
		RuleJSON:            rule.Definition,
		Lateness:            lateness,
	}
	compiled, err := compileThreshold(d)
	if err != nil {
		if reason, ok := err.(refusal); ok {
			return Definition{}, string(reason)
		}
		return Definition{}, "invalid_definition"
	}
	metric, found := p.Metrics[compiled.GateMetric]
	switch {
	case !found:
		return Definition{}, "metric_missing"
	case metric.Calculated:
		return Definition{}, "calculated_metric"
	case !metric.Double:
		return Definition{}, "metric_type"
	}
	return d, ""
}
