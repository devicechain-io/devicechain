// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package svcclient

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// CachedToken serves only a token that is still usable, and never mints.
func TestCachedTokenIsOnlyAUsableCachedToken(t *testing.T) {
	c := &Client{}
	require.Empty(t, c.CachedToken(), "nothing cached")
	c.token, c.expiresAt = "tok", time.Now().Add(time.Hour)
	require.Equal(t, "tok", c.CachedToken())
	c.expiresAt = time.Now().Add(refreshSkew / 2)
	require.Empty(t, c.CachedToken(), "inside the refresh margin it is not served")
}
