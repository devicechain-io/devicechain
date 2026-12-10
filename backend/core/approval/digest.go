// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package approval

import (
	"fmt"
	"math/big"
	"sort"
	"strings"

	"github.com/devicechain-io/dc-microservice/ledger"
)

// Digest is the digest of t's canonical form, using core/ledger's one canonical JSON
// implementation: "sha256:" plus 64 hex characters.
//
// The canonical form does not depend on how the terms were written down: every set is sorted,
// every time is in UTC, an empty set or map is the same as an absent one, and every decimal bound is in its shortest exact form, so the same terms
// always digest the same and different terms never do. Terms that fail Validate have no digest.
func Digest(t Terms) (string, error) {
	if err := Validate(t); err != nil {
		return "", err
	}
	c, err := canonicalTerms(t)
	if err != nil {
		return "", err
	}
	return ledger.Digest(c)
}

func canonicalTerms(t Terms) (Terms, error) {
	c := t
	c.Scope.Points = sortedSet(t.Scope.Points)
	c.Scope.Target.Members = sortedSet(t.Scope.Target.Members)
	c.Bounds.Kinds = sortedSet(t.Bounds.Kinds)
	c.Approvers.Authorities = sortedSet(t.Approvers.Authorities)
	c.Evidence.Required = sortedSet(t.Evidence.Required)
	c.Conditions = nil
	if len(t.Conditions) > 0 {
		c.Conditions = append([]Condition(nil), t.Conditions...)
		sort.Slice(c.Conditions, func(i, j int) bool { return c.Conditions[i].Name < c.Conditions[j].Name })
	}
	c.Bounds.Values = nil
	if len(t.Bounds.Values) > 0 {
		c.Bounds.Values = make(map[string]ValueBound, len(t.Bounds.Values))
		for point, vb := range t.Bounds.Values {
			cb := ValueBound{Enum: sortedSet(vb.Enum)}
			lo, hi, err := vb.rangeRats()
			if err != nil {
				return Terms{}, fmt.Errorf("approval: the range on %q: %w", point, err)
			}
			cb.Min, cb.Max = decimalString(lo), decimalString(hi)
			c.Bounds.Values[point] = cb
		}
	}
	if t.Rate != nil {
		r := *t.Rate
		c.Rate = &r
	}
	c.Expiry.RequestedAt = t.Expiry.RequestedAt.UTC()
	c.Expiry.ApproveBy = t.Expiry.ApproveBy.UTC()
	c.Expiry.ExpiresAt = t.Expiry.ExpiresAt.UTC()
	if t.Expiry.NotBefore != nil {
		nb := t.Expiry.NotBefore.UTC()
		c.Expiry.NotBefore = &nb
	}
	return c, nil
}

// sortedSet is xs sorted, with an empty set written as null so [] and nil digest the same.
func sortedSet(xs []string) []string {
	if len(xs) == 0 {
		return nil
	}
	out := append([]string(nil), xs...)
	sort.Strings(out)
	return out
}

// decimalString is r's shortest exact decimal form, or nil. r is always a finite decimal here:
// parseDecimal accepts only decimal notation, whose denominators divide a power of ten.
func decimalString(r *big.Rat) *string {
	if r == nil {
		return nil
	}
	digits := 0
	for scaled := new(big.Rat).Set(r); !scaled.IsInt(); digits++ {
		scaled.Mul(scaled, big.NewRat(10, 1))
	}
	s := r.FloatString(digits)
	if digits > 0 {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	return &s
}
