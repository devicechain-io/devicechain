// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/stretchr/testify/require"
)

// The intent row's spec must be one createIntent accepts, or the seed refuses on a live
// instance after every offline check passed. It is held to the same parser the server
// runs, and the negative control proves that parser can refuse.
func TestTheProbeIntentSpecParses(t *testing.T) {
	_, err := intent.Parse([]byte(probeIntentSpec))
	require.NoError(t, err)
	_, err = intent.Parse([]byte(`{}`))
	require.Error(t, err, "control: an empty spec is refused")
}
