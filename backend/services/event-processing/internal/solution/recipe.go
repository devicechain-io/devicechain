// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package solution owns the recipe a solution is set up from: what a device measures, which
// readings raise an alarm, and which dashboard layout to start with. A template fills one in the
// Console and a model may propose one, and both go through Compile: nothing a recipe can say
// reaches further than draft readings, alarm-only rules and one of the built-in layouts.
package solution

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/devicechain-io/dc-event-processing/internal/rules"
	"github.com/devicechain-io/dc-microservice/calcfield"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/solutionwire"
)

// RecipeVersion is the recipe format this release reads.
const RecipeVersion = 1

const (
	maxRecipeBytes = 32 << 10
	maxTokenBytes  = 48
	maxKeyBytes    = 32
	maxNameRunes   = 80
	maxTextRunes   = 400
	maxUnitRunes   = 16
	maxHoldSeconds = 24 * 60 * 60
)

// Diagnostic codes. The Console words them and a repair turn quotes them, so they carry no text
// from the recipe.
const (
	CodeInvalidDocument = "INVALID_DOCUMENT"
	CodeRequired        = "REQUIRED"
	CodeInvalidKey      = "INVALID_KEY"
	CodeDuplicate       = "DUPLICATE"
	CodeTooMany         = "TOO_MANY"
	CodeTooLong         = "TOO_LONG"
	CodeNotPlainText    = "NOT_PLAIN_TEXT"
	CodeUnknownValue    = "UNKNOWN_VALUE"
	CodeUnknownMetric   = "UNKNOWN_METRIC"
	CodeWrongComparison = "WRONG_COMPARISON"
	CodeOutOfRange      = "OUT_OF_RANGE"
	CodeRuleRejected    = "RULE_REJECTED"
)

// Diagnostic is one reason a recipe is refused: where, and a stable code.
type Diagnostic struct {
	Path string
	Code string
}

// Recipe is the document.
type Recipe struct {
	Version     int      `json:"version"`
	Token       string   `json:"token"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Metrics     []Metric `json:"metrics"`
	Alarms      []Alarm  `json:"alarms"`
	Dashboard   string   `json:"dashboard"`
}

// Metric is one reading of the device.
type Metric struct {
	Key      string `json:"key"`
	Name     string `json:"name"`
	DataType string `json:"dataType"`
	Unit     string `json:"unit,omitempty"`
}

// Alarm raises while a reading compares true, or once it has for ForSeconds.
type Alarm struct {
	Key        string   `json:"key"`
	Name       string   `json:"name"`
	Metric     string   `json:"metric"`
	Op         string   `json:"op"`
	Threshold  *float64 `json:"threshold"`
	ForSeconds int      `json:"forSeconds,omitempty"`
	Severity   string   `json:"severity"`
}

var (
	dataTypes  = []string{"DOUBLE", "INT", "BOOLEAN"}
	dashboards = []string{"overview", "device", "alarms"}
	severities = []string{"critical", "major", "minor", "warning"}
	numericOps = []string{"gt", "ge", "lt", "le"}
)

// Compiled is an accepted recipe: the bundle device-management creates and the rules to check.
type Compiled struct {
	Recipe Recipe
	Bundle solutionwire.DeviceBundle
	rules  []rules.Rule
}

// Compile decodes, validates and assembles a recipe, and compiles every rule under the production
// limits. It returns either a result or the reasons there is none.
func Compile(text string) (*Compiled, []Diagnostic) {
	r, ok := decode(text)
	if !ok {
		return nil, []Diagnostic{{Code: CodeInvalidDocument}}
	}
	return r.compile()
}

func (r Recipe) compile() (*Compiled, []Diagnostic) {
	if diags := r.validate(); len(diags) > 0 {
		return nil, diags
	}
	out := &Compiled{Recipe: r, Bundle: solutionwire.DeviceBundle{
		Version:    solutionwire.Version,
		Profile:    solutionwire.Entity{Token: r.Token, Name: r.Name, Description: r.Description},
		DeviceType: solutionwire.Entity{Token: r.Token, Name: r.Name, Description: r.Description},
		Rules:      []solutionwire.Rule{},
	}}
	for _, m := range r.Metrics {
		out.Bundle.Metrics = append(out.Bundle.Metrics, solutionwire.Metric{
			Token: r.Token + "-" + m.Key, Key: m.Key, Name: m.Name, DataType: m.DataType, Unit: m.Unit})
	}
	var diags []Diagnostic
	for i, a := range r.Alarms {
		rule := a.rule()
		definition, err := json.Marshal(rule)
		if err == nil {
			rule.ID = a.Key // Compile needs an id; the stored definition carries none.
			_, err = rules.Compile(rule, rules.DefaultLimits())
		}
		if err != nil {
			diags = append(diags, Diagnostic{Path: fmt.Sprintf("alarms[%d]", i), Code: CodeRuleRejected})
			continue
		}
		out.rules = append(out.rules, rule)
		out.Bundle.Rules = append(out.Bundle.Rules, solutionwire.Rule{
			Token: r.Token + "-" + a.Key, Name: a.Name, Definition: definition})
	}
	if len(diags) > 0 {
		return nil, diags
	}
	return out, nil
}

func decode(text string) (Recipe, bool) {
	var r Recipe
	if len(text) > maxRecipeBytes {
		return r, false
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(text)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return r, false
	}
	if r.Alarms == nil {
		r.Alarms = []Alarm{} // Left out or null: readers of the document get a list.
	}
	_, err := dec.Token()
	return r, errors.Is(err, io.EOF) && r.Version == RecipeVersion
}

// hold is how long the condition must last. validate refuses more than maxHoldSeconds; the bound here
// keeps the product in range whoever calls.
func (a Alarm) hold() time.Duration {
	return time.Duration(min(a.ForSeconds, maxHoldSeconds)) * time.Second
}

// rule is the alarm as a detection rule. Its only action raises the alarm.
func (a Alarm) rule() rules.Rule {
	r := rules.Rule{Name: a.Name, Type: rules.TypeThreshold, Severity: rules.Severity(a.Severity),
		When:    rules.Condition{Metric: a.Metric, Op: rules.CompareOp(a.Op), Threshold: a.Threshold},
		Actions: []rules.Action{{Type: rules.ActionRaiseAlarm, RaiseAlarm: &rules.RaiseAlarmAction{AlarmKey: a.Key}}}}
	if a.ForSeconds > 0 {
		r.Type, r.Hold = rules.TypeDuration, rules.Duration(a.hold())
	}
	return r
}

type checker struct{ diags []Diagnostic }

func (c *checker) add(path, code string) {
	c.diags = append(c.diags, Diagnostic{Path: path, Code: code})
}

func (c *checker) key(path, value string, limit int) {
	switch {
	case value == "":
		c.add(path, CodeRequired)
	case len(value) > limit:
		c.add(path, CodeTooLong)
	case core.ValidateToken(value) != nil:
		c.add(path, CodeInvalidKey)
	}
}

// text accepts one line of plain prose. Addresses are refused because a proposal has no use for
// one and a reader might follow it.
func (c *checker) text(path, value string, limit int, required bool) {
	switch {
	case strings.TrimSpace(value) == "":
		if required {
			c.add(path, CodeRequired)
		}
	case utf8.RuneCountInString(value) > limit:
		c.add(path, CodeTooLong)
	case !plainText(value):
		c.add(path, CodeNotPlainText)
	}
}

func plainText(value string) bool {
	lower := strings.ToLower(value)
	return utf8.ValidString(value) && !strings.Contains(lower, "://") && !strings.Contains(lower, "www.") &&
		!strings.ContainsAny(value, "<>") && !strings.ContainsFunc(value, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	})
}

func (c *checker) oneOf(path, value string, allowed []string) {
	if !slices.Contains(allowed, value) {
		c.add(path, CodeUnknownValue)
	}
}

func (r Recipe) validate() []Diagnostic {
	c := &checker{}
	c.key("token", r.Token, maxTokenBytes)
	c.text("name", r.Name, maxNameRunes, true)
	c.text("description", r.Description, maxTextRunes, false)
	c.oneOf("dashboard", r.Dashboard, dashboards)
	if len(r.Metrics) == 0 {
		c.add("metrics", CodeRequired)
	}
	if len(r.Metrics) > solutionwire.MaxMetrics {
		c.add("metrics", CodeTooMany)
	}
	if len(r.Alarms) > solutionwire.MaxRules {
		c.add("alarms", CodeTooMany)
	}
	if len(c.diags) > 0 && (len(r.Metrics) > solutionwire.MaxMetrics || len(r.Alarms) > solutionwire.MaxRules) {
		return c.diags // Not worth a diagnostic per entry of an oversized list.
	}
	types := map[string]string{}
	for i, m := range r.Metrics {
		at := fmt.Sprintf("metrics[%d].", i)
		c.key(at+"key", m.Key, maxKeyBytes)
		c.text(at+"name", m.Name, maxNameRunes, true)
		c.text(at+"unit", m.Unit, maxUnitRunes, false)
		c.oneOf(at+"dataType", m.DataType, dataTypes)
		if _, seen := types[m.Key]; seen {
			c.add(at+"key", CodeDuplicate)
		}
		types[m.Key] = m.DataType
	}
	keys := map[string]bool{}
	for i, a := range r.Alarms {
		at := fmt.Sprintf("alarms[%d].", i)
		c.key(at+"key", a.Key, maxKeyBytes)
		c.text(at+"name", a.Name, maxNameRunes, true)
		c.oneOf(at+"severity", a.Severity, severities)
		if keys[a.Key] {
			c.add(at+"key", CodeDuplicate)
		}
		keys[a.Key] = true
		if a.ForSeconds < 0 || a.ForSeconds > maxHoldSeconds {
			c.add(at+"forSeconds", CodeOutOfRange)
		}
		dataType, known := types[a.Metric]
		if !known {
			c.add(at+"metric", CodeUnknownMetric)
		}
		c.comparison(at, a, dataType)
	}
	return c.diags
}

func (c *checker) comparison(at string, a Alarm, dataType string) {
	ops := numericOps
	if dataType == "BOOLEAN" {
		ops = []string{"eq"}
	}
	if !slices.Contains(ops, a.Op) {
		c.add(at+"op", CodeWrongComparison)
	}
	switch {
	case a.Threshold == nil:
		c.add(at+"threshold", CodeRequired)
	case math.Abs(*a.Threshold) >= calcfield.StoredMagnitude,
		dataType == "BOOLEAN" && *a.Threshold != 0 && *a.Threshold != 1,
		dataType == "INT" && *a.Threshold != math.Trunc(*a.Threshold):
		c.add(at+"threshold", CodeOutOfRange)
	default:
		// The checks feed the engine directly; a value ingestion refuses would pass there and never live.
		if quiet, alarm := sides(a, dataType); max(math.Abs(quiet), math.Abs(alarm)) >= calcfield.StoredMagnitude {
			c.add(at+"threshold", CodeOutOfRange)
		}
	}
}
