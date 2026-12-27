// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/rdb"
)

// v2.0 databases hold this digest. A new table belongs in RuntimeGrants; if a merge puts it in
// this list instead, no upgrade from v2.0 is recognised.
func TestRuntimeGrantsV20IsTheReleasedManifest(t *testing.T) {
	require.Equal(t, "1a11afc16617fbf0e7683061c9c1b071baccaf57ec318f5224c687b5e1795209", rdb.ManifestDigest(RuntimeGrantsV20()))
}
