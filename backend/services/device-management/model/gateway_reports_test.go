// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/ota"
)

const childSync = `{"v":1,"kind":"sync","config":{"haveRevision":0}}`

func gatewayConfigFixture(t *testing.T) (*Api, context.Context, string, string) {
	t.Helper()
	api, ctx := configTestApi(t)
	seedConfiguredDevice(t, api, ctx, []ConfigurationKey{{Key: "mode", ValueType: "STRING"}})
	rev := mintOne(t, api, ctx)
	for _, token := range []string{"a", "b", "other"} {
		_, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: token, DeviceTypeToken: "sensor"})
		require.NoError(t, err)
	}
	db := api.RDB.DB(core.WithSystemContext(ctx))
	for range 2 {
		require.NoError(t, schema.GatewayBindingsSchema.Migrate(db))
	}
	_, err := api.AssignDeviceGateway(ctx, "dev", "a")
	require.NoError(t, err)
	body, err := json.Marshal(ota.ConfigStatusReport{V: 1, Kind: ota.KindConfigStatus, Revision: rev.Revision, Digest: rev.Digest, Status: ota.ConfigApplied})
	require.NoError(t, err)
	return api, ctx, messaging.GatewayReportsSubject("i", "acme", "a", "dev"), string(body)
}

func gatewayFrame(t *testing.T, assignment, report string) []byte {
	t.Helper()
	if assignment == "" {
		assignment = "open"
	}
	wire, err := ota.EncodeGatewayReport(ota.GatewayConfigRoute{SessionID: "live", AssignmentID: assignment}, []byte(report))
	require.NoError(t, err)
	return wire
}

func TestGatewayLegacyOpeningRefused(t *testing.T) {
	api, ctx, subject, _ := gatewayConfigFixture(t)
	wire, err := ota.EncodeGatewayReport(ota.GatewayConfigRoute{SessionID: "legacy"}, []byte(childSync))
	require.NoError(t, err)
	_, err = api.HandleGatewayReport(ctx, "i", subject, wire)
	require.ErrorIs(t, err, ErrGatewayBinding)
}

func TestGatewayRenewal(t *testing.T) {
	for _, change := range []string{"recreate", "roundtrip", "unchanged"} {
		t.Run(change, func(t *testing.T) {
			clock := fakeSyncClock(t)
			api, ctx, subject, _ := gatewayConfigFixture(t)
			send := func(route ota.GatewayConfigRoute) (ota.GatewayConfigRoute, error) {
				wire, err := ota.EncodeGatewayReport(route, []byte(childSync))
				require.NoError(t, err)
				return api.HandleGatewayReport(ctx, "i", subject, wire)
			}
			old, err := send(ota.GatewayConfigRoute{SessionID: "first", AssignmentID: "open"})
			require.NoError(t, err)
			_, err = send(old)
			require.NoError(t, err)
			switch change {
			case "recreate":
				// Exercise the delete and insert triggers after token reuse is allowed.
				dev := deviceOf(t, api, ctx, "dev")
				db := api.RDB.DB(ctx)
				require.NoError(t, db.Unscoped().Delete(dev).Error)
				next, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "dev", DeviceTypeToken: "sensor"})
				require.NoError(t, err)
				require.NotEqual(t, dev.ID, next.ID)
				_, err = api.AssignDeviceGateway(ctx, "dev", "a")
				require.NoError(t, err)
				var binding gatewayBinding
				require.NoError(t, db.Where("device_id = ?", next.ID).Take(&binding).Error)
				require.EqualValues(t, 1, binding.Generation)
			case "roundtrip":
				for _, gateway := range []string{"b", "a"} {
					_, err = api.AssignDeviceGateway(ctx, "dev", gateway)
					require.NoError(t, err)
				}
			}
			clock.advance(2 * time.Hour)
			request := ota.GatewayConfigRoute{SessionID: "next", AssignmentID: "renew_" + old.AssignmentID}
			next, err := send(request)
			if change != "unchanged" {
				require.ErrorIs(t, err, ErrGatewayBinding)
				request.AssignmentID = "open" // only a new child publication can start over
				next, err = send(request)
			}
			require.NoError(t, err)
			require.NotEqual(t, old.AssignmentID, next.AssignmentID)
			_, err = send(next)
			require.NoError(t, err)
		})
	}
}

func TestGatewayBindingGeneration(t *testing.T) {
	api, ctx, subject, status := gatewayConfigFixture(t)
	db := api.RDB.DB(ctx)
	dev := deviceOf(t, api, ctx, "dev")
	a, b := deviceOf(t, api, ctx, "a"), deviceOf(t, api, ctx, "b")
	for _, next := range []any{b.ID, nil} {
		route, err := api.HandleGatewayReport(ctx, "i", subject, gatewayFrame(t, "", childSync))
		require.NoError(t, err)
		require.NotEmpty(t, route.AssignmentID)
		// Old-pod SQL, with no knowledge of bindings, including a round trip.
		for _, id := range []any{next, a.ID} {
			require.NoError(t, db.Model(&Device{}).Where("id = ?", dev.ID).UpdateColumn("gateway_id", id).Error)
		}
		for _, body := range []string{status, childSync} {
			_, err = api.HandleGatewayReport(ctx, "i", subject, gatewayFrame(t, route.AssignmentID, body))
			require.ErrorIs(t, err, ErrGatewayBinding)
		}
	}
	require.Nil(t, reportedState(t, api, ctx))
}

func TestGatewaySubjectChild(t *testing.T) {
	api, ctx, subject, status := gatewayConfigFixture(t)
	_, err := api.AssignDeviceGateway(ctx, "other", "a")
	require.NoError(t, err)
	// Even a payload ID that names a real second child has no routing authority.
	const sync = `{"v":1,"kind":"sync","syncId":"other","config":{"haveRevision":0}}`
	route, err := api.HandleGatewayReport(ctx, "i", subject, gatewayFrame(t, "", sync))
	require.NoError(t, err)
	var bound gatewayBinding
	require.NoError(t, api.RDB.DB(ctx).Where("assignment_id = ?", route.AssignmentID).Take(&bound).Error)
	require.Equal(t, "dev", bound.DeviceToken)
	wire := gatewayFrame(t, route.AssignmentID, status)
	other := messaging.GatewayReportsSubject("i", "acme", "a", "other")
	_, err = api.HandleGatewayReport(ctx, "i", other, wire)
	require.ErrorIs(t, err, ErrGatewayBinding)
	_, err = api.HandleGatewayReport(ctx, "i", messaging.GatewayReportsSubject("i", "else", "a", "dev"), wire)
	require.Error(t, err)
	require.Nil(t, reportedState(t, api, ctx))
	_, err = api.HandleGatewayReport(ctx, "i", subject, wire)
	require.NoError(t, err)
}

func TestGatewaySibling(t *testing.T) {
	api, ctx, subject, status := gatewayConfigFixture(t)
	route, err := api.HandleGatewayReport(ctx, "i", subject, gatewayFrame(t, "", childSync))
	require.NoError(t, err)
	sibling := messaging.GatewayReportsSubject("i", "acme", "b", "dev")
	for _, wire := range [][]byte{gatewayFrame(t, "", childSync), gatewayFrame(t, route.AssignmentID, status)} {
		_, err := api.HandleGatewayReport(ctx, "i", sibling, wire)
		require.ErrorIs(t, err, ErrGatewayBinding)
	}
	require.Nil(t, reportedState(t, api, ctx))
}

func TestGatewayDisabledAtCommit(t *testing.T) {
	for _, token := range []string{"a", "dev"} {
		for _, kind := range []string{"status", "sync"} {
			t.Run(token+"/"+kind, func(t *testing.T) {
				api, ctx, subject, status := gatewayConfigFixture(t)
				route, err := api.HandleGatewayReport(ctx, "i", subject, gatewayFrame(t, "", childSync))
				require.NoError(t, err)
				// Disable after token resolution, just before the first locked read.
				hit := false
				require.NoError(t, api.RDB.DB(ctx).Callback().Query().Before("gorm:query").Register("disable", func(tx *gorm.DB) {
					if _, locked := tx.Statement.Clauses["FOR"]; locked && !hit {
						hit = true
						tx.AddError(tx.Session(&gorm.Session{NewDB: true}).Model(&Device{}).Where("token = ?", token).UpdateColumn("disabled_at", time.Now()).Error)
					}
				}))
				if kind == "sync" {
					status = childSync
				}
				_, err = api.HandleGatewayReport(ctx, "i", subject, gatewayFrame(t, route.AssignmentID, status))
				require.True(t, hit)
				require.Equal(t, ReportRejectedDeviceDisabled, refusalReason(err))
				require.Nil(t, reportedState(t, api, ctx))
			})
		}
	}
}

func TestGatewaySessionAndExpiry(t *testing.T) {
	clock := fakeSyncClock(t)
	api, ctx, subject, status := gatewayConfigFixture(t)
	route, err := api.HandleGatewayReport(ctx, "i", subject, gatewayFrame(t, "", childSync))
	require.NoError(t, err)
	bad := route
	bad.SessionID = "restarted"
	wire, err := ota.EncodeGatewayReport(bad, []byte(status))
	require.NoError(t, err)
	_, err = api.HandleGatewayReport(ctx, "i", subject, wire)
	require.ErrorIs(t, err, ErrGatewayBinding)
	clock.advance(time.Minute)
	_, err = api.HandleGatewayReport(ctx, "i", subject, gatewayFrame(t, route.AssignmentID, status))
	require.ErrorIs(t, err, ErrGatewayBinding)
	require.Nil(t, reportedState(t, api, ctx))
}

func TestGatewayBoundReports(t *testing.T) {
	api, ctx, subject, status := gatewayConfigFixture(t)
	pub := &recordingDesired{}
	api.DeviceDesiredPublisher = pub
	route, err := api.HandleGatewayReport(ctx, "i", subject, gatewayFrame(t, "", childSync))
	require.NoError(t, err)
	require.Nil(t, reportedState(t, api, ctx))
	_, err = api.HandleGatewayReport(ctx, "i", subject, gatewayFrame(t, route.AssignmentID, childSync))
	require.NoError(t, err)
	require.True(t, reportedState(t, api, ctx).LastSyncAt.Valid)
	require.Empty(t, pub.snapshot())
	var bound gatewayBinding
	require.NoError(t, api.RDB.DB(ctx).Take(&bound).Error)
	require.True(t, bound.Confirmed)
	wire := gatewayFrame(t, route.AssignmentID, status)
	_, err = api.HandleGatewayReport(ctx, "i", subject, wire)
	require.NoError(t, err)
	state := reportedState(t, api, ctx)
	require.Equal(t, string(ConfigurationApplied), state.ReportedStatus.String)
	_, err = api.HandleGatewayReport(ctx, "i", subject, wire)
	require.NoError(t, err)
	require.Equal(t, state.ReportedAt, reportedState(t, api, ctx).ReportedAt)
	var late ota.ConfigStatusReport
	require.NoError(t, json.Unmarshal([]byte(status), &late))
	late.Status = ota.ConfigReceived
	body, err := json.Marshal(late)
	require.NoError(t, err)
	_, err = api.HandleGatewayReport(ctx, "i", subject, gatewayFrame(t, route.AssignmentID, string(body)))
	require.Equal(t, ReportRejectedStale, refusalReason(err))
	require.False(t, readConfig(t, api, ctx).Pending)
}
