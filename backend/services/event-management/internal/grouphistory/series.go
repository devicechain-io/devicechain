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
	"github.com/devicechain-io/dc-microservice/core"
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

type fleetBusy struct{}

func (fleetBusy) Error() string              { return "a fleet history read is already running for this tenant" }
func (fleetBusy) Extensions() map[string]any { return map[string]any{"code": "FLEET_BUSY"} }

func (s *Service) Series(ctx context.Context, group string, grid fleetseries.Grid) (*Series, error) {
	ctx, cancel := context.WithTimeout(ctx, budget)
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
	if err := s.checkWindow(grid, time.Now()); err != nil {
		return nil, err
	}
	before, err := s.Reader.Members(ctx, group)
	if err != nil {
		return nil, err
	}
	// Admit only the local work. Neither roster RPC may pin a pool slot.
	db := s.Database.DB(ctx)
	var result *Series
	read := func(session *gorm.DB) error {
		// Nested Readings and LiveDeviceReceiptBounds resolve the snapshot through
		// its manager. Bind that manager to the lock session for the whole read.
		store := &rdb.RdbManager{Database: session}
		var err error
		result, err = s.calculate(ctx, store, tenant, before, grid)
		return err
	}
	if db.Dialector.Name() == "sqlite" {
		err = read(db) // In-memory fixtures have no PostgreSQL sessions.
	} else {
		store := &rdb.RdbManager{Database: db}
		err = store.SingletonPassSession(ctx, "event-management/group-history/"+tenant, read)
	}
	if errors.Is(err, core.ErrPassSkipped) {
		return nil, fleetBusy{}
	}
	if err != nil {
		if refusal, ok := limit.As(err); ok {
			return nil, refusal
		}
		return nil, ErrUnverified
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
	return result, nil
}

func (s *Service) checkWindow(grid fleetseries.Grid, now time.Time) error {
	// Retention can drop a chunk before the scan locks it. Reserve the full
	// request budget plus a minute at the first endpoint's oldest reading.
	const margin = budget + time.Minute
	start := grid.From.Add(grid.Interval - grid.MaxAge)
	if grid.To.After(now) || grid.From.Before(now.Add(-fleetseries.MaxHistory)) ||
		(s.RetentionDays == 1 && start.Before(now.Add(-24*time.Hour+margin))) {
		return errors.New("fleet history requires closed endpoints and retained readings")
	}
	return nil
}

func (s *Service) calculate(ctx context.Context, store *rdb.RdbManager, tenant string, before *roster, grid fleetseries.Grid) (*Series, error) {
	var readings []fleetseries.Reading
	var now time.Time
	opts := rdb.SnapshotOptions{StatementTimeout: rdb.SnapshotTimeoutForCaller(ctx)}
	err := store.ReadSnapshot(ctx, opts, func(ctx context.Context, tx *gorm.DB) error {
		var err error
		now, err = rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		if err := s.checkWindow(grid, now); err != nil {
			return err
		}
		observe, inc := rdb.ObserveFreshTenantIncarnation(ctx)
		if err := rdb.CheckTenantFence(observe, tx, tenant); err != nil || !inc.Known || inc.Epoch.UTC().Format(time.RFC3339Nano) != before.Epoch {
			return ErrUnverified
		}
		readings, err = Readings(ctx, store, before.Members, grid)
		return err
	})
	if err != nil {
		return nil, err
	}
	points, err := fleetseries.Calculate(slices.Collect(maps.Values(before.Members)), readings, grid)
	if err != nil {
		return nil, err
	}
	return &Series{now.UTC(), points}, ctx.Err()
}
