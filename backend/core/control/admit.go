// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package control

import (
	"strings"
	"time"
)

// Enforced is a build constant: this release records admission evidence only.
const Enforced = false

// Kind distinguishes a direct effect from a fan-out, independently of origin class.
type Kind string

const (
	KindDirect Kind = "DIRECT"
	KindBulk   Kind = "BULK"
)

// KindOf classifies attribute writers. Command batch callers supply KindBulk explicitly.
func KindOf(s Stamp) Kind {
	if strings.HasPrefix(s.Writer, WriterFleetOpPrefix) {
		return KindBulk
	}
	return KindDirect
}

// Purpose explains why a claim exists; only HOLD is placed in this release.
type Purpose string

const (
	PurposeHold       Purpose = "HOLD"
	PurposeStanding   Purpose = "STANDING"
	PurposeOverride   Purpose = "OVERRIDE"
	PurposeProtective Purpose = "PROTECTIVE"
	PurposeEmergency  Purpose = "EMERGENCY"
)

// Claim is the arbitration value after scope and point resolution. Holder is a
// canonical writer reference, in the same namespace as Stamp.Writer.
// LeaseUntil and now must come from the caller's database clock.
type Claim struct {
	Token              string
	Holder             string
	Purpose            Purpose
	Class              Class
	LeaseUntil         time.Time
	AcquiredGeneration int64
}

// Effect is the origin and kind of one effect. Missing/unknown stored classes
// are read as OPTIMIZATION; they never gain human privileges.
type Effect struct {
	Stamp Stamp
	Kind  Kind
}

type Outcome string

const (
	OutcomeAdmitted       Outcome = "ADMITTED"
	OutcomeWouldRefuse    Outcome = "WOULD_REFUSE"
	OutcomeManualOverHold Outcome = "MANUAL_OVER_HOLD"
	CodeControlHold               = "CONTROL_HOLD"
	CodeControlClaim              = "CONTROL_CLAIM"
)

// Verdict retains the raw evidence, including the decisive claim by value.
type Verdict struct {
	Outcome Outcome
	Code    string
	Claim   Claim
}

// Effective projects a verdict without a tenant activation. Callers with
// verified policy evidence use ResolveAction directly.
func (v Verdict) Effective() Outcome {
	if ResolveAction(Activation{}, PolicyStamp{}, DecisionFromVerdict(v)).Action == ActionContinue {
		return OutcomeAdmitted
	}
	return v.Outcome
}

// Admit applies ADR-088 section 3.1 to scope/point-resolved claims without I/O,
// mutation or clock reads. Refusals outrank shared human admission. Among
// decisive claims, highest class then earliest acquisition wins; token orders
// simultaneous acquisitions, so input order cannot change the evidence.
func Admit(effect Effect, covering []Claim, now time.Time) Verdict {
	class := effect.Stamp.Class
	if !class.Valid() {
		class = ClassOptimization
	}
	verdict := Verdict{Outcome: OutcomeAdmitted}
	for _, claim := range covering {
		if !claim.LeaseUntil.After(now) {
			continue
		}
		// A missing writer is never the holder. Sharing a person's writer ref
		// does not exempt a lower-class origin (such as their agent) from a claim.
		// Invalid claim classes must still fail closed below.
		nonDirectHold := effect.Kind != KindDirect && claim.Purpose == PurposeHold &&
			claim.Class == class && (class == ClassManual || class == ClassEmergency)
		if !nonDirectHold && effect.Stamp.Writer != "" && claim.Holder == effect.Stamp.Writer && claim.Class.Valid() && claim.Class.Rank() <= class.Rank() {
			continue
		}
		outcome := OutcomeAdmitted
		switch {
		case !claim.Class.Valid(), claim.Class.Rank() > class.Rank():
			outcome = OutcomeWouldRefuse
		case claim.Class == class:
			switch class {
			case ClassManual, ClassEmergency:
				if effect.Kind == KindDirect {
					outcome = OutcomeManualOverHold
				} else if effect.Kind != KindBulk || claim.Purpose == PurposeHold {
					// Human-class claims are shared among people: only a HOLD
					// refuses an equal-class bulk effect. Unknown kinds fail closed.
					outcome = OutcomeWouldRefuse
				}
			default:
				outcome = OutcomeWouldRefuse
			}
		}
		if outcome == OutcomeAdmitted {
			continue
		}
		if verdict.Outcome == OutcomeWouldRefuse && outcome != OutcomeWouldRefuse {
			continue
		}
		if verdict.Outcome == outcome && !claimBefore(claim, verdict.Claim) {
			continue
		}
		verdict = Verdict{Outcome: outcome, Claim: claim}
		if outcome == OutcomeWouldRefuse {
			verdict.Code = CodeControlClaim
			if claim.Purpose == PurposeHold {
				verdict.Code = CodeControlHold
			}
		}
	}
	return verdict
}

func claimBefore(a, b Claim) bool {
	if a.Class.Rank() != b.Class.Rank() {
		return a.Class.Rank() > b.Class.Rank()
	}
	if a.AcquiredGeneration != b.AcquiredGeneration {
		return a.AcquiredGeneration < b.AcquiredGeneration
	}
	return a.Token < b.Token
}
