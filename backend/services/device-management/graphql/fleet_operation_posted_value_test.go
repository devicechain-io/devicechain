// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"database/sql"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/stretchr/testify/require"
)

// An OTA line stores its sealed physical unit generation in the posted-value column; the API never
// serves it as a value that was applied. A configuration line's posted value is served unchanged.
func TestOTALineNeverServesItsUnitGenerationAsAPostedValue(t *testing.T) {
	sealed := sql.NullString{String: "0", Valid: true}
	ota := &FleetOperationLineResolver{M: model.FleetOperationLine{
		TargetIncarnation: sql.NullInt64{Int64: 7, Valid: true}, PostedValue: sealed}}
	require.Nil(t, ota.PostedValue())
	config := &FleetOperationLineResolver{M: model.FleetOperationLine{PostedValue: sealed}}
	require.NotNil(t, config.PostedValue())
	require.Equal(t, "0", *config.PostedValue())
}
