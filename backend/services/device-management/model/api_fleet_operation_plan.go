// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/devicechain-io/dc-microservice/approval"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/typedvalue"
	"gorm.io/gorm"
)

// The planner: it turns a create request into the frozen list of lines and the three digests,
// and writes nothing. planFleetOperation and the create path run THIS code, so what an operator
// previews is what create stores.

// Fleet-operation kinds known to this build.
const FleetKindConfigSet = "config.set"

// Refusal codes a plan or create can answer. They ride extensions.code.
const (
	FleetCodeConflict          = "CONFLICT"
	FleetCodeKindNotExecutable = "KIND_NOT_EXECUTABLE"
	FleetCodeOperationTooLarge = "OPERATION_TOO_LARGE"
	FleetCodeInputTooLarge     = "INPUT_TOO_LARGE"
	FleetCodeQuotaExceeded     = "QUOTA_EXCEEDED"
	FleetCodeAdmissionBusy     = "ADMISSION_BUSY"
	FleetCodeInvalidRequest    = "INVALID_REQUEST"
	FleetCodeAgentNotPermitted = "AGENT_NOT_PERMITTED"

	// Plan-time line refusals.
	FleetLineTargetNotFound  = "TARGET_NOT_FOUND"
	FleetLineDuplicateTarget = "DUPLICATE_TARGET"
)

// MaxFleetPlanRefusals caps the refusals a plan lists per code; the per-code counts are complete.
const MaxFleetPlanRefusals = 100

// FleetOperationError is a refusal with a stable code on extensions.code.
type FleetOperationError struct {
	Code    string
	Message string
	// Quota names the budget a QUOTA_EXCEEDED refusal hit.
	Quota string
}

func (e *FleetOperationError) Error() string { return e.Message }

func (e *FleetOperationError) Extensions() map[string]any {
	ext := map[string]any{"code": e.Code}
	if e.Quota != "" {
		ext["quota"] = e.Quota
	}
	return ext
}

func fleetErr(code, format string, args ...any) *FleetOperationError {
	return &FleetOperationError{Code: code, Message: fmt.Sprintf(format, args...)}
}

// FleetConfigSetIntent is the intent of a config.set operation: one declared SHARED key, set or
// unset. Its canonical JSON is what the digests cover.
type FleetConfigSetIntent struct {
	Key       string  `json:"key"`
	ValueType string  `json:"valueType,omitempty"`
	Value     *string `json:"value,omitempty"`
	Unset     bool    `json:"unset"`
	// Reverse marks a reversal: each line restores the before-image of the original line it reverses,
	// so the intent carries no value. Both flags are omitted when false, which keeps every digest of
	// an ordinary config.set exactly what it was before reversals existed.
	Reverse bool `json:"reverse,omitempty"`
	// OverrideAll is a reversal's request to apply every selected line over a change made since the
	// original, instead of naming the lines one by one.
	OverrideAll bool `json:"overrideAll,omitempty"`
}

// FleetSafetyRequest is the safety contract a creator asks for. A nil rate or deadline takes the
// documented default; a nil threshold means none.
type FleetSafetyRequest struct {
	MaxPostsPerSecond     *int32
	FailureThreshold      *int32
	AmbiguityThreshold    *int32
	SettleDeadlineSeconds *int32
}

// FleetOperationCreateRequest is a plan or create request.
type FleetOperationCreateRequest struct {
	Token             string
	Name              string
	Kind              string
	ConfigSet         *FleetConfigSetIntent
	FacetsSet         *FleetFacetsSetIntent
	DevicesSetEnabled *FleetDevicesSetEnabledIntent
	GroupsMembership  *FleetGroupsMembershipIntent
	OTAAssign         *FleetOTAAssignIntent
	CommandsSend      *FleetCommandsSendIntent
	DeviceTokens      []string
	Safety            FleetSafetyRequest
	// permit makes this a wave of an acting intent. Only RunIntentWave sets it; no API input reaches it.
	permit  *IntentPermit
	outcome *OutcomeOffer
}

// FleetPlanLine is one planned line: admitted when Code is empty, refused at plan time otherwise.
type FleetPlanLine struct {
	Ordinal           int32
	Token             string
	TargetId          *uint
	TargetIncarnation int64
	UnitGeneration    *int64
	Code              string
	// Posting is the state a refused line is stored in: REFUSED when empty, or SKIPPED for a reversal
	// line whose original was never applied.
	Posting string
	// ReversesLineId and OverrideChanged are set on a reversal's lines only.
	ReversesLineId  *uint
	OverrideChanged bool
}

// FleetPlanRefusal is one refused input, with the token the operator supplied.
type FleetPlanRefusal struct {
	Ordinal int32
	Token   string
	Code    string
}

// FleetPlan is the result of planning. It is also the unit create stores.
type FleetPlan struct {
	Kind           string
	Intent         string
	Safety         ledger.Safety
	Lines          []FleetPlanLine
	Admitted       int
	Refused        int
	RefusalCounts  map[string]int
	Refusals       []FleetPlanRefusal
	RequestDigest  string
	PlanDigest     string
	ContractDigest string
	ContractBody   string
	ApprovalKind   string
}

// fleetNormalized is a validated request: everything that does not need the database.
type fleetNormalized struct {
	kind          string
	intent        any
	intentJSON    string
	tokens        []string
	safety        ledger.Safety
	requestDigest string
	// reversal is set when the request reverses an earlier operation.
	reversal *fleetReversalNormalized
	permit   *IntentPermit
	outcome  *OutcomeOffer
}

func (n *fleetNormalized) approvalKind() string {
	if n.permit != nil || n.outcome != nil {
		return string(approval.KindIntentStanding)
	}
	return FleetApprovalHumanDirect
}

// normalizeFleetRequest computes the stable request digest before create probes for
// a replay. New admission checks run after that probe.
func normalizeFleetRequest(req *FleetOperationCreateRequest) (*fleetNormalized, error) {
	if req == nil {
		return nil, fleetErr(FleetCodeInvalidRequest, "a request is required")
	}
	intent, err := normalizeFleetIntent(req)
	if err != nil {
		return nil, err
	}
	intentJSON, err := ledger.Canonical(intent)
	if err != nil {
		return nil, err
	}
	if len(intentJSON) > ledger.MaxIntentBytes {
		return nil, fleetErr(FleetCodeInputTooLarge, "the intent exceeds %d bytes", ledger.MaxIntentBytes)
	}
	// The body bound comes before any normalisation work, so a huge list is refused cheaply.
	bytes := 0
	for _, t := range req.DeviceTokens {
		bytes += len(t) + 1
	}
	if bytes > ledger.MaxRequestBytes {
		return nil, fleetErr(FleetCodeInputTooLarge, "the device list exceeds %d bytes", ledger.MaxRequestBytes)
	}
	tokens := normalizeFleetTokens(req.DeviceTokens)
	if len(tokens) == 0 {
		return nil, fleetErr(FleetCodeInvalidRequest, "at least one device token is required")
	}
	if len(tokens) > ledger.MaxLinesPerOperation {
		return nil, fleetErr(FleetCodeOperationTooLarge, "an operation may target at most %d devices, got %d", ledger.MaxLinesPerOperation, len(tokens))
	}
	safety, err := normalizeFleetSafety(req.Safety)
	if err != nil {
		return nil, err
	}
	input := ledger.RequestDigestInput{Kind: req.Kind, Intent: intent, TargetTokens: tokens, Safety: safety}
	var digest string
	if req.Kind == FleetKindOTAAssign {
		// First occurrence fixes the ordinal. Reordering is a different OTA request.
		digest, err = ledger.Digest(input)
	} else {
		digest, err = ledger.RequestDigest(input)
	}
	if err != nil {
		return nil, err
	}
	return &fleetNormalized{kind: req.Kind, intent: intent, intentJSON: string(intentJSON), tokens: tokens, safety: safety, requestDigest: digest, permit: req.permit, outcome: req.outcome}, nil
}

func normalizeFleetIntent(req *FleetOperationCreateRequest) (any, error) {
	if req.OTAAssign != nil && req.Kind != FleetKindOTAAssign {
		return nil, fleetErr(FleetCodeInvalidRequest, "otaAssign is only accepted for ota.assign")
	}
	if (req.CommandsSend != nil) != (req.Kind == FleetKindCommandsSend) {
		return nil, fleetErr(FleetCodeInvalidRequest, "commandsSend is the only intent accepted for kind commands.send, and for no other")
	}
	switch req.Kind {
	case FleetKindCommandsSend:
		if req.OTAAssign != nil || req.ConfigSet != nil || req.FacetsSet != nil || req.DevicesSetEnabled != nil || req.GroupsMembership != nil {
			return nil, fleetErr(FleetCodeInvalidRequest, "commandsSend must be the sole intent for commands.send")
		}
		return normalizeFleetCommands(*req.CommandsSend)
	case FleetKindOTAAssign:
		if !fleetKindExecutable(req.Kind) {
			return nil, fleetErr(FleetCodeKindNotExecutable, "kind %q is not executable by this build", req.Kind)
		}
		if req.OTAAssign == nil || req.ConfigSet != nil || req.FacetsSet != nil || req.DevicesSetEnabled != nil || req.GroupsMembership != nil {
			return nil, fleetErr(FleetCodeInvalidRequest, "otaAssign must be the sole intent for ota.assign")
		}
		return normalizeFleetOTA(*req.OTAAssign)
	case FleetKindConfigSet:
		if req.ConfigSet == nil || req.FacetsSet != nil || req.DevicesSetEnabled != nil || req.GroupsMembership != nil {
			return nil, fleetErr(FleetCodeInvalidRequest, "configSet is the only intent accepted for kind %s", req.Kind)
		}
		return normalizeConfigSet(req.ConfigSet)
	case FleetKindFacetsSet:
		if req.FacetsSet == nil || req.ConfigSet != nil || req.DevicesSetEnabled != nil || req.GroupsMembership != nil {
			return nil, fleetErr(FleetCodeInvalidRequest, "facetsSet is the only intent accepted for kind %s", req.Kind)
		}
		return canonicalFleetFacetsSet(*req.FacetsSet)
	case FleetKindDevicesSetEnabled:
		if req.DevicesSetEnabled == nil || req.ConfigSet != nil || req.FacetsSet != nil || req.GroupsMembership != nil {
			return nil, fleetErr(FleetCodeInvalidRequest, "devicesSetEnabled is the only intent accepted for kind %s", req.Kind)
		}
		return *req.DevicesSetEnabled, nil
	case FleetKindGroupsMembership:
		if !ledger.Executable(req.Kind) {
			return nil, fleetErr(FleetCodeKindNotExecutable, "kind %q is not executable by this build", req.Kind)
		}
		if req.GroupsMembership == nil || req.ConfigSet != nil || req.FacetsSet != nil || req.DevicesSetEnabled != nil {
			return nil, fleetErr(FleetCodeInvalidRequest, "groupsMembership is the only intent accepted for kind %s", req.Kind)
		}
		return normalizeFleetGroupsMembership(*req.GroupsMembership)
	default:
		return nil, fleetErr(FleetCodeKindNotExecutable, "kind %q is not executable by this build", req.Kind)
	}
}

func (n *fleetNormalized) validateNewIntent(req *FleetOperationCreateRequest) error {
	if facet, ok := n.intent.(FleetFacetsSetIntent); ok {
		return validateFleetFacetInput(req.FacetsSet, facet)
	}
	return validateNewConfigSet(req.ConfigSet)
}

func validateNewConfigSet(cfg *FleetConfigSetIntent) error {
	// normalizeConfigSet reads a LONG the rounding way, so that a request admitted under it
	// still replays as itself; a new one must be exact.
	if cfg != nil && !cfg.Unset && cfg.Value != nil && AttributeValueType(cfg.ValueType) == AttributeValueLong {
		if err := checkBytes("attribute value", *cfg.Value, MaxAttributeValueBytes); err != nil {
			return fleetErr(FleetCodeInvalidRequest, "%s", err)
		}
		if _, err := typedvalue.CanonicalLong(*cfg.Value); errors.Is(err, typedvalue.ErrInexact) {
			return fleetErr(FleetCodeInvalidRequest, "configSet LONG value cannot be normalized without changing its value; use an exact signed 64-bit integer")
		}
	}
	return nil
}

func normalizeConfigSet(in *FleetConfigSetIntent) (FleetConfigSetIntent, error) {
	out := FleetConfigSetIntent{Key: strings.TrimSpace(in.Key), Unset: in.Unset}
	if out.Key == "" || len(out.Key) > 256 {
		return out, fleetErr(FleetCodeInvalidRequest, "configSet.key must be 1-256 characters")
	}
	if in.Unset {
		if in.Value != nil || in.ValueType != "" {
			return out, fleetErr(FleetCodeInvalidRequest, "an unset carries neither a value nor a valueType")
		}
		return out, nil
	}
	if !AttributeValueType(in.ValueType).Valid() {
		return out, fleetErr(FleetCodeInvalidRequest, "configSet.valueType %q is not a value type", in.ValueType)
	}
	if in.Value == nil {
		return out, fleetErr(FleetCodeInvalidRequest, "configSet.value is required unless it is an unset")
	}
	out.ValueType = in.ValueType
	v := *in.Value
	if err := checkBytes("attribute value", v, MaxAttributeValueBytes); err != nil {
		return out, fleetErr(FleetCodeInvalidRequest, "%s", err)
	}
	canonical, err := normalizeAttributeValue(out.ValueType, &v)
	if err != nil {
		return out, fleetErr(FleetCodeInvalidRequest, "%s", err)
	}
	out.Value = canonical
	return out, nil
}

// normalizeFleetTokens trims every token and drops later repeats, keeping the first occurrence's
// position so ordinals follow the operator's own input order.
func normalizeFleetTokens(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, t := range in {
		t = strings.TrimSpace(t)
		if _, dup := seen[t]; dup {
			continue
		}
		seen[t] = struct{}{}
		out = append(out, t)
	}
	return out
}

func normalizeFleetSafety(in FleetSafetyRequest) (ledger.Safety, error) {
	return normalizeFleetSafetyWithLimit(in, ledger.TenantPostsPerSecond)
}

func normalizeFleetSafetyWithLimit(in FleetSafetyRequest, ceiling int) (ledger.Safety, error) {
	rate := int64(min(ledger.DefaultMaxPostsPerSecond, ceiling))
	if in.MaxPostsPerSecond != nil {
		rate = int64(*in.MaxPostsPerSecond)
	}
	if rate < 1 || rate > int64(ceiling) {
		return ledger.Safety{}, fleetErr(FleetCodeInvalidRequest, "maxPostsPerSecond must be 1-%d", ceiling)
	}
	deadline := int64(ledger.DefaultSettleDeadlineSeconds)
	if in.SettleDeadlineSeconds != nil {
		deadline = int64(*in.SettleDeadlineSeconds)
	}
	if deadline < ledger.MinSettleDeadlineSeconds || deadline > ledger.MaxSettleDeadlineSeconds {
		return ledger.Safety{}, fleetErr(FleetCodeInvalidRequest, "settleDeadlineSeconds must be %d-%d", ledger.MinSettleDeadlineSeconds, ledger.MaxSettleDeadlineSeconds)
	}
	out := ledger.Safety{MaxPostsPerSecond: &rate, SettleDeadlineSeconds: deadline}
	for name, pair := range map[string]struct {
		in  *int32
		out **int64
	}{
		"failureThreshold":   {in.FailureThreshold, &out.FailureThreshold},
		"ambiguityThreshold": {in.AmbiguityThreshold, &out.AmbiguityThreshold},
	} {
		if pair.in == nil {
			continue
		}
		if *pair.in < 1 {
			return ledger.Safety{}, fleetErr(FleetCodeInvalidRequest, "%s must be at least 1 when given", name)
		}
		v := int64(*pair.in)
		*pair.out = &v
	}
	return out, nil
}

// PlanFleetOperation resolves the request's targets and returns the plan. It writes nothing and
// takes no lock. An unknown token, a token of another tenant and an empty token all become the
// same plan-time refusal, so the answer reveals nothing about other tenants.
func (api *Api) PlanFleetOperation(ctx context.Context, req *FleetOperationCreateRequest) (*FleetPlan, error) {
	n, err := normalizeFleetRequest(req)
	if err != nil {
		return nil, err
	}
	if err := checkFleetHandoffWriter(ctx, n.kind, ""); err != nil {
		return nil, err
	}
	if err := n.validateNewIntent(req); err != nil {
		return nil, err
	}
	return api.planFleetAdmission(ctx, n)
}

func (api *Api) planFleetAdmission(ctx context.Context, n *fleetNormalized) (*FleetPlan, error) {
	if n.kind == FleetKindOTAAssign {
		return api.planFleetOTA(ctx, n)
	}
	if n.kind == FleetKindCommandsSend {
		return api.planFleetCommands(ctx, n)
	}
	// A replay finishing PLANNING must not depend on the group still existing.
	if intent, ok := n.intent.(FleetGroupsMembershipIntent); ok {
		if err := validateFleetMembershipGroup(api.RDB.DB(ctx), intent.GroupToken); err != nil {
			return nil, err
		}
	}
	plan, err := api.planNormalized(ctx, n)
	if err != nil {
		return nil, err
	}
	if intent, ok := n.intent.(FleetFacetsSetIntent); ok {
		if err := previewFleetFacetConfiguration(api.RDB.DB(ctx), intent, plan.Lines); err != nil {
			return nil, err
		}
	}
	return plan, nil
}

func (api *Api) planNormalized(ctx context.Context, n *fleetNormalized) (*FleetPlan, error) {
	return planNormalizedOn(api.RDB.DB(ctx), n)
}

// planNormalizedOn is planNormalized on a given session, so the intent seam's preview can run the
// same code inside its own read-only, time-bounded transaction.
func planNormalizedOn(db *gorm.DB, n *fleetNormalized) (*FleetPlan, error) {
	// A sealed NUL reaches here only when a retry finishes a reservation an earlier build took
	// (admission refuses it now). Finish it rather than refuse: refused here, the reservation
	// would sit in PLANNING until it is abandoned, while finished, posting refuses each of its
	// lines terminally (FACET_VALUE_INVALID). The declaration lookup is skipped, since PostgreSQL
	// cannot take a NUL as a text parameter.
	if intent, ok := n.intent.(FleetFacetsSetIntent); ok && !fleetFacetHasNUL(intent) {
		decision, err := fleetFacetDeclarationOn(db, intent)
		if err != nil {
			return nil, err
		}
		if decision != nil {
			return nil, fleetErr(decision.code, "%s", decision.detail)
		}
	}
	ids := make(map[string]uint, len(n.tokens))
	for start := 0; start < len(n.tokens); start += rdb.MaxLookupKeys {
		chunk := n.tokens[start:min(start+rdb.MaxLookupKeys, len(n.tokens))]
		var rows []Device
		if err := rdb.FindByKeys(db.Session(&gorm.Session{}).Select("id", "token"), &rows, "token", chunk); err != nil {
			return nil, err
		}
		for _, d := range rows {
			ids[d.Token] = d.ID
		}
	}

	return buildFleetPlan(n, ids)
}

// buildFleetPlan turns the resolved tokens into lines and digests. It is pure: ids maps a token to
// the device it names, and a token missing from the map names none in this tenant.
func buildFleetPlan(n *fleetNormalized, ids map[string]uint) (*FleetPlan, error) {
	return buildFleetPlanWithDecisions(n, ids, nil, nil)
}

func buildFleetPlanWithDecisions(n *fleetNormalized, ids map[string]uint, refusals map[string]string, generations map[uint]int64) (*FleetPlan, error) {
	plan := &FleetPlan{Kind: n.kind, Intent: n.intentJSON, Safety: n.safety, RefusalCounts: map[string]int{}}
	taken := make(map[uint]struct{}, len(ids))
	digestLines := make([]ledger.PlanLine, 0, len(n.tokens))
	for i, token := range n.tokens {
		line := FleetPlanLine{Ordinal: int32(i + 1), Token: token}
		id, found := ids[token]
		switch {
		case !found:
			line.Code = FleetLineTargetNotFound
		case refusals[token] != "":
			line.Code = refusals[token]
		default:
			if _, dup := taken[id]; dup {
				line.Code = FleetLineDuplicateTarget
			} else {
				taken[id] = struct{}{}
				v := id
				line.TargetId = &v
				if isFleetHandoffKind(n.kind) {
					line.TargetIncarnation = deviceIncarnationOf(id)
					if generation, ok := generations[id]; ok {
						line.UnitGeneration = &generation
					}
				}
			}
		}
		dl := ledger.PlanLine{Ordinal: int64(line.Ordinal), Admission: "ADMITTED"}
		if line.TargetId != nil {
			t := int64(*line.TargetId)
			dl.TargetID = &t
		}
		if line.Code != "" {
			dl.Admission = line.Code
			plan.Refused++
			plan.RefusalCounts[line.Code]++
			if plan.RefusalCounts[line.Code] <= MaxFleetPlanRefusals {
				plan.Refusals = append(plan.Refusals, FleetPlanRefusal{Ordinal: line.Ordinal, Token: token, Code: line.Code})
			}
		} else {
			plan.Admitted++
		}
		digestLines = append(digestLines, dl)
		plan.Lines = append(plan.Lines, line)
	}
	if err := sealFleetPlan(plan, n, digestLines, ledger.Overrides{}); err != nil {
		return nil, err
	}
	return plan, nil
}

// sealFleetPlan computes the plan digest and the contract over a finished list of lines. A reversal
// passes its overrides, so the selection and the override set are part of what start approves.
func sealFleetPlan(plan *FleetPlan, n *fleetNormalized, digestLines []ledger.PlanLine, overrides ledger.Overrides) error {
	plan.RequestDigest = n.requestDigest
	var err error
	if isFleetHandoffKind(n.kind) {
		// Bind each incarnation independently of the local primary key. All lines
		// belong to the single implicit wave (zero). Refusals store no identifiers.
		tuples := make([][]any, len(digestLines))
		for i, l := range digestLines {
			line := plan.Lines[i]
			tuples[i] = []any{l.Ordinal, l.TargetID, line.TargetIncarnation, l.Admission, 0}
			if line.UnitGeneration != nil {
				tuples[i] = append(tuples[i], *line.UnitGeneration)
			}
		}
		plan.PlanDigest, err = ledger.Digest(tuples)
		// Match ContractDigest's normalization in the reviewable JSON too.
		overrides.OverrideOrdinals = []int64{}
	} else {
		plan.PlanDigest, err = ledger.PlanDigest(ledger.PlanDigestInput{Lines: digestLines})
	}
	if err != nil {
		return err
	}
	contract := ledger.ContractDigestInput{V: 1, Kind: n.kind, Intent: n.intent, PlanDigest: plan.PlanDigest, Safety: n.safety,
		Overrides: overrides, Approval: ledger.Approval{Kind: n.approvalKind(), PolicyVersion: 1}}
	plan.ApprovalKind = contract.Approval.Kind
	if plan.ContractDigest, err = ledger.ContractDigest(contract); err != nil {
		return err
	}
	body, err := ledger.Canonical(contract)
	if err != nil {
		return err
	}
	plan.ContractBody = string(body)
	return nil
}

// FleetApprovalHumanDirect is the approval of a bulk change a person started. An acting intent's
// wave carries approval.KindIntentStanding instead.
const FleetApprovalHumanDirect = "HUMAN_DIRECT"

// intentFrom decodes a stored intent.
func fleetIntentFrom(s string) (*FleetConfigSetIntent, error) {
	var in FleetConfigSetIntent
	if err := json.Unmarshal([]byte(s), &in); err != nil {
		return nil, err
	}
	return &in, nil
}
