// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBusyTableLockOrder(t *testing.T) {
	// Writer order is deliberate, even when it isn't lexical.
	tables := []string{`"owner".z`, `"owner".a`}
	sql, err := busyTableLock(ShareRowExclusive, tables)
	require.NoError(t, err)
	require.Equal(t, `LOCK TABLE "owner".z, "owner".a IN SHARE ROW EXCLUSIVE MODE`, sql)
	sql, err = busyTableLock(AccessExclusive, tables[:1])
	require.NoError(t, err)
	require.Equal(t, `LOCK TABLE "owner".z IN ACCESS EXCLUSIVE MODE`, sql)
	_, err = busyTableLock(ShareRowExclusive, nil)
	require.Error(t, err)
	_, err = busyTableLock("ROW EXCLUSIVE", tables)
	require.Error(t, err)
}
