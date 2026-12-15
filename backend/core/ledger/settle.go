// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package ledger

import (
	"bytes"
	"encoding/json"
)

// Raw is a configuration value rendered by the configuration document builder.
// A nil *Raw means the key is absent, distinct from JSON null.
type Raw = json.RawMessage

type PostedImage struct {
	// Nil means no configuration revision existed at posting.
	Revision *int64
	Value    *Raw
}

// Report is the first terminal report at or above the posted revision, selected
// by (revision ASC, id ASC) in the store's single-snapshot evidence query.
type Report struct {
	Revision   int64
	Status     string
	Detail     string
	FromLog    bool
	Source     string
	GapThrough *int64
}

type Verdict struct {
	Decided     bool
	Settlement  Settlement
	Code        string
	Detail      string
	Basis       string
	Revision    int64
	Contradicts bool
}

// Decide never invents evidence or a deadline verdict. A resolved line keeps its
// operator verdict, but may acquire evidence and a contradiction flag.
func Decide(posted PostedImage, deciding *Report, docValue *Raw, current *Settlement) Verdict {
	// The scalar path compares exactly as before: a one-sided value is a
	// mismatch, never a validation failure.
	equal := posted.Value == nil && docValue == nil
	if posted.Value != nil && docValue != nil {
		var valid bool
		if equal, valid = sameValue(posted.Value, docValue); !valid {
			return Verdict{}
		}
	}
	return decide(posted.Revision, deciding, current, equal)
}

func sameValue(want, got *Raw) (equal, valid bool) {
	if want == nil || got == nil {
		return want == got, (want == nil || json.Valid(*want)) && (got == nil || json.Valid(*got))
	}
	a, errA := Canonical(*want)
	b, errB := Canonical(*got)
	return bytes.Equal(a, b), errA == nil && errB == nil
}

// DecideMany compares the complete expected key set with a single deciding
// document. A nil expected value requires absence. JSON null is a present
// value. The caller verifies coverage against the sealed intent before use.
func DecideMany(revision *int64, expected map[string]*Raw, deciding *Report, document map[string]Raw, current *Settlement) Verdict {
	if len(expected) == 0 || len(expected) > MaxSnapshotKeys || document == nil {
		return Verdict{}
	}
	equal := true
	for key, want := range expected {
		var got *Raw
		if value, present := document[key]; present {
			got = &value
		}
		match, valid := sameValue(want, got)
		if key == "" || !valid {
			return Verdict{}
		}
		if !match {
			equal = false
		}
	}
	return decide(revision, deciding, current, equal)
}

func decide(revision *int64, deciding *Report, current *Settlement, equal bool) Verdict {
	if revision == nil {
		return Verdict{}
	}
	if current != nil {
		switch *current {
		case SettlementAmbiguous, SettlementResolvedConfirmed, SettlementResolvedFailed:
		default:
			return Verdict{}
		}
	}
	if deciding == nil || deciding.Revision < *revision ||
		(deciding.Status != "APPLIED" && deciding.Status != "REJECTED") {
		return Verdict{}
	}
	v := Verdict{Decided: true, Settlement: SettlementSuperseded, Basis: "LATEST_STATE", Revision: deciding.Revision}
	gapThrough := int64(-1)
	if deciding.GapThrough != nil {
		gapThrough = *deciding.GapThrough
	}
	if deciding.FromLog && deciding.Source == "REPORT" && *revision > gapThrough {
		v.Basis = "REPORT_LOG"
	}
	if equal {
		v.Settlement = SettlementConfirmed
		if deciding.Status == "REJECTED" {
			v.Settlement, v.Code = SettlementFailed, "DEVICE_REJECTED"
			detail := []rune(deciding.Detail)
			if len(detail) > 512 {
				detail = detail[:512]
			}
			v.Detail = string(detail)
		}
	}
	if current != nil {
		v.Contradicts = (*current == SettlementResolvedConfirmed && v.Settlement != SettlementConfirmed) ||
			(*current == SettlementResolvedFailed && v.Settlement != SettlementFailed)
	}
	return v
}
