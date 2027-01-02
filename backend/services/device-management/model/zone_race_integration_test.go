// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type zoneRace struct {
	f        *pgFixture
	ctx      context.Context
	req      *GeoFenceCreateRequest
	approval *ZoneConfirmation
}

func newZoneRace(t *testing.T) zoneRace {
	t.Helper()
	f := newPgFixture(t)
	f.api.Zones3D = true
	ctx := core.WithTenant(ruleActionClaims(auth.LocationRead, auth.CommandWrite), f.tenant)
	c, _ := auth.ClaimsFromContext(ctx)
	c.Tenant, c.Username, c.SessionID = f.tenant, "operator", "session"
	c.Amr, c.MfaTime = auth.AmrPasswordOTP(), jwt.NewNumericDate(time.Now())
	frame, err := f.api.CreateLocalFrame(ctx, &LocalFrameCreateRequest{Token: "bay"})
	require.NoError(t, err)
	raw := strings.Replace(testPrism, `"revision":3`, `"revision":1`, 1)
	doc, _, err := canonicalizeZone(raw, frame)
	require.NoError(t, err)
	seedProfileWithRule(t, f.api, ctx, "p", "r", true)
	return zoneRace{f, ctx, &GeoFenceCreateRequest{Token: "yard", Geometry: raw}, &ZoneConfirmation{
		FenceToken: "yard", GeometryDigest: GeoFenceGeometryHash([]byte(doc)),
		FrameToken: "bay", FrameId: fmt.Sprint(frame.ID), FrameRevision: 1,
	}}
}

func (z zoneRace) create(api *Api) error {
	_, err := api.CreateGeoFence(WithZoneConfirmation(z.ctx, z.approval), z.req)
	return err
}

// race runs first and, once it has written table and before it commits, starts
// second on a session that defaults to repeatable read. second must wait for
// the active-rules lock and then see what first committed.
func (z zoneRace) race(t *testing.T, table string, first, second func(*Api) error) error {
	t.Helper()
	sys := z.f.mgr.Database.WithContext(core.WithSystemContext(z.ctx))
	creates := z.f.mgr.Database.Callback().Create()
	done := make(chan error, 1)
	ran := false
	require.NoError(t, creates.After("gorm:create").Register("test:zone_race", func(tx *gorm.DB) {
		if ran || tx.Statement.Table != table || tx.Error != nil {
			return
		}
		ran = true
		writer := backendPID(t, tx)
		go func() {
			done <- z.f.mgr.Database.Connection(func(conn *gorm.DB) error {
				if err := conn.Exec("SET default_transaction_isolation = 'repeatable read'").Error; err != nil {
					return err
				}
				defer conn.Exec("RESET default_transaction_isolation")
				api := NewApi(&rdb.RdbManager{Database: conn})
				api.Zones3D = true
				return second(api)
			})
		}()
		waitForRowWaiter(t, sys, done, "second writer", writer, "%pg_advisory_xact_lock%")
	}))
	t.Cleanup(func() { _ = creates.Remove("test:zone_race") })
	require.NoError(t, first(z.f.api))
	require.True(t, ran, "%s was never written", table)
	return <-done
}

// A command rule and a zone it names are never both live, whichever commits first.
func TestZoneRuleRacePostgres(t *testing.T) {
	const expr = `geo.inFence("yard")`
	publish := func(z zoneRace) func(*Api) error {
		return func(api *Api) error {
			_, err := api.PublishDeviceProfile(z.ctx, "p", nil, nil, "publisher")
			return err
		}
	}
	// commandDraft publishes nothing: the live version stays the alarm-only seed.
	commandDraft := func(t *testing.T, z zoneRace) {
		def := fmt.Sprintf(`{"name":"test","type":"threshold","severity":"major","when":{"cel":%q},"actions":[{"type":"sendCommand","sendCommand":{"command":"stop"}}]}`, expr)
		_, err := z.f.api.UpdateDetectionRule(z.ctx, "r", &DetectionRuleUpdateRequest{Definition: dcgraphql.OptionalStringOf(def)})
		require.NoError(t, err)
	}
	t.Run("zone then publish", func(t *testing.T) {
		z := newZoneRace(t)
		commandDraft(t, z)
		require.ErrorIs(t, z.race(t, "geo_fences", z.create, publish(z)), errZoneAction)
	})
	t.Run("publish then zone", func(t *testing.T) {
		z := newZoneRace(t)
		commandDraft(t, z)
		require.ErrorIs(t, z.race(t, "device_profile_versions", publish(z), z.create), errZoneAction)
		require.Zero(t, z.f.count(&GeoFence{}))
	})
	t.Run("zone then rollback", func(t *testing.T) {
		z := newZoneRace(t)
		command, err := publishZoneRule(z.f.api, z.ctx, expr, "sendCommand")
		require.NoError(t, err)
		_, err = publishZoneRule(z.f.api, z.ctx, expr, "raiseAlarm")
		require.NoError(t, err)
		require.ErrorIs(t, z.race(t, "geo_fences", z.create, func(api *Api) error {
			_, err := api.RollbackDeviceProfile(z.ctx, "p", command.Version)
			return err
		}), errZoneAction)
	})
}
