// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"crypto/rand"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The table the migration builds keeps one row for one step, and keeps tenants apart: another
// tenant's row under the same numbers must neither block a text nor stand for it.
func TestSMSStepIsUniquePerTenantOnPostgres(t *testing.T) {
	api, base := channelPostgres(t)
	a, b := core.WithTenant(base, "sms-"+rand.Text()), core.WithTenant(base, "sms-"+rand.Text())
	row := func(edit func(*SMSSend)) *SMSSend {
		s := &SMSSend{ChannelID: 1, AlarmToken: "a1", CycleUs: 7, Step: "RAISED", StepRef: 7,
			ReservedAt: time.Now().UTC(), Status: SMSSending}
		if edit != nil {
			edit(s)
		}
		return s
	}
	insert := func(ctx context.Context, edit func(*SMSSend)) error { return api.RDB.DB(ctx).Create(row(edit)).Error }
	require.NoError(t, insert(a, nil))
	require.NoError(t, insert(b, nil), "another tenant's row took this tenant's step")
	require.True(t, rdb.IsUniqueViolation(insert(a, nil)))
	for name, edit := range map[string]func(*SMSSend){
		"channel": func(s *SMSSend) { s.ChannelID = 2 },
		"alarm":   func(s *SMSSend) { s.AlarmToken = "a2" },
		"cycle":   func(s *SMSSend) { s.CycleUs = 8 },
		"step":    func(s *SMSSend) { s.Step = "ESCALATED" },
		"ref":     func(s *SMSSend) { s.StepRef = 8 },
	} {
		require.NoError(t, insert(a, edit), name)
	}
	require.NoError(t, api.RDB.DB(a).Create(&SMSDaily{Day: "2027-01-01", Ceiling: 1}).Error)
	require.NoError(t, api.RDB.DB(b).Create(&SMSDaily{Day: "2027-01-01", Ceiling: 1}).Error)
}

// wrongClock stands in for a pod whose own clock is off: on PostgreSQL only the database's counts.
func wrongClock() time.Time { return time.Date(1999, 1, 1, 0, 0, 0, 0, time.UTC) }

func smsPostgres(t *testing.T, limit int64) (*Api, context.Context, *NotificationChannel) {
	t.Helper()
	api, ctx := channelPostgres(t)
	ctx = core.WithTenant(ctx, "sms-"+rand.Text())
	allowSMS(ctx, api, limit)
	return api, ctx, smsChannel(t, api, ctx, "phone")
}

// raceSMS runs claim n times at once, each on a connection of its own, and returns every answer.
func raceSMS(t *testing.T, api *Api, ctx context.Context, n int, claim func(i int) (uint, SMSStep)) []*SMSClaim {
	t.Helper()
	claims, errs := make([]*SMSClaim, n), make([]error, n)
	open := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			<-open
			channel, step := claim(i)
			claims[i], errs[i] = api.ClaimSMS(ctx, channel, step, wrongClock)
		})
	}
	close(open)
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
	return claims
}

func countSMS(claims []*SMSClaim) (send, capped int) {
	for _, c := range claims {
		if c.Send() {
			send++
		}
		if c.Status == SMSCapped {
			capped++
		}
	}
	return send, capped
}

func usedToday(t *testing.T, api *Api, ctx context.Context) int64 {
	t.Helper()
	var total int64
	for day, used := range smsUsed(t, api, ctx) {
		require.NotContains(t, day, "1999", "the pod's clock decided the day")
		total += used
	}
	return total
}

func TestReplicasClaimOneSMSOnceOnPostgres(t *testing.T) {
	api, ctx, ch := smsPostgres(t, 100)
	for round := range 10 {
		alarm := fmt.Sprintf("a%d", round)
		send, _ := countSMS(raceSMS(t, api, ctx, 16, func(int) (uint, SMSStep) { return ch.ID, raisedStep(alarm) }))
		require.Equal(t, 1, send)
	}
	require.EqualValues(t, 10, usedToday(t, api, ctx))
}

func TestReplicasStayUnderTheSMSLimitOnPostgres(t *testing.T) {
	api, ctx, first := smsPostgres(t, 5)
	second := smsChannel(t, api, ctx, "phone-2")
	claims := raceSMS(t, api, ctx, 20, func(i int) (uint, SMSStep) {
		return []uint{first.ID, second.ID}[i%2], raisedStep(fmt.Sprintf("a%d", i))
	})
	send, capped := countSMS(claims)
	require.Equal(t, 5, send)
	require.Equal(t, 15, capped)
	require.EqualValues(t, 5, usedToday(t, api, ctx))
}

// A reservation whose commit never happens uses no place: the row and the count go together.
func TestSMSPlaceIsGivenUpWithItsReservationOnPostgres(t *testing.T) {
	api, base, ch := smsPostgres(t, 1)
	ctx, cancel := context.WithCancel(base)
	defer cancel()
	require.NoError(t, api.RDB.Database.Callback().Update().After("gorm:commit_or_rollback_transaction").
		Register("test:die_after_count", func(tx *gorm.DB) {
			if tx.Statement.Table == "sms_daily" {
				cancel()
			}
		}))
	_, err := api.ClaimSMS(ctx, ch.ID, raisedStep("a1"), wrongClock)
	require.Error(t, err)
	require.Error(t, ctx.Err(), "the sender did not stop after its count")
	require.Zero(t, usedToday(t, api, base))
	c, err := api.ClaimSMS(base, ch.ID, raisedStep("a1"), wrongClock)
	require.NoError(t, err)
	require.True(t, c.Send())
}

// A claim that meets a revocation in progress waits for it and is refused.
func TestSMSClaimSeesARevocationInProgressOnPostgres(t *testing.T) {
	api, ctx, ch := smsPostgres(t, 5)
	type answer struct {
		claim *SMSClaim
		err   error
	}
	got := make(chan answer, 1)
	require.NoError(t, api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := api.updateChannel(ctx, tx, "phone", &NotificationChannelUpdateRequest{Secret: dcgraphql.OptionalString{Set: true}}); err != nil {
			return err
		}
		go func() {
			c, err := api.ClaimSMS(ctx, ch.ID, raisedStep("a1"), wrongClock)
			got <- answer{c, err}
		}()
		select {
		case a := <-got:
			t.Errorf("the claim did not wait for the revocation: %v", a.err)
			got <- a
		case <-time.After(500 * time.Millisecond):
		}
		return nil
	}))
	require.ErrorIs(t, (<-got).err, ErrSMSNotAllowed)
	require.Zero(t, usedToday(t, api, ctx))
}

// The number and the credentials are in none of the area's tables but the encrypted one, and the
// audit journal names only the channel.
func TestSMSLeavesNoNumberInTheDatabaseOnPostgres(t *testing.T) {
	api, ctx, ch := smsPostgres(t, 5)
	c, err := api.ClaimSMS(ctx, ch.ID, raisedStep("a1"), wrongClock)
	require.NoError(t, err)
	require.NoError(t, api.SettleSMS(ctx, c.ID, SMSRefused, SMSReasonRejected))
	_, err = api.UpdateNotificationChannel(ctx, "phone", &NotificationChannelUpdateRequest{Secret: dcgraphql.OptionalString{Set: true}})
	require.NoError(t, err)
	var tables []string
	require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).Raw(
		`SELECT table_name FROM information_schema.tables WHERE table_schema = 'notification-management'`).Scan(&tables).Error)
	require.Contains(t, tables, "audit_events")
	require.Contains(t, tables, "sms_sends")
	for _, table := range tables {
		for _, secret := range []string{"5550100", "not-a-real-token"} {
			var hits int64
			require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).Raw(
				fmt.Sprintf(`SELECT count(*) FROM "notification-management".%q t WHERE t::text LIKE ?`, table), "%"+secret+"%").Scan(&hits).Error)
			require.Zero(t, hits, table)
		}
	}
}
