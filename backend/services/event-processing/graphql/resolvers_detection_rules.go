// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/devicechain-io/dc-event-processing/internal/rules"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/limit"
)

// MaxRulesPerValidation is the most rules one validateDetectionRules call compiles;
// more is refused with LIMIT_EXCEEDED before any rule is decoded or compiled. It is a
// fixed, generous bound, far above any real profile, deliberately not the per-tenant
// rule budget, which only warns today: capping the gate at it would refuse profiles
// that already publish. Device-management refuses a publish above the same number
// itself (model.MaxEnabledDetectionRulesPerPublish) so an author sees the bound instead
// of "validation unavailable". The two numbers must move together; TestRuleCountBoundAgreesWithThePublishBound in event-processing pins them.
const MaxRulesPerValidation = 1000

// detectionRuleInput is one rule submitted to the validation gate: its authoring token
// (for error anchoring) and the opaque rules.Rule JSON to compile.
type detectionRuleInput struct {
	Token       string
	Definition  string
	GroupScoped bool
}

// detectionMetricInput is one metric of the profile the rules belong to: its key and data type.
type detectionMetricInput struct {
	Key      string
	DataType string
}

// validateArgs are validateDetectionRules' arguments. Metrics is optional: omitted means the
// caller did not send the profile's metric types and no STRING-metric warning is given.
type validateArgs = struct {
	Rules   []detectionRuleInput
	Metrics *[]detectionMetricInput
}

// MaxMetricsPerValidation bounds the optional metric list of one validation call.
const MaxMetricsPerValidation = 1000

// ValidateDetectionRules compiles and cost-gates a batch of detection-rule definitions —
// the ADR-044 synchronous validation gate device-management calls at profile publish
// (ADR-051 slice 4b) so a profile carrying an uncompilable rule fails closed. It is the
// single-homed authority for rule structure, type coherence, CEL type-checking, and the
// predicate-cost ceiling: device-management stores the rule blob opaquely and never parses
// the taxonomy, so this is where a bad rule is actually caught.
//
// It gates on device:read — the least-privilege authority for a read-only check over the
// device/profile aggregate that rules belong to (the caller mints a service token carrying
// only it). The compile is pure: no state is read or written, so a hostile caller can gain
// nothing beyond a CEL-compilation oracle, which the cost gate and auth already bound;
// the rule count is bounded by MaxRulesPerValidation.
func (r *SchemaResolver) ValidateDetectionRules(ctx context.Context, args validateArgs) (*DetectionRuleValidationResultResolver, error) {
	if err := auth.Authorize(ctx, auth.DeviceRead); err != nil {
		return nil, err
	}
	if len(args.Rules) > MaxRulesPerValidation {
		return nil, limit.Exceeded("detection rules in one validation", len(args.Rules), MaxRulesPerValidation)
	}

	// The profile's STRING metric keys, when the caller sent its metric types. Omitted means no
	// warning, so a caller that predates the argument is unaffected.
	var stringKeys map[string]bool
	if args.Metrics != nil {
		if len(*args.Metrics) > MaxMetricsPerValidation {
			return nil, limit.Exceeded("metrics in one validation", len(*args.Metrics), MaxMetricsPerValidation)
		}
		var err error
		if stringKeys, err = stringMetricKeys(*args.Metrics); err != nil {
			return nil, err
		}
	}

	// Platform-default compile limits, shared verbatim with the runtime fact-consumer
	// (runtime.CompilePublishedRules, slice 4b-3) via rules.DefaultLimits so a rule that
	// passes this publish gate compiles identically when the engine consumes it — see the
	// doc on DefaultLimits.
	limits := rules.DefaultLimits()

	errs := make([]*DetectionRuleValidationErrorResolver, 0)
	warns := make([]*DetectionRuleValidationWarningResolver, 0)
	for i, in := range args.Rules {
		rule, err := rules.Decode([]byte(in.Definition))
		if err != nil {
			errs = append(errs, newValidationError(i, in.Token, err))
			continue
		}
		// ADR-062 S4: a group scope only applies to an event-driven, device-keyed kind. Reject
		// it on an absence (timer-driven off the roster) or correlation (anchor-keyed) rule with
		// an author-facing error at publish — the same refusal the runtime makes fail-closed on
		// load (CompilePublishedRules), surfaced here so the author sees it instead of the rule
		// silently not running. device-management forwards the scoped flag (it never parses the
		// taxonomy); this gate owns the kind check.
		if in.GroupScoped &&
			(rule.Type == rules.TypeAbsence || rule.Type == rules.TypeCorrelation) {
			rejection := newValidationErrorMsg(i, in.Token,
				fmt.Sprintf("a group scope is not supported on a rule of type %q (only event-driven, device-keyed kinds can be group-scoped)", rule.Type))
			rejection.field = "groupScoped"
			errs = append(errs, rejection)
			continue
		}
		if rule.Type == rules.TypeCrossing && !r.Areas3D {
			rejection := newValidationErrorMsg(i, in.Token, "gate crossings need 3D areas, which are not enabled on this instance")
			rejection.field = "type"
			errs = append(errs, rejection)
			continue
		}
		// The stored blob carries no runtime id (that is composed at fact-emit time), so
		// force the token as the compile-time id: Compile requires a non-empty id and uses
		// it only to anchor its error messages, so this yields token-named errors without
		// affecting what is validated.
		rule.ID = in.Token
		compiled, err := rules.Compile(rule, limits)
		if err != nil {
			errs = append(errs, newValidationError(i, in.Token, err))
			continue
		}
		for _, w := range append(append([]rules.Warning{}, compiled.Warnings...), rules.StringMetricWarnings(compiled, stringKeys)...) {
			warns = append(warns, &DetectionRuleValidationWarningResolver{
				index: int32(i), token: in.Token, code: w.Code, params: append([]string{}, w.Params...), message: w.Message,
			})
		}
	}

	return &DetectionRuleValidationResultResolver{errors: errs, warnings: warns}, nil
}

// newValidationError builds a rejection resolver anchored to the offending rule.
func newValidationError(index int, token string, err error) *DetectionRuleValidationErrorResolver {
	r := newValidationErrorMsg(index, token, err.Error())
	var validation *rules.ValidationError
	if errors.As(err, &validation) {
		r.field = validation.Field
	}
	return r
}

// newValidationErrorMsg builds a rejection resolver from a ready message (a rejection that is
// not a compile error — e.g. an unsupported group scope, ADR-062 S4).
func newValidationErrorMsg(index int, token, message string) *DetectionRuleValidationErrorResolver {
	return &DetectionRuleValidationErrorResolver{index: int32(index), token: token, message: message}
}

// DetectionRuleValidationResultResolver resolves the batch outcome. It carries only the
// rejections; valid is derived (no rejections ⇒ valid) so the two can never disagree.
type DetectionRuleValidationResultResolver struct {
	errors   []*DetectionRuleValidationErrorResolver
	warnings []*DetectionRuleValidationWarningResolver
}

// Warnings returns the advisory findings on rules that compiled (never affects Valid).
func (r *DetectionRuleValidationResultResolver) Warnings() []*DetectionRuleValidationWarningResolver {
	return r.warnings
}

// DetectionRuleValidationWarningResolver resolves one advisory finding.
type DetectionRuleValidationWarningResolver struct {
	index   int32
	token   string
	code    string
	params  []string
	message string
}

// Index resolves the zero-based position of the rule in the input list.
func (r *DetectionRuleValidationWarningResolver) Index() int32 { return r.index }

// Token resolves the rule's device-management token.
func (r *DetectionRuleValidationWarningResolver) Token() string { return r.token }

// Code resolves the stable warning code.
func (r *DetectionRuleValidationWarningResolver) Code() string { return r.code }

// Params resolves the values the code's text interpolates.
func (r *DetectionRuleValidationWarningResolver) Params() []string { return r.params }

// Message resolves the English fallback text.
func (r *DetectionRuleValidationWarningResolver) Message() string { return r.message }

// Valid reports whether every submitted rule compiled.
func (r *DetectionRuleValidationResultResolver) Valid() bool { return len(r.errors) == 0 }

// Errors returns one entry per rejected rule (empty when valid).
func (r *DetectionRuleValidationResultResolver) Errors() []*DetectionRuleValidationErrorResolver {
	return r.errors
}

// DetectionRuleValidationErrorResolver resolves a single rejection.
type DetectionRuleValidationErrorResolver struct {
	index   int32
	token   string
	message string
	field   string
}

// Field resolves the authored definition's field, or groupScoped for a scope
// rejection. Errors without a reliable field anchor apply to the whole rule.
func (r *DetectionRuleValidationErrorResolver) Field() *string {
	if r.field == "" {
		return nil
	}
	return &r.field
}

// Index resolves the zero-based position of the offending definition in the input list.
func (r *DetectionRuleValidationErrorResolver) Index() int32 { return r.index }

// Token resolves the rejected rule's device-management token.
func (r *DetectionRuleValidationErrorResolver) Token() string { return r.token }

// Message resolves the console-surfaceable failure reason.
func (r *DetectionRuleValidationErrorResolver) Message() string { return r.message }

// stringMetricKeys returns the keys of the STRING metrics in the list, failing closed on a data type
// outside the metric vocabulary (the error names the key: a type this gate does not know would
// otherwise read as "not STRING" and quietly drop the warning) and on a key listed twice with
// different types.
func stringMetricKeys(metrics []detectionMetricInput) (map[string]bool, error) {
	types := make(map[string]string, len(metrics))
	out := map[string]bool{}
	for _, m := range metrics {
		dt := strings.ToUpper(m.DataType)
		switch dt {
		case "DOUBLE", "INT", "BOOLEAN", "STRING":
		default:
			return nil, fmt.Errorf("metric %q has the unknown data type %q; use DOUBLE, INT, BOOLEAN or STRING", m.Key, m.DataType)
		}
		if prev, dup := types[m.Key]; dup && prev != dt {
			return nil, fmt.Errorf("metric %q is listed with conflicting data types %s and %s", m.Key, prev, dt)
		}
		types[m.Key] = dt
		if dt == "STRING" {
			out[m.Key] = true
		}
	}
	return out, nil
}
