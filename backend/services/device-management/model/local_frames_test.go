// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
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
	require.NoError(t, api.RDB.DB(ctx).AutoMigrate(&LocalFrame{}, &LocalFrameRevision{}))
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
