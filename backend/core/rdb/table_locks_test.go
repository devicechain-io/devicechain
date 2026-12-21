// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTableLocksWaitForTheBusyTableFirst(t *testing.T) {
	l := TableLocks{Tables: []string{"a", "b", "c"}}
	require.Equal(t, []string{"a", "b", "c"}, l.order())
	l.busy = "a"
	require.Equal(t, []string{"a", "b", "c"}, l.order())
	l.busy = "c"
	require.Equal(t, []string{"c", "a", "b"}, l.order())
	l.busy = "b"
	require.Equal(t, []string{"b", "a", "c"}, l.order(), "every table is still locked")
	require.Equal(t, []string{"a", "b", "c"}, l.Tables)
}
