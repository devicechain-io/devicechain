// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

// A clustered stream leader can answer a snapshot of a just-restored stream
// before it has attached the stream's assignment, or fail to reach a consumer's
// leader for its state, and then sends one of those two 500s in place of the
// archive. snapshot asks again for exactly those refusals, and only while
// nothing has been written. A failing server flushes the archive's buffered
// start as a final, unacknowledged chunk just before the 500 ("final first"
// below); that chunk is held, never written, so it does not count as written.
func TestSnapshotAsksAgainWhileTheAssignmentIsNotAttached(t *testing.T) {
	saved := snapshotAssignmentWait
	snapshotAssignmentWait = 500 * time.Millisecond
	t.Cleanup(func() { snapshotAssignmentWait = saved })

	pending := nats.Header{"Status": []string{"500"}, "Description": []string{snapshotAssignmentPending}}
	const unreachableReason = "failed to get consumer state for 'test > worker-a'"
	unreachable := nats.Header{"Status": []string{"500"}, "Description": []string{unreachableReason}}
	for _, tc := range []struct {
		name string
		// refusals is how many requests are refused before one is served;
		// -1 refuses them all.
		refusals int
		header   nats.Header
		// ackedFirst sends an acknowledged chunk before the refusal: bytes that
		// were written. finalFirst sends an unacknowledged one: the server's
		// flushed, final chunk, which must not be written.
		ackedFirst, finalFirst bool
		wantErr                string
		wantRequests           func(int32) bool
	}{
		{name: "attached on the second request", refusals: 1, header: pending,
			wantRequests: func(n int32) bool { return n == 2 }},
		{name: "attached after several requests", refusals: 4, header: pending,
			wantRequests: func(n int32) bool { return n == 5 }},
		{name: "never attached", refusals: -1, header: pending, wantErr: "500 " + snapshotAssignmentPending,
			wantRequests: func(n int32) bool { return n > 1 }},
		{name: "another 500 stands", refusals: 1,
			header:  nats.Header{"Status": []string{"500"}, "Description": []string{"disk failure"}},
			wantErr: "snapshot status: 500 disk failure", wantRequests: func(n int32) bool { return n == 1 }},
		{name: "a 500 without a reason stands", refusals: 1,
			header:  nats.Header{"Status": []string{"500"}},
			wantErr: "snapshot status: 500", wantRequests: func(n int32) bool { return n == 1 }},
		{name: "pending after archive bytes stands", refusals: 1, header: pending, ackedFirst: true,
			wantErr: "500 " + snapshotAssignmentPending, wantRequests: func(n int32) bool { return n == 1 }},
		{name: "consumer state unreachable on the first request", refusals: 1, header: unreachable,
			wantRequests: func(n int32) bool { return n == 2 }},
		{name: "consumer state unreachable after a final chunk", refusals: 2, header: unreachable, finalFirst: true,
			wantRequests: func(n int32) bool { return n == 3 }},
		{name: "consumer state never reachable", refusals: -1, header: unreachable, finalFirst: true,
			wantErr: "500 " + unreachableReason, wantRequests: func(n int32) bool { return n > 1 }},
		{name: "consumer state unreachable after archive bytes stands", refusals: 1, header: unreachable, ackedFirst: true,
			wantErr: "500 " + unreachableReason, wantRequests: func(n int32) bool { return n == 1 }},
		{name: "another 500 after a final chunk stands", refusals: 1, finalFirst: true,
			header:  nats.Header{"Status": []string{"500"}, "Description": []string{"failed to get stream state"}},
			wantErr: "snapshot status: 500 failed to get stream state", wantRequests: func(n int32) bool { return n == 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nc := protocolServer(t)
			var requests atomic.Int32
			subscribeGuarded(t, nc, "$JS.API.STREAM.SNAPSHOT.test", func(m *nats.Msg, fail func(string, ...any)) {
				var req struct {
					Deliver string `json:"deliver_subject"`
				}
				if err := json.Unmarshal(m.Data, &req); err != nil {
					fail("%v", err)
					return
				}
				n := requests.Add(1)
				m.Respond([]byte(`{"config":{"name":"test"},"attempt":` + strconv.Itoa(int(n)) + `}`))
				if tc.refusals < 0 || int(n) <= tc.refusals {
					if tc.ackedFirst {
						nc.PublishRequest(req.Deliver, "snapshot.ack.test", []byte("partial archive"))
					}
					if tc.finalFirst {
						nc.Publish(req.Deliver, []byte("flushed archive start"))
					}
					nc.PublishMsg(&nats.Msg{Subject: req.Deliver, Header: tc.header})
					return
				}
				nc.Publish(req.Deliver, []byte("native archive bytes"))
				nc.Publish(req.Deliver, nil)
			})
			require.NoError(t, nc.Flush())

			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var out bytes.Buffer
			var metadata []byte
			err := snapshot(ctx, nc, "test", &out, &metadata)
			if tc.wantErr == "" {
				require.NoError(t, err)
				require.Equal(t, "native archive bytes", out.String(), "a refused attempt must write nothing")
				require.Contains(t, string(metadata), `"attempt":`+strconv.Itoa(tc.refusals+1),
					"the metadata must come from the attempt that was served")
			} else {
				require.ErrorContains(t, err, tc.wantErr)
				if !tc.ackedFirst {
					require.Zero(t, out.Len(), "a refusal must write nothing that was not acknowledged")
				}
				require.NotErrorIs(t, err, context.DeadlineExceeded, "the budget, not the caller's deadline, must end the wait")
			}
			require.True(t, tc.wantRequests(requests.Load()), "snapshot requests: %d", requests.Load())
		})
	}
}
