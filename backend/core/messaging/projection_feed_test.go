// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestProjectionFeedBackpressuresBeforeEvictingUnreadWork(t *testing.T) {
	_, js := purgeRig(t)
	feed := ProjectionFeed{Stream: "projection-b00", Filter: "inst.*.state-projection-v1-b00", Durable: "projection-b00"}
	require.NoError(t, ProvisionProjectionFeeds(t.Context(), js, nil, []ProjectionFeed{feed}, 6<<10, 1))
	require.NoError(t, VerifyProjectionFeeds(t.Context(), js, nil, []ProjectionFeed{feed}))
	first := bytes.Repeat([]byte("a"), 4<<10)
	second := bytes.Repeat([]byte("b"), 4<<10)
	_, err := js.Publish("inst.tenant.state-projection-v1-b00", first)
	require.NoError(t, err)
	_, err = js.Publish("inst.tenant.state-projection-v1-b00", second)
	require.Error(t, err)
	raw, err := js.GetMsg(feed.Stream, 1)
	require.NoError(t, err)
	require.Equal(t, first, raw.Data)
}
