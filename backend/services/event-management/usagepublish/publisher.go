// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package usagepublish writes the instance's sealed daily usage to ConfigMaps in its own
// namespace, where a provider can read it with a read-only Kubernetes credential.
package usagepublish

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/incluster"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/devicechain-io/dc-microservice/usagefeed"
	"github.com/devicechain-io/dc-microservice/usagereport"
)

// EnvEnabled turns the publisher on. The chart sets it together with the credential. It is an
// environment variable and not configuration, so a pod of an earlier release still parses
// everything it is given.
const EnvEnabled = "DC_USAGE_REPORTS"

const (
	// Interval is short enough that a day is published soon after its last hour is final.
	Interval = time.Hour
	lockName = "event-management/usage-publish"
	// recentDays is how far back a pass asks the other areas for figures it does not have.
	// The first pass of a process asks for the whole window.
	recentDays = 7
	// wrongDate is how far ahead of the clock a published report is taken for an error and
	// replaced. No provider accepts one, and it would block its slot until that date.
	wrongDate = 24 * time.Hour
)

// Enabled reads the opt-in. A typo refuses to start instead of deciding either way.
func Enabled(getenv func(string) string) (bool, error) {
	switch v := getenv(EnvEnabled); v {
	case "", "false":
		return false, nil
	case "true":
		return true, nil
	default:
		return false, fmt.Errorf("%s must be true or false", EnvEnabled)
	}
}

// Publisher brings all slots up to the store's current figures in each pass. Every replica
// runs it and the database lock lets one through.
type Publisher struct {
	*core.PeriodicTask

	instance string
	tenants  func(context.Context) ([]admission, error)
	usage    usageSource
	epoch    func(context.Context, string) (time.Time, error)
	now      func(context.Context) (time.Time, error)
	open     func() (slotStore, func(), error)
	// caughtUp is set once every peer has answered for the whole window.
	caughtUp bool
}

// admission is a tenant and when it was created.
type admission struct {
	Token     string
	CreatedAt time.Time
}

type usageSource interface {
	RefreshUsageDimensions(ctx context.Context, tenant string, from, to time.Time, inventory, commands bool) bool
	TenantEventUsage(ctx context.Context, tenant string, from, to time.Time) ([]model.TenantEventUsageDay, error)
}

// New builds the publisher. um lists the instance's tenants.
func New(ms *core.Microservice, db *rdb.RdbManager, api *model.Api, um svcclient.Seam) *Publisher {
	p := &Publisher{
		instance: ms.InstanceId,
		usage:    api,
		tenants: func(ctx context.Context) ([]admission, error) {
			return admissions(ctx, um, ms.InstanceId)
		},
		epoch: func(ctx context.Context, tenant string) (time.Time, error) {
			current, err := usagefeed.Incarnation(db.DB(core.WithTenant(ctx, tenant)), tenant)
			return current.Epoch, err
		},
		now: func(ctx context.Context) (time.Time, error) {
			// System context: reads the database clock, no table.
			return rdb.WallNow(db.DB(core.WithSystemContext(ctx)), time.Now)
		},
		open: func() (slotStore, func(), error) {
			cluster, err := incluster.Open(os.Getenv, Mount)
			if err != nil {
				return nil, nil, err
			}
			return configMaps{cluster, ms.InstanceId}, cluster.Close, nil
		},
	}
	p.PeriodicTask = core.NewPeriodicTask(ms.FunctionalArea, "usage-publish", Interval, func(ctx context.Context) error {
		return db.SingletonPass(ctx, lockName, func() error { return p.publish(ctx) })
	}, core.NewNoOpLifecycleCallbacks(), ms.NewPeriodicTaskMetrics("usage_publish"), core.WithImmediateFirstPass())
	return p
}

// admissions walks every page of the tenant list. The pages follow the token, so a tenant that
// exists throughout is always listed. One created or deleted during the walk may be left out: it
// is then absent from this pass, never zero.
func admissions(ctx context.Context, um svcclient.Seam, instance string) ([]admission, error) {
	var all []admission
	var after *string
	for {
		var out struct {
			TenantAdmissions struct {
				Entries    []admission
				NextCursor *string
			}
		}
		if err := um.Client.Query(ctx, um.URL, instance, `query($after: String) {
			tenantAdmissions(after: $after) { entries { token createdAt } nextCursor }
		}`, map[string]any{"after": after}, &out); err != nil {
			return nil, err
		}
		all = append(all, out.TenantAdmissions.Entries...)
		if after = out.TenantAdmissions.NextCursor; after == nil {
			return all, nil
		}
	}
}

func (p *Publisher) publish(ctx context.Context) error {
	now, err := p.now(ctx)
	if err != nil {
		return fmt.Errorf("reading the usage publish clock: %w", err)
	}
	last := usagefeed.Floor(now).AddDate(0, 0, -1)
	first := last.AddDate(0, 0, 1-usagereport.Slots)
	reports, err := p.collect(ctx, first, last)
	if err != nil {
		return err
	}
	store, closeStore, err := p.open()
	if err != nil {
		return fmt.Errorf("opening the usage report ConfigMaps: %w", err)
	}
	defer closeStore()
	var failed int
	var lastErr error
	for i := range reports {
		if err := p.publishDay(ctx, store, reports[i], now); err != nil {
			failed, lastErr = failed+1, fmt.Errorf("usage report for %s: %w", reports[i].Day, err)
			log.Error().Err(err).Str("day", reports[i].Day).Msg("A day of usage could not be published.")
		}
	}
	return core.PassResult(len(reports), failed, lastErr)
}

// collect builds one report per day from first to last. Any tenant that cannot be read fails
// the pass: a report without it would say the tenant was not on the instance.
func (p *Publisher) collect(ctx context.Context, first, last time.Time) ([]usagereport.Report, error) {
	tenants, err := p.tenants(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing tenants for usage reports: %w", err)
	}
	slices.SortFunc(tenants, func(a, b admission) int { return strings.Compare(a.Token, b.Token) })
	reports := make([]usagereport.Report, 0, usagereport.Slots)
	for day := first; !day.After(last); day = day.AddDate(0, 0, 1) {
		reports = append(reports, usagereport.Report{Instance: p.instance, Day: day.Format(usagefeed.DayLayout), Tenants: []usagereport.Tenant{}})
	}
	ask := first
	if p.caughtUp {
		ask = last.AddDate(0, 0, 1-recentDays)
	}
	answered := true
	for _, admitted := range tenants {
		tenant := admitted.Token
		epoch, err := p.epoch(ctx, tenant)
		if errors.Is(err, rdb.ErrTenantPurged) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("reading tenant %q for usage reports: %w", tenant, err)
		}
		answered = p.usage.RefreshUsageDimensions(ctx, tenant, ask, last, true, true) && answered
		days, err := p.usage.TenantEventUsage(ctx, tenant, first, last)
		if err != nil {
			return nil, err
		}
		after, err := p.epoch(ctx, tenant)
		if errors.Is(err, rdb.ErrTenantPurged) {
			continue
		}
		if err != nil || !after.Equal(epoch) || len(days) != len(reports) {
			return nil, errors.Join(err, fmt.Errorf("tenant %q changed while its usage was read", tenant))
		}
		created := usagefeed.Floor(admitted.CreatedAt)
		for i, day := range days {
			if day.Day.Before(created) {
				continue // the store fills these days with zero
			}
			if !epoch.IsZero() && day.Day.Before(usagefeed.Floor(epoch)) {
				continue // the previous holder of the name had this day
			}
			row := usagereport.Tenant{Token: tenant, Epoch: usagereport.FormatEpoch(epoch),
				RegisteredDevices: day.RegisteredDevices, CommandsAccepted: day.CommandsAccepted}
			if day.Complete {
				row.EventsIngested = &day.EventsIngested
			}
			reports[i].Tenants = append(reports[i].Tenants, row)
		}
	}
	p.caughtUp = p.caughtUp || answered
	return reports, nil
}

// publishDay replaces the slot only when a figure changed. now is from before the figures were
// read, so a document at or after it can hold newer ones: a replica that lost the lock drops its
// report, and so does a pass after the clock went back until the clock has caught up.
func (p *Publisher) publishDay(ctx context.Context, store slotStore, report usagereport.Report, now time.Time) error {
	day, err := time.Parse(usagefeed.DayLayout, report.Day)
	if err != nil {
		return err
	}
	slot := usagereport.Slot(day)
	raw, version, err := store.read(ctx, slot)
	if err != nil {
		return err
	}
	report.PublishedAt = now.UTC().Truncate(time.Microsecond)
	// An unreadable document is replaced like an empty one.
	if previous, err := usagereport.Decode(raw, p.instance, slot); err == nil {
		// The date comes first: a reader refuses a wrong one, so the figures under it never arrived.
		if !report.PublishedAt.After(previous.PublishedAt) {
			if current, err := p.now(ctx); err != nil || !previous.PublishedAt.After(current.Add(wrongDate)) {
				return err
			}
		} else if previous.Day == report.Day && slices.EqualFunc(previous.Tenants, report.Tenants, sameFigures) {
			return nil
		}
	}
	next, err := usagereport.Encode(report)
	if errors.Is(err, usagereport.ErrTooLarge) && raw != nil {
		// Leave no older day in the slot: it can hold a tenant that has since been purged.
		return errors.Join(err, store.write(ctx, slot, nil, version))
	}
	if err != nil {
		return err
	}
	return store.write(ctx, slot, next, version)
}

func sameFigures(a, b usagereport.Tenant) bool {
	return a.Token == b.Token && a.Epoch == b.Epoch && same(a.EventsIngested, b.EventsIngested) &&
		same(a.RegisteredDevices, b.RegisteredDevices) && same(a.CommandsAccepted, b.CommandsAccepted)
}

func same(a, b *int64) bool { return a == b || (a != nil && b != nil && *a == *b) }
