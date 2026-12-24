// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bulkevidence

import (
	"errors"
	"testing"
)

// A closed OTA bundle may hold a line a person resolved while the device's last evidence was UNKNOWN,
// but not one left ambiguous, one resolved without its resolution event, or one still in flight.
func TestClosedOTAEvidenceAcceptsOnlyAResolvedUnknownLine(t *testing.T) {
	str := func(s string) *string { return &s }
	rev, event := int64(3), int64(1)
	valid := "0123456789abcdef"
	target := func(settlement, reason string, resolution *int64) Target {
		return Target{Type: "target", Ordinal: 1, Posting: "POSTED", Settlement: str(settlement), ReasonCode: str(reason),
			EvidenceRevision: &rev, OTAAssignmentToken: str(valid), OTAAttemptToken: str(valid), ResolutionEvent: resolution}
	}
	for _, tc := range []struct {
		name string
		t    Target
		ok   bool
	}{
		{"resolved unknown line", target("RESOLVED_FAILED", "UNKNOWN", &event), true},
		{"resolved without its event", target("RESOLVED_FAILED", "UNKNOWN", nil), false},
		{"still ambiguous", target("AMBIGUOUS", "UNKNOWN", nil), false},
		{"confirmed but not terminal", target("CONFIRMED", "INSTALLING", nil), false},
		{"confirmed terminal", target("CONFIRMED", "UPDATED", nil), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &bodyState{header: Header{EvidenceState: "CLOSED"}}
			err := s.checkOTATarget(tc.t)
			if tc.ok && err != nil || !tc.ok && !errors.Is(err, ErrSchema) {
				t.Fatalf("checkOTATarget = %v, want ok=%v", err, tc.ok)
			}
		})
	}
}

// A line the update-management side never answered for is exported with no evidence revision and the
// OTA_STATUS_UNREADABLE reason: allowed while open and once a person resolved it, never closed as ambiguous,
// and the reason alone does not excuse a settlement that has no such shape.
func TestOTAUnreadableLineExports(t *testing.T) {
	str := func(s string) *string { return &s }
	event := int64(1)
	valid := "0123456789abcdef"
	line := func(state, settlement, reason string, resolution *int64) Target {
		return Target{Type: "target", Ordinal: 1, Posting: "POSTED", Settlement: str(settlement), ReasonCode: str(reason),
			OTAAssignmentToken: str(valid), OTAAttemptToken: str(valid), ResolutionEvent: resolution}
	}
	for _, tc := range []struct {
		name  string
		state string
		t     Target
		ok    bool
	}{
		{"open and ambiguous", "OPEN", line("", "AMBIGUOUS", "OTA_STATUS_UNREADABLE", nil), true},
		{"closed and resolved by a person", "CLOSED", line("", "RESOLVED_FAILED", "OTA_STATUS_UNREADABLE", &event), true},
		{"closed and still ambiguous", "CLOSED", line("", "AMBIGUOUS", "OTA_STATUS_UNREADABLE", nil), false},
		{"settled by the platform without a revision", "OPEN", line("", "CONFIRMED", "OTA_STATUS_UNREADABLE", nil), false},
		{"another reason without a revision", "OPEN", line("", "AMBIGUOUS", "UNKNOWN", nil), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &bodyState{header: Header{EvidenceState: tc.state}}
			err := s.checkOTATarget(tc.t)
			if tc.ok && err != nil || !tc.ok && !errors.Is(err, ErrSchema) {
				t.Fatalf("checkOTATarget = %v, want ok=%v", err, tc.ok)
			}
		})
	}
}

// A reservation the update service never answered for is exported as a posted, ambiguous line with no
// attempt references and the OTA_HANDOFF_UNANSWERED reason, and only so.
func TestOTAUnansweredReservationExports(t *testing.T) {
	str := func(s string) *string { return &s }
	event := int64(1)
	valid := "0123456789abcdef"
	line := func(settlement, reason string, refs bool, resolution *int64) Target {
		t := Target{Type: "target", Ordinal: 1, Posting: "POSTED", Settlement: str(settlement), ReasonCode: str(reason), ResolutionEvent: resolution}
		if refs {
			t.OTAAssignmentToken, t.OTAAttemptToken = str(valid), str(valid)
		}
		return t
	}
	for _, tc := range []struct {
		name  string
		state string
		t     Target
		ok    bool
	}{
		{"open and ambiguous", "OPEN", line("AMBIGUOUS", "OTA_HANDOFF_UNANSWERED", false, nil), true},
		{"closed and resolved", "CLOSED", line("RESOLVED_FAILED", "OTA_HANDOFF_UNANSWERED", false, &event), true},
		{"closed and still ambiguous", "CLOSED", line("AMBIGUOUS", "OTA_HANDOFF_UNANSWERED", false, nil), false},
		{"settled by the platform", "OPEN", line("CONFIRMED", "OTA_HANDOFF_UNANSWERED", false, nil), false},
		{"another reason without references", "OPEN", line("AMBIGUOUS", "UNKNOWN", false, nil), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &bodyState{header: Header{EvidenceState: tc.state}}
			err := s.checkOTATarget(tc.t)
			if tc.ok && err != nil || !tc.ok && !errors.Is(err, ErrSchema) {
				t.Fatalf("checkOTATarget = %v, want ok=%v", err, tc.ok)
			}
		})
	}
}
