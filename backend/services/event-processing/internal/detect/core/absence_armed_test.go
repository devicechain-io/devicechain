// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// An absence with no known unit is dated by when its arming reading was received, and that date
// survives a restart. A checkpoint that held none gives no date; a never-reported series has
// no reading to date it by.
func TestAbsenceCarriesWhenItsReadingWasReceived(t *testing.T) {
	rules := []Rule{{ID: "r", Kind: Absence, Timeout: 10 * time.Second}}
	key := SeriesKey{Rule: "r", Series: "d"}
	beat := func(e *Engine, seq uint64, sec int, r Receipt) {
		e.ProcessReceived(seq, at(sec), r, []Event{{Seq: seq, Key: key, Time: at(sec)}})
	}
	restored := func(e *Engine) *Engine {
		data, err := e.Snapshot()
		require.NoError(t, err)
		out, err := Restore(rules, time.Minute, data)
		require.NoError(t, err)
		return out
	}
	fired := func(e *Engine) Detection {
		e.Advance(at(600))
		got := e.Drain()
		require.Len(t, got, 1)
		return got[0]
	}

	e := NewEngine(rules, time.Minute)
	beat(e, 1, 1, Receipt{Received: at(3), Stored: at(4)})
	got := fired(restored(e))
	require.True(t, got.Armed)
	require.True(t, got.ArmedAt.Equal(at(3)), "the received time, not the deadline %s", got.At)

	// A checkpoint written before readings were held, as the service restores it.
	undated := func(e *Engine) *Engine {
		s := e.snapshotState()
		s.AbsUnits = nil
		data, err := json.Marshal(s)
		require.NoError(t, err)
		data, err = UndateAbsences(rules, data)
		require.NoError(t, err)
		out, err := Restore(rules, time.Minute, data)
		require.NoError(t, err)
		return out
	}
	old := fired(undated(e))
	require.True(t, old.Armed, "a checkpoint without the time still says a reading armed it")
	require.True(t, old.ArmedAt.IsZero())

	never := NewEngine(rules, time.Minute)
	never.SetExpected(key, at(0))
	require.False(t, fired(undated(never)).Armed)
}
