// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package coalesce

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestJoinKeepsTheFirstBatchAndDeviceArrivalOrder(t *testing.T) {
	type event struct {
		key Key
		n   int
	}
	a, b, c := Key{"tenant-a", "same"}, Key{"tenant-b", "same"}, Key{"tenant-a", "different"}
	d := Key{"tenant-a", "another"}
	batches := [][]event{
		{{a, 1}, {a, 2}},
		{{c, 3}, {d, 4}},
		{{a, 5}, {c, 6}},
		{{b, 7}},
		{{d, 8}},
	}
	Join(batches, func(e event) Key { return e.key })
	require.Equal(t, []event{{a, 1}, {a, 2}, {c, 3}, {d, 4}, {a, 5}, {c, 6}, {d, 8}}, batches[0])
	require.Empty(t, batches[1])
	require.Empty(t, batches[2])
	require.Equal(t, []event{{b, 7}}, batches[3])
	require.Empty(t, batches[4])
}
