// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package control

import (
	"errors"
	"time"
)

const (
	OutcomeUnknown    Outcome = "UNKNOWN"
	OutcomeWouldDefer Outcome = "WOULD_DEFER"
	OutcomeNoEvidence Outcome = "NO_EVIDENCE"
)

type Reason string

const (
	ReasonNone                    Reason = "NONE"
	ReasonControlHold             Reason = CodeControlHold
	ReasonControlClaim            Reason = CodeControlClaim
	ReasonClaimStoreUnavailable   Reason = "CLAIM_STORE_UNAVAILABLE"
	ReasonTimeout                 Reason = "TIMEOUT"
	ReasonUnresolvedScope         Reason = "UNRESOLVED_SCOPE"
	ReasonUnsupportedProtocol     Reason = "UNSUPPORTED_PROTOCOL"
	ReasonInvalidEvidence         Reason = "INVALID_EVIDENCE"
	ReasonGenerationRaced         Reason = "GENERATION_RACED"
	ReasonWriteBoundaryUnverified Reason = "WRITE_BOUNDARY_UNVERIFIED"
	ReasonBudgetExhausted         Reason = "BUDGET_EXHAUSTED"
	ReasonReaderPanic             Reason = "READER_PANIC"
	ReasonVerdictExpired          Reason = "VERDICT_EXPIRED"
	ReasonFloorStale              Reason = "FLOOR_STALE"
	ReasonFloorUninitialized      Reason = "FLOOR_UNINITIALIZED"
)

type GenerationSource string

const (
	GenerationSnapshot      GenerationSource = "SNAPSHOT"
	GenerationEnqueueCache  GenerationSource = "ENQUEUE_CACHE"
	GenerationEnqueueStamp  GenerationSource = "ENQUEUE_STAMP"
	GenerationDispatchFloor GenerationSource = "DISPATCH_FLOOR"
)

// Decision is the raw evidence about one effect. UNKNOWN and WOULD_DEFER
// carry a reason and any verified observation metadata, with no deciding claim.
type Decision struct {
	CoverageEpoch      string                 `gorm:"-"`
	DeviceCoverage     *DeviceCoverageVersion `gorm:"-"`
	FloorCoverageEpoch *int64                 `gorm:"-"`
	Result             Outcome
	Reason             Reason
	ClaimToken         string
	ObservedAt         *time.Time
	ValidUntil         *time.Time
	Generation         *int64
	GenerationFrom     GenerationSource
}

// DeviceCoverageVersion identifies the device and the committed SHARED
// attribute generation supplying its dynamic-group membership inputs.
type DeviceCoverageVersion struct {
	Device     uint64
	Generation int64
}

func DecisionFromVerdict(verdict Verdict) Decision {
	switch verdict.Outcome {
	case OutcomeAdmitted:
		return Decision{Result: OutcomeAdmitted, Reason: ReasonNone}
	case OutcomeManualOverHold:
		return Decision{Result: OutcomeManualOverHold, Reason: ReasonNone, ClaimToken: verdict.Claim.Token}
	case OutcomeWouldRefuse:
		switch verdict.Code {
		case CodeControlHold, CodeControlClaim:
			return Decision{Result: OutcomeWouldRefuse, Reason: Reason(verdict.Code), ClaimToken: verdict.Claim.Token}
		}
	}
	return UnknownDecision(ReasonInvalidEvidence)
}

func UnknownDecision(reason Reason) Decision {
	return Decision{Result: OutcomeUnknown, Reason: reason}
}

type Mode string

const (
	ModeInherit Mode = "INHERIT"
	ModeShadow  Mode = "SHADOW"
)

var ErrInvalidPolicyMode = errors.New("invalid v1.13 control admission policy mode")

// ResolveV112Mode resolves the instance default for a missing policy and
// guards against a value left by a newer writer or an invalid policy row.
func ResolveV112Mode(requested, effective Mode) (Mode, error) {
	switch {
	case requested == "" && effective == "":
		return ModeShadow, nil
	case (requested == ModeInherit || requested == ModeShadow) && effective == ModeShadow:
		return ModeShadow, nil
	default:
		return ModeShadow, ErrInvalidPolicyMode
	}
}

type Action string

const ActionContinue Action = "CONTINUE"

// V112Action has no enforce branch. A future policy or a fixture can supply its
// raw inputs without creating an enforcement path in this build.
func V112Action(_ Mode, _ Decision) Action {
	return ActionContinue
}
