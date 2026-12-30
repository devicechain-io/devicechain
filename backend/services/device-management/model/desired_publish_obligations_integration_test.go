// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func desiredObligationFixture(t *testing.T) (*gorm.DB, desiredPublishObligation) {
	t.Helper()
	db := newPostgresRdbManager(t).Database
	return db, desiredPublishObligation{
		TenantId:  fmt.Sprintf("desired-obligation-%d", time.Now().UnixNano()),
		AttemptID: "first", BootID: "boot", DeviceToken: "unit", Revision: 1,
		Digest: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte("{}"))),
	}
}

func recordTestDesiredObligation(db *gorm.DB, row desiredPublishObligation) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := lockRoute(tx, row.TenantId, RouteDesiredConfiguration, false); err != nil {
			return err
		}
		if err := controljournal.LockCaptureFence(tx); err != nil {
			return err
		}
		return recordDesiredPublishObligation(tx, row)
	})
}

func TestDesiredPublishObligationStorage(t *testing.T) {
	db, first := desiredObligationFixture(t)
	first.GatewaySubject, first.FrameHash = "i.t.gateways.g.devices.unit.desired", first.Digest
	second, other := first, first
	second.AttemptID = "second"
	other.TenantId += "-other"
	for _, row := range []desiredPublishObligation{first, second, other} {
		require.NoError(t, recordTestDesiredObligation(db, row))
	}
	require.True(t, rdb.IsUniqueViolation(recordTestDesiredObligation(db, first)), "the attempt can only be admitted once")

	for range 2 {
		require.NoError(t, schema.GatewayDesiredSchema.Migrate(db))
	}
	found, err := listPendingDesiredPublishObligations(db, first.TenantId, "", 2)
	require.NoError(t, err)
	require.Equal(t, []desiredPublishObligation{first, second}, found)
	found, err = listPendingDesiredPublishObligations(db, first.TenantId, first.AttemptID, 1)
	require.NoError(t, err)
	require.Equal(t, []desiredPublishObligation{second}, found)
	removed, err := clearDesiredPublishObligation(db, first, DesiredPublishUnknown)
	require.ErrorIs(t, err, errControlDeferred)
	require.False(t, removed)

	stale := first
	stale.ErasureEpoch++
	removed, err = clearDesiredPublishObligation(db, stale, DesiredNotSent)
	require.NoError(t, err)
	require.False(t, removed, "a proof from another erasure epoch cannot clear the attempt")
	removed, err = clearDesiredPublishObligation(db, second, DesiredSentAndFlushed)
	require.NoError(t, err)
	require.True(t, removed)
	removed, err = clearDesiredPublishObligation(db, second, DesiredSentAndFlushed)
	require.NoError(t, err)
	require.False(t, removed, "repeating the same acknowledgement changes nothing")
	found, err = listPendingDesiredPublishObligations(db, first.TenantId, "", 2)
	require.NoError(t, err)
	require.Equal(t, []desiredPublishObligation{first}, found, "a later success leaves the first unknown attempt pending")
	found, err = listPendingDesiredPublishObligations(db, other.TenantId, "", 2)
	require.NoError(t, err)
	require.Equal(t, []desiredPublishObligation{other}, found)
	for _, row := range []desiredPublishObligation{first, other} {
		removed, err = clearDesiredPublishObligation(db, row, DesiredNotSent)
		require.NoError(t, err)
		require.True(t, removed)
	}
}

func TestDesiredPublishObligationPurge(t *testing.T) {
	db, row := desiredObligationFixture(t)
	ctx := context.Background()
	require.NoError(t, db.Exec(`INSERT INTO "device-management".control_route_exclusions
 (tenant_id, route, state, generation, placement_group, placement_epoch, erasure_epoch, closing_at, actor, reason)
 VALUES (?, ?, 'CLOSING', 1, 0, 0, 0, now(), 'ops', 'retire configuration delivery')`,
		row.TenantId, RouteDesiredConfiguration).Error)
	require.NoError(t, recordTestDesiredObligation(db, row))
	require.NoError(t, schema.NewDesiredPublishObligationsSchema().Migrate(db), "replay with a pending row")

	plan, err := tenantpurge.Classify(ctx, db)
	require.NoError(t, err)
	require.Contains(t, plan.OfClass(tenantpurge.ClassDirect), tenantpurge.Entry{
		Table: tenantpurge.Table{Schema: "device-management", Name: "desired_publish_obligations"},
		Class: tenantpurge.ClassDirect, Column: "tenant_id",
	})
	epoch := time.Now().UTC().Truncate(time.Microsecond)
	_, err = tenantpurge.PlantFence(ctx, db, plan, row.TenantId, epoch, epoch, nil)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(ctx, db, plan, row.TenantId, epoch, nil)
	require.ErrorContains(t, err, "pending configuration publish obligation blocks tenant erasure")
	newAttempt := row
	newAttempt.AttemptID = "late"
	require.ErrorIs(t, recordTestDesiredObligation(db, newAttempt), rdb.ErrTenantPurged, "the veto leaves the fence standing")
	var count int64
	require.NoError(t, db.WithContext(attributeTestTenant(row.TenantId)).Model(&DeviceRouteExclusion{}).Count(&count).Error)
	require.EqualValues(t, 1, count, "the veto rolls back deletes earlier in the same sweep")

	missingProof := func(context.Context, desiredPublishObligation) (bool, error) { return false, nil }
	removed, err := cleanupDesiredPublishObligation(db, row, missingProof)
	require.ErrorIs(t, err, errControlDeferred)
	require.False(t, removed)
	proofUnavailable := errors.New("proof unavailable")
	removed, err = cleanupDesiredPublishObligation(db, row, func(context.Context, desiredPublishObligation) (bool, error) {
		return false, proofUnavailable
	})
	require.ErrorIs(t, err, proofUnavailable)
	require.False(t, removed)
	enableRouteExclusion(t, true)
	broker, writer, _ := desiredBroker(t)
	publish := context.WithValue(attributeTestTenant(row.TenantId), desiredAttemptKey{}, row.AttemptID)
	msg, err := DesiredConfigurationMessage(publish, &DeviceConfigurationRevision{Revision: row.Revision, Digest: row.Digest, Document: "{}"})
	require.NoError(t, err)
	require.NoError(t, writer.WriteToDevice(publish, row.DeviceToken, msg))
	require.NoError(t, NewApi(&rdb.RdbManager{Database: db}).SweepDesiredPublishObligations(ctx, broker))

	erased, err := tenantpurge.Sweep(ctx, db, plan, row.TenantId, epoch, nil)
	require.NoError(t, err)
	require.True(t, erased.Complete())
	require.EqualValues(t, 1, erased.Rows)
	require.NoError(t, tenantpurge.LiftFence(ctx, db, plan, row.TenantId, epoch, nil))
	again, err := tenantpurge.Sweep(ctx, db, plan, row.TenantId, epoch, nil)
	require.NoError(t, err)
	require.True(t, again.Complete())
	require.Zero(t, again.Rows, "a second purge pass changes nothing")
	require.Empty(t, again.Redacted)
}

func TestDesiredPublishBrokerReadbackPostgres(t *testing.T) {
	for _, scenario := range []string{"matching", "later-same-revision", "missing-history", "replacement-broker", "different-payload", "different-subject"} {
		t.Run(scenario, func(t *testing.T) {
			api, ctx, tenant, db, _ := routeExclusionPG(t)
			rev := desiredRouteRevision(t, api, ctx, "d-arid")
			broker, writer, proxy := desiredBroker(t)
			var lost *nats.RawStreamMsg
			api.DeviceDesiredPublisher = desiredPublishFunc(func(publish context.Context) DesiredPublishOutcome {
				lost = loseDesiredPubAck(t, publish, tenant, rev, writer, proxy)
				return DesiredPublishUnknown
			})
			require.NoError(t, api.sendDesiredConfiguration(ctx, "d-arid", rev))
			rows, err := listPendingDesiredPublishObligations(db, tenant, "", 2)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			t.Cleanup(func() { _, _ = deleteProvenDesiredPublishObligation(db, rows[0]) })
			js, err := broker.Conn().JetStream()
			require.NoError(t, err)
			name := messaging.StreamName(broker.Microservice.InstanceId, streams.DeviceDesired)
			if scenario == "later-same-revision" || scenario == "matching" {
				api.DeviceDesiredPublisher = desiredPublishFunc(func(publish context.Context) DesiredPublishOutcome {
					msg, err := DesiredConfigurationMessage(publish, rev)
					require.NoError(t, err)
					require.NoError(t, writer.WriteToDevice(publish, "d-arid", msg))
					return DesiredSentAndFlushed
				})
				require.NoError(t, api.sendDesiredConfiguration(ctx, "d-arid", rev))
			}
			switch scenario {
			case "later-same-revision", "missing-history", "different-payload", "different-subject":
				require.NoError(t, js.DeleteMsg(name, lost.Sequence))
			case "replacement-broker":
				broker, _, _ = desiredBroker(t)
			}
			switch scenario {
			case "different-payload":
				data := []byte(strings.Replace(string(lost.Data), `"{}"`, `"[]"`, 1))
				require.NotEqual(t, lost.Data, data)
				_, err := js.PublishMsg(&nats.Msg{Subject: lost.Subject, Header: lost.Header, Data: data})
				require.NoError(t, err)
			case "different-subject":
				subject := messaging.DeviceScopedSubject(broker.Microservice.InstanceId, tenant, streams.DeviceDesired, "other-device")
				_, err := js.PublishMsg(&nats.Msg{Subject: subject, Header: lost.Header, Data: lost.Data})
				require.NoError(t, err)
			}
			peer := NewApi(api.RDB)
			_, err = peer.CloseDeviceRoute(ctx, RouteDesiredConfiguration, "ops", "retire")
			require.NoError(t, err)
			requireDesiredClosing(t, peer, ctx)
			require.NoError(t, peer.SweepDesiredPublishObligations(t.Context(), broker))
			if scenario == "matching" {
				got, err := peer.SettleDeviceRoute(ctx, RouteDesiredConfiguration)
				require.NoError(t, err)
				require.Equal(t, RouteClosed, got.State)
			} else {
				requireDesiredClosing(t, peer, ctx)
			}
		})
	}
}
