// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intent

import (
	"slices"
	"testing"
)

func TestLargeSpecAndMemberSetRoundTrip(t *testing.T) {
	s := mustParse(t, with(`"maxDevices":2000`, `"maxDevices":100000`))
	canonical, err := Canonical(s)
	if err != nil {
		t.Fatal(err)
	}
	roundTrip, err := Parse(canonical)
	if err != nil || roundTrip.Ceiling.MaxDevices != 100_000 {
		t.Fatalf("canonical round trip: %+v, %v", roundTrip, err)
	}
	before, err := SpecDigest(s)
	if err != nil {
		t.Fatal(err)
	}
	if after, err := SpecDigest(roundTrip); err != nil || after != before {
		t.Fatalf("round-trip digest = %q, %v; want %q", after, err, before)
	}

	ids := make([]int64, 100_001)
	for i := range ids {
		ids[i] = 2*int64(i) + 1
	}
	atCap := ids[:100_000]
	encoded, err := EncodeMemberSet(atCap)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := DecodeMemberSet(encoded); err != nil || !slices.Equal(got, atCap) {
		t.Fatalf("decoded %d members, %v; want all %d", len(got), err, len(atCap))
	}
	if _, err := DecodeMemberSet(encoded[:len(encoded)-1]); err == nil {
		t.Fatal("accepted a truncated set")
	}
	if _, err := EncodeMemberSet(ids); err == nil {
		t.Fatal("accepted a set beyond the compatibility envelope")
	}
}
