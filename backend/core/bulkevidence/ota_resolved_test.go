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
