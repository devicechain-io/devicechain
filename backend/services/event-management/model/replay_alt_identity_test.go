// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestEventIdentityDoesNotDependOnTheDeviceIncarnation(t *testing.T) {
	for _, alt := range []sql.NullString{{}, {String: "1", Valid: true}} {
		live := Event{DeviceToken: "sensor", OccurredTime: time.Unix(2, 0), AltId: alt}
		replay := live
		replay.DeviceIncarnation = 7
		require.Equal(t, DeriveEventId("acme", &live, nil), DeriveEventId("acme", &replay, nil))
		liveID, err := DeriveEventIdForPayload("acme", &live, nil)
		require.NoError(t, err)
		replayID, err := DeriveEventIdForPayload("acme", &replay, nil)
		require.NoError(t, err)
		require.Equal(t, liveID, replayID)
	}
}
