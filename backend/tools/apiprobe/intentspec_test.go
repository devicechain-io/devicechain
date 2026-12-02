// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/stretchr/testify/require"
)

func seededEntity(t *testing.T, name string) entity {
	t.Helper()
	var found []entity
	for _, e := range allEntities() {
		if e.Name == name {
			found = append(found, e)
		}
	}
	require.Len(t, found, 1, "the seed must hold exactly one %q row", name)
	return found[0]
}

func reqOf(t *testing.T, e entity, st *state) map[string]any {
	t.Helper()
	req, ok := e.Vars(st)["req"].(map[string]any)
	require.True(t, ok, "%s has no req variable", e.Name)
	return req
}

// The two specs the upgrade drill publishes must aim at what the seed actually leaves publishable:
// the dynamic group it publishes ONCE (so version 1 is its only version) with a selector its device
// matches, and the configuration key the profile declares before its one publish. Written as
// separate literals they would drift, and the symptom would be a D5 refused TARGET_REJECTED or
// KEY_UNDECLARED on a healthy instance, which reads exactly like the defect D5 exists to find.
func TestThePublishableIntentAimsAtTheSeededTarget(t *testing.T) {
	st := newState("apiprobe")
	group := reqOf(t, seededEntity(t, "entity-group-dynamic"), st)
	require.Equal(t, "dynamic", group["membershipMode"])
	require.Equal(t, "device", group["memberType"])
	require.Equal(t, probeSelector, group["selector"])

	// The selector matches the seeded device: the attribute row sets the facet it reads, on the
	// device, in the one scope a selector can see.
	st.tokens["device"] = st.tok("device")
	attr := reqOf(t, seededEntity(t, "entity-attribute"), st)
	require.Equal(t, st.tok("device"), attr["entity"])
	require.Equal(t, probeAttrScope, attr["scope"])
	require.Equal(t, probeFacetKey, attr["attrKey"])
	require.Equal(t, probeFacetValue, attr["value"])

	// Each parent is published exactly once, so the group's only version is 1 and the profile's
	// active version is the one that froze the declaration.
	pubs := map[string]int{}
	for _, p := range publishes {
		pubs[p.Of+"/"+p.Mutation]++
	}
	require.Equal(t, 1, pubs["entity-group-dynamic/publishEntityGroup"])
	require.Equal(t, 1, pubs["device-profile/publishDeviceProfile"])
	require.Equal(t, 1, probeIntentGroupVersion)

	// The declaration is set on the profile before it is published, and the device's type adopts it.
	decl := seededEntity(t, "device-profile-configuration").Vars(st)
	require.Equal(t, st.tok("device-profile"), decl["token"])
	keys, ok := decl["keys"].([]any)
	require.True(t, ok)
	require.Len(t, keys, 1)
	key := keys[0].(map[string]any)
	require.Equal(t, probeConfigKey, key["key"])
	require.Equal(t, probeValueType, key["valueType"])
	st.tokens["profile"] = st.tok("device-profile")
	require.Equal(t, st.tok("device-profile"), reqOf(t, seededEntity(t, "device-type"), st)["profileToken"])
	st.tokens["deviceType"] = st.tok("device-type")
	require.Equal(t, st.tok("device-type"), reqOf(t, seededEntity(t, "device"), st)["deviceTypeToken"])

	declared := probeValueType
	for kind, fits := range map[string]bool{intentSpecPublishable: true, intentSpecMismatched: false} {
		raw, err := publishableIntentSpec(kind)
		require.NoError(t, err)
		spec, err := intent.Parse([]byte(raw))
		require.NoError(t, err, "%s: createIntent would refuse it", kind)
		require.Equal(t, st.tok("entity-group-dynamic"), spec.Target.GroupToken, kind)
		require.EqualValues(t, probeIntentGroupVersion, spec.Target.GroupVersion, kind)
		require.Equal(t, probeConfigKey, spec.Point.ConfigKey, kind)
		require.GreaterOrEqual(t, spec.Ceiling.MaxDevices, int64(1), kind)
		got, err := intent.Fits(spec, &declared)
		require.NoError(t, err)
		require.Equal(t, fits, got, "%s: whether a member declaring %s fits", kind, declared)
		// The counterweight: a member that does not declare the key never fits, so a pass above
		// is about the declared type and not a function that answers true.
		got, err = intent.Fits(spec, nil)
		require.NoError(t, err)
		require.False(t, got, "%s: a member that does not declare the key fits", kind)
	}
}

func TestAnUnknownIntentSpecIsRefused(t *testing.T) {
	_, err := publishableIntentSpec("other")
	require.Error(t, err)
	require.Error(t, runIntentSpec(nil))
	require.Error(t, runIntentSpec([]string{intentSpecPublishable, intentSpecMismatched}))
}
