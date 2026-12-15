// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"testing"
	"time"

	nats "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

// Install the replacement on the broker but lose the reply. Only StreamInfo
// can tell the caller whether its own create or a conflicting one landed.
type ambiguousAddJS struct {
	nats.JetStreamContext
	replace func(*nats.StreamConfig)
}

func (j *ambiguousAddJS) AddStream(cfg *nats.StreamConfig, opts ...nats.JSOpt) (*nats.StreamInfo, error) {
	if cfg.Name != captureStreamOn("test") || cfg.Retention != nats.WorkQueuePolicy {
		return j.JetStreamContext.AddStream(cfg, opts...)
	}
	actual := *cfg
	j.replace(&actual)
	if _, err := j.JetStreamContext.AddStream(&actual, opts...); err != nil {
		return nil, err
	}
	return nil, nats.ErrTimeout
}

func TestRetentionRecreateRejectsConflictingStreamAfterAmbiguousAdd(t *testing.T) {
	for _, tc := range []struct {
		name     string
		replace  func(*nats.StreamConfig)
		conflict bool
	}{
		{"reused sequence", func(c *nats.StreamConfig) { c.FirstSeq = 1 }, true},
		{"different subjects", func(c *nats.StreamConfig) { c.Subjects = []string{"other.events"} }, true},
		{"lost reply", func(*nats.StreamConfig) {}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := startEmbeddedServer(t)
			nmgr, reader := replicaManagerWith(t, srv, uniqueArea("ambiguous"), 1, func(n *NatsManager) {
				n.js = &ambiguousAddJS{JetStreamContext: n.js, replace: tc.replace}
				n.retentionAddBackoff = 10 * time.Millisecond
			})
			consumeCaptured(t, reader)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			err := nmgr.MigratePendingRetention(ctx)
			info, readErr := nmgr.js.StreamInfo(captureStreamOn("test"))
			require.NoError(t, readErr)
			require.Equal(t, nats.WorkQueuePolicy, info.Config.Retention)
			if tc.conflict {
				require.ErrorContains(t, err, "conflicting replacement")
				require.Equal(t, []string{captureSuffix}, nmgr.PendingRetentionMigrations())

				// A retry sees the desired retention, but the same conflicting stream.
				require.ErrorContains(t, nmgr.MigratePendingRetention(ctx), "conflicting replacement")
				require.Equal(t, []string{captureSuffix}, nmgr.PendingRetentionMigrations())
				after, err := nmgr.js.StreamInfo(info.Config.Name)
				require.NoError(t, err)
				require.Equal(t, info.Created, after.Created)
				require.Equal(t, info.Config, after.Config)
				return
			}
			require.NoError(t, err)
			require.Empty(t, nmgr.PendingRetentionMigrations())
			require.EqualValues(t, 1+1+retentionSeqMargin, publishCaptured(t, nmgr.js, "after"))
		})
	}
}
