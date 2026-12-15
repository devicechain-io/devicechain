// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

// inexactLongs have a LONG spelling only through float64: storing one stores a neighbouring
// integer, with no error.
var inexactLongs = map[string]string{
	"9007199254740993.0":   "9007199254740992", // 2^53 + 1 has no float64
	"3.0000000000000001":   "3",
	"1e-400":               "0", // nonzero, underflows to zero
	"-9223372036854775809": "-9223372036854775808",
}

// TestADirectLongWriteIsRefusedRatherThanRounded is the direct-write half of what a bulk change's
// facet value already refused: setEntityAttribute stored "9007199254740993.0" as 9007199254740992.
// An exact spelling, float-shaped or not, is still accepted and stored as before.
func TestADirectLongWriteIsRefusedRatherThanRounded(t *testing.T) {
	api, _, ctx := newAttrEmitTestApi(t)
	set := func(value string) (*EntityAttribute, error) {
		return api.SetEntityAttribute(ctx, &EntityAttributeSetRequest{EntityType: "device", Entity: "d1",
			Scope: "SERVER", AttrKey: "count", ValueType: "LONG", Value: &value})
	}
	_, err := set("7")
	require.NoError(t, err)
	for raw := range inexactLongs {
		_, err := set(raw)
		require.Error(t, err, raw)
		var stored EntityAttribute
		require.NoError(t, api.RDB.DB(ctx).Where("attr_key = ?", "count").Take(&stored).Error)
		require.Equal(t, "7", stored.Value.String, "a refused write leaves the value it found (%s)", raw)
	}
	for raw, want := range map[string]string{
		"3.0": "3", "1e3": "1000", "9007199254740993": "9007199254740993",
		"-9223372036854775808": "-9223372036854775808", "0e9223372036854775808": "0",
	} {
		row, err := set(raw)
		require.NoError(t, err, raw)
		require.Equal(t, want, row.Value.String, raw)
	}
}

// TestTheReplayReadingOfALongStillRounds pins the other reading: a bulk change admitted before
// exactness was required stored its intent through it, and a replay must read the same request
// the same way, so normalizeAttributeValue keeps rounding.
func TestTheReplayReadingOfALongStillRounds(t *testing.T) {
	for raw, rounded := range inexactLongs {
		v := raw
		got, err := normalizeAttributeValue(string(AttributeValueLong), &v)
		require.NoError(t, err, raw)
		require.Equal(t, rounded, *got, raw)
		_, err = normalizeNewAttributeValue(string(AttributeValueLong), &v)
		require.Error(t, err, raw)
	}
}

func TestAFacetImportRefusesARoundedLong(t *testing.T) {
	api, ctx := facetImportFixture(t)
	rows := []*FacetValueImportRow{
		{MemberType: "device", Token: "d1", Key: "floors", Value: "9007199254740993.0"},
		{MemberType: "device", Token: "d2", Key: "floors", Value: "9007199254740993"},
	}
	got, err := api.ImportFacetValues(ctx, rows, false)
	require.NoError(t, err)
	require.Equal(t, []string{"INVALID", "SET"}, facetOutcomes(got))
	var stored EntityAttribute
	require.NoError(t, api.RDB.DB(ctx).Where("attr_key = ?", "floors").Take(&stored).Error)
	require.Equal(t, "9007199254740993", stored.Value.String)
}

// TestANewConfigSetBulkChangeRefusesARoundedLong: a configuration bulk change wrote its value
// through the same rounding reading, with no check at all; a new one is now refused, at plan and
// at create, and reserves nothing.
func TestANewConfigSetBulkChangeRefusesARoundedLong(t *testing.T) {
	armed(t)
	api, ctx := configTestApi(t)
	require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).AutoMigrate(&FleetOperation{}, &FleetOperationRuntime{}, &FleetOperationContract{},
		&FleetOperationLine{}, &FleetOperationEvent{}))
	dev := seedConfiguredDevice(t, api, ctx, []ConfigurationKey{{Key: "k", ValueType: "LONG"}})
	request := func(token, value string) *FleetOperationCreateRequest {
		return &FleetOperationCreateRequest{Token: token, Name: "n", Kind: FleetKindConfigSet, DeviceTokens: []string{dev.Token},
			ConfigSet: &FleetConfigSetIntent{Key: "k", ValueType: "LONG", Value: &value}}
	}
	for raw := range inexactLongs {
		_, err := api.PlanFleetOperation(ctx, request("lossy", raw))
		requireFleetCode(t, err, FleetCodeInvalidRequest)
		_, err = api.CreateFleetOperation(ctx, request("lossy", raw), "creator")
		requireFleetCode(t, err, FleetCodeInvalidRequest)
	}
	var n int64
	require.NoError(t, api.RDB.DB(ctx).Model(&FleetOperation{}).Count(&n).Error)
	require.Zero(t, n)
	op, err := api.CreateFleetOperation(ctx, request("exact", "9007199254740993"), "creator")
	require.NoError(t, err)
	require.JSONEq(t, `{"key":"k","unset":false,"valueType":"LONG","value":"9007199254740993"}`, op.Intent)
}
