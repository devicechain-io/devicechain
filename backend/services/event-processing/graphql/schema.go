// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	_ "embed"
	"time"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-event-processing/internal/nldraft"
	"github.com/devicechain-io/dc-event-processing/internal/preview"
	"github.com/devicechain-io/dc-event-processing/internal/runtime"
	"github.com/devicechain-io/dc-event-processing/internal/solution"
	"github.com/devicechain-io/dc-event-processing/model"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
)

//go:embed schema.graphql
var SchemaContent string

// FunctionalArea is the functional-area name this service serves; surfaced by the
// scaffold query and matching the Helm/functionalarea catalog entry (ADR-051).
const FunctionalArea = "event-processing"

// SchemaResolver is the GraphQL root resolver. The scaffold identity probe and the ADR-044
// detection-rule validation gate (resolvers_detection_rules.go) are pure/state-free; the
// rule-health read (resolvers_rule_health.go, slice 7b) reads the durable rule + firing
// projections, so the resolver carries their stores. The stores are nil on the pure-validation
// path (a test constructing the bare resolver); the rule-health resolver nil-checks them and
// fails closed rather than panicking.
type SchemaResolver struct {
	DetectRules *model.DetectRuleStore
	RuleStats   *model.RuleStatStore
	// AverageUsage is nil while liveAveragesPreview is off.
	AverageUsage *rdb.RdbManager
	Profiles     *model.ProfileActiveStore
	// PublishedRules reads enabled rules from device-management's frozen active snapshots.
	PublishedRules interface {
		ActiveProfiles(context.Context, string) ([]dmcontract.ActiveProfileRules, error)
	}
	// Drafter is the ADR-056 NL→rule drafting orchestrator (slice 1). It is nil when the
	// inference path is not wired (ai-inference is an opt-in area); the draft resolver
	// nil-checks it and returns an unavailable result rather than panicking.
	Drafter *nldraft.Drafter
	// SolutionDrafter drafts a solution recipe from a description; nil exactly when Drafter is.
	SolutionDrafter *solution.Drafter
	// FenceSets resolves a fence-set version's FROZEN geofence snapshot from device-management
	// (ADR-078). The replay preview needs it because a previewed rule's containment calls are
	// stamped with the versions those events carried — often ones the live projection has long
	// evicted — so without a source a geofence preview would report eval errors instead of the
	// answer the rule would really have given. It is off the single-writer loop and may block,
	// which is exactly why the preview may hold it and the fan-out may not. Nil when the seam is
	// not wired (no service secret / no device-management coordinate), in which case a geofence
	// preview degrades loudly rather than silently reporting "never fires".
	FenceSets runtime.FenceSetSource
	// Replay opens the time-started replay reader a preview reads history through. Nil in
	// production, where the NATS manager injected as a graphql provider is used; a test sets it to
	// preview against canned history without a broker.
	Replay preview.ReplayOpener
	// Live opens a tenant's live stream. Nil in production, where the injected NATS
	// manager is used; tests can supply a channel without a broker.
	Live func(ctx context.Context, tenant, stream string) (<-chan messaging.Message, error)
	// Constants reads the current per-device constants (`device.name` in a calculated-metric
	// formula) of a profile's devices from device-management, for a preview of a draft whose
	// formulas read them. Nil when the seam is not wired, in which case such a preview says so
	// and skips those formulas rather than computing them with defaults.
	Constants preview.ConstantSource
	// AppliedGuard is whether live DETECT runs its duplicate-event guard (event envelopes on). The
	// preview applies the same rule, so it neither drops nor keeps a duplicate differently.
	AppliedGuard bool
	// EvaluationLateness is live DETECT's configured watermark lateness. evaluateRules holds its
	// engine's frontier the same distance behind the newest event, so an out-of-order reading is
	// used or declined in a test exactly as live uses or declines it.
	EvaluationLateness time.Duration
	// Crossings reads recorded passages through gates.
	Crossings *model.GateCrossingStore
}

// EventProcessingInfo resolves the scaffold identity query.
func (r *SchemaResolver) EventProcessingInfo(ctx context.Context) *EventProcessingInfoResolver {
	return &EventProcessingInfoResolver{}
}

// EventProcessingInfoResolver resolves the EventProcessingInfo type.
type EventProcessingInfoResolver struct{}

// FunctionalArea resolves the functionalArea field.
func (r *EventProcessingInfoResolver) FunctionalArea() string { return FunctionalArea }
