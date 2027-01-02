// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package outcomeobserve

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func postgresStore(t *testing.T) *rdb.RdbManager {
	t.Helper()
	port, err := strconv.Atoi(cmp.Or(os.Getenv("DC_IT_PGPORT"), "5432"))
	require.NoError(t, err)
	host, user := cmp.Or(os.Getenv("DC_IT_PGHOST"), "localhost"), cmp.Or(os.Getenv("DC_IT_PGUSER"), "postgres")
	password := cmp.Or(os.Getenv("DC_IT_PGPASSWORD"), "postgres")
	database := fmt.Sprintf("dcoutcome%d", time.Now().UnixNano())
	require.NoError(t, rdbtest.EnsureDatabase(context.Background(), host, port, user, password, database, ""))
	mgr := &rdb.RdbManager{
		Microservice: &core.Microservice{InstanceId: database, FunctionalArea: "device-management"},
		Migrations:   schema.Migrations,
		InstanceConfig: config.DatastoreConfiguration{Type: "postgres95",
			Configuration: map[string]interface{}{"hostname": host, "port": port, "username": user, "password": password}},
	}
	require.NoError(t, mgr.ExecuteInitialize(context.Background()))
	t.Cleanup(func() {
		if db, err := mgr.Database.DB(); err == nil {
			_ = db.Close()
		}
	})
	return mgr
}

func waitForOfferLock(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.Eventually(t, func() bool {
		var waiting int64
		err := db.Raw("SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND cardinality(pg_blocking_pids(pid)) > 0").Scan(&waiting).Error
		return err == nil && waiting == 1
	}, 3*time.Second, 10*time.Millisecond, "the second offer never waited")
}

func TestOutcomeOfferWaitsForClosurePostgres(t *testing.T) {
	doorStore = postgresStore
	t.Cleanup(func() { doorStore = nil })
	f, api, b := door(t)
	ctx := starterContext(f.ctx, api)
	db := api.RDB.DB(ctx)
	api.PrincipalStanding, api.IntentActing, api.OutcomePreview = standing{}, true, true
	require.NoError(t, db.Create(&model.IntentExecutionPolicy{Enabled: true}).Error)
	_, review, freeze := offered(t, ctx, api, b)
	now, err := rdb.WallNow(db, time.Now)
	require.NoError(t, err)
	review.Report.Last.At = now.Add(-time.Minute)
	first := freeze()
	terms, err := Offer(ctx, api, first)
	require.NoError(t, err)
	require.NoError(t, Start(ctx, api, first.ReviewDigest, terms))
	requireOutcomeReads(t, ctx, api, first.ReviewDigest, model.IntentExecutionUnconfirmed, 1)
	review.Report.Last.At = now
	next := freeze()

	tx := db.Begin()
	defer tx.Rollback()
	require.NoError(t, model.CloseOutcomePermits(tx, tx.Where("review_digest = ?", first.ReviewDigest), model.IntentExecutionUserStop))
	done := make(chan error, 1)
	go func() {
		_, err := Offer(ctx, api, next)
		done <- err
	}()
	waitForOfferLock(t, db)
	require.NoError(t, tx.Commit().Error)
	require.EqualError(t, <-done, model.IntentExecutionNeedsReview)
	requireOutcomeReads(t, ctx, api, first.ReviewDigest, "CLOSED", 0)
}

// The history joins posts, lines and operations; its state is judged on the store's clock.
func requireOutcomeReads(t *testing.T, ctx context.Context, api *model.Api, digest, state string, open int) {
	t.Helper()
	rows, _, err := api.OutcomeExecutions(ctx, nil, &digest, rdb.KeysetPage{PageSize: 1})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, state, rows[0].State)
	require.False(t, rows[0].PendingDelivery)
	targets, _, err := api.OutcomeStopTargets(ctx, rdb.KeysetPage{PageSize: 1})
	require.NoError(t, err)
	require.Len(t, targets, open)
}

// Two offers for one publication, the second started while the first holds its uncommitted row.
func TestConcurrentOffersPostgres(t *testing.T) {
	doorStore = postgresStore
	t.Cleanup(func() { doorStore = nil })
	for _, same := range []bool{true, false} {
		t.Run(fmt.Sprintf("same=%t", same), func(t *testing.T) {
			f, api, b := door(t)
			ctx, db := f.ctx, api.RDB.DB(f.ctx)
			api.PrincipalStanding, api.IntentActing, api.OutcomePreview = standing{}, true, true
			require.NoError(t, db.Create(&model.IntentExecutionPolicy{Enabled: true}).Error)
			_, review, freeze := offered(t, ctx, api, b)
			first := freeze()
			second := first
			if !same {
				review.Report.Last.Digest = "changed"
				second = freeze()
			}
			type answer struct {
				digest string
				err    error
			}
			late := make(chan answer, 1)
			var once sync.Once
			creates := api.RDB.Database.Callback().Create()
			require.NoError(t, creates.After("gorm:create").Register("test:outcome_offer", func(tx *gorm.DB) {
				if tx.Statement.Table != "outcome_offers" {
					return
				}
				once.Do(func() {
					go func() {
						digest, err := Offer(ctx, api, second)
						late <- answer{digest, err}
					}()
					waitForOfferLock(t, db)
				})
			}))
			digest, err := Offer(ctx, api, first)
			require.NoError(t, err)
			got := <-late
			if same {
				require.Equal(t, answer{digest: digest}, got)
			} else {
				require.EqualError(t, got.err, model.IntentExecutionTermsChanged)
			}
			var rows []model.OutcomeOffer
			require.NoError(t, db.Find(&rows).Error)
			require.Len(t, rows, 1)
			require.Equal(t, digest, rows[0].TermsDigest)
			require.NoError(t, Revoke(ctx, api, first.ReviewDigest))
			_, err = Offer(ctx, api, second)
			if same {
				require.EqualError(t, err, model.IntentExecutionTermsChanged)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// The facts and the observation read the same on the migrated tables.
func TestObservePostgres(t *testing.T) {
	doorStore = postgresStore
	t.Cleanup(func() { doorStore = nil })
	t.Run("disagreement", TestObserveInterveningDisagreement)
	t.Run("replacement", TestObserveReplacement)
	t.Run("missing configuration", TestObserveMissingConfigurationWaits)
}

// The upgrade gives a permit that is already open its reservation, and running it again changes nothing.
func TestReservationBackfillPostgres(t *testing.T) {
	mgr := postgresStore(t)
	ctx := core.WithTenant(t.Context(), "one")
	const spec = `{"target":{"groupToken":"g","groupVersion":1},"class":"OPTIMIZATION","point":{"configKey":"heat"},
		"value":{"valueType":"LONG","value":"21"},"ceiling":{"maxDevices":1},
		"reconcile":{"minIntervalSeconds":300,"maxLinesPerReconcile":1,"maxActuationsPerDevicePerDay":2}}`
	permit := &model.IntentPermit{IntentToken: "fixed", Spec: spec}
	seed(t, mgr.DB(ctx), permit)
	seed(t, mgr.DB(ctx), &model.IntentPermitDevice{PermitId: int64(permit.ID), DeviceId: 7, Incarnation: 7, Token: "thermostat"})
	for range 2 {
		require.NoError(t, schema.OutcomePermitsSchema.Migrate(mgr.DB(core.WithSystemContext(t.Context()))))
		var row model.IntentPermitDevice
		require.NoError(t, mgr.DB(ctx).Take(&row).Error)
		require.Equal(t, new("heat"), row.ConfigKey)
	}
}
