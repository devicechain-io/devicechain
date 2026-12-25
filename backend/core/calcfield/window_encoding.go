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
//
// Each window is its number of steps and then the steps, oldest first: the step (its number for
// the first, the distance from the one before for the others), then the columns in use.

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

// Sizes of the parts, at their largest. A step is at most 72 minutes, so a time in it fits 42 bits
// and a count of 2^35 readings in one is out of reach.
const (
	sizeOfFirstStep = binary.MaxVarintLen64
	sizeOfStep      = 1
	sizeOfCount     = 5
	sizeOfFloat     = 8
	sizeOfOffset    = 6
)

// MaxSize is the most bytes Append ever adds for one device.
func (w *Windows) MaxSize() int {
	total := 0
	for _, c := range w.columns {
		step := sizeOfStep
		if c&(columnMean|columnPair) != 0 {
			step += sizeOfCount
		}
		for _, one := range []windowColumns{columnMean, columnMin, columnMax} {
			if c&one != 0 {
				step += sizeOfFloat
			}
		}
		if c&columnEnds != 0 {
			step += 2 * (sizeOfFloat + sizeOfOffset)
		}
		total += 1 + sizeOfFirstStep + WindowSteps*step
	}
	return total
}

// Append adds the kept form of a device's windows to dst.
func (w *Windows) Append(dst []byte, state []WindowState) []byte {
	float := func(v float64) { dst = binary.LittleEndian.AppendUint64(dst, math.Float64bits(v)) }
	for i, c := range w.columns {
		dst = binary.AppendUvarint(dst, uint64(len(state[i])))
		before := int64(0)
		for _, b := range state[i] {
			dst = binary.AppendVarint(dst, b.Step-before)
			before = b.Step
			if c&(columnMean|columnPair) != 0 {
				dst = binary.AppendUvarint(dst, uint64(b.Count))
			}
			if c&columnMean != 0 {
				float(b.Sum)
			}
			if c&columnMin != 0 {
				float(b.Min)
			}
			if c&columnMax != 0 {
				float(b.Max)
			}
			if c&columnEnds != 0 {
				float(b.First)
				dst = binary.AppendUvarint(dst, uint64(b.FirstAt))
				float(b.Last)
				dst = binary.AppendUvarint(dst, uint64(b.LastAt))
			}
		}
	}
	return dst
}

// ErrWindowState is kept windows that are not what Append writes for these time functions.
var ErrWindowState = errors.New("the kept windows cannot be read")

// Decode reads what Append wrote into state, which New made, reusing its memory.
func (w *Windows) Decode(kept []byte, state []WindowState) error {
	r := windowReader{b: kept}
	for i, c := range w.columns {
		state[i] = state[i][:0]
		n := r.uvarint()
		if n > WindowSteps {
			return ErrWindowState
		}
		step := int64(0)
		for range n {
			step += r.varint()
			b := WindowBucket{Step: step}
			if c&(columnMean|columnPair) != 0 {
				b.Count = int64(r.uvarint())
			}
			if c&columnMean != 0 {
				b.Sum = r.float()
			}
			if c&columnMin != 0 {
				b.Min = r.float()
			}
			if c&columnMax != 0 {
				b.Max = r.float()
			}
			if c&columnEnds != 0 {
				b.First, b.FirstAt = r.float(), int64(r.uvarint())
				b.Last, b.LastAt = r.float(), int64(r.uvarint())
			}
			state[i] = append(state[i], b)
		}
	}
	if r.bad || len(r.b) > 0 {
		return ErrWindowState
	}
	return nil
}

type windowReader struct {
	b   []byte
	bad bool
}

func (r *windowReader) take(n int) bool {
	if n <= 0 || n > len(r.b) {
		r.b, r.bad = nil, true
		return false
	}
	r.b = r.b[n:]
	return true
}

func (r *windowReader) uvarint() uint64 {
	v, n := binary.Uvarint(r.b)
	r.take(n)
	return v
}

func (r *windowReader) varint() int64 {
	v, n := binary.Varint(r.b)
	r.take(n)
	return v
}

func (r *windowReader) float() float64 {
	b := r.b
	if !r.take(sizeOfFloat) {
		return 0
	}
	return math.Float64frombits(binary.LittleEndian.Uint64(b))
}
