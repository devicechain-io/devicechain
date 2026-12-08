// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bulkevidence

import (
	"crypto/sha256"
	"errors"
	"io"
	"strings"
	"testing"
)

// The v1 format limits are part of what an offline verifier accepts and what an operator is
// told, so they are pinned here as literals: changing one is a format decision, made on
// purpose, never a drift. The operator documentation states the same numbers.
func TestV1LimitsArePinned(t *testing.T) {
	for name, tc := range map[string]struct{ got, want int64 }{
		"file bytes, signed trailer included": {MaxFileSize, 134_217_728},
		"record bytes":                        {MaxRecordSize, 1_048_576},
		"events per export":                   {MaxEvents, 50_000},
		"targets per export":                  {MaxTargets, 10_000},
	} {
		if tc.got != tc.want {
			t.Errorf("%s = %d, want %d", name, tc.got, tc.want)
		}
	}
}

// Each count limit admits exactly its ceiling and refuses the next one, as a limit, both
// when a body is written and when one is verified (the writer validates through the same
// state).
func TestCountLimitsAreInclusive(t *testing.T) {
	var s bodyState
	s.counts.Targets = MaxTargets - 1
	if err := s.addTarget(Target{Ordinal: MaxTargets, Posting: "REFUSED"}); err != nil {
		t.Fatalf("target %d refused: %v", MaxTargets, err)
	}
	if err := s.addTarget(Target{Ordinal: MaxTargets + 1, Posting: "REFUSED"}); !errors.Is(err, ErrLimit) {
		t.Fatalf("target %d: %v, want ErrLimit", MaxTargets+1, err)
	}
	s.counts.Events = MaxEvents - 1
	if err := s.addEvent(Event{Ref: MaxEvents, Kind: "PAUSE"}); err != nil {
		t.Fatalf("event %d refused: %v", MaxEvents, err)
	}
	if err := s.addEvent(Event{Ref: MaxEvents + 1, Kind: "PAUSE"}); !errors.Is(err, ErrLimit) {
		t.Fatalf("event %d: %v, want ErrLimit", MaxEvents+1, err)
	}

	header := goldenRecords()[0]
	at := replace(t, header, `"targetCount":3`, `"targetCount":10000`)
	if err := new(bodyState).readHeader([]byte(at)); err != nil {
		t.Fatalf("a header declaring %d targets was refused: %v", MaxTargets, err)
	}
	over := replace(t, header, `"targetCount":3`, `"targetCount":10001`)
	if err := new(bodyState).readHeader([]byte(over)); !errors.Is(err, ErrLimit) {
		t.Fatalf("a header declaring %d targets: %v, want ErrLimit", MaxTargets+1, err)
	}
}

// The writer stages a body up to the file ceiling and refuses the byte after it, before
// writing anything of the record that would cross it.
func TestTheWriterStopsAtTheFileCeiling(t *testing.T) {
	var staged countingWriter
	w := bodyWriter{dst: &staged, hash: sha256.New()}
	w.size = MaxFileSize - 4
	if err := w.write([]byte("1234")); err != nil {
		t.Fatalf("a write ending exactly at the ceiling was refused: %v", err)
	}
	if err := w.write([]byte("5")); !errors.Is(err, ErrLimit) {
		t.Fatalf("one byte past the ceiling: %v, want ErrLimit", err)
	}
	if staged.n != 4 {
		t.Fatalf("staged %d bytes, want only the 4 inside the ceiling", staged.n)
	}

	w = bodyWriter{dst: io.Discard, hash: sha256.New()}
	if err := w.record(strings.Repeat("x", MaxRecordSize-2), func([]byte) error { return nil }); err != nil {
		t.Fatalf("a record of exactly %d bytes was refused: %v", MaxRecordSize, err)
	}
	if err := w.record(strings.Repeat("x", MaxRecordSize-1), func([]byte) error { return nil }); !errors.Is(err, ErrLimit) {
		t.Fatalf("a record of %d bytes: %v, want ErrLimit", MaxRecordSize+1, err)
	}
}

type countingWriter struct{ n int }

func (c *countingWriter) Write(p []byte) (int, error) {
	c.n += len(p)
	return len(p), nil
}
