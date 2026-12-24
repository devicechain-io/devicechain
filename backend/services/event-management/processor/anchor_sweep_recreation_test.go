// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"encoding/binary"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestSweepAnchorPinning(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	pool.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&model.EventAnchor{}))
	checkSweepAnchorPinning(t, db)
}

func TestPostgresSweepAnchorPinning(t *testing.T) {
	if os.Getenv("DC_IT_PGPORT") == "" && os.Getenv("DC_IT_PGHOST") == "" {
		t.Skip("set DC_IT_PGPORT or DC_IT_PGHOST to run against Postgres")
	}
	env := func(key, fallback string) string {
		if value := os.Getenv(key); value != "" {
			return value
		}
		return fallback
	}
	dsn := url.URL{Scheme: "postgres", Path: "/postgres", RawQuery: "sslmode=disable&connect_timeout=5",
		Host: net.JoinHostPort(env("DC_IT_PGHOST", "127.0.0.1"), env("DC_IT_PGPORT", "5432")),
		User: url.UserPassword(env("DC_IT_PGUSER", "postgres"), env("DC_IT_PGPASSWORD", "postgres"))}
	db, err := gorm.Open(postgres.Open(dsn.String()), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	require.NoError(t, db.Connection(func(conn *gorm.DB) error {
		require.NoError(t, conn.Exec(`CREATE TEMP TABLE event_anchors (
			tenant_id varchar NOT NULL, occurred_time timestamptz NOT NULL, event_id bytea NOT NULL,
			anchor_type varchar NOT NULL, anchor_token varchar(128) NOT NULL,
			device_token varchar(128) NOT NULL, event_type bigint NOT NULL,
			PRIMARY KEY (tenant_id, occurred_time, event_id, anchor_type, anchor_token)
		)`).Error)
		checkSweepAnchorPinning(t, conn)
		return nil
	}))
}

func checkSweepAnchorPinning(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, rdb.RegisterTenantScoping(db))
	var reads []int64
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("count_anchor_pin_rows", func(tx *gorm.DB) {
		sql := tx.Statement.SQL.String()
		if strings.Contains(sql, " AS matched") && !strings.HasPrefix(sql, "SELECT DISTINCT ") && strings.HasPrefix(sql, "SELECT ") {
			reads = append(reads, tx.RowsAffected)
		}
	}))
	const history = 2*rdb.KeyBatchSize + 1
	for _, tc := range []struct {
		name          string
		live          bool
		recreateAt    int32
		failAt        int32
		deletedSource bool
		remaining     int
	}{
		{name: "live_refs", live: true, remaining: history},
		{name: "deleted_ref", deletedSource: true, remaining: 0},
		{name: "recreated_between_checks", recreateAt: 1, remaining: history + 1},
		{name: "recreated_after_second_check", recreateAt: 2, remaining: history + 1 - rdb.KeyBatchSize},
		{name: "second_check_unresolved", failAt: 2, remaining: history},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads = nil
			tctx := core.WithTenant(t.Context(), tc.name)
			other := core.WithTenant(t.Context(), tc.name+"-other")
			old := make([]model.EventAnchor, history)
			for i := range old {
				old[i] = model.EventAnchor{EventId: binary.BigEndian.AppendUint32(nil, uint32(i)),
					OccurredTime: time.Unix(100, 0).UTC(), DeviceToken: "device-1", AnchorType: "asset", AnchorToken: "reused"}
				if tc.live && i%2 == 0 {
					old[i].AnchorToken = "another-live-asset"
				}
			}
			require.NoError(t, rdb.CreateChunked(db.WithContext(tctx), &old).Error)
			require.NoError(t, db.WithContext(other).Create(&model.EventAnchor{
				EventId: old[0].EventId, OccurredTime: old[0].OccurredTime, DeviceToken: old[0].DeviceToken,
				AnchorType: old[0].AnchorType, AnchorToken: old[0].AnchorToken,
			}).Error)

			fresh := old[0]
			fresh.EventId = binary.BigEndian.AppendUint32(nil, history)
			missingType := "asset"
			if tc.deletedSource {
				missingType = "device"
			}
			var checks atomic.Int32
			dm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Variables struct{ Refs []model.AnchorRef }
				}
				if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&body)) {
					http.Error(w, "invalid request", http.StatusBadRequest)
					return
				}
				check := checks.Add(1)
				if check == tc.failAt {
					http.Error(w, "unavailable", http.StatusServiceUnavailable)
					return
				}
				existing := []model.AnchorRef{}
				for _, ref := range body.Variables.Refs {
					if tc.live || ref.Type != missingType || (tc.recreateAt != 0 && check > tc.recreateAt) {
						existing = append(existing, ref)
					}
				}
				// Hold the result just decided while device-management recreates the token
				// and an event for it reaches event-management.
				if check == tc.recreateAt && !assert.NoError(t, db.WithContext(tctx).Create(&fresh).Error) {
					http.Error(w, "inserting anchor failed", http.StatusInternalServerError)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"existingEntityRefs": existing}})
			}))
			defer dm.Close()
			sweep := &AnchorReconciliationSweep{Api: model.NewApi(&rdb.RdbManager{Database: db}), dmURL: dm.URL,
				client: svcclient.New(mintOnly(t), "shh", "event-management", []string{string(auth.DeviceRead)})}
			err := sweep.sweepTenant(t.Context(), tc.name)
			if tc.failAt != 0 {
				require.ErrorIs(t, err, errUnresolved)
				require.Equal(t, tc.failAt, checks.Load(), "tenant must stop at the failed recheck")
			} else {
				require.NoError(t, err)
			}
			if tc.live {
				require.Empty(t, reads, "live refs must issue zero anchor-row reads")
			}
			if tc.name == "deleted_ref" {
				require.Equal(t, []int64{rdb.KeyBatchSize, rdb.KeyBatchSize, 1}, reads)
			}
			var remaining int64
			require.NoError(t, db.WithContext(tctx).Model(&model.EventAnchor{}).Count(&remaining).Error)
			require.EqualValues(t, tc.remaining, remaining, "remaining anchors in swept tenant")
			if tc.recreateAt != 0 {
				require.NoError(t, db.WithContext(tctx).Model(&model.EventAnchor{}).Where("event_id = ?", fresh.EventId).Count(&remaining).Error)
				require.EqualValues(t, 1, remaining, "the recreated token's new anchor must survive")
			}
			require.NoError(t, db.WithContext(other).Model(&model.EventAnchor{}).Count(&remaining).Error)
			require.EqualValues(t, 1, remaining, "the matching row in another tenant must survive")
		})
	}
}
