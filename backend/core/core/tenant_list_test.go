// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseTenantList(t *testing.T) {
	for _, off := range []string{"", "  "} {
		got, err := ParseTenantList("DC_X", off)
		require.NoError(t, err)
		require.Empty(t, got)
	}
	got, err := ParseTenantList("DC_X", " acme, globex ")
	require.NoError(t, err)
	require.Equal(t, map[string]bool{"acme": true, "globex": true}, got)
	for _, bad := range []string{"*", "acme,", ",", "acme globex", "acme;globex"} {
		_, err := ParseTenantList("DC_X", bad)
		require.ErrorContains(t, err, "DC_X", bad)
	}
}
