// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package calcfield

import (
	"encoding/binary"
	"errors"
	"math"
)

// The kept form of one device's windows. It holds what the time functions in use read and nothing
// more, so its size is known in advance (Windows.MaxSize): that is what lets a caller limit it.
// Each window is its number of steps and then the steps, oldest first.

// windowColumns says which fields of a bucket a window's functions read.
type windowColumns uint8

const (
	columnMean windowColumns = 1 << iota // Count, Sum
	columnMin
	columnMax
	columnEnds // First, Last and their times
	columnPair // whether there are two values: Count
)

var columnsOf = map[WindowFunc]windowColumns{
	WindowAvg: columnMean, WindowMin: columnMin, WindowMax: columnMax, WindowLast: columnEnds, WindowChange: columnEnds | columnPair,
}

// fields visits the kept fields of a bucket, for writing and for reading them.
func (c windowColumns) fields(b *WindowBucket, number func(*int64), value func(*float64)) {
	number(&b.Step)
	if c&(columnMean|columnPair) != 0 {
		number(&b.Count)
	}
	if c&columnMean != 0 {
		value(&b.Sum)
	}
	if c&columnMin != 0 {
		value(&b.Min)
	}
	if c&columnMax != 0 {
		value(&b.Max)
	}
	if c&columnEnds != 0 {
		value(&b.First)
		number(&b.FirstAt)
		value(&b.Last)
		number(&b.LastAt)
	}
}

// MaxSize is the most bytes Append ever adds for one device: every window full, of the largest
// numbers. A count of 2^34 readings in one step is out of reach.
func (w *Windows) MaxSize() int {
	full := make(WindowState, WindowSteps)
	for i := range full {
		full[i] = WindowBucket{Step: math.MinInt64 + int64(i), Count: 1<<34 - 1,
			FirstAt: int64(MaxWindow / WindowSteps), LastAt: int64(MaxWindow / WindowSteps)}
	}
	state := w.New()
	for i := range state {
		state[i] = full
	}
	return len(w.Append(nil, state))
}

// Append adds the kept form of a device's windows to dst.
func (w *Windows) Append(dst []byte, state []WindowState) []byte {
	number := func(v *int64) { dst = binary.AppendVarint(dst, *v) }
	value := func(v *float64) { dst = binary.LittleEndian.AppendUint64(dst, math.Float64bits(*v)) }
	var b WindowBucket
	for i, c := range w.columns {
		dst = binary.AppendUvarint(dst, uint64(len(state[i])))
		before := int64(0)
		for _, b = range state[i] {
			b.Step, before = b.Step-before, b.Step
			c.fields(&b, number, value)
		}
	}
	return dst
}

// ErrWindowState is kept windows that are not what Append writes for these time functions.
var ErrWindowState = errors.New("the kept windows cannot be read")

// Decode reads what Append wrote into state, which New made, reusing its memory.
func (w *Windows) Decode(kept []byte, state []WindowState) error {
	bad := false
	take := func(n int) {
		if n <= 0 || n > len(kept) {
			kept, bad = nil, true
			return
		}
		kept = kept[n:]
	}
	number := func(v *int64) {
		var n int
		*v, n = binary.Varint(kept)
		take(n)
	}
	value := func(v *float64) {
		if len(kept) >= 8 {
			*v = math.Float64frombits(binary.LittleEndian.Uint64(kept))
		}
		take(8)
	}
	for i, c := range w.columns {
		state[i] = state[i][:0]
		steps, n := binary.Uvarint(kept)
		if take(n); steps > WindowSteps {
			return ErrWindowState
		}
		before := int64(0)
		for range steps {
			state[i] = append(state[i], WindowBucket{})
			b := &state[i][len(state[i])-1]
			c.fields(b, number, value)
			b.Step += before
			before = b.Step
		}
	}
	if bad || len(kept) > 0 {
		return ErrWindowState
	}
	return nil
}
