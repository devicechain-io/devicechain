// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package solution

import (
	"cmp"
	"encoding/json"
	"math"
	"reflect"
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
	Name       string   `json:"name,omitempty"` // Absent means the key is the name.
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
func CompilePackage(text string) (*CompiledPackage, solutionwire.Refusal) {
	if len(text) > solutionwire.MaxFileBytes {
		return nil, "TOO_LARGE"
	}
	// Inspect the array sizes before decoding individual measurements or alarms.
	var lists struct {
		Metrics []json.RawMessage `json:"metrics"`
		Alarms  []json.RawMessage `json:"alarms"`
	}
	if json.Unmarshal([]byte(text), &lists) != nil {
		return nil, "INVALID_FILE"
	}
	if len(lists.Metrics) > solutionwire.MaxMetrics || len(lists.Alarms) > solutionwire.MaxRules {
		return nil, CodeTooMany
	}
	var p automationPackage
	issues, err := strict.UnmarshalStrict([]byte(text), &p)
	if err != nil || len(issues) != 0 || !utf8.ValidString(text) {
		return nil, "INVALID_FILE"
	}
	if p.Version != packageVersion {
		return nil, "UNKNOWN_FORMAT"
	}
	if p.Revision < 1 || p.Revision > math.MaxInt32 || len(p.Alarms) == 0 {
		return nil, "INVALID_FILE"
	}
	r := Recipe{Version: RecipeVersion, Token: "package", Name: p.Label, Dashboard: "alarms"}
	used := map[string]bool{}
	for _, a := range p.Alarms {
		if a.ForSeconds == nil {
			return nil, "INVALID_FILE"
		}
		r.Alarms = append(r.Alarms, Alarm{Key: a.Key, Name: cmp.Or(a.Name, a.Key), Metric: a.Metric, Op: a.Op,
			Threshold: a.Threshold, ForSeconds: *a.ForSeconds, Severity: a.Severity})
		used[a.Metric] = true
	}
	for _, m := range p.Metrics {
		if m.Unit == nil || !used[m.Key] {
			return nil, "INVALID_FILE"
		}
		r.Metrics = append(r.Metrics, Metric{Key: m.Key, Name: m.Key, DataType: m.DataType, Unit: *m.Unit})
	}
	c, diags := r.compile()
	if len(diags) != 0 {
		return nil, "INVALID_FILE"
	}
	return &CompiledPackage{Compiled: c, Revision: p.Revision}, ""
}

// ExportPackage judges each rule independently, then checks the selection
// together (two portable rules can still collide on the same alarm key).
func ExportPackage(in solutionwire.ExportRequest) (out solutionwire.ExportAnswer) {
	if len(in.Rules) > solutionwire.MaxRules {
		out.Refusal = CodeTooMany
		return
	}
	p := automationPackage{Version: packageVersion, Label: in.Label, Revision: in.Revision}
	seen := map[string]bool{}
	for _, source := range in.Rules {
		a, m, reason := portableAlarm(source, in.Metrics)
		out.Reasons = append(out.Reasons, reason)
		if reason != "" {
			out.Refusal = "NOT_EXPORTABLE"
			continue
		}
		p.Alarms = append(p.Alarms, a)
		if !seen[a.Metric] {
			seen[a.Metric] = true
			p.Metrics = append(p.Metrics, m)
		}
	}
	if in.VerdictsOnly {
		out.Refusal = ""
		return
	}
	if out.Refusal == "" {
		data, err := json.Marshal(p)
		if err != nil {
			out.Refusal = "INVALID_FILE"
		} else if _, out.Refusal = CompilePackage(string(data)); out.Refusal == "" {
			out.FileJSON = string(data)
		}
	}
	return
}

// portableName is the name to write for a rule: empty when the key says the same, or when a
// file carrying it would be refused.
func portableName(name, key string) string {
	c := &checker{}
	c.text("name", name, maxNameRunes, true)
	if len(c.diags) != 0 || name == key {
		return ""
	}
	return name
}

func portableAlarm(source solutionwire.SourceRule, metrics []solutionwire.SourceMetric) (packageAlarm, packageMetric, solutionwire.ExportReason) {
	if !source.Enabled {
		return packageAlarm{}, packageMetric{}, "DISABLED"
	}
	if source.GroupScoped {
		return packageAlarm{}, packageMetric{}, "GROUP_SCOPED"
	}
	var r rules.Rule
	issues, err := strict.UnmarshalStrict(source.Definition, &r)
	if err != nil || len(issues) != 0 || !utf8.Valid(source.Definition) {
		return packageAlarm{}, packageMetric{}, "INVALID_RULE"
	}
	if (r.Type != rules.TypeThreshold && r.Type != rules.TypeDuration) || r.When.Threshold == nil {
		return packageAlarm{}, packageMetric{}, "UNSUPPORTED_CONDITION"
	}
	if len(r.Actions) != 1 || r.Actions[0].Type != rules.ActionRaiseAlarm || r.Actions[0].RaiseAlarm == nil {
		return packageAlarm{}, packageMetric{}, "UNSUPPORTED_ACTION"
	}
	key := r.Actions[0].RaiseAlarm.AlarmKey
	if key == "" || r.Actions[0].Guard != "" || r.Actions[0].RaiseAlarm.AlarmKeyTemplate != "" {
		return packageAlarm{}, packageMetric{}, "ALARM_KEY_NOT_FIXED"
	}
	// Discard runtime identity and authoring prose. Only the rule's name travels, where the
	// importer would accept it; otherwise the local key stands in for it.
	name := portableName(source.Name, key)
	r.ID, r.Name, r.Description = "", cmp.Or(name, key), ""
	seconds := int(r.Hold.D() / time.Second)
	a := packageAlarm{Key: key, Name: name, Metric: r.When.Metric, Op: string(r.When.Op),
		Threshold: r.When.Threshold, ForSeconds: &seconds, Severity: string(r.Severity)}
	var found *solutionwire.SourceMetric
	for i := range metrics {
		if metrics[i].Key == a.Metric {
			if found != nil {
				return a, packageMetric{}, "METRIC_AMBIGUOUS"
			}
			found = &metrics[i]
		}
	}
	if found == nil || found.Calculated {
		return a, packageMetric{}, "METRIC_NOT_MEASURED"
	}
	m := packageMetric{Key: a.Metric, DataType: found.DataType, Unit: &found.Unit}
	// Use a neutral label and revision so file metadata never affects a verdict.
	data, err := json.Marshal(automationPackage{packageVersion, "package", 1, []packageMetric{m}, []packageAlarm{a}})
	c, refusal := CompilePackage(string(data))
	if err != nil || refusal != "" {
		return a, m, "INVALID_RULE"
	}
	rebuilt, err := rules.Decode(c.Bundle.Rules[0].Definition)
	if err != nil || !reflect.DeepEqual(r, rebuilt) {
		return a, m, "WOULD_CHANGE"
	}
	return a, m, ""
}
