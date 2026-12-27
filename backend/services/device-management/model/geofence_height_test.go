// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/stretchr/testify/require"
)

func heightGeometry(altitude string) string {
	doc := strings.Replace(yardGeometry, GeoFenceKindPolygon2D, GeoFenceKindPolygon25D, 1)
	return doc[:len(doc)-1] + `,"altitude":` + altitude + `}`
}

func TestHeightRangeIsValidatedAndCanonical(t *testing.T) {
	stored, positions, err := validateGeoFenceGeometry(heightGeometry(`{"maxMeters":1.2e2, "minMeters":-0.5}`))
	require.NoError(t, err)
	require.Contains(t, stored, `"altitude":{"minMeters":-0.5,"maxMeters":120}`)
	counted, err := geoFencePositionsIn([]byte(stored))
	require.NoError(t, err)
	require.Equal(t, positions, counted, "the budget must count a fence with a height range")
	require.Positive(t, counted)

	for _, bad := range []string{`null`, `[]`, `{}`, `{"minMeters":1}`, `{"minMeters":2,"maxMeters":2}`,
		`{"minMeters":3,"maxMeters":2}`, `{"minMeters":0,"maxMeters":1e6}`, `{"minMeters":0,"maxMeters":1,"note":1}`} {
		_, _, err := validateGeoFenceGeometry(heightGeometry(bad))
		require.Error(t, err, bad)
	}
	_, _, err = validateGeoFenceGeometry(yardGeometry[:len(yardGeometry)-1] + `,"altitude":{"minMeters":0,"maxMeters":1}}`)
	require.ErrorContains(t, err, "has no height range")
}

// The switch gates both write doors and nothing else: a stored fence is still read, renamed and
// deleted after it is turned off.
func TestHeightRangeWritesNeedTheSwitch(t *testing.T) {
	api := newGeoFenceTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	tall := heightGeometry(`{"minMeters":0,"maxMeters":120}`)
	request := &GeoFenceCreateRequest{Token: "air", Geometry: tall}

	require.Equal(t, []string{GeoFenceKindPolygon2D}, api.GeoFenceKinds())
	_, err := api.CreateGeoFence(ctx, request)
	require.ErrorIs(t, err, ErrAreas3DOff)
	_, err = api.CreateGeoFence(ctx, &GeoFenceCreateRequest{Token: "yard", Geometry: yardGeometry})
	require.NoError(t, err)
	_, err = api.UpdateGeoFence(ctx, "yard", &GeoFenceUpdateRequest{Geometry: dcgraphql.OptionalString{Set: true, Value: &tall}})
	require.ErrorIs(t, err, ErrAreas3DOff)

	api.Areas3D = true
	require.Equal(t, []string{GeoFenceKindPolygon2D, GeoFenceKindPolygon25D, GeoFenceKindBox3D}, api.GeoFenceKinds())
	created, err := api.CreateGeoFence(ctx, request)
	require.NoError(t, err)
	require.Equal(t, GeoFenceKindPolygon25D, created.Kind())

	api.Areas3D = false
	name := "Air space"
	renamed, err := api.UpdateGeoFence(ctx, "air", &GeoFenceUpdateRequest{Name: dcgraphql.OptionalString{Set: true, Value: &name}})
	require.NoError(t, err)
	require.Equal(t, GeoFenceKindPolygon25D, renamed.Kind())
	deleted, err := api.DeleteGeoFence(ctx, "air")
	require.NoError(t, err)
	require.True(t, deleted)
}

func TestAreas3DPreviewEnabledFailsClosed(t *testing.T) {
	for value, want := range map[string]bool{"": false, "false": false, "true": true} {
		got, err := Areas3DPreviewEnabled(func(string) string { return value })
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	_, err := Areas3DPreviewEnabled(func(string) string { return "yes" })
	require.Error(t, err)
}
