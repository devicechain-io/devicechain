// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func newFrameApi(t *testing.T) (*Api, context.Context) {
	t.Helper()
	api := newGeoFenceTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	require.NoError(t, api.RDB.DB(ctx).AutoMigrate(&LocalFrame{}, &LocalFrameRevision{}, &Building{}))
	api.Areas3D = true
	return api, ctx
}

func setTo(v float64) dcgraphql.OptionalFloat64 {
	return dcgraphql.OptionalFloat64{Set: true, Value: &v}
}

func TestLocalFrameRevisions(t *testing.T) {
	api, ctx := newFrameApi(t)
	created, err := api.CreateLocalFrame(ctx, &LocalFrameCreateRequest{Token: "hall", Latitude: 47, Longitude: 8, ElevationMeters: 400})
	require.NoError(t, err)
	require.EqualValues(t, 1, created.Revision)

	name := "Hall"
	labelled, err := api.UpdateLocalFrame(ctx, "hall", &LocalFrameUpdateRequest{Name: dcgraphql.OptionalString{Set: true, Value: &name}})
	require.NoError(t, err)
	require.EqualValues(t, 1, labelled.Revision, "a label is not a placement")
	turned, err := api.UpdateLocalFrame(ctx, "hall", &LocalFrameUpdateRequest{YawDegrees: setTo(30)})
	require.NoError(t, err)
	require.EqualValues(t, 2, turned.Revision)
	require.Equal(t, 47.0, turned.Latitude)

	_, err = api.UpdateLocalFrame(ctx, "hall", &LocalFrameUpdateRequest{YawDegrees: setTo(360)})
	require.Error(t, err)
	_, err = api.UpdateLocalFrame(ctx, "hall", &LocalFrameUpdateRequest{Latitude: dcgraphql.OptionalFloat64{Set: true}})
	require.ErrorContains(t, err, "cannot be cleared")
	_, err = api.UpdateLocalFrame(ctx, "other", &LocalFrameUpdateRequest{})
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)

	history, err := api.LocalFrameRevisions(ctx, "hall")
	require.NoError(t, err)
	require.Len(t, history, 2, "a refused edit must leave no revision")
	require.Equal(t, []float64{30, 0}, []float64{history[0].YawDegrees, history[1].YawDegrees})

	other := core.WithTenant(context.Background(), "globex")
	history, err = api.LocalFrameRevisions(other, "hall")
	require.NoError(t, err)
	require.Empty(t, history)

	page, err := api.LocalFrames(ctx, LocalFrameSearchCriteria{Pagination: rdb.Pagination{PageNumber: 1, PageSize: 10}})
	require.NoError(t, err)
	require.Len(t, page.Results, 1)
	deleted, err := api.DeleteLocalFrame(ctx, "hall")
	require.NoError(t, err)
	require.True(t, deleted)
	deleted, err = api.DeleteLocalFrame(ctx, "hall")
	require.NoError(t, err)
	require.False(t, deleted)
}

const gateGeometry = `{"kind":"BOX_3D","box":{"frame":{"token":"hall"},"center":{"x":10,"y":-5,"z":3},` +
	`"headingDegrees":90,"size":{"depth":1.4,"width":9,"height":6}}}`

// A box keeps the placement of the frame it was saved with. The frame can then move or be deleted.
func TestBoxFenceFreezesItsFrame(t *testing.T) {
	api, ctx := newFrameApi(t)
	_, err := api.CreateGeoFence(ctx, &GeoFenceCreateRequest{Token: "gate", Geometry: gateGeometry})
	require.ErrorContains(t, err, "does not exist")
	_, err = api.CreateLocalFrame(ctx, &LocalFrameCreateRequest{Token: "hall", Latitude: 47, Longitude: 8, ElevationMeters: 400})
	require.NoError(t, err)
	created, err := api.CreateGeoFence(ctx, &GeoFenceCreateRequest{Token: "gate", Geometry: gateGeometry})
	require.NoError(t, err)
	require.Equal(t, GeoFenceKindBox3D, created.Kind())

	placement := func(raw []byte) (revision int32, latitude float64) {
		var doc GeoFenceGeometry
		require.NoError(t, json.Unmarshal(raw, &doc))
		box, err := doc.Box.Box()
		require.NoError(t, err)
		return doc.Box.Frame.Revision, box.Frame.OriginLat
	}
	revision, latitude := placement(created.Geometry)
	require.EqualValues(t, 1, revision)
	require.Equal(t, 47.0, latitude)
	positions, err := geoFencePositionsIn(created.Geometry)
	require.NoError(t, err)
	require.Equal(t, 5, positions)

	_, err = api.UpdateLocalFrame(ctx, "hall", &LocalFrameUpdateRequest{Latitude: setTo(48)})
	require.NoError(t, err)
	stored, err := api.GeoFencesByToken(ctx, []string{"gate"})
	require.NoError(t, err)
	revision, _ = placement(stored[0].Geometry)
	require.EqualValues(t, 1, revision, "moving a frame must not move a fence")

	// Saving the document that was read back takes the frame's current placement.
	readBack := string(stored[0].Geometry)
	resaved, err := api.UpdateGeoFence(ctx, "gate", &GeoFenceUpdateRequest{Geometry: dcgraphql.OptionalString{Set: true, Value: &readBack}})
	require.NoError(t, err)
	revision, latitude = placement(resaved.Geometry)
	require.EqualValues(t, 2, revision)
	require.Equal(t, 48.0, latitude)
}

func TestBoxDocumentIsStrict(t *testing.T) {
	for _, bad := range []string{
		`{"kind":"BOX_3D"}`,
		`{"kind":"BOX_3D","box":null}`,
		`{"kind":"BOX_3D","box":{"frame":{"token":"hall"}}}`,
		`{"kind":"POLYGON_2D","geometry":{"type":"Polygon","coordinates":[]},"box":{}}`,
	} {
		_, _, err := validateGeoFenceGeometry(bad)
		require.Error(t, err, bad)
	}
}

// The newest 200 placements are kept, as many as the history query returns.
func TestLocalFrameRevisionsAreBounded(t *testing.T) {
	api, ctx := newFrameApi(t)
	_, err := api.CreateLocalFrame(ctx, &LocalFrameCreateRequest{Token: "other", Latitude: 1, Longitude: 1})
	require.NoError(t, err)
	_, err = api.CreateLocalFrame(ctx, &LocalFrameCreateRequest{Token: "hall", Latitude: 47, Longitude: 8})
	require.NoError(t, err)
	for i := range maxLocalFrameRevisions + 1 {
		_, err = api.UpdateLocalFrame(ctx, "hall", &LocalFrameUpdateRequest{YawDegrees: setTo(float64(i%2 + 1))})
		require.NoError(t, err)
	}
	var kept []int32
	require.NoError(t, api.RDB.DB(ctx).Model(&LocalFrameRevision{}).Order("local_frame_id, revision").Pluck("revision", &kept).Error)
	require.Len(t, kept, maxLocalFrameRevisions+1, "and the other frame's one")
	require.Equal(t, []int32{1, 3, maxLocalFrameRevisions + 2}, []int32{kept[0], kept[1], kept[len(kept)-1]})
}
