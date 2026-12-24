// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"database/sql"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/stretchr/testify/require"
)

// An OTA reservation stamps posted_at so an unanswered one can age out; the line must not show
// that time as when it was posted until it is.
func TestFleetLinePostedAtIsShownOnlyOnceThePostHappened(t *testing.T) {
	at := sql.NullTime{Time: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), Valid: true}
	reserved := &FleetOperationLineResolver{M: model.FleetOperationLine{Posting: "DISPATCHING", PostedAt: at}}
	require.Nil(t, reserved.PostedAt())
	posted := &FleetOperationLineResolver{M: model.FleetOperationLine{Posting: "POSTED", PostedAt: at}}
	require.NotNil(t, posted.PostedAt())
}
