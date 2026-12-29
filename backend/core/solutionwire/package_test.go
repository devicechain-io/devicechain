// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package solutionwire

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPackageWire(t *testing.T) {
	in := PlanRequest{Target: &PackageTarget{TakenTokens: map[string]bool{"busy": true}}}
	raw, err := json.Marshal(in)
	require.NoError(t, err)
	got, refusal := DecodePackage[PlanRequest](string(raw))
	require.Empty(t, refusal)
	require.Equal(t, in, got)
	for _, text := range []string{"null", "{}", string(raw) + "{}", strings.Repeat(" ", MaxPackageBytes+1),
		strings.Replace(string(raw), "{", `{"Actor":"pat",`, 1),
		strings.Replace(string(raw), `"busy":true`, `"busy":false,"busy":true`, 1)} {
		_, refusal = DecodePackage[PlanRequest](text)
		require.NotEmpty(t, refusal)
	}
}
