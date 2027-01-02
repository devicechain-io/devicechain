// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package grouphistory

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/devicechain-io/dc-event-management/internal/fleetseries"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

type Service struct {
	Reader        *Reader
	Database      *rdb.RdbManager
	Tenants       []string
	RetentionDays int
}

type Series struct {
	CalculatedAt time.Time
	Points       []fleetseries.Point
}

func (s *Service) Series(ctx context.Context, group string, grid fleetseries.Grid) (*Series, error) {
	ctx, cancel := context.WithTimeout(ctx, ReadBudget)
	defer cancel()
	tenant, err := historyTenant(ctx)
	if err != nil {
		return nil, err
	}
	if s == nil || s.Reader == nil || !slices.Contains(s.Tenants, tenant) {
		return nil, auth.ErrForbidden
	}
	if err := grid.Validate(0); err != nil {
		return nil, err
	}
	// Check before contacting either store, then against the snapshot clock.
	// Only a one-day retention can cut into the first endpoint's lookback.
	check := func(now time.Time) error {
		if grid.To.After(now) || grid.From.Before(now.Add(-fleetseries.MaxHistory)) ||
			(s.RetentionDays == 1 && grid.From.Add(grid.Interval-grid.MaxAge).Before(now.Add(-24*time.Hour))) {
			return errors.New("fleet history requires closed endpoints and retained readings")
		}
		return nil
	}
	if err := check(time.Now()); err != nil {
		return nil, err
	}
	before, err := s.Reader.Members(ctx, group)
	if err != nil {
		return nil, err
	}
	var readings []fleetseries.Reading
	var now time.Time
	err = s.Database.ReadSnapshot(ctx, rdb.SnapshotOptions{StatementTimeout: rdb.SnapshotTimeoutForCaller(ctx)}, func(ctx context.Context, tx *gorm.DB) error {
		var err error
		now, err = rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		if err := check(now); err != nil {
			return err
		}
		observe, inc := rdb.ObserveFreshTenantIncarnation(ctx)
		if err := rdb.CheckTenantFence(observe, tx, tenant); err != nil || !inc.Known || inc.Epoch.UTC().Format(time.RFC3339Nano) != before.Epoch {
			return ErrUnverified
		}
		readings, err = Readings(ctx, s.Database, before.Members, grid)
		return err
	})
	if err != nil {
		if refusal, ok := limit.As(err); ok {
			return nil, refusal
		}
		return nil, ErrUnverified
	}
	points, err := fleetseries.Calculate(slices.Collect(maps.Values(before.Members)), readings, grid)
	if err != nil {
		return nil, err
	}
	after, err := s.Reader.Members(ctx, group)
	if err != nil {
		return nil, err
	}
	if before.GroupID != after.GroupID || before.Epoch != after.Epoch || *before.Version != *after.Version || !maps.Equal(before.Members, after.Members) {
		return nil, ErrUnverified
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &Series{now.UTC(), points}, nil
}
