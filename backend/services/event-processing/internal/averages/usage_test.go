// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package averages

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAllUsageIsACopyIncludingRefusals(t *testing.T) {
	s := New(Limits{TenantReadings: 1, TenantWindows: 1, PartitionReadings: 2, PartitionWindows: 2}, false)
	one(s, "z", "d", ten, ten, "1")
	one(s, "z", "d", minute(1), minute(1), "2")
	one(s, "a", "d", ten, ten, "1")
	one(s, "b", "d", ten, ten, "1")
	got := s.AllUsage()
	require.Equal(t, []string{"a", "b", "z"}, []string{got[0].Tenant, got[1].Tenant, got[2].Tenant})
	s.RemoveTenant("z")
	require.EqualValues(t, 1, got[2].OverLimit)
	require.EqualValues(t, 1, got[1].NoRoom)
	got[0].Windows = 0
	require.Equal(t, 1, s.AllUsage()[0].Windows)
}
