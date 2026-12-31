// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package averages

import (
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/calcfield"
)

const snapshotVersion = 1

var errCorrupt = errors.New("averages: the saved windows cannot be read")

// ErrPosition says that saved windows belong to another stream position than the engine beside
// them: a release that does not know them wrote the engine since.
var ErrPosition = errors.New("averages: the saved windows belong to another stream position")

// Snapshot is the whole set at a stream position. Equal sets give equal bytes.
func (s *Set) Snapshot(position uint64) ([]byte, error) {
	b := []byte{snapshotVersion}
	b = binary.AppendUvarint(b, position)
	b = appendTime(b, s.clock)
	b = appendTime(b, s.swept)
	b = appendTime(b, s.lostAt)
	b = binary.AppendUvarint(b, uint64(s.skew))
	b = appendBool(b, s.lost)
	b = binary.AppendUvarint(b, uint64(len(s.tenants)))
	for _, id := range slices.Sorted(maps.Keys(s.tenants)) {
		t := s.tenants[id]
		b = appendString(b, id)
		b = appendTime(b, t.incomplete)
		for _, n := range t.counts.list() {
			b = binary.AppendUvarint(b, *n)
		}
		b = binary.AppendUvarint(b, uint64(len(t.windows)))
		for _, key := range slices.SortedFunc(maps.Keys(t.windows), compareKeys) {
			w := t.windows[key]
			b = appendString(b, key.Device)
			b = binary.AppendUvarint(b, key.Incarnation)
			b = binary.AppendUvarint(b, key.Generation)
			b = appendString(b, key.Metric)
			b = appendString(b, key.Unit)
			b = binary.AppendUvarint(b, uint64(key.Length))
			b = appendTime(b, w.incomplete)
			saved, err := w.MarshalBinary()
			if err != nil {
				return nil, err
			}
			b = appendString(b, string(saved))
		}
	}
	return b, nil
}

// Restore rebuilds a set saved at position. Every error leaves the caller one choice: New with
// lost set, which holds averages back until they are complete again.
func Restore(limits Limits, data []byte, position uint64) (*Set, error) {
	r := reader{data: data}
	if r.byte() != snapshotVersion {
		return nil, errCorrupt
	}
	if saved := r.uint(); !r.bad && saved != position {
		return nil, fmt.Errorf("%w: %d, not %d", ErrPosition, saved, position)
	}
	s := New(limits, false)
	s.clock, s.swept, s.lostAt = r.time(), r.time(), r.time()
	s.skew = time.Duration(r.uint())
	s.lost = r.byte() == 1
	for n := r.uint(); n > 0 && !r.bad; n-- {
		id := r.string()
		t := &tenant{windows: map[seriesKey]*window{}, incomplete: r.time()}
		for _, c := range t.counts.list() {
			*c = r.uint()
		}
		s.tenants[id] = t
		for m := r.uint(); m > 0 && !r.bad; m-- {
			key := seriesKey{Device: r.string(), Incarnation: r.uint(), Generation: r.uint(),
				Metric: r.string(), Unit: r.string(), Length: time.Duration(r.uint())}
			w := &window{incomplete: r.time()}
			saved := r.string()
			if r.bad {
				break
			}
			var err error
			w.AverageWindow, err = calcfield.RestoreAverageWindow([]byte(saved), calcfield.MaxWindowSamples)
			if err != nil || w.Counters().Length != key.Length {
				return nil, errCorrupt
			}
			t.windows[key] = w
			t.readings += w.Len()
			s.readings += w.Len()
			s.windows++
		}
	}
	if r.bad || len(r.data) != 0 {
		return nil, errCorrupt
	}
	return s, nil
}

func (c *Counts) list() []*uint64 { return []*uint64{&c.Late, &c.TooOld, &c.OverLimit, &c.NoRoom} }

func compareKeys(a, b seriesKey) int {
	return cmp.Or(cmp.Compare(a.Device, b.Device), cmp.Compare(a.Incarnation, b.Incarnation),
		cmp.Compare(a.Generation, b.Generation), cmp.Compare(a.Metric, b.Metric),
		cmp.Compare(a.Unit, b.Unit), cmp.Compare(a.Length, b.Length))
}

func appendBool(b []byte, on bool) []byte {
	if on {
		return append(b, 1)
	}
	return append(b, 0)
}

func appendString(b []byte, s string) []byte {
	return append(binary.AppendUvarint(b, uint64(len(s))), s...)
}

func appendTime(b []byte, t time.Time) []byte {
	return binary.AppendUvarint(binary.AppendVarint(b, t.Unix()), uint64(t.Nanosecond()))
}

// reader reads the snapshot's fields. A read past the end sets bad and answers zero.
type reader struct {
	data []byte
	bad  bool
}

func (r *reader) take(n uint64) []byte {
	if r.bad || n > uint64(len(r.data)) {
		r.bad = true
		return nil
	}
	b := r.data[:n]
	r.data = r.data[n:]
	return b
}

func (r *reader) byte() byte {
	if b := r.take(1); b != nil {
		return b[0]
	}
	return 0
}

func (r *reader) uint() uint64 {
	v, n := binary.Uvarint(r.data)
	if n <= 0 {
		r.bad = true
		return 0
	}
	r.data = r.data[n:]
	return v
}

func (r *reader) string() string { return string(r.take(r.uint())) }

func (r *reader) time() time.Time {
	sec, n := binary.Varint(r.data)
	if n <= 0 {
		r.bad = true
		return time.Time{}
	}
	r.data = r.data[n:]
	return time.Unix(sec, int64(r.uint())).UTC()
}
