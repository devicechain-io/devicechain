// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/rdb"
)

var (
	// ErrMonth is returned for anything but a month written YYYY-MM.
	ErrMonth = errors.New("month must be written YYYY-MM")
	// ErrNotFound means nothing was ever collected for the instance or tenant.
	ErrNotFound = errors.New("no usage collected")
)

// NotAvailable names the figures no instance seals yet. They are listed, never estimated: AI
// and connector counts are lower bounds at the source, and stored bytes are not measured.
var NotAvailable = []string{"aiCalls", "connectorDispatches", "logicalBytes"}

const dayLayout = time.DateOnly

// Total adds up sealed days. Without one it is null, never zero.
type Total struct {
	Total      *int64 `json:"total"`
	SealedDays int    `json:"sealedDays"`
	// MissingDays counts closed days of the month without a sealed figure.
	MissingDays int `json:"missingDays"`
}

func (t *Total) add(n *int64) {
	if n == nil {
		return
	}
	if t.Total == nil {
		t.Total = new(int64)
	}
	*t.Total += *n
}

// day counts one closed day of a single tenant.
func (t *Total) day(n *int64) {
	t.add(n)
	if n == nil {
		t.MissingDays++
	} else {
		t.SealedDays++
	}
}

// Totals holds one Total per figure. Registered devices are counted at the end of each day, so
// their sum over a month is device-days.
type Totals struct {
	EventsIngested       Total `json:"eventsIngested"`
	RegisteredDeviceDays Total `json:"registeredDeviceDays"`
	CommandsAccepted     Total `json:"commandsAccepted"`
}

// InstanceMonth is one instance's month. A day on which any tenant's figure is missing is a
// missing day of the instance; the tenants that have one still count.
type InstanceMonth struct {
	ClusterID    string     `json:"clusterId"`
	InstanceName string     `json:"instanceName"`
	Problem      Problem    `json:"problem"`
	CollectedAt  *time.Time `json:"collectedAt"`
	AgeSeconds   *int64     `json:"ageSeconds"`
	Totals       Totals     `json:"totals"`
	// UnreportedDays lists closed days for which the instance sent no report at all.
	UnreportedDays []string `json:"unreportedDays"`
}

// Day is one day added up over the instances. A figure is null if no instance sealed it.
type Day struct {
	Day               string `json:"day"`
	EventsIngested    *int64 `json:"eventsIngested"`
	RegisteredDevices *int64 `json:"registeredDevices"`
	CommandsAccepted  *int64 `json:"commandsAccepted"`
	// Missing names the figures at least one instance has not sealed, so their sums can still grow.
	Missing []string `json:"missing"`
}

// Month is a project's usage. ClosedDays counts the month's days that have ended, in UTC.
type Month struct {
	Month        string          `json:"month"`
	ClosedDays   int             `json:"closedDays"`
	NotAvailable []string        `json:"notAvailable"`
	Instances    []InstanceMonth `json:"instances"`
	Days         []Day           `json:"days"`
}

// TenantMonth is one tenant's month on one instance.
type TenantMonth struct {
	Tenant string `json:"tenant"`
	// Epoch is empty unless the tenant took over the name of a deleted one.
	Epoch       string `json:"epoch"`
	Totals      Totals `json:"totals"`
	Corrections int64  `json:"corrections"`
}

// TenantDay is one closed day of one tenant.
type TenantDay struct {
	Day string `json:"day"`
	// State is "reported", "missing" (no report from the instance) or "absent" (the instance
	// reported the day and the tenant was not on it).
	State             string `json:"state"`
	EventsIngested    *int64 `json:"eventsIngested"`
	RegisteredDevices *int64 `json:"registeredDevices"`
	CommandsAccepted  *int64 `json:"commandsAccepted"`
}

// Correction is a sealed figure the instance replaced after it was collected.
type Correction struct {
	Day        string    `json:"day"`
	Figure     string    `json:"figure"`
	OldValue   int64     `json:"oldValue"`
	NewValue   int64     `json:"newValue"`
	RecordedAt time.Time `json:"recordedAt"`
}

// TenantDetail is one tenant's days and corrections in a month.
type TenantDetail struct {
	Days        []TenantDay  `json:"days"`
	Corrections []Correction `json:"corrections"`
}

// closedDays lists the days of month that ended before now.
func closedDays(month string, now time.Time) ([]string, error) {
	start, err := time.Parse("2006-01", month)
	if err != nil || start.Year() < 1970 {
		return nil, ErrMonth
	}
	days := []string{}
	for d := start; d.Month() == start.Month() && !d.AddDate(0, 0, 1).After(now); d = d.AddDate(0, 0, 1) {
		days = append(days, d.Format(dayLayout))
	}
	return days, nil
}

// read runs fn on one snapshot, so sums, reports and sources agree. A zero timeout is the default.
func (s *Store) read(ctx context.Context, month string, timeout time.Duration, fn func(tx *gorm.DB, days []string, now time.Time) error) error {
	return rdb.ReadSnapshotDB(ctx, s.db.WithContext(ctx), rdb.SnapshotOptions{Timeout: timeout}, func(tx *gorm.DB) error {
		now, err := rdb.WallNow(tx, s.now)
		if err != nil {
			return err
		}
		days, err := closedDays(month, now.UTC())
		if err != nil {
			return err
		}
		return fn(tx, days, now)
	})
}

// inMonth bounds a day column. Days are ISO text, so text order is date order.
func inMonth(tx *gorm.DB, project, month string) *gorm.DB {
	return tx.Where("project_id = ? AND day >= ? AND day <= ?", project, month+"-01", month+"-31")
}

type instanceKey struct{ cluster, instance string }

// reported maps each instance to the days it reported.
func reported(tx *gorm.DB, project, month string) (map[instanceKey]map[string]bool, error) {
	var rows []reportRow
	if err := inMonth(tx, project, month).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := map[instanceKey]map[string]bool{}
	for _, r := range rows {
		k := instanceKey{r.ClusterID, r.InstanceName}
		if out[k] == nil {
			out[k] = map[string]bool{}
		}
		out[k][r.Day] = true
	}
	return out, nil
}

// clusterProblems names what keeps a cluster from being read at all. Its instances are not
// collected meanwhile, so their own last outcome would look current.
func clusterProblems(tx *gorm.DB, project string) (map[string]Problem, error) {
	var clusters []clusterRow
	if err := tx.Where("project_id = ?", project).Find(&clusters).Error; err != nil {
		return nil, err
	}
	out := map[string]Problem{}
	for _, c := range clusters {
		switch {
		case !c.Connected:
			out[c.ID] = ProblemUnreachable
		case !c.EnrollmentVerified || c.RegisteredEnrollmentUID != c.CurrentEnrollmentUID:
			out[c.ID] = ProblemUnverified
		}
	}
	return out, nil
}

const figureSums = `COUNT(*) AS n,
	COUNT(events_ingested) AS events_n, CAST(SUM(events_ingested) AS BIGINT) AS events,
	COUNT(registered_devices) AS devices_n, CAST(SUM(registered_devices) AS BIGINT) AS devices,
	COUNT(commands_accepted) AS commands_n, CAST(SUM(commands_accepted) AS BIGINT) AS commands`

type sums struct {
	ClusterID, InstanceName, Tenant, Epoch, Day string
	N, EventsN, DevicesN, CommandsN             int
	Events, Devices, Commands                   *int64
}

// Month adds up a project's month by instance and by day.
func (s *Store) Month(ctx context.Context, project, month string) (Month, error) {
	out := Month{Month: month, NotAvailable: NotAvailable, Instances: []InstanceMonth{}, Days: []Day{}}
	err := s.read(ctx, month, 0, func(tx *gorm.DB, days []string, now time.Time) error {
		out.ClosedDays = len(days)
		var sources []Source
		if err := tx.Where("project_id = ?", project).Order("instance_name, cluster_id").Find(&sources).Error; err != nil {
			return err
		}
		problems, err := clusterProblems(tx, project)
		if err != nil {
			return err
		}
		reports, err := reported(tx, project, month)
		if err != nil {
			return err
		}
		var rows []sums
		if err := inMonth(tx.Model(&dayRow{}), project, month).Select("cluster_id, instance_name, day, " + figureSums).
			Group("cluster_id, instance_name, day").Scan(&rows).Error; err != nil {
			return err
		}
		type dayKey struct {
			instanceKey
			day string
		}
		byDay := make(map[dayKey]sums, len(rows))
		for _, r := range rows {
			byDay[dayKey{instanceKey{r.ClusterID, r.InstanceName}, r.Day}] = r
		}
		totals := make([]Day, len(days))
		for _, source := range sources {
			key := instanceKey{source.ClusterID, source.InstanceName}
			view := InstanceMonth{ClusterID: source.ClusterID, InstanceName: source.InstanceName,
				Problem: cmp.Or(problems[source.ClusterID], source.Problem), CollectedAt: source.CollectedAt, UnreportedDays: []string{}}
			if source.CollectedAt != nil {
				age := int64(max(0, now.Sub(*source.CollectedAt)) / time.Second)
				view.AgeSeconds = &age
			}
			for i, day := range days {
				if !reports[key][day] {
					view.UnreportedDays = append(view.UnreportedDays, day)
				}
				row := byDay[dayKey{key, day}]
				for _, f := range []struct {
					name   string
					total  *Total
					day    **int64
					sum    *int64
					sealed int
				}{
					{figureEvents, &view.Totals.EventsIngested, &totals[i].EventsIngested, row.Events, row.EventsN},
					{figureDevices, &view.Totals.RegisteredDeviceDays, &totals[i].RegisteredDevices, row.Devices, row.DevicesN},
					{figureCommands, &view.Totals.CommandsAccepted, &totals[i].CommandsAccepted, row.Commands, row.CommandsN},
				} {
					f.total.add(f.sum)
					sum := Total{Total: *f.day}
					sum.add(f.sum)
					*f.day = sum.Total
					if reports[key][day] && f.sealed == row.N {
						f.total.SealedDays++
					} else {
						f.total.MissingDays++
						if !slices.Contains(totals[i].Missing, f.name) {
							totals[i].Missing = append(totals[i].Missing, f.name)
						}
					}
				}
			}
			out.Instances = append(out.Instances, view)
		}
		for i, day := range days {
			totals[i].Day = day
			if len(sources) == 0 {
				totals[i].Missing = []string{figureEvents, figureDevices, figureCommands}
			} else if totals[i].Missing == nil {
				totals[i].Missing = []string{}
			}
		}
		out.Days = totals
		return nil
	})
	return out, err
}

// Tenants adds up one instance's month by tenant, in name order. after is the cursor of the
// last row of the page before (TenantMonth.Cursor).
func (s *Store) Tenants(ctx context.Context, project, month, cluster, instance, after string, limit int) ([]TenantMonth, error) {
	out := []TenantMonth{}
	err := s.read(ctx, month, 0, func(tx *gorm.DB, days []string, _ time.Time) error {
		reports, err := reported(tx.Where("cluster_id = ? AND instance_name = ?", cluster, instance), project, month)
		if err != nil {
			return err
		}
		tenant, epoch, _ := strings.Cut(after, "~")
		var rows []sums
		if err := inMonth(tx.Model(&dayRow{}), project, month).Select("tenant, epoch, "+figureSums).
			Where("cluster_id = ? AND instance_name = ?", cluster, instance).
			Where("(tenant > ? OR (tenant = ? AND epoch > ?))", tenant, tenant, epoch).
			Group("tenant, epoch").Order("tenant, epoch").Limit(limit).Scan(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		var fixed []struct {
			Tenant, Epoch string
			N             int64
		}
		if err := inMonth(tx.Model(&correctionRow{}), project, month).Select("tenant, epoch, COUNT(*) AS n").
			Where("cluster_id = ? AND instance_name = ? AND tenant >= ? AND tenant <= ?", cluster, instance, rows[0].Tenant, rows[len(rows)-1].Tenant).
			Group("tenant, epoch").Scan(&fixed).Error; err != nil {
			return err
		}
		unreported := len(days) - len(reports[instanceKey{cluster, instance}])
		for _, r := range rows {
			// A reported day without a row is a day the tenant was not on the instance.
			view := TenantMonth{Tenant: r.Tenant, Epoch: r.Epoch, Totals: Totals{
				EventsIngested:       Total{r.Events, r.EventsN, unreported + r.N - r.EventsN},
				RegisteredDeviceDays: Total{r.Devices, r.DevicesN, unreported + r.N - r.DevicesN},
				CommandsAccepted:     Total{r.Commands, r.CommandsN, unreported + r.N - r.CommandsN},
			}}
			for _, f := range fixed {
				if f.Tenant == r.Tenant && f.Epoch == r.Epoch {
					view.Corrections = f.N
				}
			}
			out = append(out, view)
		}
		return nil
	})
	return out, err
}

// Cursor names this row for the next page. A tenant ID never holds the separator.
func (t TenantMonth) Cursor() string { return t.Tenant + "~" + t.Epoch }

// Tenant lists every closed day of one tenant's month and the corrections to it.
func (s *Store) Tenant(ctx context.Context, project, month, cluster, instance, tenant, epoch string) (TenantDetail, error) {
	out := TenantDetail{Days: []TenantDay{}, Corrections: []Correction{}}
	err := s.read(ctx, month, 0, func(tx *gorm.DB, days []string, _ time.Time) error {
		reports, err := reported(tx.Where("cluster_id = ? AND instance_name = ?", cluster, instance), project, month)
		if err != nil {
			return err
		}
		const one = "cluster_id = ? AND instance_name = ? AND tenant = ? AND epoch = ?"
		var rows []dayRow
		if err := inMonth(tx, project, month).Where(one, cluster, instance, tenant, epoch).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return ErrNotFound
		}
		for _, day := range days {
			view := TenantDay{Day: day, State: "missing"}
			if reports[instanceKey{cluster, instance}][day] {
				view.State = "absent"
			}
			if i := slices.IndexFunc(rows, func(r dayRow) bool { return r.Day == day }); i >= 0 {
				view.State = "reported"
				view.EventsIngested, view.RegisteredDevices, view.CommandsAccepted = rows[i].EventsIngested, rows[i].RegisteredDevices, rows[i].CommandsAccepted
			}
			out.Days = append(out.Days, view)
		}
		var fixed []correctionRow
		if err := inMonth(tx, project, month).Where(one, cluster, instance, tenant, epoch).Order("id").Find(&fixed).Error; err != nil {
			return err
		}
		for _, c := range fixed {
			out.Corrections = append(out.Corrections, Correction{c.Day, c.Figure, c.OldValue, c.NewValue, c.RecordedAt})
		}
		return nil
	})
	return out, err
}
