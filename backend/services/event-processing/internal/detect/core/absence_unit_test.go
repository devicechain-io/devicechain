// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The unit of an absence is the unit of the heartbeat that holds its deadline.
func TestAbsenceUnitFollowsTheDeadlineHolder(t *testing.T) {
	rules := []Rule{{ID: "r", Kind: Absence, Timeout: 10 * time.Second}}
	key := SeriesKey{Rule: "r", Series: "d"}
	old, next := &SourceUnit{DeviceID: 42}, &SourceUnit{DeviceID: 42, Generation: 88}
	fired := func(beats ...Event) *SourceUnit {
		e := NewEngine(rules, time.Minute)
		for i, ev := range beats {
			ev.Seq, ev.Key = uint64(i+1), key
			e.ProcessEvent(ev)
		}
		e.Advance(at(600))
		got := e.Drain()
		require.Len(t, got, 1)
		return got[0].Unit
	}
	require.Equal(t, next, fired(Event{Time: at(1), Unit: old}, Event{Time: at(2), Unit: next}))
	require.Equal(t, next, fired(Event{Time: at(5), Unit: next}, Event{Time: at(2), Unit: old}),
		"a late reading from the old unit does not take the deadline")
	require.Nil(t, fired(Event{Time: at(1), Unit: old}, Event{Time: at(2)}),
		"a newer reading with no unit clears the older one")

	t.Run("a removed series forgets its unit", func(t *testing.T) {
		e := NewEngine(rules, time.Minute)
		e.ProcessEvent(Event{Seq: 1, Key: key, Time: at(1), Unit: old})
		e.RemoveExpected(key)
		require.Empty(t, e.absUnits)
	})
}
