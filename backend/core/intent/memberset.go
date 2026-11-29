// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intent

import (
	"errors"
	"fmt"
	"math"
)

// memberSetVersion is the first byte of every encoded member set.
const memberSetVersion = 1

// MaxMemberSetSize is the most members an encoded member set may hold: the largest target a
// completed walk can cover, since a spec's ceiling is at most MaxDevicesPerIntent.
const MaxMemberSetSize = MaxDevicesPerIntent

// ErrMalformedMemberSet is returned for bytes that are not exactly the encoding of a member set.
var ErrMalformedMemberSet = errors.New("member set: malformed encoding")

// EncodeMemberSet encodes the device ids of a completed walk, which must be positive and strictly
// ascending, as the walk returns them. The encoding is
//
//	0x01, uvarint(count), uvarint(first id), uvarint(id - previous id) for each later id
//
// where uvarint is the unsigned LEB128 varint of encoding/binary, written in its shortest form.
// Delta coding keeps a fleet of nearby ids at about one or two bytes per member. Every set has
// exactly one encoding, so equal sets encode to equal bytes. The empty set encodes to 0x01 0x00,
// which is a set, not the absence of one: a caller with no previous walk stores nothing.
// testdata/vectors_evaluation.json pins the format.
func EncodeMemberSet(ids []int64) ([]byte, error) {
	if err := checkMembers("member set", ids); err != nil {
		return nil, err
	}
	out := make([]byte, 0, 1+maxVarintLen+len(ids)*2)
	out = append(out, memberSetVersion)
	out = appendUvarint(out, uint64(len(ids)))
	prev := int64(0)
	for _, id := range ids {
		out = appendUvarint(out, uint64(id-prev))
		prev = id
	}
	return out, nil
}

// DecodeMemberSet is the inverse of EncodeMemberSet. It accepts only bytes EncodeMemberSet could
// have produced: a known version, shortest-form varints, a count within MaxMemberSetSize that the
// bytes actually hold, positive strictly ascending ids, and nothing after the last id. Anything
// else is ErrMalformedMemberSet, never a partial set, because joined/left computed from a guessed
// set would be wrong evidence.
func DecodeMemberSet(b []byte) ([]int64, error) {
	if len(b) == 0 {
		return nil, fmt.Errorf("%w: empty input", ErrMalformedMemberSet)
	}
	if b[0] != memberSetVersion {
		return nil, fmt.Errorf("%w: unknown version %d", ErrMalformedMemberSet, b[0])
	}
	rest := b[1:]
	count, n, err := readUvarint(rest)
	if err != nil {
		return nil, err
	}
	rest = rest[n:]
	// Every member takes at least one byte, so a count the input cannot hold is refused before
	// anything is allocated for it.
	if count > MaxMemberSetSize || count > uint64(len(rest)) {
		return nil, fmt.Errorf("%w: count %d with %d bytes left", ErrMalformedMemberSet, count, len(rest))
	}
	ids := make([]int64, 0, count)
	prev := int64(0)
	for i := uint64(0); i < count; i++ {
		delta, n, err := readUvarint(rest)
		if err != nil {
			return nil, err
		}
		rest = rest[n:]
		if delta == 0 {
			return nil, fmt.Errorf("%w: member %d does not ascend", ErrMalformedMemberSet, i)
		}
		if delta > uint64(math.MaxInt64-prev) {
			return nil, fmt.Errorf("%w: member %d overflows a device id", ErrMalformedMemberSet, i)
		}
		prev += int64(delta)
		ids = append(ids, prev)
	}
	if len(rest) != 0 {
		return nil, fmt.Errorf("%w: %d bytes after the last member", ErrMalformedMemberSet, len(rest))
	}
	return ids, nil
}

// JoinedLeft compares the member set of the previous completed walk with this one: joined is the
// number of devices in cur and not in prev, left the number in prev and not in cur. Both sets must
// be positive and strictly ascending, as EncodeMemberSet requires and DecodeMemberSet returns.
func JoinedLeft(prev, cur []int64) (joined, left int64, err error) {
	if err := checkMembers("joined/left: previous set", prev); err != nil {
		return 0, 0, err
	}
	if err := checkMembers("joined/left: current set", cur); err != nil {
		return 0, 0, err
	}
	i, j := 0, 0
	for i < len(prev) && j < len(cur) {
		switch {
		case prev[i] == cur[j]:
			i++
			j++
		case prev[i] < cur[j]:
			left++
			i++
		default:
			joined++
			j++
		}
	}
	left += int64(len(prev) - i)
	joined += int64(len(cur) - j)
	return joined, left, nil
}

// checkMembers refuses a set that is too large, holds a non-positive id or does not strictly
// ascend.
func checkMembers(what string, ids []int64) error {
	if len(ids) > MaxMemberSetSize {
		return fmt.Errorf("%s: %d members, more than %d", what, len(ids), MaxMemberSetSize)
	}
	for i, id := range ids {
		if id < 1 {
			return fmt.Errorf("%s: device id %d is not positive", what, id)
		}
		if i > 0 && id <= ids[i-1] {
			return fmt.Errorf("%s: device ids are not strictly ascending at %d", what, id)
		}
	}
	return nil
}

// maxVarintLen is the longest uvarint of a uint64.
const maxVarintLen = 10

// appendUvarint appends x as an unsigned LEB128 varint in its shortest form, the same bytes as
// encoding/binary.AppendUvarint.
func appendUvarint(b []byte, x uint64) []byte {
	for x >= 0x80 {
		b = append(b, byte(x)|0x80)
		x >>= 7
	}
	return append(b, byte(x))
}

// readUvarint reads one shortest-form uvarint from the front of b and returns it with the number
// of bytes it took. Truncation, overflow of a uint64, and a longer form than necessary (a last
// byte of zero after the first) are all ErrMalformedMemberSet, so each value has one encoding.
func readUvarint(b []byte) (uint64, int, error) {
	var x uint64
	for i := 0; i < len(b) && i < maxVarintLen; i++ {
		c := b[i]
		if i == maxVarintLen-1 && c > 1 {
			return 0, 0, fmt.Errorf("%w: varint overflows 64 bits", ErrMalformedMemberSet)
		}
		x |= uint64(c&0x7f) << (7 * i)
		if c < 0x80 {
			if c == 0 && i > 0 {
				return 0, 0, fmt.Errorf("%w: varint is not in its shortest form", ErrMalformedMemberSet)
			}
			return x, i + 1, nil
		}
	}
	return 0, 0, fmt.Errorf("%w: truncated varint", ErrMalformedMemberSet)
}
