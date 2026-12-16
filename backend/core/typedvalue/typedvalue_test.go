// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package typedvalue

import (
	"errors"
	"testing"
)

func TestCanonicalLongAcceptsExactSpellings(t *testing.T) {
	for raw, want := range map[string]string{
		"3":                         "3",
		"+40":                       "40",
		"040":                       "40",
		"-0":                        "0",
		"3.0":                       "3",
		"3e0":                       "3",
		"1e3":                       "1000",
		"0x1.8p1":                   "3",
		"0x_1p4":                    "16",
		"9007199254740993":          "9007199254740993", // 2^53 + 1, an integer spelling keeps every digit
		"9223372036854775807":       "9223372036854775807",
		"-9223372036854775808":      "-9223372036854775808",
		"-9223372036854775808.":     "-9223372036854775808", // -2^63 is a float64 exactly
		"0e9223372036854775808":     "0",                    // exact zero, exponent too large to expand
		"-0.0e-9223372036854775808": "0",
		"0x0.0p9223372036854775808": "0",
	} {
		got, err := CanonicalLong(raw)
		if err != nil || got != want {
			t.Errorf("CanonicalLong(%q) = %q, %v; want %q", raw, got, err, want)
		}
		rounded, err := RoundedLong(raw)
		if err != nil || rounded != want {
			t.Errorf("RoundedLong(%q) = %q, %v; want %q, the same as CanonicalLong", raw, rounded, err, want)
		}
	}
}

// TestCanonicalLongRefusesWhatOnlyRoundingMakesALong: each of these has a LONG spelling only
// through float64. RoundedLong, the reading a direct write used to take, stores the rounded
// integer; CanonicalLong refuses it.
func TestCanonicalLongRefusesWhatOnlyRoundingMakesALong(t *testing.T) {
	for raw, rounded := range map[string]string{
		"9007199254740993.0":        "9007199254740992", // 2^53 + 1 has no float64
		"9007199254740993e0":        "9007199254740992",
		"3.0000000000000001":        "3",
		"1e-400":                    "0", // nonzero, underflows to zero
		"-1e-400":                   "0",
		"0x1p-1080":                 "0",
		"0x0ep-9223372036854775808": "0",                    // nonzero significand, unrepresentable exponent
		"9223372036854775807.0":     "",                     // rounds to 2^63, out of range: refused either way
		"-9223372036854775809":      "-9223372036854775808", // overflows int64, but its float is -2^63
	} {
		_, err := CanonicalLong(raw)
		if err == nil {
			t.Errorf("CanonicalLong(%q) accepted a value it can only round", raw)
			continue
		}
		got, rerr := RoundedLong(raw)
		if rounded == "" {
			if rerr == nil {
				t.Errorf("RoundedLong(%q) = %q; want refused", raw, got)
			}
			continue
		}
		if !errors.Is(err, ErrInexact) {
			t.Errorf("CanonicalLong(%q) = %v; want ErrInexact", raw, err)
		}
		if rerr != nil || got != rounded {
			t.Errorf("RoundedLong(%q) = %q, %v; want the rounded %q", raw, got, rerr, rounded)
		}
	}
}

func TestCanonicalLongRefusesWhatIsNotALong(t *testing.T) {
	for _, raw := range []string{"", "abc", "3.5", "NaN", "Inf", "1e400", "12345678901234567890", "0x1p63", "true"} {
		if got, err := CanonicalLong(raw); err == nil {
			t.Errorf("CanonicalLong(%q) = %q; want refused", raw, got)
		} else if errors.Is(err, ErrInexact) {
			t.Errorf("CanonicalLong(%q): %v is not a rounding refusal", raw, err)
		}
		if got, err := RoundedLong(raw); err == nil {
			t.Errorf("RoundedLong(%q) = %q; want refused", raw, got)
		}
	}
}

func TestCanonicalDouble(t *testing.T) {
	for raw, want := range map[string]string{
		"0x1p2": "4", "1e3": "1000", "72.50": "72.5", "-0": "-0", "1e-400": "0",
		"9007199254740993": "9007199254740992", // a DOUBLE is the nearest float64
	} {
		if got, err := CanonicalDouble(raw); err != nil || got != want {
			t.Errorf("CanonicalDouble(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	for _, raw := range []string{"", "1.2.3", "NaN", "-Inf", "1e400"} {
		if got, err := CanonicalDouble(raw); err == nil {
			t.Errorf("CanonicalDouble(%q) = %q; want refused", raw, got)
		}
	}
}

func TestCanonicalBool(t *testing.T) {
	for raw, want := range map[string]string{"true": "true", "True": "true", "1": "true", "t": "true", "FALSE": "false", "0": "false"} {
		if got, err := CanonicalBool(raw); err != nil || got != want {
			t.Errorf("CanonicalBool(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	for _, raw := range []string{"", "maybe", "yes", "2"} {
		if got, err := CanonicalBool(raw); err == nil {
			t.Errorf("CanonicalBool(%q) = %q; want refused", raw, got)
		}
	}
}
