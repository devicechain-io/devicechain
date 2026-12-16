// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package typedvalue is the canonical spelling of a typed attribute value: the text
// device-management stores for a LONG, a DOUBLE or a BOOLEAN, whatever spelling it was written
// in. LONG is strconv.FormatInt base 10, DOUBLE strconv.FormatFloat 'f' -1 of a finite float64,
// BOOLEAN strconv.FormatBool. A stored value, a configuration digest and an intent's digest all
// read these spellings, so they are fixed: a change here moves what a digest reads.
//
// 🔴 A LONG HAS TWO READINGS, AND A NEW WRITE TAKES THE EXACT ONE. A LONG written in a float
// spelling ("3.0", "1e3", "0x1p4") has always been accepted and stored as the integer it parses
// to through float64. That path rounds: "9007199254740993.0" is stored as 9007199254740992, and
// "1e-400" as 0, with no error. CanonicalLong refuses such a value; RoundedLong is the old
// reading, kept only to recognise what was admitted under it (a replayed request whose stored
// intent was canonicalized that way must still read as the same request).
//
// Pattern: turn the text of a LONG, DOUBLE or BOOLEAN value into the spelling device-management stores and digests, refusing a value the type cannot hold exactly
// Use: CanonicalLong, CanonicalDouble, CanonicalBool, RoundedLong
// Replaces: hand-rolled strconv.ParseInt, ParseFloat and ParseBool chains with their own float fallback, which round a LONG such as "9007199254740993.0" to a neighbouring integer. CanonicalLong et al. are for a value being written now; RoundedLong only where a value admitted before exactness was required must read the same way again (a replayed request, a stored intent)
// Example: backend/services/device-management/model/api_attributes.go normalizeNewAttributeValue
// Not for: checking that text is ALREADY canonical (an intent's authored value must be the stored spelling verbatim, so compare against the canonical result rather than accept the raw text), and not for STRING or JSON values, which are stored as written
// Tags: typed value, canonical, long, float64 rounding, attribute, digest
package typedvalue

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
)

// ErrInexact is wrapped by CanonicalLong's refusal of a value that has a LONG spelling only by
// rounding: a fraction float64 cannot hold, an integer beyond float64's precision, or a nonzero
// value that underflows to zero.
var ErrInexact = errors.New("the value cannot be stored as a LONG without changing it")

// CanonicalLong returns the stored spelling of a LONG written as raw. It accepts any spelling
// strconv.ParseFloat does whose value is exactly a signed 64-bit integer ("3.0", "3e0" and
// "0x1.8p1" all give "3"), and refuses one whose value is not, wrapping ErrInexact when only
// rounding would have made it one.
func CanonicalLong(raw string) (string, error) {
	canonical, err := RoundedLong(raw)
	if err != nil {
		return "", err
	}
	if !exactLong(raw, canonical) {
		return "", fmt.Errorf("%q: %w; use an exact signed 64-bit integer", raw, ErrInexact)
	}
	return canonical, nil
}

// RoundedLong is the reading of a LONG device-management applied before exactness was
// required: an integer spelling exactly, any other finite spelling through float64, refused
// only when that float is not integral or not in range. It accepts every value CanonicalLong
// does, with the same result, and some it refuses, rounded.
//
// It is for recognising what was admitted under it, never for admitting a new write.
func RoundedLong(raw string) (string, error) {
	// An integer spelling is taken exactly, keeping the digits float64 cannot hold.
	if i, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return strconv.FormatInt(i, 10), nil
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return "", fmt.Errorf("%q is not a LONG (a finite number)", raw)
	}
	// An integer spelling that overflows int64 is refused here rather than taken as the float
	// it also parses as, which is a different number.
	if f != math.Trunc(f) || f < math.MinInt64 || f >= math.MaxInt64 {
		return "", fmt.Errorf("%q is not a LONG (a whole number that fits in 64 bits)", raw)
	}
	return strconv.FormatInt(int64(f), 10), nil
}

// exactLong reports whether raw, a spelling RoundedLong read as canonical, names exactly that
// integer.
func exactLong(raw, canonical string) bool {
	if _, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return true
	}
	// ParseFloat accepts underscores between digits of a prefixed spelling; big.Rat does not.
	// The syntax has already been checked, so they carry nothing.
	raw = strings.ReplaceAll(raw, "_", "")
	if canonical == "0" {
		// Exact zero may be spelled with an exponent too large for big.Rat to expand ("0e99999999999");
		// inspect the significand instead, so zero is accepted however it is spelled while a
		// nonzero value that underflowed is not.
		significand := strings.TrimLeft(raw, "+-")
		exponents := "eE"
		if strings.HasPrefix(significand, "0x") || strings.HasPrefix(significand, "0X") {
			significand = significand[2:]
			exponents = "pP"
		}
		if i := strings.IndexAny(significand, exponents); i >= 0 {
			significand = significand[:i]
		}
		return strings.Trim(significand, "0.") == ""
	}
	// A nonzero canonical value is at least 1 in magnitude and at most 2^63, so the exponent of
	// a spelling that reaches it is bounded by the spelling's own length: expanding it is cheap.
	exact, ok := new(big.Rat).SetString(raw)
	return ok && exact.IsInt() && exact.Num().String() == canonical
}

// CanonicalDouble returns the stored spelling of a DOUBLE written as raw: plain decimal, no
// exponent, the shortest that reads back as the same float64. A value that is not a finite
// float64 is refused. Rounding to the nearest float64 is what a DOUBLE is, so a spelling with
// more precision than float64 holds is accepted.
func CanonicalDouble(raw string) (string, error) {
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return "", fmt.Errorf("%q is not a DOUBLE (a finite number)", raw)
	}
	return strconv.FormatFloat(f, 'f', -1, 64), nil
}

// CanonicalBool returns "true" or "false" for any spelling strconv.ParseBool accepts.
func CanonicalBool(raw string) (string, error) {
	b, err := strconv.ParseBool(raw)
	if err != nil {
		return "", fmt.Errorf("%q is not a BOOLEAN (expected true or false)", raw)
	}
	return strconv.FormatBool(b), nil
}
