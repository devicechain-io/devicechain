// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package trial reads raw evidence for a frozen comparison window.
package trial

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/devicechain-io/dc-event-management/internal/fleetseries"
	"github.com/devicechain-io/dc-event-management/internal/grouphistory"
	"github.com/devicechain-io/dc-microservice/comparison"
	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// Retention holds the owner's resolved raw history limits for this tenant.
// Zero means explicitly unlimited. Supply a negative value for unknown.
type Retention struct{ TenantDays, InstanceDays int }

// Evidence.Verified attests only to the complete raw scan. The owner must
// still verify the frozen roster, physical units and operating conditions
// before setting Reading.Verified for Reduce.
type Evidence struct {
	Samples  map[uint64][]comparison.Sample
	SealedAt time.Time
	Verified bool
}

var (
	errUnverified = errors.New("unverified comparison window")
	ErrBusy       = errors.New("comparison busy, try again")
	ErrOpen       = errors.New("comparison window not sealed")
)

// Read takes a trusted owner snapshot of the devices, including their
// incarnations. A silent device has an empty slice under its device ID.
func Read(ctx context.Context, db *rdb.RdbManager, devices []comparison.Pin, w comparison.Window, m comparison.Metric, retention Retention) (Evidence, error) {
	if len(devices) > comparison.MaxDevices {
		return Evidence{}, limit.Exceeded("comparison devices", len(devices), comparison.MaxDevices)
	}
	if len(devices) == 0 || !w.Valid() || !m.ValidMeasurements() || m.Tolerance < 0 || m.Name == m.LoadMetric {
		return Evidence{}, errUnverified
	}
	units := map[string]string{m.Name: m.Unit, m.LoadMetric: m.LoadUnit}
	for name, unit := range units {
		if strings.TrimSpace(name) == "" || strings.TrimSpace(unit) == "" {
			return Evidence{}, errUnverified
		}
	}
	tenant := devices[0].Tenant
	roster := make(map[string]uint64, len(devices))
	pins := make(map[uint64]comparison.Pin, len(devices))
	samples := make(map[uint64][]comparison.Sample, len(devices))
	for _, id := range devices {
		if !id.Valid() || id.Tenant != tenant || roster[id.Token] != 0 || pins[id.Incarnation].DeviceID != 0 {
			return Evidence{}, errUnverified
		}
		if _, duplicate := samples[id.DeviceID]; duplicate {
			return Evidence{}, errUnverified
		}
		roster[id.Token] = id.Incarnation
		pins[id.Incarnation] = id
		samples[id.DeviceID] = nil
	}
	scan := grouphistory.Scan{
		Members: roster, Names: []string{m.Name, m.LoadMetric},
		Start: w.Start, Last: w.End().Add(-time.Microsecond),
	}
	var sealed time.Time
	check := func(ctx context.Context, tx *gorm.DB, caller string) error {
		if caller != tenant.ID {
			return errUnverified
		}
		var err error
		sealed, err = seal(ctx, tx, tenant, w, retention)
		return err
	}
	err := scan.Read(ctx, db, check, func(r fleetseries.Reading) error {
		if err := r.ValidateNumber(); err != nil {
			return err
		}
		id := pins[r.DeviceID]
		if id.DeviceID == 0 || r.Unit != units[r.Name] {
			return errUnverified
		}
		samples[id.DeviceID] = append(samples[id.DeviceID], comparison.Sample{
			Pin: id, PayloadID: string(r.PayloadID), At: r.Occurred.UTC(),
			Name: r.Name, Unit: r.Unit, Value: *r.Value,
		})
		return nil
	})
	if err != nil {
		return Evidence{}, err
	}
	return Evidence{Samples: samples, SealedAt: sealed, Verified: true}, nil
}

func seal(ctx context.Context, tx *gorm.DB, tenant comparison.Tenant, w comparison.Window, retention Retention) (time.Time, error) {
	now, err := rdb.WallNow(tx, time.Now)
	if err != nil {
		return time.Time{}, err
	}
	sealed := now.UTC()
	if tx.Dialector.Name() == "postgres" {
		// The repeatable-read snapshot may predate the wall sample. Require
		// the transaction itself to have begun after the lateness allowance.
		key := rdb.AdvisoryLockKey("comparison:" + tenant.ID)
		var acquired bool
		row := tx.Raw("SELECT transaction_timestamp(), pg_try_advisory_xact_lock(?)", key).Row()
		if err := row.Scan(&sealed, &acquired); err != nil {
			return time.Time{}, err
		}
		if !acquired {
			return time.Time{}, ErrBusy
		}
	}
	if sealed.Before(w.SealAfter()) || now.Before(w.SealAfter()) {
		return time.Time{}, ErrOpen
	}
	for _, days := range []int{retention.TenantDays, retention.InstanceDays} {
		if days < 0 || (days > 0 && w.Start.Before(now.UTC().AddDate(0, 0, -days))) {
			return time.Time{}, errUnverified
		}
	}
	observe, inc := rdb.ObserveFreshTenantIncarnation(ctx)
	if err := rdb.CheckTenantFence(observe, tx, tenant.ID); err != nil || !inc.Known || !inc.Epoch.Equal(tenant.Epoch) {
		return time.Time{}, errUnverified
	}
	return sealed.UTC(), nil
}
