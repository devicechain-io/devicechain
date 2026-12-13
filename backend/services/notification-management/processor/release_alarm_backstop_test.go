// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"errors"
	"testing"
	"time"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	"github.com/stretchr/testify/require"
)

// A held page is released only for an alarm that is still open. The notification state is
// what normally says an alarm cleared, but it is not always there to ask: a CLEARED processed
// before its RAISED leaves the RAISED to be held after the clear, and once the cleared state
// passes its retention window it is pruned. A backlog of held pages (a scheduler that did not
// run for a while) then meets no state at all. The owner of the alarm is asked before release:
// an alarm it reports cleared or does not have is dropped as resolved. A failed lookup pages,
// as the escalation backstop does, because an unavailable owner must not silence an alarm.
func TestReleaseAsksTheAlarmOwnerWhenNoStateResolvesTheHold(t *testing.T) {
	for _, tc := range []struct {
		name   string
		found  map[string]string
		err    error
		lookup bool
		pages  int
	}{
		{name: "cleared", found: map[string]string{"a1": "CLEARED"}, lookup: true, pages: 0},
		{name: "gone", found: map[string]string{}, lookup: true, pages: 0},
		{name: "active", found: map[string]string{"a1": "ACTIVE"}, lookup: true, pages: 1},
		{name: "lookup failed", err: errors.New("device-management unavailable"), lookup: true, pages: 1},
		{name: "unconfigured", pages: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clock := insideQuiet
			n, api, fa, ctx := quietFixture(t, "Europe/Berlin", quietSlots, "", &clock)
			require.NoError(t, n.dispatch(ctx, eventAt(dmcontract.AlarmEventRaised, "MAJOR", clock)))
			held := heldRows(t, api, ctx)
			require.Len(t, held, 1)
			states, err := api.NotificationStatesByAlarmToken(ctx, []string{"a1"})
			require.NoError(t, err)
			require.Empty(t, states, "the fixture is the case with no state to consult")
			var lookup *fakeAlarmLookup
			if tc.lookup {
				lookup = &fakeAlarmLookup{found: tc.found, err: tc.err}
				n.AlarmLookup = lookup
			}

			clock = held[0].ReleaseAt.Add(time.Second)
			policies := enabledPolicies(t, api, ctx)
			require.NoError(t, n.ReleaseHeld(ctx, policies, clock))
			require.Equal(t, tc.pages, fa.calls)
			require.Empty(t, heldRows(t, api, ctx), "the hold is settled either way")
			if lookup != nil {
				require.Equal(t, [][]string{{"a1"}}, lookup.calls)
			}
		})
	}
}
