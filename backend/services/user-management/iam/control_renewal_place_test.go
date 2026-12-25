// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"slices"
	"strconv"
	"testing"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/stretchr/testify/require"
)

// A release outlives one failed pass only while each tenant keeps its place in the pass.
func TestATenantKeepsItsPlaceInARenewalPass(t *testing.T) {
	const jitter = 10 // percent, the default of a periodic task
	require.Less(t, 2*(renewalSlow+RenewalPause+RenewalPause*jitter/100), cj.ContinuityLifetime)

	var all []releasedTenant
	for i := range 500 {
		all = append(all, releasedTenant{TenantId: strconv.Itoa(1000 + i)})
	}
	starts := map[string]bool{}
	for range 5 {
		c := &Coordinator{renewal: &renewalWatch{}}
		first := c.inPlace(all)
		starts[first[0].TenantId] = true
		require.ElementsMatch(t, all, first)
		require.Equal(t, first, c.inPlace(all))
		// Another tenant that comes or goes moves nobody else.
		less := slices.DeleteFunc(slices.Clone(all), func(v releasedTenant) bool { return v == first[7] })
		require.Equal(t, slices.Delete(slices.Clone(first), 7, 8), c.inPlace(less))
		// The one it started with may go too.
		less = slices.DeleteFunc(slices.Clone(all), func(v releasedTenant) bool { return v == first[0] })
		require.ElementsMatch(t, less, c.inPlace(less))
	}
	require.Greater(t, len(starts), 1, "each process starts somewhere else")
}
