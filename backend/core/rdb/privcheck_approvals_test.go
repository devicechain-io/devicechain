// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestEveryShippedDefinerApprovalNamesItsOwner: an approval with no Owner would let the same
// signature through whoever owns it. The only shipped approvals are the rollout fence's, each bound
// to the fence's private schema, no extension, and the fence owner.
func TestEveryShippedDefinerApprovalNamesItsOwner(t *testing.T) {
	require.Len(t, approvedDefinerRoutines, 16)
	for a, ok := range approvedDefinerRoutines {
		require.True(t, ok)
		require.Equal(t, FenceOwner, a.Owner, "%+v", a)
		require.Equal(t, "dc_rollout_fence", a.Schema, "%+v", a)
		require.Empty(t, a.Extension, "%+v", a)
		require.True(t, strings.HasSuffix(a.Signature, ")"), "%+v", a)
	}
}

func TestFenceOwnerRoleNameStaysOutOfTheReservedPrefix(t *testing.T) {
	require.Equal(t, "prod_fence-own", FenceOwnerRoleName("prod"))
	require.Equal(t, "_pg_fence-own", FenceOwnerRoleName("pg"))
}
