// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package verify

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/svcclient"

	"github.com/devicechain-io/dc-command-delivery/model"
)

// ControlEvidenceReader asks device-management what control admission WOULD say about a command
// on each of a list of devices. It satisfies command-delivery's model.ControlEvidenceReader.
//
// 🔴 EVERYTHING IT RETURNS IS EVIDENCE. The caller records the answer on the command row and
// does nothing else with it, and treats every error here alike: no evidence. So this type fails
// CLOSED TOWARDS "NO EVIDENCE", never towards an answer: an entry it cannot read in full is
// counted unavailable rather than guessed at, and above all is never read as ADMITTED.
type ControlEvidenceReader struct {
	OwnerTransport *controljournal.OwnerTransport
	client         *svcclient.Client
	url            string
}

// NewControlEvidenceReader binds a reader to a service client and device-management's GraphQL
// endpoint URL.
func NewControlEvidenceReader(client *svcclient.Client, graphqlURL string) *ControlEvidenceReader {
	return &ControlEvidenceReader{client: client, url: graphqlURL}
}

var _ model.ControlEvidenceReader = (*ControlEvidenceReader)(nil)

const commandControlFloor = `query {
  commandControlFloor { presence generation coverageEpoch observedAt group placement incarnation }
}`

// ReadControlFloorWithContinuity captures local CD evidence before the DM
// observation. The batch validates both again against database time.
func (r *ControlEvidenceReader) ReadControlFloorWithContinuity(ctx context.Context) (control.ClaimFloor, context.Context, error) {
	bound, err := r.OwnerTransport.Released(ctx)
	if err != nil {
		return control.ClaimFloor{}, nil, err
	}
	floor, err := r.ReadControlFloor(ctx)
	return floor, bound, err
}

// ReadControlFloor reads the service-only current-primary observation. Older
// peers and malformed responses provide no observation of absence.
func (r *ControlEvidenceReader) ReadControlFloor(ctx context.Context) (control.ClaimFloor, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return control.ClaimFloor{}, errors.New("verify: no tenant for claim floor")
	}
	var out struct {
		Floor *claimFloorResponse `json:"commandControlFloor"`
	}
	if err := r.client.QueryOnBehalfOfScopedCaller(ctx, r.url, tenant, commandControlFloor, nil, &out); err != nil {
		return control.ClaimFloor{}, err
	}
	return parseFloor(tenant, out.Floor)
}

type claimFloorResponse struct {
	Presence      string
	Generation    string
	CoverageEpoch string
	ObservedAt    time.Time
	Group         *int
	Placement     string
	Incarnation   string
}

func parseFloor(tenant string, f *claimFloorResponse) (control.ClaimFloor, error) {
	if f == nil || f.Group == nil {
		return control.ClaimFloor{}, errors.New("verify: missing claim floor")
	}
	generation, generationErr := strconv.ParseInt(f.Generation, 10, 64)
	coverage, coverageErr := strconv.ParseInt(f.CoverageEpoch, 10, 64)
	placement, placementErr := strconv.ParseUint(f.Placement, 10, 64)
	incarnation, incarnationErr := strconv.ParseInt(f.Incarnation, 10, 64)
	floor := control.ClaimFloor{Tenant: tenant, Presence: f.Presence, Generation: generation,
		CoverageEpoch: coverage, ObservedAt: f.ObservedAt, Group: *f.Group, Placement: placement, Incarnation: incarnation}
	if generationErr != nil || coverageErr != nil || placementErr != nil || incarnationErr != nil || !floor.Valid() {
		return control.ClaimFloor{}, errors.New("verify: invalid claim floor")
	}
	return floor, nil
}

// controlAdmission is the whole question. `enforced` is asked for and deliberately not acted on:
// this service never refuses, holds or delays a command because of an answer, whatever that
// field says.
const controlAdmission = `query($input: ControlAdmissionInput!) {
  controlAdmission: commandControlEvidence(input: $input) {
    reason
    claimGeneration
    observedAt
    entries {
      deviceToken
      state
      outcome
      wouldRefuseCode
      claimToken
      validUntil
      coverageEpoch
    }
  }
}`

// The entry states device-management answers with.
const (
	admissionEvaluated       = "EVALUATED"
	admissionDeviceNotFound  = "DEVICE_NOT_FOUND"
	admissionUnresolvedScope = "UNRESOLVED_SCOPE"
	admissionUnavailable     = "UNAVAILABLE"
)

// ErrControlAdmissionUnsupported marks an answer that says device-management does not serve
// controlAdmission: an older version, which is what a rolling upgrade looks like from a
// command-delivery replica that is already new. It is a DIAGNOSTIC ONLY. The caller records no
// evidence for it exactly as it does for every other error, and nothing may branch on it to
// decide an enqueue.
var ErrControlAdmissionUnsupported = fmt.Errorf("%w: device-management does not serve controlAdmission "+
	"(an older version, mid-upgrade?); commands are recorded without control-admission evidence", controljournal.ErrUnsupportedProtocol)

// classifyControlAdmissionError marks the refusal of an unknown field or input type. It reads the
// GraphQL error's own messages and nothing else, so a transport failure whose text happens to
// mention the field is not mistaken for one. Every other failure is returned as it was.
func classifyControlAdmissionError(err error) error {
	var refused *svcclient.GraphQLError
	if !errors.As(err, &refused) {
		return err
	}
	for _, msg := range refused.Messages {
		names := strings.Contains(msg, "commandControlEvidence") || strings.Contains(msg, "controlAdmission") || strings.Contains(msg, "ControlAdmissionInput") || strings.Contains(msg, "CommandControlEvidenceEntry")
		unknown := strings.Contains(msg, "Cannot query field") || strings.Contains(msg, "Unknown type") ||
			strings.Contains(msg, "unknown field")
		if names && unknown {
			return fmt.Errorf("%w: %w", ErrControlAdmissionUnsupported, err)
		}
	}
	return err
}

// ReadControlEvidence implements model.ControlEvidenceReader for at most
// model.MaxControlEvidenceDevices distinct devices.
//
// The whole question is unanswered (an error) when the request fails in any way, when the answer
// lacks the generation or the entry list, when the generation is not a non-negative 64-bit
// decimal, and when the number of entries is not the number of devices asked about. Within an
// answer that passes those, one device is counted unavailable when its entry is missing or
// repeated, names a state or outcome this build does not know, or is a would-refuse without one
// of the two refusal codes.
//
// 🔑 IT MAY BE CALLED WHILE SERVING A SCOPED MEMBER (ADR-081), and it says so to svcclient on this
// one call. The service token reads the device unscoped, which is safe here for one reason:
// nothing this returns reaches the member. It is written to two columns of a command the member
// was already allowed to create, after the device's ownership was decided.
func (r *ControlEvidenceReader) ReadControlEvidence(ctx context.Context, deviceTokens []string, pointKey string,
	effect model.ControlEffect) (model.ControlEvidenceAnswer, error) {
	return r.readControlEvidence(ctx, deviceTokens, pointKey, effect, false, nil)
}

func (r *ControlEvidenceReader) ReadDispatchEvidence(ctx context.Context, deviceTokens []string, pointKey string,
	effect model.ControlEffect) (model.ControlEvidenceAnswer, error) {
	return r.readControlEvidence(ctx, deviceTokens, pointKey, effect, true, nil)
}

func (r *ControlEvidenceReader) readControlEvidence(ctx context.Context, deviceTokens []string, pointKey string,
	effect model.ControlEffect, dispatch bool, primary *model.DispatchObservation) (model.ControlEvidenceAnswer, error) {
	none := model.ControlEvidenceAnswer{}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return none, fmt.Errorf("verify: no tenant in context")
	}
	if len(deviceTokens) == 0 {
		return none, nil
	}
	if len(deviceTokens) > model.MaxControlEvidenceDevices {
		return none, fmt.Errorf("verify: %d devices in one control-admission question, over %d",
			len(deviceTokens), model.MaxControlEvidenceDevices)
	}
	asked := map[string]any{"originClass": string(effect.Class), "kind": string(effect.Kind)}
	// An unknown writer is left out rather than sent empty: device-management reads an absent
	// writer as nobody, and refuses the whole question for one that is not a writer reference.
	// The same test it applies is applied here first, so a sign-in name too long to be one costs
	// the question its writer and not the commands their evidence.
	if sendableWriter(effect.Writer) {
		asked["writer"] = effect.Writer
	}
	vars := map[string]any{"input": map[string]any{
		"deviceTokens": deviceTokens,
		"pointKey":     pointKey,
		"effect":       asked,
	}}
	// Pointers throughout, so a field the answer lost is told apart from one it set: an absent
	// outcome must never decode to a value.
	var out struct {
		ControlAdmission *struct {
			DispatchFloor      *claimFloorResponse
			DispatchClear      *bool
			Reason             string  `json:"reason"`
			ClaimGeneration    *string `json:"claimGeneration"`
			FloorCoverageEpoch *string `json:"floorCoverageEpoch"`
			ObservedAt         string  `json:"observedAt"`
			Entries            *[]struct {
				DeviceToken       string  `json:"deviceToken"`
				State             string  `json:"state"`
				Outcome           *string `json:"outcome"`
				WouldRefuseCode   *string `json:"wouldRefuseCode"`
				ClaimToken        *string `json:"claimToken"`
				CoverageEpoch     string  `json:"coverageEpoch"`
				MembershipVersion string  `json:"membershipVersion"`
				ValidUntil        string  `json:"validUntil"`
			} `json:"entries"`
		} `json:"controlAdmission"`
	}
	query := controlAdmission
	if dispatch {
		query = strings.NewReplacer("input: $input)", "input: $input, dispatch: true)", "coverageEpoch", "coverageEpoch membershipVersion",
			"claimGeneration", "claimGeneration floorCoverageEpoch").Replace(query)
	}
	if primary != nil {
		// Require both facts in the admission snapshot. A separate floor read
		// or the absence of a visible hold is insufficient.
		query = strings.Replace(query, "floorCoverageEpoch", "floorCoverageEpoch dispatchClear dispatchFloor { presence generation coverageEpoch observedAt group placement incarnation }", 1)
	}
	if err := r.client.QueryOnBehalfOfScopedCaller(ctx, r.url, tenant, query, vars, &out); err != nil {
		if primary != nil && strings.Contains(err.Error(), "dispatch") {
			return none, errors.Join(ErrDispatchClearance, err)
		}
		return none, classifyControlAdmissionError(err)
	}
	if response := out.ControlAdmission; response != nil && response.Reason != "" {
		switch control.Reason(response.Reason) {
		case control.ReasonUnsupportedProtocol:
			return none, controljournal.ErrUnsupportedProtocol
		case control.ReasonTimeout:
			return none, context.DeadlineExceeded
		case control.ReasonClaimStoreUnavailable:
			return none, controljournal.ErrStoreUnavailable
		default:
			return none, controljournal.ErrInvalidEvidence
		}
	}
	if out.ControlAdmission == nil || out.ControlAdmission.ClaimGeneration == nil || out.ControlAdmission.Entries == nil {
		return none, fmt.Errorf("%w: device-management returned no control-admission answer", controljournal.ErrInvalidEvidence)
	}
	if primary != nil {
		if out.ControlAdmission.DispatchClear == nil || !*out.ControlAdmission.DispatchClear {
			return none, ErrDispatchClearance
		}
		f, err := parseFloor(tenant, out.ControlAdmission.DispatchFloor)
		if err != nil {
			return none, err
		}
		primary.Floor = f
	}
	generation, err := strconv.ParseInt(*out.ControlAdmission.ClaimGeneration, 10, 64)
	if err != nil || generation < 0 {
		return none, fmt.Errorf("%w: claim generation %q is not a non-negative 64-bit decimal",
			controljournal.ErrInvalidEvidence, *out.ControlAdmission.ClaimGeneration)
	}
	var floorCoverage *int64
	if dispatch {
		if epoch := out.ControlAdmission.FloorCoverageEpoch; epoch != nil {
			if number, err := strconv.ParseInt(*epoch, 10, 64); err == nil && number >= 0 {
				floorCoverage = &number
			}
		}
		if floorCoverage == nil {
			return none, fmt.Errorf("%w: dispatch evidence omitted its claim floor coverage epoch", controljournal.ErrInvalidEvidence)
		}
	}
	entries := *out.ControlAdmission.Entries
	if len(entries) != len(deviceTokens) {
		return none, fmt.Errorf("%w: control admission answered %d entries for %d devices",
			controljournal.ErrInvalidEvidence, len(entries), len(deviceTokens))
	}

	// One entry per device, or none of them is believed for it.
	seen := make(map[string]int, len(entries))
	for _, e := range entries {
		seen[e.DeviceToken]++
	}
	answer := model.ControlEvidenceAnswer{
		Evidence:  make(map[string]model.ControlEvidence, len(entries)),
		Decisions: make(map[string]control.Decision, len(entries)),
	}
	observed, clockErr := time.Parse(time.RFC3339Nano, out.ControlAdmission.ObservedAt)
	requested := make(map[string]struct{}, len(deviceTokens))
	for _, d := range deviceTokens {
		requested[d] = struct{}{}
		if seen[d] != 1 {
			answer.Unavailable++
		}
	}
	for _, e := range entries {
		if _, wanted := requested[e.DeviceToken]; !wanted || seen[e.DeviceToken] != 1 {
			continue
		}
		decision := control.UnknownDecision(control.ReasonInvalidEvidence)
		switch e.State {
		case admissionEvaluated:
			stored, readable := storedEvidence(e.Outcome, e.WouldRefuseCode)
			if !readable {
				answer.Unavailable++
				break
			}
			answer.Evidence[e.DeviceToken] = model.ControlEvidence{WouldRefuse: stored, Generation: generation}
			verdict := control.Verdict{Outcome: control.Outcome(*e.Outcome)}
			if e.WouldRefuseCode != nil {
				verdict.Code = *e.WouldRefuseCode
			}
			if e.ClaimToken != nil {
				verdict.Claim.Token = *e.ClaimToken
			}
			if clockErr == nil {
				decision = control.DecisionFromVerdict(verdict)
			}
		case admissionDeviceNotFound:
			// No evidence, and not a failure to read any: the device is not there to judge.
			continue
		case admissionUnresolvedScope:
			decision = control.UnknownDecision(control.ReasonUnresolvedScope)
			answer.Unavailable++
		case admissionUnavailable:
			answer.Unavailable++
		default:
			// A state a later release added. No evidence either way; never an admission.
			answer.Unavailable++
		}
		if dispatch {
			device, generation, _ := strings.Cut(e.MembershipVersion, ":")
			id, idErr := strconv.ParseUint(device, 10, 64)
			version, versionErr := strconv.ParseInt(generation, 10, 64)
			if idErr == nil && versionErr == nil && id > 0 && version >= 0 && e.CoverageEpoch != "" {
				decision.DeviceCoverage = &control.DeviceCoverageVersion{Device: id, Generation: version}
			} else if decision.Result != control.OutcomeUnknown {
				decision = control.UnknownDecision(control.ReasonWriteBoundaryUnverified)
			}
		}
		decision.CoverageEpoch = e.CoverageEpoch
		decision.FloorCoverageEpoch = floorCoverage
		decision.Generation, decision.GenerationFrom = &generation, control.GenerationSnapshot
		if clockErr == nil {
			decision.ObservedAt = &observed
			if until, err := time.Parse(time.RFC3339Nano, e.ValidUntil); err == nil && until.After(observed) {
				decision.ValidUntil = &until
			}
		}
		if e.State == admissionEvaluated && decision.ValidUntil == nil {
			decision.Result, decision.Reason, decision.ClaimToken = control.OutcomeUnknown, control.ReasonInvalidEvidence, ""
		}
		answer.Decisions[e.DeviceToken] = decision
	}
	return answer, nil
}

// sendableWriter reports whether w is a writer reference device-management accepts from a
// service: non-empty, within the length bound, with one of the known prefixes and a name after it.
func sendableWriter(w string) bool {
	return w != "" && control.Stamp{Class: control.ClassManual, Writer: w}.Validate() == nil
}

// storedEvidence is what an EVALUATED entry is recorded as: ADMITTED, MANUAL_OVER_HOLD, or the
// refusal code of a WOULD_REFUSE. It reports false for anything it cannot read in full: no
// outcome, an outcome this build does not know, a would-refuse with no code or with a code
// outside the two, and an admission that carries a refusal code.
func storedEvidence(outcome, code *string) (string, bool) {
	if outcome == nil {
		return "", false
	}
	hasCode := code != nil && *code != ""
	switch control.Outcome(*outcome) {
	case control.OutcomeAdmitted, control.OutcomeManualOverHold:
		if hasCode {
			return "", false
		}
		return *outcome, true
	case control.OutcomeWouldRefuse:
		if !hasCode {
			return "", false
		}
		switch *code {
		case control.CodeControlHold, control.CodeControlClaim:
			return *code, true
		}
	}
	return "", false
}

var ErrDispatchClearance = errors.New("device-management: no affirmative primary clearance for pending holds")

func (r *ControlEvidenceReader) ReadDispatch(ctx context.Context, req h.ReserveRequest, c model.Command) (model.DispatchObservation, error) {
	var out model.DispatchObservation
	b := req.Binding
	if tenant, ok := core.TenantFromContext(ctx); !ok || tenant != b.Activation.Tenant || core.IsSystemContext(ctx) || c.Token != req.CommandToken || c.DeviceToken == "" {
		return out, controljournal.ErrInvalidEvidence
	}
	e := c.DispatchEffect()
	// This read belongs to one command being sent, and neither caller holds a lock across it. Refused
	// at once for want of a reader slot, the command would wait for the next sweep.
	ctx = core.WithEvidenceWait(ctx)
	answer, err := r.readControlEvidence(ctx, []string{c.DeviceToken}, c.Name, model.ControlEffect{Class: e.Stamp.Class, Kind: e.Kind, Writer: e.Stamp.Writer}, true, &out)
	if err != nil {
		return model.DispatchObservation{}, err
	}
	d, f := answer.Decisions[c.DeviceToken], out.Floor
	if f.Group != int(b.PlacementGroup) || f.Incarnation != b.DMErasureEpoch || d.DeviceCoverage == nil || d.ValidUntil == nil ||
		d.Generation == nil || *d.Generation != f.Generation || d.FloorCoverageEpoch == nil || *d.FloorCoverageEpoch != f.CoverageEpoch ||
		d.ObservedAt == nil || !d.ObservedAt.Equal(f.ObservedAt) || !d.ValidUntil.After(time.Now()) ||
		d.Result != control.OutcomeAdmitted && d.Result != control.OutcomeManualOverHold {
		return model.DispatchObservation{}, controljournal.ErrInvalidEvidence
	}
	out.Binding, out.Clear, out.Decision = b, true, d
	return out, nil
}
