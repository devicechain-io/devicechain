// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package backfill

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

// Model a database that processes one hour in 50 seconds. An interrupted CALL
// commits nothing. Zero statement_timeout means no SQL execution deadline.
type throughputHourlyProgress struct {
	memoryHourlyProgress
}

func (p *throughputHourlyProgress) refresh(ctx context.Context, from, to time.Time, budget time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.starts = append(p.starts, from)
	cost := to.Sub(from) / 72
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < cost {
		return context.DeadlineExceeded
	}
	if budget > 0 && cost > budget {
		*p.clock = p.clock.Add(budget)
		return &pgconn.PgError{Code: "57014", Message: "statement timeout"}
	}
	*p.clock = p.clock.Add(cost)
	p.completed[from] = true
	return nil
}

func TestHourlySlowAtomicHoursCompleteAcrossPassesAndRestarts(t *testing.T) {
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	end := now
	p := &throughputHourlyProgress{memoryHourlyProgress{
		marker: end, floor: end.Add(-2 * time.Hour), databaseNow: end,
		completed: map[time.Time]bool{}, clock: &now,
	}}
	for pass := 0; pass < 2; pass++ {
		// A fresh worker reads only durable progress, like a different replica.
		s := hourlyTask(nil)
		s.now = func() time.Time { return now }
		require.NoError(t, s.pass(context.Background(), p))
		require.Len(t, p.starts, pass+1, "yield after an atomic hour exceeds the admission budget")
		require.Equal(t, end.Add(-time.Duration(pass+1)*time.Hour), p.marker)
		require.Equal(t, 1.0, testutil.ToFloat64(s.slowWindows))
	}
	require.Equal(t, p.floor, p.marker)
	require.Len(t, p.completed, 2)
}

func TestHourlyCallerCancellationStillLeavesHourOwed(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Hour)
	p := &throughputHourlyProgress{memoryHourlyProgress{
		marker: now, floor: now.Add(-time.Hour), completed: map[time.Time]bool{}, clock: &now,
	}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := hourlyTask(nil)
	s.now = func() time.Time { return now }
	require.ErrorIs(t, s.pass(ctx, p), context.Canceled)
	require.Equal(t, now, p.marker)
	require.Empty(t, p.starts)
}

func TestHourlyOldHardBudgetNeverCompletesNegativeControl(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Hour)
	end := now
	p := &throughputHourlyProgress{memoryHourlyProgress{
		marker: end, floor: end.Add(-time.Hour), completed: map[time.Time]bool{}, clock: &now,
	}}
	for pass := 0; pass < 5; pass++ {
		require.Error(t, p.refresh(context.Background(), end.Add(-time.Hour), end, hourlyPassBudget))
		require.Equal(t, end, p.marker)
		require.Empty(t, p.completed)
	}
}
