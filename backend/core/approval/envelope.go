// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package approval

import (
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/ledger"
)

// Kind is what an envelope approves. The set is closed: a new kind is a code change, never
// tenant configuration.
type Kind string

const (
	// KindFleetOperation approves one bulk change, consumed at its start and re-checked at every
	// batch.
	KindFleetOperation Kind = "FLEET_OPERATION"
	// KindIntentStanding is an intent's standing approval, consumed by many operations.
	KindIntentStanding Kind = "INTENT_STANDING"
	// KindAgentProposal approves one agent proposal at its commit point.
	KindAgentProposal Kind = "AGENT_PROPOSAL"
	// KindRuleChangeset approves one automation rule changeset at publish.
	KindRuleChangeset Kind = "RULE_CHANGESET"
	// KindExecutorStep approves one provider-console executor step.
	KindExecutorStep Kind = "EXECUTOR_STEP"
)

// Consumption says how often an envelope may be used.
type Consumption string

const (
	// OneTime is consumed once, atomically with its effect.
	OneTime Consumption = "ONE_TIME"
	// Standing is consumed by many operations until it expires or is revoked, and re-validates
	// its approvers at every batch.
	Standing Consumption = "STANDING"
)

// Consumption returns the kind's consumption, and false for a kind this build does not know.
func (k Kind) Consumption() (Consumption, bool) {
	switch k {
	case KindFleetOperation, KindAgentProposal, KindRuleChangeset, KindExecutorStep:
		return OneTime, true
	case KindIntentStanding:
		return Standing, true
	default:
		return "", false
	}
}

// ProposerClass is who proposed the change.
type ProposerClass string

const (
	ProposerPerson     ProposerClass = "PERSON"
	ProposerAgent      ProposerClass = "AGENT"
	ProposerDelegate   ProposerClass = "DELEGATE"
	ProposerPackage    ProposerClass = "PACKAGE"
	ProposerReconciler ProposerClass = "RECONCILER"
)

func (c ProposerClass) valid() bool {
	switch c {
	case ProposerPerson, ProposerAgent, ProposerDelegate, ProposerPackage, ProposerReconciler:
		return true
	}
	return false
}

// Impact is how much harm the approved effects can do. There is no "unknown, so mild": an impact
// this build does not know makes the envelope invalid.
type Impact string

const (
	ImpactRoutine     Impact = "ROUTINE"
	ImpactDestructive Impact = "DESTRUCTIVE"
)

func (i Impact) rank() int {
	switch i {
	case ImpactRoutine:
		return 1
	case ImpactDestructive:
		return 2
	}
	return 0
}

// SelfRule says whether the proposer may approve their own request.
type SelfRule string

const (
	// SelfNever excludes the proposer. It is the default.
	SelfNever SelfRule = "NEVER"
	// SelfSoleAdminCoolingOff lets a sole administrator approve their own request after the
	// cooling-off period and a typed confirmation (see Envelope evaluation).
	SelfSoleAdminCoolingOff SelfRule = "SOLE_ADMIN_COOLING_OFF"
)

// TargetKind is how a scope names its targets.
type TargetKind string

const (
	TargetSnapshot TargetKind = "SNAPSHOT"
	TargetGroup    TargetKind = "GROUP"
	TargetList     TargetKind = "LIST"
	TargetSingle   TargetKind = "SINGLE"
)

func (k TargetKind) valid() bool {
	switch k {
	case TargetSnapshot, TargetGroup, TargetList, TargetSingle:
		return true
	}
	return false
}

// State is an envelope's stored state. It is not covered by the digest.
type State string

const (
	StateRequested State = "REQUESTED"
	StateApproved  State = "APPROVED"
	StateActive    State = "ACTIVE"
	StateConsumed  State = "CONSUMED"
	StateExpired   State = "EXPIRED"
	StateRevoked   State = "REVOKED"
	StateRejected  State = "REJECTED"
	StateRefused   State = "REFUSED"
)

// Envelope is the stored approval: its digest-covered Terms, the approvals people gave, and its
// state. Only Terms enters the digest, so recording an approval never changes what was approved.
type Envelope struct {
	Terms     Terms      `json:"terms"`
	Approvals []Approval `json:"approvals"`
	State     State      `json:"state"`
}

// Terms is everything an approval is given to. Every field is covered by Digest.
type Terms struct {
	// Token is the server-generated envelope token. Version is monotonic per subject.
	Token   string `json:"token"`
	Tenant  string `json:"tenant"`
	Area    string `json:"area"`
	Kind    Kind   `json:"kind"`
	Version int64  `json:"version"`
	// Subject is what is approved: a reference and the digest of its content.
	Subject  Subject  `json:"subject"`
	Proposer Proposer `json:"proposer"`
	Impact   Impact   `json:"impact"`
	// OriginClassMax is the highest origin class the approved effects may carry.
	OriginClassMax control.Class `json:"originClassMax"`
	Scope          Scope         `json:"scope"`
	Bounds         Bounds        `json:"bounds"`
	// Rate is required for a STANDING envelope and refused on a ONE_TIME one.
	Rate       *Rate       `json:"rate"`
	Expiry     Expiry      `json:"expiry"`
	Approvers  Approvers   `json:"approvers"`
	Conditions []Condition `json:"conditions"`
	Evidence   Evidence    `json:"evidence"`
}

// Subject names what is approved.
type Subject struct {
	Ref    string `json:"ref"`
	Digest string `json:"digest"`
}

// Proposer is who asked. Principal is the sign-in name, as everywhere, in user-management's
// canonical spelling: Validate refuses a spelling it can tell is not canonical, because two
// spellings of one person would let the proposer count as an independent approver.
type Proposer struct {
	Principal string        `json:"principal"`
	Class     ProposerClass `json:"class"`
}

// Scope is what the effects may touch.
type Scope struct {
	Target Target `json:"target"`
	// Count is how many targets the scope names; the typed confirmation repeats it.
	Count int64 `json:"count"`
	// MaxDevices is the device ceiling. Zero means the scope reaches no device.
	MaxDevices int64 `json:"maxDevices"`
	// Points are the control points (keys or capabilities) the effects may write. A set.
	Points []string `json:"points"`
}

// Target names the scope's members. Members, when present, is the explicit member set, which
// lets Compare see a subset; without it two targets compare only by identity.
type Target struct {
	Kind         TargetKind `json:"kind"`
	Ref          string     `json:"ref"`
	MemberDigest string     `json:"memberDigest"`
	Members      []string   `json:"members"`
}

// Bounds are the limits on each effect.
type Bounds struct {
	// Kinds are the effect kinds allowed, for example config.set. A set.
	Kinds []string `json:"kinds"`
	// Values bounds each point's value. A point without an entry is unbounded.
	Values               map[string]ValueBound `json:"values"`
	Safety               ledger.Safety         `json:"safety"`
	MaxLinesPerOperation int64                 `json:"maxLinesPerOperation"`
	MaxOperationsOpen    int64                 `json:"maxOperationsOpen"`
}

// ValueBound is a range (Min and Max as exact decimals, either open) or an enum. Exactly one form.
type ValueBound struct {
	Min  *string  `json:"min"`
	Max  *string  `json:"max"`
	Enum []string `json:"enum"`
}

// Rate is a STANDING envelope's usage ceiling per period. A nil limit is no ceiling.
type Rate struct {
	PeriodSeconds                int64  `json:"periodSeconds"`
	MaxLinesPerPeriod            *int64 `json:"maxLinesPerPeriod"`
	MaxOperationsPerPeriod       *int64 `json:"maxOperationsPerPeriod"`
	MaxActuationsPerDevicePerDay *int64 `json:"maxActuationsPerDevicePerDay"`
}

// Expiry bounds the envelope in time. RequestedAt starts the cooling-off period.
type Expiry struct {
	RequestedAt time.Time  `json:"requestedAt"`
	ApproveBy   time.Time  `json:"approveBy"`
	NotBefore   *time.Time `json:"notBefore"`
	ExpiresAt   time.Time  `json:"expiresAt"`
}

// Approvers is who may approve, and how many must.
type Approvers struct {
	Required            int      `json:"required"`
	Authorities         []string `json:"authorities"`
	StepUpMaxAgeSeconds int64    `json:"stepUpMaxAgeSeconds"`
	SelfRule            SelfRule `json:"selfRule"`
	// Policy names the policy that set Required, for the record.
	Policy Policy `json:"policy"`
}

// Policy names a policy and its version.
type Policy struct {
	Source  string `json:"source"`
	Version string `json:"version"`
}

// Condition is a named, platform-evaluated precondition whose evidence may be at most
// MaxAgeSeconds old. Never free text, never an expression written by the proposer.
type Condition struct {
	Name          string `json:"name"`
	MaxAgeSeconds int64  `json:"maxAgeSeconds"`
}

// Evidence names what had to exist before approval, and the digest of what approvers were shown.
type Evidence struct {
	Required    []string `json:"required"`
	ShownDigest string   `json:"shownDigest"`
}

// Approval is one person's approval. It is not covered by the digest.
type Approval struct {
	Principal string        `json:"principal"`
	Class     ProposerClass `json:"class"`
	// Sid is the sign-in the approval was given from. An approval without one never counts.
	Sid string `json:"sid"`
	// TermsDigest is the Digest of the terms approved. An approval counts only for those exact
	// terms, so changing any term leaves every earlier approval behind.
	TermsDigest string     `json:"termsDigest"`
	Incarnation string     `json:"incarnation"`
	StepUpAt    *time.Time `json:"stepUpAt"`
	At          time.Time  `json:"at"`
	// SelfApproved marks the proposer approving their own request; Confirmation is what they typed.
	SelfApproved bool   `json:"selfApproved"`
	Confirmation string `json:"confirmation"`
}
