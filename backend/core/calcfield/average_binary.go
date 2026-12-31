// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package calcfield

import (
	"encoding/binary"
	"time"
)

// V1 is a fixed little-endian header followed by Count (offset ns, float64)
// pairs. Store the oldest instant once. Loss is the distance from the
// newest reading back to the newest missing one plus one nanosecond, so zero means complete.
type averageHeader struct {
	Version                 uint8
	Limit, Count            uint16
	Length                  time.Duration
	Late, TooOld, OverLimit uint64
	Duplicates              uint64
	Seconds                 int64
	Nanos                   int32
	Loss                    time.Duration
}

// MarshalBinary checkpoints one window at the caller's stream position.
func (w *AverageWindow) MarshalBinary() ([]byte, error) {
	s := &w.state
	if s.Length <= 0 {
		return nil, errInvalidWindow
	}
	h := averageHeader{
		Version: 1, Limit: uint16(s.Limit), Count: uint16(len(w.samples)),
		Length: s.Length, Duplicates: s.Duplicates, Late: s.Late, TooOld: s.TooOld, OverLimit: s.OverLimit,
		Seconds: w.base.Unix(), Nanos: int32(w.base.Nanosecond()),
	}
	if s.LostThrough != nil {
		h.Loss = w.Newest().Sub(*s.LostThrough) + 1
	}
	b := make([]byte, 0, binary.Size(h)+binary.Size(w.samples))
	b, err := binary.Append(b, binary.LittleEndian, h)
	if err != nil {
		return nil, err
	}
	return binary.Append(b, binary.LittleEndian, w.samples)
}

// RestoreAverageWindow validates the saved window before applying the current
// limit. A reduction creates a gap just like an overflow during Add.
func RestoreAverageWindow(data []byte, limit int) (*AverageWindow, error) {
	var h averageHeader
	n, err := binary.Decode(data, binary.LittleEndian, &h)
	if err != nil || h.Version != 1 ||
		h.Count > h.Limit || len(data)-n != int(h.Count)*binary.Size(reading{}) ||
		h.Nanos < 0 || h.Nanos >= 1e9 || h.Loss < 0 || h.Loss > h.Length {
		return nil, errInvalidWindow
	}
	w, err := NewAverageWindowWithLimit(h.Length, int(h.Limit))
	if err != nil {
		return nil, err
	}
	w.base = time.Unix(h.Seconds, int64(h.Nanos)).UTC()
	w.samples = make([]reading, h.Count)
	if _, err := binary.Decode(data[n:], binary.LittleEndian, w.samples); err != nil {
		return nil, err
	}
	w.state.Duplicates = h.Duplicates
	w.state.Late, w.state.TooOld, w.state.OverLimit = h.Late, h.TooOld, h.OverLimit
	if h.Loss != 0 {
		lost := w.Newest().Add(1 - h.Loss)
		w.state.LostThrough = &lost
	}
	return w.restore(limit)
}
