// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package replaycoverage

import (
	"slices"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/rolloutfence"
	"github.com/stretchr/testify/require"
)

// The owners are exactly the replay areas that control ingest: the live publishers and the
// device registry. A new publisher in the manifest without an owner here (or the reverse)
// would leave its routes outside every inventory.
func TestOwnersAreTheReplayManifestIngestAreas(t *testing.T) {
	want := append(rolloutfence.ReplayLivePublisherAreas(), "device-management")
	slices.Sort(want)
	got := make([]string, 0, len(Owners()))
	for _, o := range Owners() {
		got = append(got, string(o))
	}
	require.Equal(t, want, got)
	require.True(t, slices.IsSorted(got))
}

func TestClassesAreProvableXorBlocked(t *testing.T) {
	require.True(t, slices.IsSorted(BlockedClasses()))
	require.True(t, slices.IsSorted(ProvableClasses()))
	require.Len(t, BlockedClasses(), 6, "the 12-05 coverage ruling names six blocked paths")
	for _, c := range BlockedClasses() {
		require.True(t, c.Blocked(), c)
		require.False(t, c.Provable(), c)
	}
	for _, c := range ProvableClasses() {
		require.True(t, c.Provable(), c)
		require.False(t, c.Blocked(), c)
	}
	require.False(t, Class("tcp").Provable())
	require.False(t, Class("tcp").Blocked())
}

func TestRouteValidate(t *testing.T) {
	// Every provable class is accepted from its own owner only; every blocked class from any owner.
	for _, c := range ProvableClasses() {
		accepted := 0
		for _, o := range Owners() {
			if (Route{Owner: o, Key: "r", Class: c}).Validate() == nil {
				accepted++
			}
		}
		require.Equal(t, 1, accepted, "a provable class has exactly one owner: %s", c)
	}
	for _, c := range BlockedClasses() {
		for _, o := range Owners() {
			require.NoError(t, Route{Owner: o, Key: "r", Class: c}.Validate())
		}
	}
	for name, r := range map[string]Route{
		"unknown owner":      {Owner: "gateway", Key: "r", Class: ClassUnboundHTTP},
		"empty owner":        {Key: "r", Class: ClassUnboundHTTP},
		"unknown class":      {Owner: OwnerEventSources, Key: "r", Class: "tcp"},
		"empty class":        {Owner: OwnerEventSources, Key: "r"},
		"foreign provable":   {Owner: OwnerDeviceManagement, Key: "r", Class: ClassDeviceMQTT},
		"empty key":          {Owner: OwnerEventSources, Class: ClassDeviceMQTT},
		"long key":           {Owner: OwnerEventSources, Key: strings.Repeat("k", MaxKeyLen+1), Class: ClassDeviceMQTT},
		"leading separator":  {Owner: OwnerEventSources, Key: "/r", Class: ClassDeviceMQTT},
		"whitespace in key":  {Owner: OwnerEventSources, Key: "a b", Class: ClassDeviceMQTT},
		"wildcard in key":    {Owner: OwnerEventSources, Key: "a.*", Class: ClassDeviceMQTT},
		"key with a newline": {Owner: OwnerEventSources, Key: "a\n", Class: ClassDeviceMQTT},
	} {
		require.ErrorIs(t, r.Validate(), ErrInvalidRoute, name)
	}
	require.NoError(t, Route{Owner: OwnerEventSources, Key: strings.Repeat("k", MaxKeyLen), Class: ClassDeviceMQTT}.Validate())
	require.NoError(t, Route{Owner: OwnerEventSources, Key: "tenant/acme:listener-1.http_2", Class: ClassBoundHTTP}.Validate())
}
