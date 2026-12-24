// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestIntegrationNotificationListSnapshots(t *testing.T) {
	api, ctx := claimsPostgres(t)
	tenant := fmt.Sprintf("page-snapshot-%d", time.Now().UnixNano())
	page := rdb.Pagination{PageNumber: 2, PageSize: 1}
	want := rdb.SearchResultsPagination{PageStart: 2, PageEnd: 1, TotalRecords: 1}

	t.Run("channels", func(t *testing.T) {
		ctx := core.WithTenant(ctx, tenant+"-channels")
		insert := func(token string) {
			require.NoError(t, api.RDB.DB(ctx).Create(&NotificationChannel{
				TokenReference: rdb.TokenReference{Token: token}, ChannelType: ChannelTypeSMTP,
			}).Error)
		}
		insert("first")
		afterNotificationListCount(t, api, func(*gorm.DB) { insert("second") })
		result, err := api.NotificationChannels(ctx, NotificationChannelSearchCriteria{Pagination: page})
		require.NoError(t, err)
		require.Equal(t, want, result.Pagination)
		require.Empty(t, result.Results, "page beyond the count snapshot must be empty")
	})

	t.Run("policies", func(t *testing.T) {
		ctx := core.WithTenant(ctx, tenant+"-policies")
		insert := func(token string) {
			require.NoError(t, api.RDB.DB(ctx).Create(&NotificationPolicy{
				TokenReference: rdb.TokenReference{Token: token},
			}).Error)
		}
		insert("first")
		afterNotificationListCount(t, api, func(*gorm.DB) { insert("second") })
		result, err := api.NotificationPolicies(ctx, NotificationPolicySearchCriteria{Pagination: page})
		require.NoError(t, err)
		require.Equal(t, want, result.Pagination)
		require.Empty(t, result.Results, "page beyond the count snapshot must be empty")
	})

	t.Run("policy-hydration", func(t *testing.T) {
		ctx := core.WithTenant(ctx, tenant+"-hydration")
		channel := NotificationChannel{TokenReference: rdb.TokenReference{Token: "original"}, ChannelType: ChannelTypeSMTP}
		policy := NotificationPolicy{TokenReference: rdb.TokenReference{Token: "policy"}}
		writer := api.RDB.DB(ctx)
		require.NoError(t, writer.Create(&channel).Error)
		require.NoError(t, writer.Create(&policy).Error)
		rule := NotificationRule{PolicyId: policy.ID, ChannelId: channel.ID, Severity: SeverityAny}
		require.NoError(t, writer.Create(&rule).Error)
		afterNotificationListCount(t, api, func(*gorm.DB) {
			require.NoError(t, writer.Transaction(func(tx *gorm.DB) error {
				if err := tx.Model(&rule).Update("severity", "CRITICAL").Error; err != nil {
					return err
				}
				return tx.Model(&channel).Update("token", "renamed").Error
			}))
		})
		result, err := api.NotificationPolicies(ctx, NotificationPolicySearchCriteria{})
		require.NoError(t, err)
		require.Equal(t, rdb.SearchResultsPagination{PageStart: 1, PageEnd: 1, TotalRecords: 1}, result.Pagination)
		require.Len(t, result.Results, 1)
		require.Len(t, result.Results[0].Rules, 1)
		loaded := result.Results[0].Rules[0]
		require.Equal(t, SeverityAny, loaded.Severity, "rule must come from the count snapshot")
		require.NotNil(t, loaded.Channel)
		require.Equal(t, "original", loaded.Channel.Token, "channel must come from the count snapshot")
	})

	for _, list := range []string{"attempts", "states"} {
		for _, access := range []string{"with-location", "without-location"} {
			t.Run(list+"-"+access, func(t *testing.T) {
				ctx := core.WithTenant(ctx, tenant+"-"+list+"-"+access)
				insert := func(token string) {
					no := false
					require.NoError(t, api.RDB.DB(ctx).Create(&NotificationState{
						AlarmToken: token, AlarmKey: "alarm", PositionDerived: &no,
					}).Error)
					require.NoError(t, api.RecordNotificationAttempt(ctx, &NotificationAttempt{AlarmToken: token}))
				}
				insert("first")
				var reader gorm.ConnPool
				afterNotificationListCount(t, api, func(q *gorm.DB) {
					reader = q.Statement.ConnPool
					insert("second")
				})
				claims := &auth.Claims{Authorities: []string{string(auth.NotificationRead)}}
				if access == "with-location" {
					claims.Authorities = append(claims.Authorities, string(auth.LocationRead))
				}
				caller := auth.WithClaims(ctx, claims)
				var asked []string
				api.PositionOracle = positionOracleFunc(func(ctx context.Context, tokens []string) (map[string]bool, error) {
					require.NotNil(t, reader)
					_, err := reader.ExecContext(ctx, "SELECT 1")
					require.ErrorIs(t, err, sql.ErrTxDone, "verification must run after the database transaction")
					asked = append(asked, tokens...)
					return map[string]bool{"first": true, "second": true}, nil
				})
				if list == "attempts" {
					result, err := api.NotificationAttempts(caller, NotificationAttemptSearchCriteria{Pagination: page})
					require.NoError(t, err)
					require.Equal(t, want, result.Pagination)
					require.Empty(t, result.Results, "page beyond the count snapshot must be empty")
				} else {
					result, err := api.NotificationStates(caller, NotificationStateSearchCriteria{Pagination: page})
					require.NoError(t, err)
					require.Equal(t, want, result.Pagination)
					require.Empty(t, result.Results, "page beyond the count snapshot must be empty")
				}
				if access == "without-location" {
					require.Equal(t, []string{"first"}, asked, "verify counted tokens even on an empty page")
				} else {
					require.Empty(t, asked)
				}
			})
		}
	}
}

// Postgres holds the count snapshot open while a write on the pool commits.
func afterNotificationListCount(t *testing.T, api *Api, write func(*gorm.DB)) {
	t.Helper()
	const hook = "test:notification_list_count"
	queries := api.RDB.Database.Callback().Query()
	counts := 0
	require.NoError(t, queries.After("gorm:query").Register(hook, func(q *gorm.DB) {
		count, ok := q.Statement.Dest.(*int64)
		if ok && q.Error == nil {
			counts++
			require.EqualValues(t, 1, *count)
			write(q)
		}
	}))
	t.Cleanup(func() {
		require.NoError(t, queries.Remove(hook))
		require.Equal(t, 1, counts, "interleaved write must have run once")
	})
}
