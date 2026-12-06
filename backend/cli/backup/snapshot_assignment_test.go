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
// before it has attached the stream's assignment, and then sends this one 500
// in place of the archive. snapshot asks again for exactly that refusal, and
// only while nothing has been written.
func TestSnapshotAsksAgainWhileTheAssignmentIsNotAttached(t *testing.T) {
	saved := snapshotAssignmentWait
	snapshotAssignmentWait = 500 * time.Millisecond
	t.Cleanup(func() { snapshotAssignmentWait = saved })

	pending := nats.Header{"Status": []string{"500"}, "Description": []string{snapshotAssignmentPending}}
	for _, tc := range []struct {
		name string
		// refusals is how many requests are refused before one is served;
		// -1 refuses them all.
		refusals     int
		header       nats.Header
		partialFirst bool
		wantErr      string
		wantRequests func(int32) bool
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
		{name: "pending after archive bytes stands", refusals: 1, header: pending, partialFirst: true,
			wantErr: "500 " + snapshotAssignmentPending, wantRequests: func(n int32) bool { return n == 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nc := protocolServer(t)
			var requests atomic.Int32
			_, err := nc.Subscribe("$JS.API.STREAM.SNAPSHOT.test", func(m *nats.Msg) {
				var req struct {
					Deliver string `json:"deliver_subject"`
				}
				if err := json.Unmarshal(m.Data, &req); err != nil {
					t.Error(err)
					return
				}
				n := requests.Add(1)
				m.Respond([]byte(`{"config":{"name":"test"},"attempt":` + strconv.Itoa(int(n)) + `}`))
				if tc.refusals < 0 || int(n) <= tc.refusals {
					if tc.partialFirst {
						nc.Publish(req.Deliver, []byte("partial archive"))
					}
					nc.PublishMsg(&nats.Msg{Subject: req.Deliver, Header: tc.header})
					return
				}
				nc.Publish(req.Deliver, []byte("native archive bytes"))
				nc.Publish(req.Deliver, nil)
			})
			require.NoError(t, err)
			require.NoError(t, nc.Flush())

			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var out bytes.Buffer
			var metadata []byte
			err = snapshot(ctx, nc, "test", &out, &metadata)
			if tc.wantErr == "" {
				require.NoError(t, err)
				require.Equal(t, "native archive bytes", out.String(), "a refused attempt must write nothing")
				require.Contains(t, string(metadata), `"attempt":`+strconv.Itoa(tc.refusals+1),
					"the metadata must come from the attempt that was served")
			} else {
				require.ErrorContains(t, err, tc.wantErr)
				require.NotErrorIs(t, err, context.DeadlineExceeded, "the budget, not the caller's deadline, must end the wait")
			}
			require.True(t, tc.wantRequests(requests.Load()), "snapshot requests: %d", requests.Load())
		})
	}
}
