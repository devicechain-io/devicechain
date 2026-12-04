// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package governance

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

func TestShedReadingCeilingDoesNotGiveStoppedTenantABurst(t *testing.T) {
	ceiling := ReadingCeiling(ShedCeiling(core.StaticCeiling(1, 1), func() int { return 3 },
		func(string) (int, bool) { return DefaultShedPriority, true }))
	require.Equal(t, core.TenantCeiling{Source: core.CeilingStatic}, ceiling("acme"))
}
