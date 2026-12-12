// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestDelegatedAlarmSubmitPostgresSerializesTheLastHourlySlot(t *testing.T) {
	r := newScopeAlarmRig(t)
	mgr := r.api.RDB
	authority := testDelegatedAlarmAuthority()
	authority.grant.ProposalsPerHour = 2
	r.api.DelegatedAlarmAuthority = authority
	r.raise(t, "acme-pump", "hourly-slot", time.Now().UTC().Truncate(time.Microsecond))
	req := DelegatedAlarmACKRequest{Customer: "acme", AlarmTokens: []string{r.alarm(t, "hourly-slot").Token}}
	caller := delegatedAlarmContext(r.tenant)
	preview, err := r.api.PreviewDelegatedAlarmACK(caller, req)
	require.NoError(t, err)
	digest := preview.Digest
	_, err = r.api.SubmitDelegatedAlarmACK(caller, req, "already-used", digest)
	require.NoError(t, err)

	other := NewApi(newPostgresRdbManager(t)) // A different pool, like a second replica.
	other.DelegatedAlarmAuthority = authority
	type firstSubmission struct{}
	inserted := make(chan int, 1)
	ctx, cancel := context.WithTimeout(caller, 30*time.Second)
	defer cancel()
	resume, commit := context.WithCancel(ctx)
	var workers sync.WaitGroup
	defer workers.Wait()
	defer commit()
	const pause = "test:park_delegated_alarm_insert"
	create := mgr.Database.Callback().Create()
	require.NoError(t, create.After("gorm:create").Register(pause, func(tx *gorm.DB) {
		if row, ok := tx.Statement.Dest.(*DelegatedAlarmProposal); !ok || row.RequestId != "first" ||
			tx.Statement.Context.Value(firstSubmission{}) != true || tx.Error != nil {
			return
		}
		var pid int
		if err := tx.Statement.ConnPool.QueryRowContext(tx.Statement.Context, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
			tx.AddError(err)
			return
		}
		inserted <- pid
		<-resume.Done()
	}))
	t.Cleanup(func() { require.NoError(t, create.Remove(pause)) })

	type result struct {
		receipt *DelegatedAlarmProposal
		err     error
	}
	first, second := make(chan result, 1), make(chan result, 1)
	workers.Go(func() {
		receipt, err := r.api.SubmitDelegatedAlarmACK(context.WithValue(ctx, firstSubmission{}, true), req, "first", digest)
		first <- result{receipt, err}
	})
	var leaderPID int
	select {
	case leaderPID = <-inserted:
	case got := <-first:
		t.Fatalf("first submission returned before reaching its uncommitted insert: %v", got.err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	workers.Go(func() {
		receipt, err := other.SubmitDelegatedAlarmACK(ctx, req, "second", digest)
		second <- result{receipt, err}
	})
	attributePoll(t, func() (bool, error) {
		select {
		case got := <-second:
			t.Fatalf("second submission finished before first committed: receipt=%v, error=%v", got.receipt != nil, got.err)
		default:
		}
		var blocked bool
		err := other.RDB.DB(r.operator).Raw(`SELECT EXISTS (
			SELECT 1 FROM pg_locks WHERE locktype = 'advisory' AND NOT granted AND ? = ANY(pg_blocking_pids(pid))
		)`, leaderPID).Scan(&blocked).Error
		return blocked, err
	})
	commit()
	winner := attributeAwait(t, first)
	require.NoError(t, winner.err)
	require.Equal(t, "first", winner.receipt.RequestId)
	refused := attributeAwait(t, second)
	require.ErrorContains(t, refused.err, actiongate.ReasonClientRateExceeded)
	require.Nil(t, refused.receipt)

	var requests []string
	require.NoError(t, mgr.DB(r.operator).Model(&DelegatedAlarmProposal{}).Order("request_id").Pluck("request_id", &requests).Error)
	require.Equal(t, []string{"already-used", "first"}, requests)
}
