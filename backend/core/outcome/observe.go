// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package outcome

import (
	"encoding/json"
	"time"
)

type Position struct {
	Subject           string
	Epoch, Generation time.Time
	Sequence          uint64
}

type Batch struct {
	Epoch   time.Time
	After   Position
	Targets []Target
}

const MaxTargets = 4

// Inspection is the automation-only reply. A rejected trial has no digest.
type Inspection struct {
	Epoch           time.Time
	Profile         Profile
	Incarnation     uint64
	Generation      uint64
	TargetDigest    string
	TrialAllowed    bool
	ActingAvailable bool
	Reasons         []string
}

type Target struct {
	// Start skips events through a later publication head on the common stream.
	Start                   uint64
	Token                   string
	Version                 int64
	Spec                    string
	Incarnation, Generation uint64
	Window                  Window
	Response                *Response `json:"-"` // only the local acting observer supplies a post
}

type Sample struct {
	Reading
	Raw, Source string
	Sequence    uint64
	Member      uint32
	Exact       bool
}

// Watermarks outlive the streak, including when a late sample breaks it.
type Watermarks struct {
	At, Received time.Time
}

type Frame struct {
	High     *Watermarks `json:",omitempty"`
	Readings []Sample
	Actual   Sample
}

type Window struct {
	Frame
	Conflict *Frame
	Binding  string
}

type Facts struct {
	Device, Profile         string
	Incarnation, Generation uint64
	Measurement, Setting    uint64
	Value, KeyGeneration    int64
	Revision                int64
	Digest                  string
	ReportStatus            string
	ReportRevision          int64
	ReportDigest            string
	ReportedAt              time.Time
}

type Result struct {
	Reason  Reason
	Token   string
	Version int64
	Facts
	Window Window
}

type Reason string

const (
	Unavailable     Reason = "EVIDENCE_UNAVAILABLE"
	TargetChanged   Reason = "TARGET_CHANGED"
	BaselineChanged Reason = "BASELINE_CHANGED"
	ResetRequired   Reason = "RESET_REQUIRED"
)

type Answer struct {
	Complete bool
	Reason   Reason
	Position Position
	Rows     []Result
}

func (w Window) ValidSize() bool {
	return len(w.Readings) <= 2 && (w.Conflict == nil || len(w.Conflict.Readings) <= 2)
}

func (b Batch) ValidSize() bool {
	for _, t := range b.Targets {
		if !t.Window.ValidSize() {
			return false
		}
	}
	return len(b.Targets) > 0 && len(b.Targets) <= MaxTargets
}

// Decode requires the exact wire shape, including explicit zeros for the first
// tenant epoch and hardware generation. Both peers use this package's encoding.
func Decode(wire string, dst any) bool {
	if json.Unmarshal([]byte(wire), dst) != nil {
		return false
	}
	raw, err := json.Marshal(dst)
	return err == nil && wire == string(raw)
}

func (s Spec) Parameters() document { return s.doc }

func (f Frame) Evidence(applied time.Time) Evidence {
	e := Evidence{BaselineAppliedAt: applied}
	if f.Actual.Exact {
		e.Actual = f.Actual.Reading
	} else if f.Actual != (Sample{}) {
		e.InexactSetting = true
	}
	// An older window has no ordering proof.
	if f.High == nil {
		return e
	}
	for _, r := range f.Readings {
		if r.Exact {
			e.Readings = append(e.Readings, r.Reading)
		} else {
			e.Readings = nil
		}
	}
	return e
}

func (f Facts) AppliedAt() time.Time {
	if f.ReportStatus == "APPLIED" && f.ReportRevision == f.Revision && f.ReportDigest == f.Digest {
		return f.ReportedAt
	}
	return time.Time{}
}

// FreshReadings checks both sensors even when Evaluate stopped at settling
// before inspecting their clocks.
func (e Evidence) FreshReadings(s Spec, now time.Time) bool {
	for _, r := range e.Readings {
		if r.timing(now, seconds(s.doc.MaxAgeSeconds)) != "" {
			return false
		}
	}
	return len(e.Readings) != 0 && e.Actual.timing(now, seconds(s.doc.MaxAgeSeconds)) == ""
}
