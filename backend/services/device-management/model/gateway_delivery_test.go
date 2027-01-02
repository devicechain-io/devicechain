// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/require"
)

func deliveryFixture(t *testing.T) (*Api, context.Context, *DeviceConfigurationRevision) {
	t.Helper()
	api, ctx, subject, _ := gatewayConfigFixture(t)
	route, err := api.HandleGatewayReport(ctx, "i", subject, gatewayFrame(t, "", childSync))
	require.NoError(t, err)
	_, err = api.HandleGatewayReport(ctx, "i", subject, gatewayFrame(t, route.AssignmentID, childSync))
	require.NoError(t, err)
	if configTestStore == nil { // the migrations create these on PostgreSQL
		db := api.RDB.DB(core.WithSystemContext(ctx))
		require.NoError(t, db.AutoMigrate(&controlProjection{}, &controlOwner{}, &controlRelease{},
			&controljournal.ActivationStage{}, &controljournal.DeliveryHold{}, &rdb.PurgedTenant{}))
		require.NoError(t, db.Exec(`ATTACH DATABASE ':memory:' AS "device-management"`).Error)
		require.NoError(t, db.Exec("CREATE TABLE "+desiredObligationTable+` (tenant_id, route, attempt_id, boot_id,
 placement_group, placement_epoch, erasure_epoch, device_token, revision, digest, gateway_subject, frame_hash, cleared DEFAULT false)`).Error)
	}
	forceClaimsWriter(t, "acme")
	routes := routeExclusionEnabled
	routeExclusionEnabled = true
	t.Cleanup(func() { routeExclusionEnabled = routes })
	api.GatewayDesiredInstance = "desired"
	api.DeviceDesiredPublisher = &recordingDesired{}
	return api, ctx, readConfig(t, api, ctx).Desired
}

func TestGatewayUncertainNoDirect(t *testing.T) {
	api, ctx, rev := deliveryFixture(t)
	var paths []string
	api.DeviceDesiredPublisher = desiredPublishFunc(func(send context.Context) DesiredPublishOutcome {
		gateway, _ := GatewayDesiredMessage(send)
		paths = append(paths, gateway)
		return DesiredPublishUnknown
	})
	require.NoError(t, api.sendObligatedDesired(ctx, ctx, "dev", rev))
	require.Equal(t, []string{"a"}, paths)
	rows, err := listPendingDesiredPublishObligations(api.RDB.DB(ctx), "acme", "", 2)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, messaging.GatewayDesiredSubject("desired", "acme", "a", "dev"), rows[0].GatewaySubject)
	require.NotEmpty(t, rows[0].FrameHash)
}

func TestGatewayAssignmentMoved(t *testing.T) {
	api, ctx, rev := deliveryFixture(t)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Exec(`CREATE TEMP TRIGGER move AFTER INSERT ON desired_publish_obligations BEGIN
 UPDATE devices SET gateway_id = NULL WHERE token = 'dev'; END;`).Error)
	require.Error(t, api.sendObligatedDesired(ctx, ctx, "dev", rev))
	require.Empty(t, api.DeviceDesiredPublisher.(*recordingDesired).snapshot())
}

func TestGatewayDeliveryHold(t *testing.T) {
	api, ctx, rev := deliveryFixture(t)
	require.NoError(t, api.RDB.DB(ctx).Exec(`CREATE TEMP TRIGGER hold AFTER INSERT ON desired_publish_obligations BEGIN
 INSERT INTO control_delivery_holds (tenant_id) VALUES ('acme'); END;`).Error)
	require.ErrorIs(t, api.sendObligatedDesired(ctx, ctx, "dev", rev), errControlDeferred)
	require.Empty(t, api.DeviceDesiredPublisher.(*recordingDesired).snapshot())
}

func TestGatewayProofExact(t *testing.T) {
	api, ctx, rev := deliveryFixture(t)
	broker, _, _ := desiredBroker(t)
	writer, err := broker.NewWriter(streams.GatewayDesired)
	require.NoError(t, err)
	var msg messaging.Message
	api.DeviceDesiredPublisher = desiredPublishFunc(func(send context.Context) DesiredPublishOutcome {
		_, msg = GatewayDesiredMessage(send)
		return DesiredPublishUnknown
	})
	require.NoError(t, api.sendObligatedDesired(ctx, ctx, "dev", rev))
	db := api.RDB.DB(ctx)
	rows, err := listPendingDesiredPublishObligations(db, "acme", "", 2)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	row := rows[0]
	route, inner, err := ota.DecodeGatewayDesired(msg.Value)
	require.NoError(t, err)
	require.Equal(t, row.AttemptID, route.AttemptID)
	direct, err := DesiredConfigurationMessage(ctx, rev)
	require.NoError(t, err)
	require.Equal(t, direct.Value, inner)
	js, err := jetstream.New(broker.Conn())
	require.NoError(t, err)
	check := func(gateway string, copy messaging.Message, pending int) {
		t.Helper()
		_, _, err := messaging.WriteGatewayDesiredTracked(ctx, writer, gateway, "dev", copy)
		require.NoError(t, err)
		require.NoError(t, recoverDesiredPublishes(db, "acme", js, "desired"))
		left, err := listPendingDesiredPublishObligations(db, "acme", "", 2)
		require.NoError(t, err)
		require.Len(t, left, pending)
	}
	check("b", msg, 1)
	check("a", msg.WithCorrelationID("another"), 1)
	changed := msg
	changed.Value = append([]byte(" "), msg.Value...)
	check("a", changed, 1)
	check("a", msg, 0)
}

func TestGatewayDesiredRoutes(t *testing.T) {
	on, err := GatewayDesiredPreviewEnabled(func(string) string { return "" })
	require.NoError(t, err)
	require.False(t, on)
	api, ctx, rev := deliveryFixture(t)
	var paths []string
	api.DeviceDesiredPublisher = desiredPublishFunc(func(send context.Context) DesiredPublishOutcome {
		g, _ := GatewayDesiredMessage(send)
		paths = append(paths, g)
		return DesiredSentAndFlushed
	})
	push := func() error { return api.sendObligatedDesired(ctx, ctx, "dev", rev) }
	require.NoError(t, push())
	_, err = api.SyncDeviceConfiguration(ctx, "dev", 0)
	require.NoError(t, err)
	require.NoError(t, push())
	// Where the route is fenced the sync delivers too; every send after it is direct.
	require.GreaterOrEqual(t, len(paths), 2)
	require.Equal(t, "a", paths[0])
	for _, path := range paths[1:] {
		require.Empty(t, path)
	}
	var b gatewayBinding
	require.NoError(t, api.RDB.DB(ctx).Take(&b).Error)
	require.Empty(t, b.AssignmentId)
	require.False(t, b.Confirmed)
	require.EqualValues(t, 1, b.Generation)
}

// A child that turned to a direct connection stays direct until it publishes
// through the gateway again. The agent's cached renewal cannot take it back.
func TestGatewayRenewalAfterDirectSync(t *testing.T) {
	clock := fakeSyncClock(t)
	api, ctx, rev := deliveryFixture(t)
	var paths []string
	api.DeviceDesiredPublisher = desiredPublishFunc(func(send context.Context) DesiredPublishOutcome {
		g, _ := GatewayDesiredMessage(send)
		paths = append(paths, g)
		return DesiredSentAndFlushed
	})
	pushed := func() string {
		require.NoError(t, api.sendObligatedDesired(ctx, ctx, "dev", rev))
		return paths[len(paths)-1]
	}
	require.Equal(t, "a", pushed())
	var bound gatewayBinding
	require.NoError(t, api.RDB.DB(ctx).Take(&bound).Error)
	clock.advance(2 * SyncCooldown)
	api.GatewayDesiredInstance = ""
	_, err := api.SyncDeviceConfiguration(ctx, "dev", 0)
	require.NoError(t, err)
	api.GatewayDesiredInstance = "desired"
	clock.advance(2 * SyncCooldown)
	subject := messaging.GatewayReportsSubject("i", "acme", "a", "dev")
	open := func(assignment string) (ota.GatewayConfigRoute, error) {
		wire, err := ota.EncodeGatewayReport(ota.GatewayConfigRoute{SessionID: "next", AssignmentID: assignment}, []byte(childSync))
		require.NoError(t, err)
		return api.HandleGatewayReport(ctx, "i", subject, wire)
	}
	_, err = open("renew_" + bound.AssignmentId)
	require.ErrorIs(t, err, ErrGatewayBinding)
	require.Empty(t, pushed())
	route, err := open("open")
	require.NoError(t, err)
	_, err = open(route.AssignmentID)
	require.NoError(t, err)
	require.Equal(t, "a", pushed())
}

func TestGatewayEnforceReplies(t *testing.T) {
	api, ctx, rev := deliveryFixture(t)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Exec(`INSERT INTO control_admission_policies (tenant_id, requested, effective, revision, activation_epoch)
 VALUES ('acme', 'ENFORCE', 'ENFORCE', 3, 17)`).Error)
	require.ErrorIs(t, api.sendObligatedDesired(ctx, ctx, "dev", rev), errControlDeferred)
	replies := recordGatewayReplies(t, api)
	subject := messaging.GatewayReportsSubject("i", "acme", "a", "dev")
	route, err := api.HandleGatewayReport(ctx, "i", subject, gatewayFrame(t, "", childSync))
	require.NoError(t, err)
	wire := append(gatewayFrame(t, route.AssignmentID, childSync), ' ')
	_, err = api.HandleGatewayReport(ctx, "i", subject, wire)
	require.NoError(t, err)
	require.Len(t, *replies, 2)
	require.Equal(t, wire, (*replies)[1])
	require.Empty(t, api.DeviceDesiredPublisher.(*recordingDesired).snapshot())
}

func TestGatewayPushAfterAssignmentChange(t *testing.T) {
	for _, change := range []string{"clear", "move"} {
		t.Run(change, func(t *testing.T) {
			api, ctx, rev := deliveryFixture(t)
			var err error
			if change == "clear" {
				_, err = api.ClearDeviceGateway(ctx, "dev")
			} else {
				_, err = api.AssignDeviceGateway(ctx, "dev", "b")
			}
			require.NoError(t, err)
			var paths []string
			api.DeviceDesiredPublisher = desiredPublishFunc(func(send context.Context) DesiredPublishOutcome {
				g, _ := GatewayDesiredMessage(send)
				paths = append(paths, g)
				return DesiredSentAndFlushed
			})
			require.NoError(t, api.sendObligatedDesired(ctx, ctx, "dev", rev))
			require.Equal(t, []string{""}, paths)
		})
	}
}

func TestGatewayDesiredStaleBinding(t *testing.T) {
	for _, change := range []string{
		"UPDATE gateway_bindings SET confirmed = false",
		"UPDATE gateway_bindings SET expires_at = CURRENT_TIMESTAMP",
		"UPDATE devices SET disabled_at = CURRENT_TIMESTAMP WHERE token = 'a'",
		"UPDATE devices SET disabled_at = CURRENT_TIMESTAMP WHERE token = 'dev'",
	} {
		api, ctx, rev := deliveryFixture(t)
		require.NoError(t, api.RDB.DB(ctx).Exec(change).Error)
		require.Error(t, api.sendObligatedDesired(ctx, ctx, "dev", rev), change)
		require.Empty(t, api.DeviceDesiredPublisher.(*recordingDesired).snapshot())
	}
}
