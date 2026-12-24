// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/devicechain-io/dc-microservice/test/restarttest"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type restartPersistenceAPI struct {
	*model.Api
	checkpoint func(string)
}

func (a restartPersistenceAPI) PersistInTx(ctx context.Context, fn func(*gorm.DB) error) error {
	err := a.Api.PersistInTx(ctx, fn)
	if err == nil {
		a.checkpoint("after-commit")
	}
	return err
}

type restartAck func() error

func (a restartAck) Ack() error { return a() }

func TestPersistenceConsumerRestart(t *testing.T) {
	const stream, durable, subject = "events", "persistence", "instance1.acme.resolved-events"
	var js nats.JetStreamContext
	restarttest.Run(t, restarttest.Operation{
		Setup: func(t *testing.T, dir string) {
			migratePersistenceDB(t, sqlitetest.OpenDSN(t, filepath.Join(dir, "events.db"), nil))
			srv := dctest.StartJetStream(t)
			t.Setenv("DC_PERSIST_RESTART_NATS", srv.ClientURL())
			nc, err := nats.Connect(srv.ClientURL())
			require.NoError(t, err)
			t.Cleanup(nc.Close)
			js, err = nc.JetStream()
			require.NoError(t, err)
			_, err = js.AddStream(&nats.StreamConfig{Name: stream, Subjects: []string{subject}})
			require.NoError(t, err)
			_, err = js.AddConsumer(stream, &nats.ConsumerConfig{
				Durable: durable, AckPolicy: nats.AckExplicitPolicy, AckWait: 300 * time.Millisecond,
			})
			require.NoError(t, err)
			for i := range 2 {
				ev := batchEvent(i, false, batchT0)
				body, err := resolvedevent.MarshalResolvedEvent(&ev)
				require.NoError(t, err)
				_, err = js.Publish(subject, body)
				require.NoError(t, err)
			}
		},
		Work: func(t *testing.T, dir string, checkpoint func(string)) {
			db := sqlitetest.OpenDSN(t, filepath.Join(dir, "events.db"), nil)
			worker := fencedPersistenceWorker(t, db)
			worker.Api = restartPersistenceAPI{worker.Api.(*model.Api), checkpoint}
			worker.MaxBatch = 2
			worker.Invalid = func(err error, _ messaging.Message, _ func(error)) { t.Errorf("invalid event: %v", err) }
			worker.Failed = func(_ string, _ uint, _ resolvedevent.ResolvedEvent, err error, _, _ string, _ func(error)) {
				t.Errorf("failed event: %v", err)
			}

			nc, err := nats.Connect(os.Getenv("DC_PERSIST_RESTART_NATS"))
			require.NoError(t, err)
			defer nc.Close()
			js, err := nc.JetStream()
			require.NoError(t, err)
			sub, err := js.PullSubscribe(subject, durable, nats.Bind(stream, durable))
			require.NoError(t, err)
			msgs, err := sub.Fetch(2, nats.MaxWait(4*time.Second))
			require.NoError(t, err)
			require.Len(t, msgs, 2)

			input := make(chan messaging.Message, len(msgs))
			for _, msg := range msgs {
				meta, err := msg.Metadata()
				require.NoError(t, err)
				input <- messaging.NewConsumedMessage(msg.Subject, msg.Data, int(meta.NumDelivered), nil, restartAck(func() error {
					checkpoint("before-ack")
					err := msg.AckSync()
					require.NoError(t, err)
					return err
				}))
			}
			close(input)
			checkpoint("before-accept")
			worker.Unpersisted = input
			worker.Process(t.Context())
		},
		Check: func(t *testing.T, dir, point string) {
			info, err := js.ConsumerInfo(stream, durable)
			require.NoError(t, err)
			require.EqualValues(t, 2, info.Delivered.Stream)
			if point == "" {
				require.EqualValues(t, 2, info.AckFloor.Stream)
				require.EqualValues(t, 4, info.Delivered.Consumer, "the replacement must redeliver both inputs")
				require.Zero(t, info.NumAckPending)
			} else {
				require.Zero(t, info.AckFloor.Stream, "broker acknowledged work before the crash checkpoint")
				require.Equal(t, 2, info.NumAckPending)
			}
			db := sqlitetest.OpenDSN(t, filepath.Join(dir, "events.db"), nil)
			events, measurements, anchors := rowCounts(t, db)
			if point == "before-accept" {
				require.Equal(t, [3]int64{}, [3]int64{events, measurements, anchors})
				return
			}
			require.Equal(t, [3]int64{2, 6, 2}, [3]int64{events, measurements, anchors},
				"the entire batch must be committed before any broker acknowledgement")
			require.NoError(t, rdb.RegisterTenantScoping(db))
			tenantDB := db.WithContext(core.WithTenant(t.Context(), fenceCostTenant))
			var parents []model.Event
			require.NoError(t, tenantDB.Order("device_token").Find(&parents).Error)
			require.Len(t, parents, 2)
			for i, parent := range parents {
				ev := batchEvent(i, false, batchT0)
				require.Equal(t, ev.SourceDeviceToken, parent.DeviceToken)
				require.True(t, ev.OccurredTime.Equal(parent.OccurredTime))
				var readings []model.MeasurementEvent
				require.NoError(t, tenantDB.Where("event_id = ?", parent.EventId).Find(&readings).Error)
				values := make(map[string]float64)
				for _, reading := range readings {
					require.True(t, reading.Value.Valid)
					values[reading.Name] = reading.Value.Float64
				}
				require.Len(t, readings, 3)
				require.Equal(t, map[string]float64{"temperature": 21.5, "humidity": 40.25, "pressure": 1013.5}, values)
				var anchor model.EventAnchor
				require.NoError(t, tenantDB.Where("event_id = ?", parent.EventId).Take(&anchor).Error)
				require.Equal(t, ev.Anchors[0].AnchorToken, anchor.AnchorToken)
			}
		},
	})
}
