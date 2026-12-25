// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bulkevidence

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"

	"github.com/devicechain-io/dc-microservice/approval"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/ota"
)

type bodyState struct {
	header            Header
	contractIntent    []byte
	counts            Counts
	lastContract      int64
	hasActiveContract bool
	contracts         map[int64]struct{}
	resolutions       map[int64]struct{}
}

func (s *bodyState) readHeader(line []byte) error {
	if err := checkJSON(line); err != nil {
		return err
	}
	if err := decodeCanonical(line, &s.header); err != nil {
		return err
	}
	h := s.header
	standing := ledger.RequiredProtocol(ledger.ProtocolFeatures{StandingApproval: true})
	config := h.Kind == "config.set" && (h.DriverProtocol == 1 || h.DriverProtocol == 2 || h.DriverProtocol == int64(standing))
	otaProtocol := ledger.RequiredProtocol(ledger.ProtocolFeatures{OTAAssignment: true})
	otaAssign := h.Kind == "ota.assign" && h.DriverProtocol == int64(otaProtocol)
	if h.Type != "header" || (!config && !otaAssign) || h.TargetKind != "DEVICE_LIST" {
		return fmt.Errorf("%w: unsupported header, operation kind, driver protocol or target kind", ErrSchema)
	}
	if h.IssuerID == "" || h.TenantID == "" || h.ChangeToken == "" || h.Name == "" ||
		h.Initiator == "" || h.ExecutionEpoch < 0 || h.ContractVersion < 1 ||
		!validDigest(h.RequestDigest) || !validDigest(h.PlanDigest) || !validDigest(h.ContractDigest) ||
		!validLimits(h.ConfiguredLimits) || !validLimits(h.EffectiveLimits) {
		return fmt.Errorf("%w: invalid header fields", ErrSchema)
	}
	if h.TargetCount < 1 || h.TargetCount > MaxTargets {
		return fmt.Errorf("%w: target count in header", ErrLimit)
	}
	if !oneOf(h.DispatchState, "DISPATCHED", "ABORTED") ||
		!oneOf(h.EvidenceState, "OPEN", "CLOSED") || h.Unsettled != (h.EvidenceState == "OPEN") {
		return fmt.Errorf("%w: dispatch or evidence state", ErrSchema)
	}
	s.contractIntent = h.Intent
	if config {
		var intent Intent
		if err := decodeCanonical(h.Intent, &intent); err != nil {
			return err
		}
		raw, err := ledger.Canonical(intent.configIntent())
		if err != nil {
			return err
		}
		s.contractIntent = raw
	}
	if !validContractIntent(h.Kind, s.contractIntent) {
		return fmt.Errorf("%w: invalid header intent", ErrSchema)
	}
	s.contracts = make(map[int64]struct{})
	s.resolutions = make(map[int64]struct{})
	return nil
}

func validContractIntent(kind string, raw []byte) bool {
	if kind == "ota.assign" {
		var i OTAIntent
		if decodeCanonical(raw, &i) != nil {
			return false
		}
		id, err := strconv.ParseInt(i.ArtifactID, 10, 64)
		return err == nil && id > 0 && strconv.FormatInt(id, 10) == i.ArtifactID &&
			core.ValidateToken(i.ArtifactToken) == nil && validDigest(i.Digest) &&
			i.Component != "" && len(i.Component) <= 64 && i.MaxInFlight >= 1 && i.MaxInFlight <= 1000 &&
			(i.MinimumTrust == ota.TrustSigned && core.ValidateToken(i.SignerToken) == nil ||
				i.MinimumTrust == ota.TrustUnverified && i.SignerToken == "")
	}
	var i ConfigIntent
	if decodeCanonical(raw, &i) != nil {
		return false
	}
	if i.Key == "" || strings.TrimSpace(i.Key) != i.Key || len(i.Key) > 256 || (i.OverrideAll && !i.Reverse) || (i.Unset && i.Reverse) {
		return false
	}
	if i.Unset || i.Reverse {
		return i.Value == nil && i.ValueType == ""
	}
	return i.Value != nil && oneOf(i.ValueType, "STRING", "LONG", "DOUBLE", "BOOLEAN", "JSON")
}

func validLimits(l Limits) bool {
	return l.SettleDeadlineSeconds > 0 &&
		(l.MaxPostsPerSecond == nil || *l.MaxPostsPerSecond > 0) &&
		(l.FailureThreshold == nil || *l.FailureThreshold > 0) &&
		(l.AmbiguityThreshold == nil || *l.AmbiguityThreshold > 0)
}

func oneOf(value string, options ...string) bool {
	for _, option := range options {
		if value == option {
			return true
		}
	}
	return false
}

func (s *bodyState) readRecord(kind string, raw []byte) error {
	switch kind {
	case "contract":
		var c Contract
		if err := decodeCanonical(raw, &c); err != nil {
			return err
		}
		return s.addContract(c)
	case "target":
		var t Target
		if err := decodeCanonical(raw, &t); err != nil {
			return err
		}
		return s.addTarget(t)
	case "event":
		var e Event
		if err := decodeCanonical(raw, &e); err != nil {
			return err
		}
		return s.addEvent(e)
	default:
		return fmt.Errorf("%w: unexpected record type", ErrSchema)
	}
}

// approvalKind is the one approval the header's protocol admits: an intent's bulk change runs under
// the intent's standing approval, and every other one under the person who started it.
func (s *bodyState) approvalKind() string {
	if s.header.DriverProtocol == int64(ledger.RequiredProtocol(ledger.ProtocolFeatures{StandingApproval: true})) {
		return string(approval.KindIntentStanding)
	}
	return "HUMAN_DIRECT"
}

func (s *bodyState) addContract(c Contract) error {
	if s.counts.Targets != 0 || s.counts.Events != 0 || c.Version <= s.lastContract {
		return fmt.Errorf("%w: contract order", ErrSchema)
	}
	b := c.Body
	if b.V != Version || b.Kind != s.header.Kind || !validContractIntent(b.Kind, b.Intent) || !validLimits(b.Safety) ||
		b.Approval.Kind != s.approvalKind() || b.Approval.PolicyVersion != 1 ||
		c.ApprovalKind != b.Approval.Kind || c.PolicyVersion != b.Approval.PolicyVersion || c.ProposedBy == "" {
		return fmt.Errorf("%w: invalid contract fields", ErrSchema)
	}
	if b.PlanDigest != s.header.PlanDigest {
		return fmt.Errorf("%w: contract plan digest differs from header", ErrIntegrity)
	}
	// The persisted digest normalizes the override set before hashing. In
	// particular, an ordinary operation's body can store null for the set.
	digest, err := ledger.ContractDigest(ledger.ContractDigestInput{
		V: b.V, Kind: b.Kind, Intent: b.Intent, PlanDigest: b.PlanDigest,
		Safety: ledger.Safety(b.Safety), Overrides: ledger.Overrides(b.Overrides), Approval: ledger.Approval(b.Approval),
	})
	if err != nil || digest != c.Digest {
		return fmt.Errorf("%w: contract digest", ErrIntegrity)
	}
	if c.Version == s.header.ContractVersion {
		if c.Digest != s.header.ContractDigest || !bytes.Equal(b.Intent, s.contractIntent) {
			return fmt.Errorf("%w: active contract differs from header", ErrIntegrity)
		}
		s.hasActiveContract = true
	}
	s.counts.Contracts++
	s.lastContract = c.Version
	s.contracts[c.Version] = struct{}{}
	return nil
}

func (s *bodyState) addTarget(t Target) error {
	if s.counts.Targets == MaxTargets {
		return fmt.Errorf("%w: target records", ErrLimit)
	}
	if s.counts.Events != 0 || t.Ordinal != s.counts.Targets+1 {
		return fmt.Errorf("%w: target record order or ordinal", ErrSchema)
	}
	if t.Redacted && t.TargetToken != nil {
		return fmt.Errorf("%w: redacted target has a token", ErrSchema)
	}
	if !oneOf(t.Posting, "PLANNED", "POSTED", "REFUSED", "SKIPPED", "CANCELLED", "DISPATCHING", "POSTING_UNKNOWN") ||
		t.Attempts < 0 || (t.Settlement != nil && (t.Posting != "POSTED" ||
		!oneOf(*t.Settlement, "CONFIRMED", "FAILED", "SUPERSEDED", "AMBIGUOUS", "RESOLVED_CONFIRMED", "RESOLVED_FAILED"))) ||
		(t.EvidenceBasis != nil && !oneOf(*t.EvidenceBasis, "REPORT_LOG", "LATEST_STATE")) {
		return fmt.Errorf("%w: target outcome", ErrSchema)
	}
	if s.header.Kind == "ota.assign" {
		if err := s.checkOTATarget(t); err != nil {
			return err
		}
	} else if t.OTAAssignmentToken != nil || t.OTAAttemptToken != nil || t.OTAReason != nil {
		return fmt.Errorf("%w: OTA fields on a config target", ErrSchema)
	} else if s.header.EvidenceState == "CLOSED" && t.Posting == "POSTED" &&
		(t.Settlement == nil || (*t.Settlement == "AMBIGUOUS" && !t.Redacted)) {
		return fmt.Errorf("%w: closed evidence has an unsettled target", ErrSchema)
	}
	if t.ResolutionEvent != nil {
		s.resolutions[*t.ResolutionEvent] = struct{}{}
	}
	s.counts.Targets++
	return nil
}

func (s *bodyState) checkOTATarget(t Target) error {
	hasRefs := t.OTAAssignmentToken != nil || t.OTAAttemptToken != nil
	if t.Redacted {
		if hasRefs || t.OTAReason != nil || t.EvidenceRevision != nil {
			return fmt.Errorf("%w: redacted OTA target has attempt evidence", ErrSchema)
		}
		return nil
	}
	posted := t.Posting == string(ledger.PostingPosted)
	// A reservation the update service never answered becomes a posted, ambiguous line with no
	// attempt at all; only that reason may stand without references.
	unanswered := posted && !hasRefs && t.EvidenceRevision == nil && t.ReasonCode != nil && *t.ReasonCode == "OTA_HANDOFF_UNANSWERED" &&
		t.Settlement != nil && oneOf(*t.Settlement, "AMBIGUOUS", "RESOLVED_CONFIRMED", "RESOLVED_FAILED")
	if posted && !unanswered {
		if t.OTAAssignmentToken == nil || t.OTAAttemptToken == nil ||
			core.ValidateToken(*t.OTAAssignmentToken) != nil || core.ValidateToken(*t.OTAAttemptToken) != nil {
			return fmt.Errorf("%w: posted OTA target requires exact attempt references", ErrSchema)
		}
	} else if hasRefs || t.EvidenceRevision != nil {
		return fmt.Errorf("%w: unposted OTA target has attempt evidence", ErrSchema)
	}
	var state ota.State
	if t.ReasonCode != nil {
		state = ota.State(*t.ReasonCode)
	}
	// A posted line with no readable status for a week is handed to a person with no evidence revision at
	// all; its reason code says why, and only an ambiguous or person-resolved line may carry it.
	unreadable := t.EvidenceRevision == nil && t.ReasonCode != nil && *t.ReasonCode == "OTA_STATUS_UNREADABLE" &&
		t.Settlement != nil && oneOf(*t.Settlement, "AMBIGUOUS", "RESOLVED_CONFIRMED", "RESOLVED_FAILED")
	if (t.EvidenceRevision != nil && (*t.EvidenceRevision < 0 || !state.Valid())) ||
		(t.Settlement != nil && t.EvidenceRevision == nil && !unreadable && !unanswered) {
		return fmt.Errorf("%w: invalid OTA attempt version or result", ErrSchema)
	}
	// A person's verdict on an ambiguous line (RESOLVED_*, with its resolution event) closes it while the
	// device's last evidence stays UNKNOWN: the verdict, not the attempt, is what settles it.
	resolved := t.Settlement != nil && t.ResolutionEvent != nil &&
		(*t.Settlement == "RESOLVED_CONFIRMED" || *t.Settlement == "RESOLVED_FAILED")
	if s.header.EvidenceState == "CLOSED" && (t.Posting == string(ledger.PostingDispatching) ||
		posted && (t.Settlement == nil || *t.Settlement == string(ledger.SettlementAmbiguous) || !resolved && !state.Terminal())) {
		return fmt.Errorf("%w: closed evidence has an unresolved OTA target", ErrSchema)
	}
	return nil
}

func (s *bodyState) addEvent(e Event) error {
	if s.counts.Events == MaxEvents {
		return fmt.Errorf("%w: event records", ErrLimit)
	}
	if e.Ref != s.counts.Events+1 {
		return fmt.Errorf("%w: event reference order", ErrSchema)
	}
	if !oneOf(e.Kind, "CREATE", "START", "PAUSE", "RESUME", "ABORT", "HANDOVER", "EXPIRE",
		"AUTO_PAUSE", "DISPATCHED", "OVERRIDE_CHANGED", "REVERSED", "REDACTED",
		"RESOLUTION", "VERDICT", "CONTRADICTING_EVIDENCE", "RETENTION_WARNING") {
		return fmt.Errorf("%w: unknown journal event kind", ErrSchema)
	}
	if e.Ordinal != nil && (*e.Ordinal < 1 || *e.Ordinal > s.counts.Targets) {
		return fmt.Errorf("%w: event refers to an absent target", ErrSchema)
	}
	if e.ContractVersion != nil {
		if _, exists := s.contracts[*e.ContractVersion]; !exists {
			return fmt.Errorf("%w: event refers to an absent contract", ErrSchema)
		}
	}
	if e.RefEvent != nil && (*e.RefEvent < 1 || *e.RefEvent >= e.Ref) {
		return fmt.Errorf("%w: event reference must name an earlier event", ErrSchema)
	}
	if e.Kind == "RESOLUTION" {
		delete(s.resolutions, e.Ref)
	}
	s.counts.Events++
	return nil
}

func (s *bodyState) complete() error {
	if s.counts.Targets != s.header.TargetCount {
		return fmt.Errorf("%w: record counts", ErrIntegrity)
	}
	if !s.hasActiveContract {
		return fmt.Errorf("%w: missing active contract", ErrSchema)
	}
	if len(s.resolutions) != 0 {
		return fmt.Errorf("%w: missing target resolution event", ErrSchema)
	}
	return nil
}
