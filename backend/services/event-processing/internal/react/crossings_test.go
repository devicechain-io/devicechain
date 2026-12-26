// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package react

import (
	"context"
	"errors"
	"testing"

	"github.com/devicechain-io/dc-event-processing/internal/runtime"
)

type fakeCrossings struct {
	err  error
	seen []runtime.GateCrossing
}

func (f *fakeCrossings) RecordCrossing(_ context.Context, _, _ string, c runtime.GateCrossing) error {
	f.seen = append(f.seen, c)
	return f.err
}

// A passage is recorded even when the rule that found it is gone, and a failure to record it brings
// the event back instead of losing it.
func TestDispatchRecordsCrossings(t *testing.T) {
	ev := evt()
	ev.Crossing = &runtime.GateCrossing{Gate: "start"}
	for name, tc := range map[string]struct {
		err  error
		want Outcome
	}{"stored": {nil, Done}, "store down": {errors.New("down"), Retry}} {
		sink := &fakeCrossings{err: tc.err}
		res := NewDispatcher(fakeResolver{}, nil, nil, nil, nil, newFakeMetrics(), WithCrossings(sink)).Dispatch(context.Background(), ev)
		if res.Outcome != tc.want || len(sink.seen) != 1 || (tc.want == Retry) != (len(res.Failed) == 1) {
			t.Errorf("%s: %+v, recorded %d", name, res, len(sink.seen))
		}
	}
	sink := &fakeCrossings{}
	NewDispatcher(fakeResolver{}, nil, nil, nil, nil, newFakeMetrics(), WithCrossings(sink)).Dispatch(context.Background(), evt())
	if len(sink.seen) != 0 {
		t.Error("an event with no passage recorded one")
	}
}
