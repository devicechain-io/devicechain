// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"database/sql"
	"testing"
	"time"

	dmconfig "github.com/devicechain-io/dc-device-management/config"
	dm "github.com/devicechain-io/dc-device-management/model"
	dmprocessor "github.com/devicechain-io/dc-device-management/processor"
	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-event-management/processor"
	esmodel "github.com/devicechain-io/dc-event-sources/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	putest "github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/devicechain-io/dc-microservice/test/msgtest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRevokedEventScopeIsExcludedFromLiveAndHistoricalReads(t *testing.T) {
	for _, scope := range []string{"customer:west", "group:north"} {
		t.Run(scope, func(t *testing.T) {
			ctx, cancel := context.WithCancel(core.WithTenant(context.Background(), streamTenant))
			defer cancel()
			graph := putest.NewSQLiteDB(t, &dm.Device{}, &dm.DeviceESIM{}, &dm.DeviceType{}, &dm.GeoFenceSetVersion{},
				&dm.EntityRelationship{}, &dm.EntityRelationshipType{}, &dm.EntityGroup{},
				&dm.EntityGroupMembership{}, &dm.EntityGroupFacetRef{})
			graphApi := dm.NewApi(&rdb.RdbManager{Database: graph})
			db := graphApi.RDB.DB(ctx)
			create := func(row any) { require.NoError(t, db.Create(row).Error) }
			dtype := &dm.DeviceType{TokenReference: rdb.TokenReference{Token: "meter"}}
			create(dtype)
			device := &dm.Device{TokenReference: rdb.TokenReference{Token: "dev"}, DeviceTypeId: dtype.ID}
			create(device)
			typ := &dm.EntityRelationshipType{TokenReference: rdb.TokenReference{Token: "tracks"}, Tracked: true}
			create(typ)
			edge := &dm.EntityRelationship{TokenReference: rdb.TokenReference{Token: "edge"},
				SourceType: "device", SourceId: device.ID, TargetType: "customer", TargetId: 1,
				TargetToken: "west", RelationshipTypeId: typ.ID}
			create(edge)
			group := &dm.EntityGroup{TokenReference: rdb.TokenReference{Token: "north"},
				MemberType: "device", MembershipMode: "dynamic", ActiveVersion: sql.NullInt32{Int32: 1, Valid: true},
				AccessScopeAt: sql.NullTime{Time: time.Now(), Valid: true}}
			create(group)
			member := &dm.EntityGroupMembership{EntityType: "device", EntityId: device.ID,
				GroupId: group.ID, GroupToken: group.Token, SelectorVersion: 1}
			create(member)
			create(&dm.EntityGroupFacetRef{FacetKey: "zone", MemberType: "device",
				GroupId: group.ID, GroupToken: group.Token, SelectorVersion: 1})

			kv := func() *messaging.Cache { return msgtest.NewMemoryKV().NewCache() }
			cached := dm.NewCachedApi(graphApi, &dm.Caches{DeviceByToken: kv(), ProfileResolutionByType: kv(),
				RelationshipsBySource: kv(), MembershipsByEntity: kv(), ScopedGroupsExist: kv()})
			require.NoError(t, graph.Exec("CREATE TABLE event_scope_versions (tenant_id text PRIMARY KEY, version text NOT NULL)").Error)
			resolver := dmprocessor.NewEventResolver(1, cached, dmconfig.AuthModeDisabled, dmprocessor.EventTimePolicy{}, nil, nil, nil, nil, nil, nil)

			api := revocationHistorian(t)
			worker := &processor.EventPersistenceWorker{Api: api}
			broker := startStreamFixture(t)
			read := &SchemaResolver{}
			live := func(scopes []string) <-chan *MeasurementEventResolver {
				stream, err := read.MeasurementStream(broker.streamCtx(ctx, scopes), struct {
					DeviceToken  *string
					DeviceTokens *[]string
					Name         *string
				}{})
				require.NoError(t, err)
				return stream
			}
			scoped, unscoped := live([]string{scope}), live(nil)
			at := time.Now().UTC().Truncate(time.Second)
			record := func(name string, at time.Time) {
				t.Helper()
				tokens, err := graphApi.CurrentDeviceTokens(ctx, streamTenant, []uint{device.ID})
				require.NoError(t, err)
				require.NotEmpty(t, tokens[device.ID].ScopeVersion)
				eventCtx := dm.WithEventScopeVersion(ctx, tokens[device.ID].ScopeVersion)
				resolved, reason, err := resolver.ResolveEvent(eventCtx, &esmodel.UnresolvedEvent{
					Source: "mqtt", Device: device.Token, EventType: eventtype.Measurement, OccurredTime: at, ProcessedTime: at,
					Payload: &esmodel.UnresolvedMeasurementsPayload{Entries: []esmodel.UnresolvedMeasurementsEntry{{
						Measurements: map[string]string{name: "21"},
					}}},
				})
				require.NoError(t, err)
				require.Zero(t, reason)
				require.Len(t, resolved, 1)
				wire, err := resolvedevent.MarshalResolvedEvent(resolved[0].Resolved)
				require.NoError(t, err)
				decoded, err := resolvedevent.UnmarshalResolvedEvent(wire)
				require.NoError(t, err)
				subject := messaging.ScopedSubject(broker.instance, streamTenant, streams.ResolvedEvents)
				if messaging.IsPerDeviceSuffix(streams.ResolvedEvents) {
					subject += "." + device.Token
				}
				require.NoError(t, broker.nats.Conn().Publish(subject, wire))
				require.NoError(t, broker.nats.Conn().Flush())
				result, err := worker.PersistEvent(ctx, *decoded)
				require.NoError(t, err)
				require.False(t, result.Deduped)
			}
			record("before", at)
			require.Equal(t, "before", nextName(t, scoped))
			require.Equal(t, "before", nextName(t, unscoped))

			// Leave the cached replies intact while revoking only the caller's scope.
			var revoked any = edge
			if scope == "group:north" {
				revoked = member
			}
			// Model the migration's transactional version bump in the SQLite graph.
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				if err := tx.Delete(revoked).Error; err != nil {
					return err
				}
				return tx.Exec("INSERT INTO event_scope_versions (tenant_id, version) VALUES (?, ?)", streamTenant, "after-revocation").Error
			}))
			record("after", at.Add(time.Second))
			// An in-scope reading after the fresh event proves that the live stream
			// processed through the denied event. The unscoped tap received both.
			broker.publishReading(t, "still-visible", scope, "marker", "22")
			require.Equal(t, "after", nextName(t, unscoped))
			require.Equal(t, "marker", nextName(t, scoped))

			history := func(scopes []string) []string {
				found, err := read.MeasurementEvents(scopedCtx(api, streamTenant, scopes, string(auth.EventRead)),
					struct{ Criteria EventSearchCriteriaInput }{Criteria: EventSearchCriteriaInput{PageNumber: 1, PageSize: 10}})
				require.NoError(t, err)
				var names []string
				for _, row := range found.Results() {
					names = append(names, row.Name())
				}
				return names
			}
			require.Equal(t, []string{"before"}, history([]string{scope}))
			require.ElementsMatch(t, []string{"before", "after"}, history(nil))
		})
	}
}

func revocationHistorian(t *testing.T) *model.Api {
	t.Helper()
	db := putest.NewSQLiteDB(t, &model.Event{}, &model.MeasurementEvent{}, &model.EventAnchor{}, &model.EntityDeletionWatermark{})
	for _, index := range []string{
		`CREATE UNIQUE INDEX idx_events_identity ON events (tenant_id, occurred_time, event_id)`,
		`CREATE UNIQUE INDEX uq_measurement_events_idem ON measurement_events (tenant_id, occurred_time, payload_id)`,
		`CREATE UNIQUE INDEX uq_event_anchors_idem ON event_anchors (tenant_id, occurred_time, event_id, anchor_type, anchor_token)`,
	} {
		require.NoError(t, db.Exec(index).Error)
	}
	return model.NewApi(&rdb.RdbManager{Database: db})
}
