// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"context"
	"testing"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/stretchr/testify/require"
)

// recoveryFixture plays command-delivery with one boot per name. It records
// every begin and finish in order.
type recoveryFixture struct {
	*PublisherRecovery
	boots   []cj.ShadowBoot
	fleet   []pod
	steps   []string
	now     time.Time
	seen    map[string]error
	cleared map[string]bool
}

func newRecovery(boots ...string) *recoveryFixture {
	f := &recoveryFixture{now: time.Now(), seen: map[string]error{}, cleared: map[string]bool{}}
	for _, b := range boots {
		f.boots = append(f.boots, cj.ShadowBoot{BootID: b, PodName: b + "-pod", PodUID: b + "-uid"})
		var p pod
		p.Metadata.Name, p.Metadata.UID = b+"-pod", b+"-uid"
		p.Status.ContainerStatuses = []containerState{{ContainerID: b}}
		p.Status.ContainerStatuses[0].State.Terminated = &terminatedState{}
		f.fleet = append(f.fleet, p)
	}
	f.PublisherRecovery = &PublisherRecovery{next: map[string]time.Time{}, now: func() time.Time { return f.now },
		pods: func(context.Context) ([]pod, error) { return f.fleet, nil },
		live: func(_ context.Context, p pod) (cj.OwnerBoot, error) {
			return cj.OwnerBoot{KeyID: p.Status.ContainerStatuses[0].ContainerID}, nil
		},
		observe: func(_ context.Context, l cj.ShadowLook) (cj.ShadowCensusObservation, error) {
			return cj.ShadowCensusObservation{ShadowLook: l, NodeReady: true}, f.seen[l.BootID]
		},
		review: func(_ context.Context, q cj.PublisherReview) (out cj.PublisherReviewed, err error) {
			switch {
			case q.Finish != nil:
				step := "failed " + q.Finish.BootID
				if q.Finish.NodeReady {
					step = "clean " + q.Finish.BootID
				}
				f.steps = append(f.steps, step)
				if !f.cleared[q.Finish.BootID] {
					err = cj.ErrOwnerProof
				}
			case q.Begin != "":
				f.steps = append(f.steps, "begin "+q.Begin)
				out.Look = &cj.ShadowLook{ShadowBoot: cj.ShadowBoot{BootID: q.Begin}, LookID: "look"}
			default:
				for _, b := range f.boots {
					if b.BootID > q.After && len(out.Boots) < 2 {
						out.Boots = append(out.Boots, b)
					}
				}
			}
			return out, err
		},
	}
	return f
}

func (f *recoveryFixture) running(i, restarts int, key string) {
	s := &f.fleet[i].Status.ContainerStatuses[0]
	s.ContainerID, s.RestartCount, s.State.Terminated, s.State.Running = key, restarts, nil, &runningState{}
}

func TestPublisherRecoveryLeavesRunningBoots(t *testing.T) {
	f := newRecovery("a", "b")
	f.running(0, 0, "a")
	f.running(1, 3, "b") // restarted before, and this row is its current process
	require.NoError(t, f.Run(t.Context()))
	require.Empty(t, f.steps)

	f.running(1, 4, "next")
	f.after = ""
	require.NoError(t, f.Run(t.Context()))
	require.Equal(t, []string{"begin b", "clean b"}, f.steps, "its successor runs, so the row is stale")
}

func TestPublisherRecoveryLooksAtAnEndInLastState(t *testing.T) {
	f := newRecovery("a", "b")
	f.live = func(context.Context, pod) (cj.OwnerBoot, error) { return cj.OwnerBoot{}, errReview }
	for i, key := range []string{"a", "other"} {
		s := &f.fleet[i].Status.ContainerStatuses[0]
		s.LastState.Terminated, s.State.Terminated, s.State.Waiting = &terminatedState{Message: key}, nil, &struct{}{}
	}
	require.NoError(t, f.Run(t.Context()))
	require.Equal(t, []string{"begin a", "clean a"}, f.steps, "only the first names its own end")
}

func TestPublisherRecoveryNeedsThePod(t *testing.T) {
	f := newRecovery("a")
	f.fleet = nil
	require.NoError(t, f.Run(t.Context()))
	require.Empty(t, f.steps, "a missing pod proves nothing")
}

func TestPublisherRecoverySpacesLooks(t *testing.T) {
	f := newRecovery("a")
	look := func() { f.after = ""; require.NoError(t, f.Run(t.Context())) }
	look()
	f.now = f.now.Add(publisherLookWait - time.Second)
	look()
	require.Equal(t, []string{"begin a", "clean a"}, f.steps, "an early second look is refused and only costs a broker scan")
	f.now, f.cleared["a"] = f.now.Add(time.Second), true
	look()
	require.Equal(t, []string{"begin a", "clean a", "begin a", "clean a"}, f.steps)
}

func TestPublisherRecoveryReportsFailedLooks(t *testing.T) {
	f := newRecovery("a", "b", "c")
	f.seen["a"] = errInconclusive
	require.ErrorIs(t, f.Run(t.Context()), errInconclusive)
	require.Equal(t, []string{"begin a", "failed a", "begin b", "clean b"}, f.steps,
		"a failed look must reset the pair, and must not stop the next boot")
	f.steps = nil
	require.NoError(t, f.Run(t.Context()))
	require.Equal(t, []string{"begin c", "clean c"}, f.steps, "stuck boots on one page must not hide the next")
	require.NoError(t, f.Run(t.Context()))
	require.Empty(t, f.after, "the scan starts over")
}
