// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	dmmodel "github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-event-processing/internal/preview"
	tracepkg "github.com/devicechain-io/dc-event-processing/internal/preview/trace"
	"github.com/devicechain-io/dc-event-processing/internal/rules"
	"github.com/devicechain-io/dc-event-processing/internal/rules/graph"
	"github.com/devicechain-io/dc-event-processing/internal/runtime"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/calcfield"
	"github.com/devicechain-io/dc-microservice/config"
	core "github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/rs/zerolog/log"
)

// previewRuleInput is the previewRule query input (a GraphQL input object). Exactly one of Graph (a
// CanvasDefinition JSON) or RuleDefinition (a rules.Rule JSON) names the DRAFT to preview.
type previewRuleInput struct {
	Graph          *string
	RuleDefinition *string
	ProfileToken   string
	Start          string // RFC3339 occurred-time window lower bound
	End            string // RFC3339 occurred-time window upper bound
	Trace          *bool  // when true (and a graph draft), attach a per-firing node trace (slice 9e)
	// DraftMetrics is the draft profile's metric list (ADR-082 preview parity): when set, the
	// replay recomputes every reading's calculated metrics under it. nil previews the values as
	// stored; an empty list is a draft with no metrics, so no calculated value at all.
	DraftMetrics *[]previewMetricInput
}

// previewMetricInput is one metric definition of the draft profile (PreviewMetricInput).
type previewMetricInput struct {
	MetricKey  string
	DataType   string
	Expression *string
	MinValue   *float64
	MaxValue   *float64
}

// maxDraftMetrics bounds the draftMetrics list one preview accepts.
const maxDraftMetrics = 1000

// draftResolution checks the draft's metric list with the publish gate's own checks and builds
// the resolution the replay recalculates under. It returns nil, nil when the request carried no
// draft. A problem is the author's to fix, so it comes back as diagnostics, not an error.
//
// 🔑 THE DRAFT TRAVELS IN THE REQUEST, under the caller's own token: event-processing holds no
// profiles and reads device-management only with its service token, which on a user's request
// would be a confused deputy. A caller who sends a formula other than their profile's only
// changes their own preview — nothing computed here is stored, streamed or fed to live
// detection — and every replayed event is already confined to the caller's tenant.
func draftResolution(in *[]previewMetricInput) (*dmmodel.ProfileResolution, []graph.Diagnostic) {
	if in == nil {
		return nil, nil
	}
	if len(*in) > maxDraftMetrics {
		return nil, []graph.Diagnostic{{Severity: "error",
			Message: fmt.Sprintf("draftMetrics has %d entries, above the maximum of %d", len(*in), maxDraftMetrics)}}
	}
	defs := make([]*dmmodel.MetricDefinition, 0, len(*in))
	for i, m := range *in {
		def := &dmmodel.MetricDefinition{MetricKey: m.MetricKey, DataType: m.DataType}
		// A definition id is the classifier stamped on a stored value; a draft value is never
		// stored, so its position is enough to keep the stamps distinct.
		def.ID = uint(i + 1)
		if m.Expression != nil {
			def.Expression = sql.NullString{String: *m.Expression, Valid: true}
		}
		if m.MinValue != nil {
			def.MinValue = sql.NullFloat64{Float64: *m.MinValue, Valid: true}
		}
		if m.MaxValue != nil {
			def.MaxValue = sql.NullFloat64{Float64: *m.MaxValue, Valid: true}
		}
		defs = append(defs, def)
	}
	if problems := dmmodel.CheckDraftCalculatedMetrics(defs); len(problems) > 0 {
		diags := make([]graph.Diagnostic, 0, len(problems))
		for _, p := range problems {
			diags = append(diags, graph.Diagnostic{Severity: "error", Message: "draft profile: " + p})
		}
		return nil, diags
	}
	r := dmmodel.NewProfileResolution(dmmodel.ProfileScope{}, defs)
	return &r, nil
}

// windowedPreview is given with every preview over a profile that has such metrics.
var windowedPreview = rules.Warning{Code: "windowedPreview", Message: "this profile has calculated metrics with a time function; the preview works them out again, " +
	"so where a reading arrived late their values can differ from live detection"}

// windowedRule is the calculated metrics with a time function that the replay computes again from
// the readings, as live detection does: the draft's when there is one, else the published version's.
// It is nil when there are none.
func (r *SchemaResolver) windowedRule(ctx context.Context, tenant, version string, draft *dmmodel.ProfileResolution) (*runtime.ScopedRule, error) {
	var entry *dmcontract.PublishedDetectionRule
	if draft != nil {
		var err error
		if entry, err = draft.WindowedRule(); err != nil {
			return nil, err
		}
	} else if r.DetectRules != nil {
		row, found, err := r.DetectRules.LoadByID(ctx, runtime.PublishedRuleID(tenant, version, dmcontract.WindowedMetricsToken))
		if err != nil {
			return nil, err
		}
		if found {
			entry = &dmcontract.PublishedDetectionRule{Token: row.RuleToken, Definition: row.Definition}
		}
	}
	if entry == nil {
		return nil, nil
	}
	scoped, failed := runtime.CompilePublishedRules(tenant, version, []dmcontract.PublishedDetectionRule{*entry})
	if failed > 0 {
		return nil, fmt.Errorf("the calculated metrics that use a time function do not compile")
	}
	return &scoped[0], nil
}

// draftConstants reads the current per-device constants the draft's formulas name, for the
// profile's devices, and returns them by device token with the note the result carries when they
// are partial or unavailable ("" when complete). A failure to read them is not a failed preview:
// the replay still answers, with every constant absent and the formulas that read one skipped as
// missing_input, which the note says in so many words so the skips are not mistaken for data.
func (r *SchemaResolver) draftConstants(ctx context.Context, tenant, profileToken string,
	keys []string) (map[string][]calcfield.Constant, string) {
	const consequence = "formulas that read them are skipped as missing_input on every reading"
	if r.Constants == nil {
		return nil, "this draft reads device constants (" + strings.Join(keys, ", ") + "), which cannot be read from " +
			"this service, so " + consequence
	}
	byDevice, truncated, err := r.Constants.DeviceConstants(ctx, tenant, profileToken, keys, preview.MaxConstantDevices)
	if err != nil {
		log.Warn().Err(err).Str("profile", profileToken).Msg("Preview could not read device constants")
		return nil, "the device constants this draft reads (" + strings.Join(keys, ", ") + ") could not be read, so " + consequence
	}
	if truncated {
		return byDevice, fmt.Sprintf("device constants were read for the first %d devices of the profile; later devices "+
			"have none, so a formula that reads one is skipped as missing_input on their readings", preview.MaxConstantDevices)
	}
	return byDevice, ""
}

// PreviewRule runs a DRAFT detection rule against replayed history and reports the RAISE/RESOLVE edges
// it WOULD have produced (ADR-053 slice 9d) — the "what would this rule have done?" headline. It builds
// a THROWAWAY in-memory DETECT core over a replay read by sequence and collects edges instead of
// publishing, so it never perturbs the live singleton (see internal/preview for the isolation contract).
//
// It gates on device:read (a read-only replay over the profile's own history) — plus location:read
// when the compiled draft tests geofence containment, because that preview's timeline IS a read of
// position; see the gate below. Tenant-scoped to the caller either way.
// A compile failure returns ok=false with node-anchored diagnostics (reusing the canvas
// diagnostic shape); an unpublished profile, an aged-out window, or the scan cap returns a degraded but
// non-error result — the console shows partial history rather than an error.
func (r *SchemaResolver) PreviewRule(ctx context.Context, args struct{ Input previewRuleInput }) (*PreviewResultResolver, error) {
	if err := auth.Authorize(ctx, auth.DeviceRead); err != nil {
		return nil, err
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return nil, core.ErrNoTenant
	}
	if r.Profiles == nil {
		return nil, fmt.Errorf("preview is unavailable: the profile projection is not configured")
	}
	in := args.Input

	// Compile the draft to a single compiled rule + its definition, through the SAME compiler + cost
	// gate the live path uses — so a preview runs exactly what a publish would run. tracePlan is the
	// canvas node-id map for the 9e node trace (nil for a ruleDefinition draft, which has no canvas).
	compiled, definition, tracePlan, cerr := r.compileDraft(in)
	if cerr != nil {
		return failedPreview(cerr...), nil
	}
	draft, derr := draftResolution(in.DraftMetrics)
	if derr != nil {
		return failedPreview(derr...), nil
	}
	// The draft's advisory warnings ride along on EVERY non-failed outcome — a degraded preview
	// (unpublished profile, concurrency gate, no fence archive) as well as a completed one — so the
	// author is not told less about the rule just because the replay could not run. They are anchored
	// on the condition node when the draft is a canvas graph.
	condID := ""
	if tracePlan != nil {
		condID = tracePlan.ConditionID
	}
	withWarnings := func(p *PreviewResultResolver) *PreviewResultResolver {
		for _, d := range graph.WarningDiagnostics(condID, compiled.Warnings) {
			p.diags = append(p.diags, newCanvasDiagnostic(d))
		}
		return p
	}

	// 🔴🔴 A PREVIEW THAT TESTS CONTAINMENT IS A READ OF POSITION, AND NEEDS THE POSITION
	// AUTHORITY. device:read alone was proportionate while a preview could only replay
	// measurements — event:read sits in the same read-only viewer baseline, so the preview
	// answered nothing its caller could not already ask. Geofence containment changed that and
	// the gate did not move with it: the returned timeline carries the device token, the instant
	// and the raise/resolve edge, so `geo.inFence("depot")` over a 24h window reconstructs which
	// devices were inside a named region and when — the exact question location:read exists to
	// gate, delivered to a caller latestLocation had just refused a single coordinate to.
	//
	// 🔑 GATED ON THE DRAFT, NOT ON THE CALLER'S ROLE, and that is what makes it more than a
	// patch. RequiresPosition is set by the same compile-time analysis that drives the
	// position-scoped feed, so the authority follows the QUESTION BEING ASKED rather than who is
	// asking it. A threshold preview keeps working on device:read and nothing about authoring
	// ordinary rules gets harder. It also closes a privilege inversion a role-based gate would
	// have left open: fence authoring is device:write, so a caller holding device:write but not
	// location:read could otherwise mint arbitrarily small fences and binary-search a device's
	// actual coordinates through repeated previews — recovering position itself, not merely
	// containment.
	//
	// Ordering: this runs AFTER compileDraft because RequiresPosition is what the compiler
	// decides, and BEFORE the archive check and the replay so an unauthorized caller is refused
	// rather than told about the instance's configuration or given a window's worth of work.
	if compiled.RequiresPosition {
		if err := auth.Authorize(ctx, auth.LocationRead); err != nil {
			return nil, err
		}
	}

	// A draft whose leaf calls inFence cannot be previewed without the frozen fence-set archive
	// (ADR-078): every containment call would report an unresolvable set, so the replay would burn
	// a whole window to produce a timeline of eval errors and no firings. Say so BEFORE replaying
	// anything — an author told "geofence evaluation is unavailable" can act on it, where an empty
	// timeline with an eval-error count reads as "my rule never fires".
	//
	// RequiresPosition is exactly "this leaf calls the containment predicate" (set by the same
	// compile-time analysis that drives the position-scoped feed), so this fires for the drafts
	// that need fences and for no others.
	if compiled.RequiresPosition && r.FenceSets == nil {
		return withWarnings(degradedPreview("this rule tests geofence containment, and the geofence archive is not " +
			"reachable from this service, so the rule cannot be previewed")), nil
	}

	// Parse and bound the occurred-time window.
	start, err := time.Parse(time.RFC3339, in.Start)
	if err != nil {
		return failedPreview(graph.Diagnostic{Severity: "error", Message: fmt.Sprintf("invalid start time: %v", err)}), nil
	}
	end, err := time.Parse(time.RFC3339, in.End)
	if err != nil {
		return failedPreview(graph.Diagnostic{Severity: "error", Message: fmt.Sprintf("invalid end time: %v", err)}), nil
	}
	if !end.After(start) {
		return failedPreview(graph.Diagnostic{Severity: "error", Message: "the end of the window must be after its start"}), nil
	}
	var clampNote string
	if end.Sub(start) > preview.DefaultMaxWindow {
		start = end.Add(-preview.DefaultMaxWindow)
		clampNote = fmt.Sprintf("the window was capped to the most recent %s", preview.DefaultMaxWindow)
	}

	// Resolve the profile's active published version — the scope the draft previews against (the
	// events the currently-live rules saw). An unpublished profile has no history to preview against.
	active, found, err := r.Profiles.Load(ctx, tenant, in.ProfileToken)
	if err != nil {
		return nil, err
	}
	if !found || active.ActiveVersionToken == "" {
		return withWarnings(degradedPreview("this profile has no published version yet, so there is no history to preview against")), nil
	}

	// Per-tenant and instance-wide concurrency guard.
	switch globalPreviewGate.tryAcquire(tenant) {
	case previewRefusedTenant:
		return withWarnings(degradedPreview("the maximum number of previews are already running for this tenant; try again in a moment")), nil
	case previewRefusedInstance:
		return withWarnings(degradedPreview(previewInstanceBusy)), nil
	case previewRefusedBurst:
		return withWarnings(degradedPreview(previewBurstBusy)), nil
	}
	defer globalPreviewGate.release(tenant)

	// Build a registry holding ONLY the draft rule, filed under the tenant + active version so the
	// live fan-out (Plan) selects it exactly as it would in production.
	reg := runtime.NewRuleRegistry([]runtime.ScopedRule{{
		Tenant:              tenant,
		ProfileVersionToken: active.ActiveVersionToken,
		Compiled:            compiled,
		Definition:          definition,
	}})

	windowed, err := r.windowedRule(ctx, tenant, active.ActiveVersionToken, draft)
	if err != nil {
		return nil, err
	}
	if windowed != nil {
		reg.Upsert(*windowed)
		compiled.Warnings = append(slices.Clip(compiled.Warnings), windowedPreview)
	}

	startedAt := time.Now()
	// The fence source is what makes a geofence preview CORRECT rather than vacuous (ADR-078). A
	// replayed event names the fence-set version that was current when IT was resolved, which the
	// live projection has usually evicted — so the preview resolves those versions from
	// device-management's frozen archive instead, one blocking read per distinct version, memoized
	// for the run. This path is off the single-writer loop, which is precisely why it may do that
	// and the fan-out may not.
	//
	// It is scoped to the CALLER's tenant, taken from the request context above and carried for the
	// resolver's whole life (runtime.NewLoadingFenceSets binds it once), so no replayed event can
	// reach another tenant's fences however it is stamped. A nil source (the seam unwired) resolves
	// everything to "unavailable", which surfaces as counted eval errors rather than as a rule that
	// quietly never fires.
	var opener preview.ReplayOpener = r.Replay
	if opener == nil {
		manager, err := r.GetNats(ctx)
		if err != nil {
			return nil, err
		}
		opener = manager
	}
	// The replay gets its own time budget, below the request's deadline, so a long replay ends
	// as a truncated (degraded) result with a response to deliver rather than as a deadline error.
	runCtx, cancel := context.WithTimeout(ctx, previewBudget(ctx))
	defer cancel()
	// A draft whose formulas read per-device constants (`device.name`) is replayed with each
	// device's CURRENT constants, read now from device-management: a stored event does not carry
	// them. Whatever cannot be read is said, never silently defaulted.
	runOpts := []preview.Option{preview.WithAppliedGuard(r.AppliedGuard)}
	var constantsNote string
	if draft != nil {
		if keys := draft.ConstantKeys(); len(keys) > 0 {
			var byDevice map[string][]calcfield.Constant
			byDevice, constantsNote = r.draftConstants(runCtx, tenant, in.ProfileToken, keys)
			runOpts = append(runOpts, preview.WithDeviceConstants(byDevice))
		}
	}
	res, err := preview.Run(runCtx, opener, streams.ResolvedEvents, reg,
		tenant, active.ActiveVersionToken, preview.TimeRange{Start: start, End: end}, 0, preview.DefaultMaxScan, preview.DefaultMaxRead, r.FenceSets, draft,
		runOpts...)
	if err != nil {
		return nil, err
	}
	wallMs := int32(time.Since(startedAt).Milliseconds())

	degraded := res.Degraded
	if constantsNote != "" {
		if degraded != "" {
			degraded = constantsNote + "; " + degraded
		} else {
			degraded = constantsNote
		}
	}
	if clampNote != "" {
		if degraded != "" {
			degraded = clampNote + "; " + degraded
		} else {
			degraded = clampNote
		}
	}

	// Reconstruct the per-firing node trace (9e) when the request asked for it and the draft is a
	// canvas graph (a ruleDefinition draft has no node map). The builder compiles the plan's guards
	// once and reuses them across firings; the reconstruction is off the engine (see internal/preview/
	// trace), so it never re-runs or perturbs the replay.
	var tb *tracepkg.Builder
	if tracePlan != nil && in.Trace != nil && *in.Trace {
		tb = tracepkg.NewBuilder(*tracePlan)
	}
	return withWarnings(newPreviewResult(res, degraded, wallMs, tb)), nil
}

// compileDraft lowers the draft (a canvas graph OR a rules.Rule definition) to one compiled rule and
// its canonical definition, returning node-anchored diagnostics on failure. Exactly one input source
// must be set. The returned *graph.NodeTracePlan is the canvas node-id map for the 9e node trace; it
// is nil for a ruleDefinition draft (which has no canvas nodes to attribute a firing back to).
func (r *SchemaResolver) compileDraft(in previewRuleInput) (*rules.CompiledRule, string, *graph.NodeTracePlan, []graph.Diagnostic) {
	hasGraph := in.Graph != nil && *in.Graph != ""
	hasDef := in.RuleDefinition != nil && *in.RuleDefinition != ""
	switch {
	case hasGraph == hasDef:
		return nil, "", nil, []graph.Diagnostic{{Severity: "error", Message: "provide exactly one of graph or ruleDefinition"}}
	case hasGraph:
		def, err := graph.Decode([]byte(*in.Graph))
		if err != nil {
			return nil, "", nil, []graph.Diagnostic{{Severity: "error", Message: err.Error()}}
		}
		res, cerr := graph.Compile(def, in.ProfileToken, rules.DefaultLimits())
		if cerr != nil {
			var ce *graph.CompileError
			if errors.As(cerr, &ce) {
				return nil, "", nil, ce.Diagnostics
			}
			return nil, "", nil, []graph.Diagnostic{{Severity: "error", Message: cerr.Error()}}
		}
		if len(res.Rules) != 1 {
			return nil, "", nil, []graph.Diagnostic{{Severity: "error", Message: "a canvas previews exactly one detection rule — this graph has more than one condition node"}}
		}
		lr := res.Rules[0]
		plan := lr.Trace
		return lr.Compiled, lr.Definition, &plan, nil
	default: // hasDef
		rule, err := rules.Decode([]byte(*in.RuleDefinition))
		if err != nil {
			return nil, "", nil, []graph.Diagnostic{{Severity: "error", Message: err.Error()}}
		}
		// Assign a stable preview id so the compiler (which requires a non-empty id) and the registry
		// (which requires uniqueness) are satisfied; the id never leaves the ephemeral engine.
		rule.ID = runtime.PublishedRuleID("preview", in.ProfileToken, "draft")
		compiled, err := rules.Compile(rule, rules.DefaultLimits())
		if err != nil {
			return nil, "", nil, []graph.Diagnostic{{Severity: "error", Message: err.Error()}}
		}
		return compiled, *in.RuleDefinition, nil, nil
	}
}

// ── Resolvers ──────────────────────────────────────────────────────────────

// PreviewResultResolver resolves a preview outcome.
type PreviewResultResolver struct {
	ok           bool
	firings      []*PreviewFiringResolver
	scanned      int32
	fireCnt      int32
	evalErrors   int32
	wallMs       int32
	recalculated int32
	calcSkips    int32
	degraded     *string
	diags        []*CanvasDiagnosticResolver
}

// newPreviewResult maps a completed preview to its resolver. When tb is non-nil (the request asked
// for a trace on a canvas draft), each firing carries its reconstructed per-node trace.
func newPreviewResult(res preview.Result, degraded string, wallMs int32, tb *tracepkg.Builder) *PreviewResultResolver {
	firings := make([]*PreviewFiringResolver, 0, len(res.Firings))
	for _, f := range res.Firings {
		signal := "resolved"
		if f.Raise {
			signal = "raised"
		}
		// RFC3339Nano: a replay preview is compared against real history, so a firing
		// time truncated to the second cannot be lined up with the event that caused it.
		fr := &PreviewFiringResolver{occurredAt: f.OccurredAt.UTC().Format(time.RFC3339Nano), series: f.Series, signal: signal, trace: []*NodeTraceStepResolver{}}
		if tb != nil {
			steps := tb.Build(tracepkg.Firing{Raise: f.Raise, Series: f.Series, Value: f.Value, HasValue: f.HasValue})
			fr.trace = make([]*NodeTraceStepResolver, 0, len(steps))
			for _, s := range steps {
				fr.trace = append(fr.trace, newNodeTraceStep(s))
			}
		}
		firings = append(firings, fr)
	}
	out := &PreviewResultResolver{
		ok:           true,
		firings:      firings,
		scanned:      int32(res.Stats.EventsScanned),
		fireCnt:      int32(res.Stats.FiringCount),
		evalErrors:   int32(res.Stats.EvalErrors),
		wallMs:       wallMs,
		recalculated: int32(res.Stats.RecalculatedSamples),
		calcSkips:    int32(res.Stats.CalculatedSkips),
		diags:        []*CanvasDiagnosticResolver{},
	}
	if degraded != "" {
		out.degraded = &degraded
	}
	return out
}

// degradedPreview is a successful-but-empty preview carrying only a degraded reason (unpublished
// profile, concurrency refusal) — ok=true so the console shows the reason, not an error.
func degradedPreview(reason string) *PreviewResultResolver {
	return &PreviewResultResolver{ok: true, firings: []*PreviewFiringResolver{}, degraded: &reason, diags: []*CanvasDiagnosticResolver{}}
}

// failedPreview is an unsuccessful preview carrying compile diagnostics (ok=false).
func failedPreview(diags ...graph.Diagnostic) *PreviewResultResolver {
	rs := make([]*CanvasDiagnosticResolver, 0, len(diags))
	for _, d := range diags {
		rs = append(rs, newCanvasDiagnostic(d))
	}
	return &PreviewResultResolver{ok: false, firings: []*PreviewFiringResolver{}, diags: rs}
}

func (r *PreviewResultResolver) Ok() bool                          { return r.ok }
func (r *PreviewResultResolver) Firings() []*PreviewFiringResolver { return r.firings }
func (r *PreviewResultResolver) Stats() *PreviewStatsResolver {
	return &PreviewStatsResolver{scanned: r.scanned, fireCnt: r.fireCnt, evalErrors: r.evalErrors, wallMs: r.wallMs,
		recalculated: r.recalculated, calcSkips: r.calcSkips}
}
func (r *PreviewResultResolver) Degraded() *string                        { return r.degraded }
func (r *PreviewResultResolver) Diagnostics() []*CanvasDiagnosticResolver { return r.diags }

// PreviewFiringResolver resolves one firing on the timeline.
type PreviewFiringResolver struct {
	occurredAt string
	series     string
	signal     string
	trace      []*NodeTraceStepResolver // empty unless the request asked for a trace on a canvas draft
}

func (r *PreviewFiringResolver) OccurredAt() string              { return r.occurredAt }
func (r *PreviewFiringResolver) Series() string                  { return r.series }
func (r *PreviewFiringResolver) Signal() string                  { return r.signal }
func (r *PreviewFiringResolver) Trace() []*NodeTraceStepResolver { return r.trace }

// NodeTraceStepResolver resolves one canvas node's disposition for a firing (slice 9e node trace).
type NodeTraceStepResolver struct {
	nodeID      string
	kind        string
	disposition string
	detail      *string
}

func newNodeTraceStep(s tracepkg.Step) *NodeTraceStepResolver {
	r := &NodeTraceStepResolver{nodeID: s.NodeID, kind: s.Kind, disposition: s.Disposition}
	if s.Detail != "" {
		d := s.Detail
		r.detail = &d
	}
	return r
}

func (r *NodeTraceStepResolver) NodeId() string      { return r.nodeID }
func (r *NodeTraceStepResolver) Kind() string        { return r.kind }
func (r *NodeTraceStepResolver) Disposition() string { return r.disposition }
func (r *NodeTraceStepResolver) Detail() *string     { return r.detail }

// PreviewStatsResolver resolves the coverage counters.
type PreviewStatsResolver struct {
	scanned      int32
	fireCnt      int32
	evalErrors   int32
	wallMs       int32
	recalculated int32
	calcSkips    int32
}

func (r *PreviewStatsResolver) EventsScanned() int32 { return r.scanned }
func (r *PreviewStatsResolver) FiringCount() int32   { return r.fireCnt }
func (r *PreviewStatsResolver) EvalErrors() int32    { return r.evalErrors }
func (r *PreviewStatsResolver) WallMs() int32        { return r.wallMs }

// RecalculatedSamples is how many readings had their calculated metrics recomputed under the draft.
func (r *PreviewStatsResolver) RecalculatedSamples() int32 { return r.recalculated }

// CalculatedSkips is how many draft formula results produced no value.
func (r *PreviewStatsResolver) CalculatedSkips() int32 { return r.calcSkips }

// previewTimeBudget is the most time one preview replay is given.
const previewTimeBudget = config.PreviewBudget

// previewBudget is the replay's time budget: previewTimeBudget, or three quarters of what is left
// of the request's deadline when that is shorter, so the response is still deliverable.
func previewBudget(ctx context.Context) time.Duration {
	budget := previewTimeBudget
	if deadline, ok := ctx.Deadline(); ok {
		if left := time.Until(deadline) * 3 / 4; left < budget {
			budget = left
		}
	}
	return budget
}
