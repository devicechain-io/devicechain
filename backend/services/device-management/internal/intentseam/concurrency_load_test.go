// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intentseam_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/stretchr/testify/require"
)

// The concurrency row of the cost gate (TestCostGateConcurrency, integration and full scale only)
// claims that digests and walks of the dense target were in flight. A rejected answer comes back
// with a nil error before the fleet is read (an unresolved group or version, a missing profile
// version, a target past the member limit), so a worker that counted it would load nothing while
// the row reported load. These are the worker checks that tell the two apart, and the test below
// is their negative control: it runs everywhere, with no database.

// checkLoadDigest reports why d is not a digest of the whole target: a rejection, a member count
// other than want, or no digest at all.
func checkLoadDigest(d *intentseam.DigestAnswer, want int64) error {
	switch {
	case d == nil:
		return errors.New("no digest answer")
	case d.Rejected:
		return fmt.Errorf("the digest was rejected %s (%s): it read no fleet", d.Code, d.Reason)
	case d.MemberCount != want:
		return fmt.Errorf("the digest counted %d members, want %d", d.MemberCount, want)
	case d.Digest == "":
		return errors.New("the digest answered no digest")
	}
	return nil
}

// loadWalk follows one worker's walks page by page: every page must be an answer (not a
// rejection), a walk may not hold more rows than the target has members, and a completed walk
// (a page with no next cursor) must hold exactly as many.
type loadWalk struct {
	want      int64
	rows      int64
	completed int
}

func (w *loadWalk) page(p *intentseam.PageAnswer) error {
	if p == nil {
		return errors.New("no page answer")
	}
	if p.Rejected {
		return fmt.Errorf("a page was rejected %s (%s): it read no fleet", p.Code, p.Reason)
	}
	w.rows += int64(len(p.Rows))
	if w.rows > w.want {
		return fmt.Errorf("a walk returned %d rows of a %d-member target", w.rows, w.want)
	}
	if p.NextCursor == 0 {
		if w.rows != w.want {
			return fmt.Errorf("a walk completed with %d rows, want %d", w.rows, w.want)
		}
		w.completed++
		w.rows = 0
	}
	return nil
}

// completedWalks requires at least one whole, validated walk across all workers. Individual
// workers may still be partway through a walk when the load window closes.
func completedWalks(walks []*loadWalk) (int, error) {
	n := 0
	for _, w := range walks {
		n += w.completed
	}
	if n == 0 {
		return 0, errors.New("no walk of the whole target completed under concurrency")
	}
	return n, nil
}

func TestConcurrencyLoadRequiresCompletedWalks(t *testing.T) {
	const want = 3
	partial := &intentseam.PageAnswer{Rows: []intentseam.Row{{DeviceID: 1}}, NextCursor: 1}
	last := &intentseam.PageAnswer{Rows: []intentseam.Row{{DeviceID: 2}, {DeviceID: 3}}}

	t.Run("no workers", func(t *testing.T) {
		_, err := completedWalks(nil)
		require.Error(t, err)
	})
	t.Run("only partial walks", func(t *testing.T) {
		walks := []*loadWalk{{want: want}, {want: want}}
		for _, w := range walks {
			require.NoError(t, w.page(partial))
		}
		n, err := completedWalks(walks)
		require.Zero(t, n)
		require.Error(t, err, "admitted pages alone do not prove a completed walk")
	})
	t.Run("always rejected", func(t *testing.T) {
		walks := []*loadWalk{{want: want}, {want: want}}
		for _, w := range walks {
			require.Error(t, w.page(&intentseam.PageAnswer{Rejection: intentseam.Rejection{
				Rejected: true, Code: intentseam.CodeTargetTooLarge, Reason: "always reject",
			}}))
		}
		n, err := completedWalks(walks)
		require.Zero(t, n)
		require.Error(t, err, "rejecting every call must fail the concurrency gate")
	})
	t.Run("completed alongside partial and idle workers", func(t *testing.T) {
		walks := []*loadWalk{{want: want}, {want: want}, {want: want}}
		for range 2 {
			require.NoError(t, walks[0].page(partial))
			require.NoError(t, walks[0].page(last))
		}
		require.NoError(t, walks[1].page(partial))
		n, err := completedWalks(walks)
		require.NoError(t, err)
		require.Equal(t, 2, n)
	})
}

func TestConcurrencyLoadChecksRefuseRejectedAnswers(t *testing.T) {
	const want = 3
	rejection := intentseam.Rejection{Rejected: true, Code: intentseam.CodeTargetTooLarge, Reason: "too large"}

	t.Run("digest", func(t *testing.T) {
		require.NoError(t, checkLoadDigest(&intentseam.DigestAnswer{MemberCount: want, Digest: "sha256:ab"}, want))
		require.Error(t, checkLoadDigest(&intentseam.DigestAnswer{Rejection: rejection}, want), "a rejection is not load")
		require.Error(t, checkLoadDigest(&intentseam.DigestAnswer{MemberCount: want - 1, Digest: "sha256:ab"}, want),
			"a digest of fewer members than the target")
		require.Error(t, checkLoadDigest(&intentseam.DigestAnswer{MemberCount: want}, want), "no digest")
		require.Error(t, checkLoadDigest(nil, want))
	})

	t.Run("walk", func(t *testing.T) {
		row := func(id int64) intentseam.Row { return intentseam.Row{DeviceID: id} }
		w := &loadWalk{want: want}
		require.NoError(t, w.page(&intentseam.PageAnswer{Rows: []intentseam.Row{row(1), row(2)}, NextCursor: 2}))
		require.NoError(t, w.page(&intentseam.PageAnswer{Rows: []intentseam.Row{row(3)}}))
		require.Equal(t, 1, w.completed)
		require.NoError(t, w.page(&intentseam.PageAnswer{Rows: []intentseam.Row{row(1)}, NextCursor: 1}), "the next walk starts over")

		// A rejected page answers no rows and no cursor: counted as load, it would look like an
		// (empty) finished walk that starts over.
		require.Error(t, (&loadWalk{want: want}).page(&intentseam.PageAnswer{Rejection: rejection}), "a rejection is not load")
		require.Error(t, (&loadWalk{want: want}).page(&intentseam.PageAnswer{Rows: []intentseam.Row{row(1)}}),
			"a walk that completes short of the target")
		over := &loadWalk{want: want}
		require.NoError(t, over.page(&intentseam.PageAnswer{Rows: []intentseam.Row{row(1), row(2)}, NextCursor: 2}))
		require.Error(t, over.page(&intentseam.PageAnswer{Rows: []intentseam.Row{row(3), row(4)}, NextCursor: 4}),
			"more rows than members")
		require.Error(t, (&loadWalk{want: want}).page(nil))
	})
}
