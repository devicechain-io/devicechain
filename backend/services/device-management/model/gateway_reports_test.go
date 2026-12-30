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
	"gorm.io/gorm/clause"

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
	replies := recordGatewayReplies(t, api)
	wire, err := ota.EncodeGatewayReport(ota.GatewayConfigRoute{SessionID: "legacy"}, []byte(childSync))
	require.NoError(t, err)
	_, err = api.HandleGatewayReport(ctx, "i", subject, wire)
	require.ErrorIs(t, err, ErrGatewayBinding)
	require.Empty(t, *replies)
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
			replies := recordGatewayReplies(t, api)
			request := ota.GatewayConfigRoute{SessionID: "next", AssignmentID: "renew_" + old.AssignmentID}
			next, err := send(request)
			if change != "unchanged" {
				require.ErrorIs(t, err, ErrGatewayBinding)
				require.Empty(t, *replies)
				request.AssignmentID = "open" // only a new child publication can start over
				next, err = send(request)
			}
			require.NoError(t, err)
			require.NotEqual(t, old.AssignmentID, next.AssignmentID)
			again, err := send(request)
			require.NoError(t, err)
			require.Equal(t, next, again)
			_, err = send(next)
			require.NoError(t, err)
			require.Len(t, *replies, 3)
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
	_, err = api.HandleGatewayReport(ctx, "i", subject, gatewayFrame(t, route.AssignmentID, sync))
	require.NoError(t, err)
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
	bound := gatewayFrame(t, route.AssignmentID, childSync)
	_, err = api.HandleGatewayReport(ctx, "i", subject, bound)
	require.NoError(t, err)
	bad := route
	bad.SessionID = "restarted"
	wire, err := ota.EncodeGatewayReport(bad, []byte(status))
	require.NoError(t, err)
	_, err = api.HandleGatewayReport(ctx, "i", subject, wire)
	require.ErrorIs(t, err, ErrGatewayBinding)
	clock.advance(2 * time.Hour)
	_, err = api.HandleGatewayReport(ctx, "i", subject, bound)
	require.ErrorIs(t, err, ErrGatewayBinding)
	push := gatewayReport{route: route, gatewayID: deviceOf(t, api, ctx, "a").ID, delivery: true}
	require.ErrorIs(t, push.bind(api.RDB.DB(ctx), deviceOf(t, api, ctx, "dev"), false), ErrGatewayBinding)
	require.Nil(t, reportedState(t, api, ctx))

	_, err = api.HandleGatewayReport(ctx, "i", subject, gatewayFrame(t, route.AssignmentID, status))
	require.NoError(t, err)
	require.Equal(t, string(ConfigurationApplied), reportedState(t, api, ctx).ReportedStatus.String)
}

func TestGatewayExpiredStatusAfterTakeover(t *testing.T) {
	for _, change := range []string{"roundtrip", "direct", "unconfirmed", "rebound"} {
		t.Run(change, func(t *testing.T) {
			clock := fakeSyncClock(t)
			api, ctx, subject, status := gatewayConfigFixture(t)
			route, err := api.HandleGatewayReport(ctx, "i", subject, gatewayFrame(t, "", childSync))
			require.NoError(t, err)
			if change != "unconfirmed" {
				_, err = api.HandleGatewayReport(ctx, "i", subject, gatewayFrame(t, route.AssignmentID, childSync))
				require.NoError(t, err)
			}
			clock.advance(2 * time.Hour)
			switch change {
			case "direct":
				api.GatewayDesiredInstance = "i"
				_, err = api.SyncDeviceConfiguration(ctx, "dev", 0)
				require.NoError(t, err)
			case "rebound": // another session replaced the expired assignment
				open, err := ota.EncodeGatewayReport(ota.GatewayConfigRoute{SessionID: "next", AssignmentID: ota.GatewayConfigOpen}, []byte(childSync))
				require.NoError(t, err)
				_, err = api.HandleGatewayReport(ctx, "i", subject, open)
				require.NoError(t, err)
			case "roundtrip":
				for _, token := range []string{"b", "a"} {
					_, err = api.AssignDeviceGateway(ctx, "dev", token)
					require.NoError(t, err)
				}
			}
			_, err = api.HandleGatewayReport(ctx, "i", subject, gatewayFrame(t, route.AssignmentID, status))
			require.ErrorIs(t, err, ErrGatewayBinding)
			if state := reportedState(t, api, ctx); state != nil {
				require.False(t, state.ReportedStatus.Valid)
			}
		})
	}
}

// With the preview off, a direct sync looks at gateway bindings only for a device that has a gateway.
func TestGatewayDirectSyncStatements(t *testing.T) {
	api, ctx, _, _ := gatewayConfigFixture(t)
	bindings := 0
	require.NoError(t, api.RDB.DB(ctx).Callback().Update().Before("gorm:update").Register("binding_update", func(tx *gorm.DB) {
		if tx.Statement.Table == "gateway_bindings" {
			bindings++
		}
	}))
	require.NoError(t, api.RDB.DB(ctx).Callback().Query().Before("gorm:query").Register("binding_query", func(tx *gorm.DB) {
		if tx.Statement.Table == "gateway_bindings" {
			bindings++
		}
	}))
	_, err := api.SyncDeviceConfiguration(ctx, "other", 0)
	require.NoError(t, err)
	require.Zero(t, bindings)
	_, err = api.SyncDeviceConfiguration(ctx, "dev", 0)
	require.NoError(t, err)
	require.Equal(t, 1, bindings)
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
	require.Nil(t, reportedState(t, api, ctx), "gateway must not start the direct cooldown")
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

// Replies must be ordinary REPORT frames, even when the document route is closed.
func recordGatewayReplies(t *testing.T, api *Api) *[][]byte {
	t.Helper()
	var replies [][]byte
	api.GatewayReply = func(subject string, body []byte) error {
		require.Equal(t, messaging.GatewayDesiredSubject("i", "acme", "a", "dev"), subject)
		replies = append(replies, body)
		return nil
	}
	return &replies
}

func TestGatewayChallengeReplay(t *testing.T) {
	clock := fakeSyncClock(t)
	api, ctx, subject, status := gatewayConfigFixture(t)
	replies := recordGatewayReplies(t, api)
	first := gatewayFrame(t, "", childSync)
	route, err := api.HandleGatewayReport(ctx, "i", subject, first)
	require.NoError(t, err)
	bound := gatewayFrame(t, route.AssignmentID, childSync)
	clock.advance(59 * time.Minute)
	_, err = api.HandleGatewayReport(ctx, "i", subject, bound)
	require.NoError(t, err)
	again, err := api.HandleGatewayReport(ctx, "i", subject, first)
	require.NoError(t, err)
	require.Equal(t, route, again)
	_, err = api.HandleGatewayReport(ctx, "i", subject, gatewayFrame(t, route.AssignmentID, status))
	require.NoError(t, err, "retry lost confirmation")
	require.Len(t, *replies, 4)
	require.Equal(t, (*replies)[0], (*replies)[2])
	require.Equal(t, bound, (*replies)[1])
	require.Equal(t, gatewayFrame(t, route.AssignmentID, status), (*replies)[3])
	got, inner, err := ota.DecodeGatewayReport((*replies)[0])
	require.NoError(t, err)
	require.Equal(t, route, got)
	require.JSONEq(t, `{"v":1,"kind":"sync","syncId":"live","config":{"haveRevision":0}}`, string(inner))
	clock.advance(time.Minute)
	_, err = api.HandleGatewayReport(ctx, "i", subject, bound)
	require.ErrorIs(t, err, ErrGatewayBinding)
	require.Equal(t, 4, len(*replies), "refused sync was echoed")
}

func TestGatewayCooldown(t *testing.T) {
	clock := fakeSyncClock(t)
	api, ctx, subject, _ := gatewayConfigFixture(t)
	replies := recordGatewayReplies(t, api)
	_, err := api.SyncDeviceConfiguration(ctx, "dev", 0)
	require.NoError(t, err)
	route, err := api.HandleGatewayReport(ctx, "i", subject, gatewayFrame(t, "", childSync))
	require.NoError(t, err)
	clock.advance(9 * time.Second)
	for range 2 {
		_, err = api.HandleGatewayReport(ctx, "i", subject, gatewayFrame(t, route.AssignmentID, childSync))
		require.NoError(t, err)
	}
	next, err := ota.EncodeGatewayReport(ota.GatewayConfigRoute{SessionID: "new", AssignmentID: "open"}, []byte(childSync))
	require.NoError(t, err)
	_, err = api.HandleGatewayReport(ctx, "i", subject, next)
	require.ErrorIs(t, err, ErrSyncThrottled)
	require.Len(t, *replies, 3)
	clock.advance(time.Second)
	fresh, err := api.HandleGatewayReport(ctx, "i", subject, next)
	require.NoError(t, err)
	require.NotEqual(t, route.AssignmentID, fresh.AssignmentID)
	_, err = api.SyncDeviceConfiguration(ctx, "dev", 0)
	require.NoError(t, err, "gateway extended direct cooldown")
}

func TestGatewayUnconfirmedStatus(t *testing.T) {
	api, ctx, subject, status := gatewayConfigFixture(t)
	route, err := api.HandleGatewayReport(ctx, "i", subject, gatewayFrame(t, "", childSync))
	require.NoError(t, err)
	replies := recordGatewayReplies(t, api)
	wire := append(gatewayFrame(t, route.AssignmentID, status), '\n')
	_, err = api.HandleGatewayReport(ctx, "i", subject, wire)
	require.ErrorIs(t, err, ErrGatewayBinding)
	require.Nil(t, reportedState(t, api, ctx))
	require.Equal(t, [][]byte{wire}, *replies)
}

func TestGatewayFailedCommitSilent(t *testing.T) {
	api, ctx, subject, status := gatewayConfigFixture(t)
	route, err := api.HandleGatewayReport(ctx, "i", subject, gatewayFrame(t, "", childSync))
	require.NoError(t, err)
	_, err = api.HandleGatewayReport(ctx, "i", subject, gatewayFrame(t, route.AssignmentID, childSync))
	require.NoError(t, err)
	replies := recordGatewayReplies(t, api)
	db := api.RDB.DB(ctx)
	// All statements succeed. Only COMMIT sees the missing parent.
	require.NoError(t, db.Exec(`PRAGMA foreign_keys = ON;
 CREATE TABLE missing (id INTEGER PRIMARY KEY);
 CREATE TABLE deferred_check (id INTEGER REFERENCES missing(id) DEFERRABLE INITIALLY DEFERRED);
 CREATE TRIGGER fail_report AFTER INSERT ON device_configuration_states BEGIN INSERT INTO deferred_check VALUES (1); END;
 CREATE TRIGGER fail_update AFTER UPDATE ON device_configuration_states BEGIN INSERT INTO deferred_check VALUES (1); END;`).Error)
	wire := gatewayFrame(t, route.AssignmentID, status)
	_, err = api.HandleGatewayReport(ctx, "i", subject, wire)
	require.ErrorContains(t, err, "FOREIGN KEY")
	_, err = api.HandleGatewayReport(ctx, "i", subject, wire[:len(wire)-1])
	require.Error(t, err)
	require.Empty(t, *replies)
}

func TestGatewayPreviousSession(t *testing.T) {
	for _, end := range []string{"direct", "move", "expiry", "renew"} {
		t.Run(end, func(t *testing.T) {
			clock := fakeSyncClock(t)
			api, ctx, subject, status := gatewayConfigFixture(t)
			db := api.RDB.DB(ctx)
			send := func(route ota.GatewayConfigRoute, body string) (ota.GatewayConfigRoute, error) {
				wire, err := ota.EncodeGatewayReport(route, []byte(body))
				require.NoError(t, err)
				return api.HandleGatewayReport(ctx, "i", subject, wire)
			}
			open := func(id string) ota.GatewayConfigRoute {
				clock.advance(SyncCooldown)
				route, err := send(ota.GatewayConfigRoute{SessionID: id, AssignmentID: "open"}, childSync)
				require.NoError(t, err)
				return route
			}
			old := open("old")
			_, err := send(old, childSync)
			require.NoError(t, err)
			abandoned := open("abandoned")
			_, err = send(old, status)
			require.NoError(t, err)
			require.Equal(t, string(ConfigurationApplied), reportedState(t, api, ctx).ReportedStatus.String)
			next := open("next")
			_, err = send(abandoned, status)
			require.ErrorIs(t, err, ErrGatewayBinding)
			_, err = send(next, childSync)
			require.NoError(t, err)
			_, err = send(old, status)
			require.NoError(t, err)
			_, err = send(old, childSync)
			require.ErrorIs(t, err, ErrGatewayBinding)
			push := gatewayReport{route: old, gatewayID: deviceOf(t, api, ctx, "a").ID, delivery: true}
			require.ErrorIs(t, push.bind(db, deviceOf(t, api, ctx, "dev"), false), ErrGatewayBinding)

			switch end {
			case "direct":
				api.GatewayDesiredInstance = "i"
				_, err = api.SyncDeviceConfiguration(ctx, "dev", 0)
				require.NoError(t, err)
			case "move":
				for _, token := range []string{"b", "a"} {
					_, err = api.AssignDeviceGateway(ctx, "dev", token)
					require.NoError(t, err)
				}
			case "expiry":
				clock.advance(time.Hour - 2*SyncCooldown)
			case "renew":
				open("third")
				_, err = send(next, status)
				require.NoError(t, err)
			}
			_, err = send(old, status)
			require.ErrorIs(t, err, ErrGatewayBinding)
			if end == "direct" || end == "move" {
				var count int64
				require.NoError(t, db.Model(&gatewayBinding{}).Where("previous_assignment_id IS NOT NULL OR previous_session_id IS NOT NULL OR previous_expires_at IS NOT NULL").Count(&count).Error)
				require.Zero(t, count)
			}
		})
	}
}

func TestGatewayBindingLocks(t *testing.T) {
	api, ctx, subject, status := gatewayConfigFixture(t)
	db := api.RDB.DB(ctx)
	var locks []string
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("binding_lock", func(tx *gorm.DB) {
		if tx.Statement.Table == "gateway_bindings" {
			if lock, ok := tx.Statement.Clauses["FOR"].Expression.(clause.Locking); ok {
				locks = append(locks, lock.Strength)
			}
		}
	}))
	route, err := api.HandleGatewayReport(ctx, "i", subject, gatewayFrame(t, "", childSync))
	require.NoError(t, err)
	for _, body := range []string{childSync, status} {
		_, err = api.HandleGatewayReport(ctx, "i", subject, gatewayFrame(t, route.AssignmentID, body))
		require.NoError(t, err)
	}
	push := gatewayReport{route: route, gatewayID: deviceOf(t, api, ctx, "a").ID, delivery: true}
	require.NoError(t, push.bind(db, deviceOf(t, api, ctx, "dev"), false))
	push.sync = true // delivery triggered by a sync
	require.NoError(t, push.bind(db, deviceOf(t, api, ctx, "dev"), false))
	require.Equal(t, []string{"UPDATE", "UPDATE", "SHARE", "SHARE", "SHARE"}, locks)
}
