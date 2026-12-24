// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/devicechain-io/dc-microservice/test/restarttest"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAlarmOutboxDrainRestart(t *testing.T) {
	const stream, subject = "alarms", "instance1.acme.alarm-events"
	open := func(t *testing.T, dir string) (*Api, *gorm.DB) {
		t.Helper()
		db := sqlitetest.OpenDSN(t, filepath.Join(dir, "alarms.db"), nil)
		require.NoError(t, rdb.RegisterTenantScoping(db))
		return NewApi(&rdb.RdbManager{Database: db}), db
	}
	var js nats.JetStreamContext
	var queued PendingAlarmEvent
	restarttest.Run(t, restarttest.Operation{
		Setup: func(t *testing.T, dir string) {
			api, db := open(t, dir)
			require.NoError(t, db.AutoMigrate(&Alarm{}, &PendingAlarmEvent{}))
			queued = alarmOutboxQueue(t, api, core.WithTenant(t.Context(), "acme"), "alarm")
			srv := dctest.StartJetStream(t)
			t.Setenv("DC_ALARM_RESTART_NATS", srv.ClientURL())
			nc, err := nats.Connect(srv.ClientURL())
			require.NoError(t, err)
			t.Cleanup(nc.Close)
			js, err = nc.JetStream()
			require.NoError(t, err)
			_, err = js.AddStream(&nats.StreamConfig{Name: stream, Subjects: []string{subject}})
			require.NoError(t, err)
		},
		Work: func(t *testing.T, dir string, checkpoint func(string)) {
			api, db := open(t, dir)
			nc, err := nats.Connect(os.Getenv("DC_ALARM_RESTART_NATS"))
			require.NoError(t, err)
			defer nc.Close()
			js, err := nc.JetStream()
			require.NoError(t, err)
			api.AlarmPublisher = alarmOutboxPublisher(func(ctx context.Context, ev *AlarmStateChangeEvent, id string) error {
				tenant, _ := core.TenantFromContext(ctx)
				require.Equal(t, "acme", tenant)
				body, err := json.Marshal(ev)
				require.NoError(t, err)
				_, err = js.Publish(subject, body, nats.MsgId(id))
				if err == nil {
					// The broker stored the send. The drain has yet to see its PubAck.
					checkpoint("after-commit")
				}
				return err
			})
			require.NoError(t, db.Callback().Delete().Before("gorm:delete").Register("restart:before-ack", func(*gorm.DB) {
				// Removing the outbox row acknowledges the work locally.
				checkpoint("before-ack")
			}))
			checkpoint("before-accept")
			require.NoError(t, api.DrainAlarmEventsLocked(t.Context()))
		},
		Check: func(t *testing.T, dir, point string) {
			api, _ := open(t, dir)
			rows := alarmOutboxRows(t, api, core.WithTenant(t.Context(), "acme"))
			if point == "" {
				require.Empty(t, rows, "the replacement must retire the accepted outbox entry")
			} else {
				require.Len(t, rows, 1)
				require.Equal(t, queued.ID, rows[0].ID)
				require.Equal(t, queued.Payload, rows[0].Payload)
			}
			info, err := js.StreamInfo(stream)
			require.NoError(t, err)
			if point == "before-accept" {
				require.Zero(t, info.State.Msgs)
				return
			}
			require.EqualValues(t, 1, info.State.Msgs, "a replay must leave exactly one broker send")
			out, err := js.GetMsg(stream, info.State.FirstSeq)
			require.NoError(t, err)
			require.Equal(t, alarmEventDedupID("acme", queued.ID), out.Header.Get(nats.MsgIdHdr))
			require.JSONEq(t, string(queued.Payload), string(out.Data))
		},
	})
}
