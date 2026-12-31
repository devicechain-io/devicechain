// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

func zoneWriteFixture(t *testing.T) (*Api, context.Context, *GeoFenceCreateRequest, *ZoneConfirmation) {
	t.Helper()
	api := newPublishEmitTestApi(t)
	require.NoError(t, api.RDB.Database.AutoMigrate(&GeoFence{}, &GeoFenceSetVersion{}, &GeoFenceGeometryBlob{}, &Area{}, &LocalFrame{}, &LocalFrameRevision{}, &Building{}))
	api.Zones3D = true
	ctx := ruleActionClaims(auth.LocationRead, auth.CommandWrite)
	c, _ := auth.ClaimsFromContext(ctx)
	c.Username, c.SessionID = "operator", "session"
	c.Amr, c.MfaTime = auth.AmrPasswordOTP(), jwt.NewNumericDate(time.Now())
	frame, err := api.CreateLocalFrame(ctx, &LocalFrameCreateRequest{Token: "bay"})
	require.NoError(t, err)
	raw := strings.Replace(testPrism, `"revision":3`, `"revision":1`, 1)
	doc, _, err := canonicalizeZone(raw, frame)
	require.NoError(t, err)
	return api, ctx, &GeoFenceCreateRequest{Token: "yard", Geometry: raw}, &ZoneConfirmation{
		FenceToken: "yard", GeometryDigest: GeoFenceGeometryHash([]byte(doc)),
		FrameToken: "bay", FrameId: fmt.Sprint(frame.ID), FrameRevision: 1,
	}
}

func TestZoneRecreatedFrame(t *testing.T) {
	api, ctx, req, approval := zoneWriteFixture(t)
	_, err := api.DeleteLocalFrame(ctx, "bay")
	require.NoError(t, err)
	next, err := api.CreateLocalFrame(ctx, &LocalFrameCreateRequest{Token: "bay"})
	require.NoError(t, err)
	require.NotEqual(t, approval.FrameId, fmt.Sprint(next.ID))
	_, err = api.CreateGeoFence(WithZoneConfirmation(ctx, approval), req)
	require.Error(t, err)
	approval.FrameId = fmt.Sprint(next.ID)
	_, err = api.CreateGeoFence(WithZoneConfirmation(ctx, approval), req)
	require.NoError(t, err)
}

func TestZoneAgentSession(t *testing.T) {
	api, ctx, req, approval := zoneWriteFixture(t)
	c, _ := auth.ClaimsFromContext(ctx)
	c.ClientId = "agent"
	_, err := api.CreateGeoFence(WithZoneConfirmation(ctx, approval), req)
	require.ErrorIs(t, err, auth.ErrForbidden)
}

func TestZoneConfirmation(t *testing.T) {
	api, ctx, req, approval := zoneWriteFixture(t)
	c, _ := auth.ClaimsFromContext(ctx)
	for name, alter := range map[string]func(*auth.Claims, *ZoneConfirmation){
		"service":  func(c *auth.Claims, _ *ZoneConfirmation) { c.TokenType = auth.TokenTypeService },
		"board":    func(c *auth.Claims, _ *ZoneConfirmation) { c.Subject = auth.ServiceAccountSubjectPrefix + "board" },
		"session":  func(c *auth.Claims, _ *ZoneConfirmation) { c.SessionID = "" },
		"location": func(c *auth.Claims, _ *ZoneConfirmation) { c.Authorities = []string{string(auth.DeviceWrite)} },
		"write":    func(c *auth.Claims, _ *ZoneConfirmation) { c.Authorities = []string{string(auth.LocationRead)} },
		"expired":  func(c *auth.Claims, _ *ZoneConfirmation) { c.MfaTime = jwt.NewNumericDate(time.Now().Add(-time.Hour)) },
		"token":    func(_ *auth.Claims, a *ZoneConfirmation) { a.FenceToken = "wrong" },
		"digest": func(_ *auth.Claims, a *ZoneConfirmation) {
			a.GeometryDigest = GeoFenceGeometryHash([]byte(req.Geometry))
		},
		"revision": func(_ *auth.Claims, a *ZoneConfirmation) { a.FrameRevision++ },
		"frame":    func(_ *auth.Claims, a *ZoneConfirmation) { a.FrameToken = "other" },
	} {
		claims, a := *c, *approval
		alter(&claims, &a)
		_, err := api.CreateGeoFence(WithZoneConfirmation(auth.WithClaims(ctx, &claims), &a), req)
		require.Error(t, err, name)
	}
	_, err := api.CreateGeoFence(WithZoneConfirmation(ctx, approval), req)
	require.NoError(t, err)
}

func TestZoneFenceSetVersion(t *testing.T) {
	api, ctx, req, approval := zoneWriteFixture(t)
	_, err := api.CreateGeoFence(ctx, &GeoFenceCreateRequest{Token: "yard", Geometry: yardGeometry})
	require.NoError(t, err)
	edit := &GeoFenceUpdateRequest{Geometry: dcgraphql.OptionalStringOf(req.Geometry)}
	_, err = api.UpdateGeoFence(ctx, "yard", edit)
	require.Error(t, err)
	ctx = WithZoneConfirmation(ctx, approval)
	_, err = api.UpdateGeoFence(ctx, "yard", edit)
	require.ErrorContains(t, err, "fence-set version")
	approval.FenceSetVersion = 1
	f, err := api.UpdateGeoFence(ctx, "yard", edit)
	require.NoError(t, err)
	require.Equal(t, approval.GeometryDigest, GeoFenceGeometryHash(f.Geometry))
	approval.FenceSetVersion = 2
	api.Zones3D = false
	_, err = api.UpdateGeoFence(ctx, "yard", edit)
	require.Error(t, err)
	_, err = api.UpdateGeoFence(ctx, "yard", &GeoFenceUpdateRequest{Name: dcgraphql.OptionalStringOf("new")})
	require.Error(t, err)
	deleted, err := api.DeleteGeoFence(ctx, "yard")
	require.NoError(t, err)
	require.True(t, deleted)
	snap, err := api.GeoFenceSetSnapshotAt(ctx, 2)
	require.NoError(t, err)
	require.Len(t, snap.Fences, 1)
}

func TestZonePublishedRuleAndRollback(t *testing.T) {
	api, ctx, req, approval := zoneWriteFixture(t)
	seedProfileWithRule(t, api, ctx, "p", "r", true)
	v, err := publishZoneRule(api, ctx, `geo.inFence("yard")`, "sendCommand")
	require.NoError(t, err)
	_, err = api.CreateGeoFence(WithZoneConfirmation(ctx, approval), req)
	require.ErrorContains(t, err, "alarm-only")
	_, err = publishZoneRule(api, ctx, `geo.inFence("yard")`, "raiseAlarm")
	require.NoError(t, err)
	_, err = api.CreateGeoFence(WithZoneConfirmation(ctx, approval), req)
	require.NoError(t, err)
	_, err = api.RollbackDeviceProfile(ctx, "p", v.Version)
	require.ErrorContains(t, err, "alarm-only")
}

func TestZoneCorridorPreview(t *testing.T) {
	api, ctx, req, approval := zoneWriteFixture(t)
	frame := &LocalFrame{Revision: 1}
	frame.Token = "bay"
	req.Geometry = strings.Replace(testCorridor, `"revision":3`, `"revision":1`, 1)
	doc, _, err := canonicalizeZone(req.Geometry, frame)
	require.NoError(t, err)
	approval.GeometryDigest = GeoFenceGeometryHash([]byte(doc))
	for _, setting := range []string{"", "false", "yes", "true"} {
		err = api.ConfigureZones3D(func(key string) string {
			require.Equal(t, "DC_ZONES_3D_PREVIEW", key)
			return setting
		})
		if setting == "yes" {
			require.Error(t, err)
			continue
		}
		f, err := api.CreateGeoFence(WithZoneConfirmation(ctx, approval), req)
		if setting != "true" {
			require.NotContains(t, api.GeoFenceKinds(), GeoFenceKindCorridor3D)
			require.Error(t, err)
			continue
		}
		require.NoError(t, err)
		require.Contains(t, api.GeoFenceKinds(), GeoFenceKindPrism3D)
		require.JSONEq(t, doc, string(f.Geometry))
	}
}

// The rule that forbids the zone is in the seventeenth profile, on the second page.
func TestZoneManyProfiles(t *testing.T) {
	api, ctx, req, approval := zoneWriteFixture(t)
	for i := range 16 {
		token := fmt.Sprintf("a%d", i)
		seedProfileWithRule(t, api, ctx, token, "r-"+token, true)
		_, err := api.PublishDeviceProfile(ctx, token, nil, nil, "publisher")
		require.NoError(t, err)
	}
	seedProfileWithRule(t, api, ctx, "p", "r", true)
	_, err := publishZoneRule(api, ctx, `geo.inFence("yard")`, "sendCommand")
	require.NoError(t, err)
	_, err = api.CreateGeoFence(WithZoneConfirmation(ctx, approval), req)
	require.ErrorIs(t, err, errZoneAction)
	_, err = publishZoneRule(api, ctx, `geo.inFence("yard")`, "raiseAlarm")
	require.NoError(t, err)
	_, err = api.CreateGeoFence(WithZoneConfirmation(ctx, approval), req)
	require.NoError(t, err)
}

// A stored zone keeps its own placement, so what happens to the frame later
// blocks neither a rename nor a change to a polygon. A new zone still needs it.
func TestZoneEditAfterFrameChange(t *testing.T) {
	for name, change := range map[string]func(*Api, context.Context) error{
		"moved": func(api *Api, ctx context.Context) error {
			_, err := api.UpdateLocalFrame(ctx, "bay", &LocalFrameUpdateRequest{Latitude: setTo(48)})
			return err
		},
		"deleted": func(api *Api, ctx context.Context) error {
			_, err := api.DeleteLocalFrame(ctx, "bay")
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			api, ctx, req, approval := zoneWriteFixture(t)
			ctx = WithZoneConfirmation(ctx, approval)
			_, err := api.CreateGeoFence(ctx, req)
			require.NoError(t, err)
			require.NoError(t, change(api, ctx))
			approval.FenceSetVersion = 1
			_, err = api.UpdateGeoFence(ctx, "yard", &GeoFenceUpdateRequest{Geometry: dcgraphql.OptionalStringOf(req.Geometry)})
			require.Error(t, err)
			rename := &GeoFenceUpdateRequest{Name: dcgraphql.OptionalStringOf("new")}
			approval.FrameRevision = 2
			_, err = api.UpdateGeoFence(ctx, "yard", rename)
			require.ErrorContains(t, err, "confirmed frame")
			approval.FrameRevision = 1
			f, err := api.UpdateGeoFence(ctx, "yard", rename)
			require.NoError(t, err)
			require.Equal(t, "new", f.Name.String)
			require.Equal(t, approval.GeometryDigest, GeoFenceGeometryHash(f.Geometry))

			polygon := &GeoFenceUpdateRequest{Geometry: dcgraphql.OptionalStringOf(yardGeometry)}
			_, err = api.UpdateGeoFence(ctx, "yard", polygon)
			require.ErrorContains(t, err, "geometry digest")
			canonical, _, err := validateGeoFenceGeometry(yardGeometry)
			require.NoError(t, err)
			approval.GeometryDigest = GeoFenceGeometryHash([]byte(canonical))
			f, err = api.UpdateGeoFence(ctx, "yard", polygon)
			require.NoError(t, err)
			require.Equal(t, GeoFenceKindPolygon2D, f.Kind())
		})
	}
}
