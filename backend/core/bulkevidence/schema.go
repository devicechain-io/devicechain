// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package bulkevidence implements the v1 offline bulk-change evidence format.
package bulkevidence

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/ledger"
)

const (
	Magic           = "DC-BULK-EVIDENCE/1\n"
	Version         = 1
	Algorithm       = "Ed25519"
	TimestampLayout = "2006-01-02T15:04:05.000000000Z"

	MaxTargets    = 10_000
	MaxEvents     = 50_000
	MaxRecordSize = 1 << 20
	MaxFileSize   = 128 << 20
)

const signingDomain = "DeviceChain bulk-change evidence v1\x00"

// Timestamp is UTC with nine fractional digits, including trailing zeros.
type Timestamp string

func (stamp *Timestamp) UnmarshalJSON(raw []byte) error {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return err
	}
	parsed, err := time.Parse(TimestampLayout, s)
	if err != nil || parsed.Year() < 1 || parsed.Format(TimestampLayout) != s {
		return errors.New("expected a UTC timestamp with nine fractional digits")
	}
	*stamp = Timestamp(s)
	return nil
}

// Counts counts the body records, excluding the magic and trailer.
type Counts struct {
	Headers   int64 `json:"headers"`
	Contracts int64 `json:"contracts"`
	Targets   int64 `json:"targets"`
	Events    int64 `json:"events"`
}

// Manifest binds the signing identity to the complete body.
type Manifest struct {
	Version     int64     `json:"version"`
	Algorithm   string    `json:"algorithm"`
	KeyID       string    `json:"keyId"`
	IssuerID    string    `json:"issuerId"`
	TenantID    string    `json:"tenantId"`
	ChangeToken string    `json:"changeToken"`
	CapturedAt  Timestamp `json:"capturedAt"`
	SignedAt    Timestamp `json:"signedAt"`
	Counts      Counts    `json:"counts"`
	BodyBytes   int64     `json:"bodyBytes"`
	BodySHA256  string    `json:"bodySha256"`
}

// SigningInput returns the domain-separated bytes consumed by ordinary Ed25519.
func SigningInput(m Manifest) ([]byte, error) {
	canonical, err := ledger.Canonical(m)
	if err != nil {
		return nil, err
	}
	return append([]byte(signingDomain), canonical...), nil
}

// KeyID identifies an Ed25519 public key by the SHA-256 of its raw bytes.
func KeyID(key ed25519.PublicKey) string {
	return digestString(sha256.Sum256(key))
}

func digestString(sum [sha256.Size]byte) string {
	return "sha256:" + hex.EncodeToString(sum[:])
}

func validDigest(s string) bool {
	if len(s) != len("sha256:")+sha256.Size*2 || s[:len("sha256:")] != "sha256:" {
		return false
	}
	for _, digit := range s[len("sha256:"):] {
		if !('0' <= digit && digit <= '9' || 'a' <= digit && digit <= 'f') {
			return false
		}
	}
	return true
}

// Intent is the normalized intent in the export header. The retained contract
// uses ConfigIntent to preserve the journal's original digest envelope.
type Intent struct {
	Key         string  `json:"key"`
	ValueType   *string `json:"valueType"`
	Value       *string `json:"value"`
	Unset       bool    `json:"unset"`
	Reverse     bool    `json:"reverse"`
	OverrideAll bool    `json:"overrideAll"`
}

func (i Intent) configIntent() ConfigIntent {
	var valueType string
	if i.ValueType != nil {
		valueType = *i.ValueType
	}
	return ConfigIntent{
		Key: i.Key, ValueType: valueType, Value: i.Value, Unset: i.Unset,
		Reverse: i.Reverse, OverrideAll: i.OverrideAll,
	}
}

// ConfigIntent preserves the normalized config.set shape used by the journal.
// Its documented omissions also apply inside the retained contract body.
type ConfigIntent struct {
	Key         string  `json:"key"`
	ValueType   string  `json:"valueType,omitempty"`
	Value       *string `json:"value,omitempty"`
	Unset       bool    `json:"unset"`
	Reverse     bool    `json:"reverse,omitempty"`
	OverrideAll bool    `json:"overrideAll,omitempty"`
}

// OTAIntent is the sealed artifact identity and concurrency policy.
type OTAIntent struct {
	ArtifactID    string `json:"artifactId"`
	ArtifactToken string `json:"artifactToken"`
	Digest        string `json:"digest"`
	Component     string `json:"component"`
	MinimumTrust  string `json:"minimumTrust"`
	SignerToken   string `json:"signerToken"`
	MaxInFlight   int32  `json:"maxInFlight"`
	CanaryFirst   bool   `json:"canaryFirst,omitempty"`
}

type Limits struct {
	MaxPostsPerSecond     *int64 `json:"maxPostsPerSecond"`
	FailureThreshold      *int64 `json:"failureThreshold"`
	AmbiguityThreshold    *int64 `json:"ambiguityThreshold"`
	SettleDeadlineSeconds int64  `json:"settleDeadlineSeconds"`
}

type Header struct {
	Type             string     `json:"type"`
	IssuerID         string     `json:"issuerId"`
	TenantID         string     `json:"tenantId"`
	ChangeToken      string     `json:"changeToken"`
	CapturedAt       Timestamp  `json:"capturedAt"`
	Name             string     `json:"name"`
	Kind             string     `json:"kind"`
	RequestDigest    string     `json:"requestDigest"`
	PlanDigest       string     `json:"planDigest"`
	ContractVersion  int64      `json:"contractVersion"`
	ContractDigest   string     `json:"contractDigest"`
	DriverProtocol   int64      `json:"driverProtocol"`
	TargetKind       string     `json:"targetKind"`
	TargetCount      int64      `json:"targetCount"`
	ConfiguredLimits Limits     `json:"configuredLimits"`
	EffectiveLimits  Limits     `json:"effectiveLimits"`
	DispatchState    string     `json:"dispatchState"`
	EvidenceState    string     `json:"evidenceState"`
	Unsettled        bool       `json:"unsettled"`
	ExecutionEpoch   int64      `json:"executionEpoch"`
	Initiator        string     `json:"initiator"`
	Grantee          *string    `json:"grantee"`
	BrokerFailClosed bool       `json:"brokerFailClosed"`
	CreatedAt        Timestamp  `json:"createdAt"`
	StartedAt        *Timestamp `json:"startedAt"`
	GrantBoundAt     *Timestamp `json:"grantBoundAt"`
	DispatchedAt     *Timestamp `json:"dispatchedAt"`
	ClosedAt         *Timestamp `json:"closedAt"`
	ExpiresAt        *Timestamp `json:"expiresAt"`

	// Use the kind's wire shape. The verifier validates the encoded intent.
	Intent json.RawMessage `json:"intent"`
}

// ContractBody mirrors the persisted H05 digest envelope, including the exact
// stored omission and null rules. V identifies the digest envelope version.
type ContractBody struct {
	V          int64     `json:"v"`
	Kind       string    `json:"kind"`
	PlanDigest string    `json:"planDigest"`
	Safety     Limits    `json:"safety"`
	Overrides  Overrides `json:"overrides"`
	Approval   Approval  `json:"approval"`

	Intent json.RawMessage `json:"intent"`
}

type Overrides struct {
	ReversalOf       *int64  `json:"reversalOf"`
	LineSelection    []int64 `json:"lineSelection"`
	OverrideOrdinals []int64 `json:"overrideOrdinals"`
}

type Approval struct {
	Kind          string `json:"kind"`
	PolicyVersion int64  `json:"policyVersion"`
}

type Contract struct {
	Type          string       `json:"type"`
	Version       int64        `json:"version"`
	Digest        string       `json:"digest"`
	Body          ContractBody `json:"body"`
	ApprovalKind  string       `json:"approvalKind"`
	PolicyVersion int64        `json:"policyVersion"`
	ProposedBy    string       `json:"proposedBy"`
	ApprovedBy    *string      `json:"approvedBy"`
	Authorities   []string     `json:"authorities"`
	ApprovedAt    *Timestamp   `json:"approvedAt"`
	ActivatedAt   *Timestamp   `json:"activatedAt"`
	ExpiresAt     *Timestamp   `json:"expiresAt"`
	StepUpAt      *Timestamp   `json:"stepUpAt"`
}

type Target struct {
	Type             string     `json:"type"`
	Ordinal          int64      `json:"ordinal"`
	TargetToken      *string    `json:"targetToken"`
	RefusedAtPlan    bool       `json:"refusedAtPlan"`
	Redacted         bool       `json:"redacted"`
	Posting          string     `json:"posting"`
	Settlement       *string    `json:"settlement"`
	ReasonCode       *string    `json:"reasonCode"`
	Attempts         int64      `json:"attempts"`
	LastErrorCode    *string    `json:"lastErrorCode"`
	PostedRevision   *int64     `json:"postedRevision"`
	PostedAt         *Timestamp `json:"postedAt"`
	SettleBy         *Timestamp `json:"settleBy"`
	SettledAt        *Timestamp `json:"settledAt"`
	EvidenceBasis    *string    `json:"evidenceBasis"`
	EvidenceRevision *int64     `json:"evidenceRevision"`
	Contradiction    bool       `json:"contradiction"`
	OverrideChanged  bool       `json:"overrideChanged"`
	ResolvedBy       *string    `json:"resolvedBy"`
	ResolvedAt       *Timestamp `json:"resolvedAt"`
	ResolutionEvent  *int64     `json:"resolutionEvent"`

	OTAAssignmentToken *string `json:"otaAssignmentToken,omitempty"`
	OTAAttemptToken    *string `json:"otaAttemptToken,omitempty"`
	OTAReason          *string `json:"otaReason,omitempty"`
}

type Event struct {
	Type            string    `json:"type"`
	Ref             int64     `json:"ref"`
	Kind            string    `json:"kind"`
	At              Timestamp `json:"at"`
	Actor           *string   `json:"actor"`
	FromGrantee     *string   `json:"fromGrantee"`
	ToGrantee       *string   `json:"toGrantee"`
	ReasonCode      *string   `json:"reasonCode"`
	ContractVersion *int64    `json:"contractVersion"`
	Ordinal         *int64    `json:"ordinal"`
	Epoch           *int64    `json:"epoch"`
	Revision        *int64    `json:"revision"`
	Status          *string   `json:"status"`
	RefEvent        *int64    `json:"refEvent"`
}

type Trailer struct {
	Type      string   `json:"type"`
	Manifest  Manifest `json:"manifest"`
	Signature string   `json:"signature"`
}
