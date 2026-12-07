// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"bytes"
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

// A transient refusal is asked about again only while the retry budget lasts:
// no attempt starts after it. With a budget shorter than the pause between
// attempts, the attempt after the pause would start past the budget, so the
// first refusal stands. The outcome does not depend on how long the first
// attempt takes: however short it is, the pause outlasts the budget.
func TestSnapshotStartsNoAttemptPastItsBudget(t *testing.T) {
	saved := snapshotAssignmentWait
	snapshotAssignmentWait = 45 * time.Millisecond
	t.Cleanup(func() { snapshotAssignmentWait = saved })

	const reason = "failed to get consumer state for 'test > worker-a'"
	nc := protocolServer(t)
	var requests atomic.Int32
	serveSnapshotDelivery(t, nc, []byte(snapshotTestMetadata), func(inbox string) error {
		requests.Add(1)
		return nc.PublishMsg(&nats.Msg{Subject: inbox, Header: nats.Header{
			"Status": {"500"}, "Description": {reason},
		}})
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var out bytes.Buffer
	var metadata []byte
	err := snapshot(ctx, nc, "test", &out, &metadata)
	require.EqualError(t, err, "snapshot status: 500 "+reason)
	// The server counts a request before answering it, and snapshot waits for
	// every answer, so a second attempt would already be counted here.
	require.EqualValues(t, 1, requests.Load(), "an attempt started after the retry budget ran out")
	require.Zero(t, out.Len())
}
