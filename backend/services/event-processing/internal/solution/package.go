// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package solution

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/devicechain-io/dc-event-processing/internal/rules"
	"github.com/devicechain-io/dc-microservice/solutionwire"
	strict "sigs.k8s.io/json"
)

const packageVersion = 1

// The file has no profile, bindings or action documents. Each alarm's local
// key is also its fixed alarm key. Revision is independent of the format version.
type automationPackage struct {
	Version  int             `json:"version"`
	Label    string          `json:"label"`
	Revision int             `json:"revision"`
	Metrics  []packageMetric `json:"metrics"`
	Alarms   []packageAlarm  `json:"alarms"`
}

type packageMetric struct {
	Key      string  `json:"key"`
	DataType string  `json:"dataType"`
	Unit     *string `json:"unit"` // Empty means unitless. Missing is ambiguous.
}

type packageAlarm struct {
	Key        string   `json:"key"`
	Metric     string   `json:"metric"`
	Op         string   `json:"op"`
	Threshold  *float64 `json:"threshold"`
	ForSeconds *int     `json:"forSeconds"` // Zero for a threshold. Never infer a missing hold.
	Severity   string   `json:"severity"`
}

// CompiledPackage carries the label in Recipe.Name and the file's own revision.
type CompiledPackage struct {
	*Compiled
	Revision int
}

// CompilePackage checks a file using the recipe compiler. The synthetic bundle
// is for inspection and engine checks only. Its tokens have no target identity.
func CompilePackage(text string) (*CompiledPackage, error) {
	if len(text) > maxRecipeBytes {
		return nil, errors.New("the package exceeds 32 KiB")
	}
	// Inspect the array sizes before decoding individual measurements or alarms.
	var lists struct {
		Metrics []json.RawMessage `json:"metrics"`
		Alarms  []json.RawMessage `json:"alarms"`
	}
	if json.Unmarshal([]byte(text), &lists) != nil {
		return nil, errors.New("use a JSON package with measurement and alarm lists")
	}
	if len(lists.Metrics) > solutionwire.MaxMetrics || len(lists.Alarms) > solutionwire.MaxRules {
		return nil, errors.New("select at most eight measurements and eight alarms")
	}
	var p automationPackage
	issues, err := strict.UnmarshalStrict([]byte(text), &p)
	if err != nil || len(issues) != 0 || !utf8.ValidString(text) {
		return nil, errors.New("use one JSON document with only known fields and no duplicate keys")
	}
	if p.Version != packageVersion || p.Revision < 1 {
		return nil, errors.New("the package needs format version 1 and a positive revision")
	}
	if len(p.Alarms) == 0 {
		return nil, errors.New("select at least one alarm")
	}
	r := Recipe{Version: RecipeVersion, Token: "package", Name: p.Label, Dashboard: "alarms"}
	used := map[string]bool{}
	for i, a := range p.Alarms {
		if a.ForSeconds == nil {
			return nil, fmt.Errorf("alarm %d needs a hold time in seconds", i+1)
		}
		r.Alarms = append(r.Alarms, Alarm{Key: a.Key, Name: a.Key, Metric: a.Metric, Op: a.Op,
			Threshold: a.Threshold, ForSeconds: *a.ForSeconds, Severity: a.Severity})
		used[a.Metric] = true
	}
	for i, m := range p.Metrics {
		if m.Unit == nil || !used[m.Key] {
			return nil, fmt.Errorf("metric %d needs an explicit unit and a matching alarm", i+1)
		}
		r.Metrics = append(r.Metrics, Metric{Key: m.Key, Name: m.Key, DataType: m.DataType, Unit: *m.Unit})
	}
	c, diags := r.compile()
	if len(diags) != 0 {
		reason := strings.ToLower(strings.ReplaceAll(diags[0].Code, "_", " "))
		return nil, fmt.Errorf("check %s in the package (%s)", diags[0].Path, reason)
	}
	return &CompiledPackage{Compiled: c, Revision: p.Revision}, nil
}

// SourceRule is one selected rule of a published profile version.
type SourceRule struct {
	Definition  []byte
	Enabled     bool
	GroupScoped bool // limited to an entity group
}

// SourceMetric is one metric of the same version. Unit is empty when it has none.
type SourceMetric struct {
	Key, DataType, Unit string
	Calculated          bool
}

// ExportPackage takes selected rules and the metric catalog from the same
// snapshot. Only the measured inputs actually used by those rules travel. The
// format has no field for a tenant, token or name of the source. An alarm or
// metric key may be spelled like a token and still travels: it is a key.
func ExportPackage(label string, revision int, selected []SourceRule, metrics []SourceMetric) (string, error) {
	if len(selected) == 0 || len(selected) > solutionwire.MaxRules {
		return "", fmt.Errorf("select between 1 and %d rules", solutionwire.MaxRules)
	}
	p := automationPackage{Version: packageVersion, Label: label, Revision: revision}
	originals := make([]rules.Rule, len(selected))
	seen := map[string]bool{}
	for i, source := range selected {
		a, original, err := portableAlarm(source)
		if err != nil {
			return "", fmt.Errorf("rule %d: %w", i+1, err)
		}
		originals[i] = original
		p.Alarms = append(p.Alarms, a)
		if seen[a.Metric] {
			continue
		}
		seen[a.Metric] = true
		var found *SourceMetric
		for j := range metrics {
			if metrics[j].Key == a.Metric {
				if found != nil {
					return "", fmt.Errorf("rule %d matches multiple metrics", i+1)
				}
				found = &metrics[j]
			}
		}
		if found == nil || found.Calculated {
			return "", fmt.Errorf("rule %d needs a measured metric", i+1)
		}
		p.Metrics = append(p.Metrics, packageMetric{Key: a.Metric, DataType: found.DataType, Unit: &found.Unit})
	}

	data, err := json.Marshal(p)
	if err != nil {
		return "", errors.New("the package cannot be encoded")
	}
	text := string(data)
	c, err := CompilePackage(text)
	if err != nil {
		return "", err
	}
	// Compare the actual recompiled definitions, including any future rule fields.
	for i, original := range originals {
		rebuilt, err := rules.Decode(c.Bundle.Rules[i].Definition)
		if err != nil || !reflect.DeepEqual(original, rebuilt) {
			return "", fmt.Errorf("rule %d would change when rebuilt from the package", i+1)
		}
	}
	return text, nil
}

func portableAlarm(source SourceRule) (packageAlarm, rules.Rule, error) {
	if !source.Enabled || source.GroupScoped {
		return packageAlarm{}, rules.Rule{}, errors.New("select an enabled profile-wide rule without group scope")
	}
	var r rules.Rule
	issues, err := strict.UnmarshalStrict(source.Definition, &r)
	if err != nil || len(issues) != 0 || !utf8.Valid(source.Definition) {
		return packageAlarm{}, rules.Rule{}, errors.New("invalid rule definition or unknown or duplicate field")
	}
	if (r.Type != rules.TypeThreshold && r.Type != rules.TypeDuration) || r.When.Threshold == nil {
		return packageAlarm{}, rules.Rule{}, errors.New("use a threshold or duration with a fixed numeric limit")
	}
	if len(r.Actions) != 1 || r.Actions[0].Type != rules.ActionRaiseAlarm || r.Actions[0].RaiseAlarm == nil {
		return packageAlarm{}, rules.Rule{}, errors.New("use exactly one raiseAlarm action")
	}
	key := r.Actions[0].RaiseAlarm.AlarmKey
	if key == "" || r.Actions[0].Guard != "" || r.Actions[0].RaiseAlarm.AlarmKeyTemplate != "" {
		return packageAlarm{}, rules.Rule{}, errors.New("use a fixed alarm key without a guard or template")
	}
	// Discard runtime identity and authoring prose. Only the local key supplies a name.
	r.ID, r.Name, r.Description = "", key, ""
	seconds := int(r.Hold.D() / time.Second)
	a := packageAlarm{Key: key, Metric: r.When.Metric, Op: string(r.When.Op),
		Threshold: r.When.Threshold, ForSeconds: &seconds, Severity: string(r.Severity)}
	return a, r, nil
}
