// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// confirmed is what a client does with a review: it sends the values back.
func confirmed(fence string, r *ZoneReview) *ZoneConfirmation {
	a := &ZoneConfirmation{FenceToken: fence, GeometryDigest: r.GeometryDigest, FrameToken: r.FrameToken,
		FrameRevision: r.FrameRevision, FenceSetVersion: r.FenceSetVersion}
	if r.FrameId != nil {
		a.FrameId = *r.FrameId
	}
	return a
}

// The real writes take what a review returned, for a new zone, a new shape and a rename.
func TestReviewZoneRoundTrip(t *testing.T) {
	api, ctx, req, _ := zoneWriteFixture(t)
	r, err := api.ReviewZone(ctx, "yard", &req.Geometry)
	require.NoError(t, err)
	require.NotNil(t, r.FrameId)
	require.Zero(t, r.FenceSetVersion)
	f, err := api.CreateGeoFence(WithZoneConfirmation(ctx, confirmed("yard", r)), req)
	require.NoError(t, err)
	require.JSONEq(t, r.Geometry, string(f.Geometry))

	taller := strings.Replace(req.Geometry, `"maxZ":`, `"maxZ":1`, 1)
	r, err = api.ReviewZone(ctx, "yard", &taller)
	require.NoError(t, err)
	require.Equal(t, int32(1), r.FenceSetVersion)
	_, err = api.UpdateGeoFence(WithZoneConfirmation(ctx, confirmed("yard", r)), "yard",
		&GeoFenceUpdateRequest{Geometry: dcgraphql.OptionalStringOf(taller)})
	require.NoError(t, err)

	// A stored zone outlives its frame, and its review says there is no live frame to name.
	_, err = api.DeleteLocalFrame(ctx, "bay")
	require.NoError(t, err)
	stored, err := api.ReviewZone(ctx, "yard", nil)
	require.NoError(t, err)
	require.Nil(t, stored.FrameId)
	require.Equal(t, r.GeometryDigest, stored.GeometryDigest)
	f, err = api.UpdateGeoFence(WithZoneConfirmation(ctx, confirmed("yard", stored)), "yard",
		&GeoFenceUpdateRequest{Name: dcgraphql.OptionalStringOf("Loading bay")})
	require.NoError(t, err)
	require.Equal(t, "Loading bay", f.Name.String)
}

// A review is for one shape in one placement of the frame.
func TestReviewZoneGoesStale(t *testing.T) {
	api, ctx, req, _ := zoneWriteFixture(t)
	r, err := api.ReviewZone(ctx, "yard", &req.Geometry)
	require.NoError(t, err)
	other := *req
	other.Geometry = strings.Replace(req.Geometry, `"maxZ":`, `"maxZ":1`, 1)
	_, err = api.CreateGeoFence(WithZoneConfirmation(ctx, confirmed("yard", r)), &other)
	require.ErrorContains(t, err, "geometry digest")

	_, err = api.UpdateLocalFrame(ctx, "bay", &LocalFrameUpdateRequest{Latitude: setTo(48)})
	require.NoError(t, err)
	_, err = api.CreateGeoFence(WithZoneConfirmation(ctx, confirmed("yard", r)), req)
	require.ErrorContains(t, err, "confirmed frame")
	_, err = api.ReviewZone(ctx, "yard", &req.Geometry)
	require.ErrorContains(t, err, "different frame or revision")
}

func TestReviewZoneRefusals(t *testing.T) {
	api, ctx, req, approval := zoneWriteFixture(t)
	_, err := api.CreateGeoFence(WithZoneConfirmation(ctx, approval), req)
	require.NoError(t, err)
	c, _ := auth.ClaimsFromContext(ctx)
	for name, alter := range map[string]func(*auth.Claims){
		"service":  func(c *auth.Claims) { c.TokenType = auth.TokenTypeService },
		"agent":    func(c *auth.Claims) { c.ClientId = "agent" },
		"session":  func(c *auth.Claims) { c.SessionID = "" },
		"location": func(c *auth.Claims) { c.Authorities = []string{string(auth.DeviceWrite)} },
		"write":    func(c *auth.Claims) { c.Authorities = []string{string(auth.LocationRead)} },
		"scoped":   func(c *auth.Claims) { c.ScopeAnchors = []string{"customer:acme"} },
	} {
		claims := *c
		alter(&claims)
		as := auth.WithClaims(ctx, &claims)
		_, err := api.ReviewZone(as, "yard", nil)
		require.ErrorIs(t, err, auth.ErrForbidden, name)
		_, write := api.UpdateGeoFence(WithZoneConfirmation(as, approval), "yard", &GeoFenceUpdateRequest{Name: dcgraphql.OptionalStringOf("x")})
		require.ErrorIs(t, write, auth.ErrForbidden, "%s: the write", name)
	}

	// The same person in another tenant finds neither the fence nor the frame.
	claims := *c
	claims.Tenant = "elsewhere"
	there := auth.WithClaims(core.WithTenant(context.WithoutCancel(ctx), "elsewhere"), &claims)
	_, err = api.ReviewZone(there, "yard", nil)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = api.ReviewZone(there, "yard", &req.Geometry)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)

	polygon := yardGeometry
	_, err = api.ReviewZone(ctx, "yard", &polygon)
	require.Error(t, err)
	api.Zones3D = false
	_, err = api.ReviewZone(ctx, "yard", nil)
	require.ErrorContains(t, err, "zones Preview")
}
