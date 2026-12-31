// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"
)

func enableBuildingV2(t *testing.T) {
	t.Helper()
	t.Setenv("DC_BUILDINGS_PREVIEW", "true")
	t.Setenv("DC_BUILDINGS_V2_WRITES", "true")
}
