// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package usage keeps the sealed daily usage a provider collects from its enrolled instances,
// and adds it up by instance, tenant and month.
package usage

import (
	"context"
	"errors"
	"slices"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/usagereport"
)

// Problem says why the last collection from an instance brought nothing new. Stored figures
// stay as they are.
type Problem string

const (
	ProblemNone Problem = ""
	// ProblemOff: the instance has no usage reports. They are off, or its release has none.
	ProblemOff Problem = "off"
	// ProblemDenied: the enrollment's credential may not read the reports.
	ProblemDenied Problem = "denied"
	// ProblemUnreachable: the cluster did not answer.
	ProblemUnreachable Problem = "unreachable"
	// ProblemUnverified: the cluster answers, but its enrollment is not the registered one or
	// is not verified, so nothing is read from it.
	ProblemUnverified Problem = "unverified"
	// ProblemDamaged: at least one report is missing or was refused. The others were stored.
	ProblemDamaged Problem = "damaged"
)

// Store holds collected usage in the fleet database.
type Store struct {
	db  *gorm.DB
	now func() time.Time
}

func NewStore(db *gorm.DB) *Store { return &Store{db: db, now: time.Now} }

// Source is one instance usage is collected from. Its cluster and name identify it. A new
// enrollment and a re-created Instance object get new UIDs and would count the same days again.
type Source struct {
	ProjectID    string `gorm:"primaryKey"`
	ClusterID    string `gorm:"primaryKey"`
	InstanceName string `gorm:"primaryKey"`
	CheckedAt    time.Time
	CollectedAt  *time.Time
	Problem      Problem
	// EnrollmentUID is the enrollment the source was listed under. It is read from the cluster
	// and not stored.
	EnrollmentUID string `gorm:"->"`
}

func (Source) TableName() string { return "provider_usage_sources" }

type reportRow struct {
	ProjectID    string `gorm:"primaryKey"`
	ClusterID    string `gorm:"primaryKey"`
	InstanceName string `gorm:"primaryKey"`
	Day          string `gorm:"primaryKey"`
	PublishedAt  time.Time
	CollectedAt  time.Time
}

func (reportRow) TableName() string { return "provider_usage_reports" }

type dayRow struct {
	ProjectID         string `gorm:"primaryKey"`
	ClusterID         string `gorm:"primaryKey"`
	InstanceName      string `gorm:"primaryKey"`
	Tenant            string `gorm:"primaryKey"`
	Epoch             string `gorm:"primaryKey"`
	Day               string `gorm:"primaryKey"`
	EventsIngested    *int64
	RegisteredDevices *int64
	CommandsAccepted  *int64
}

func (dayRow) TableName() string { return "provider_usage_days" }

type correctionRow struct {
	ID                                 int64 `gorm:"primaryKey"`
	ProjectID, ClusterID, InstanceName string
	Tenant, Epoch, Day, Figure         string
	OldValue, NewValue                 int64
	PublishedAt, RecordedAt            time.Time
}

func (correctionRow) TableName() string { return "provider_usage_corrections" }

// instanceRow is the inventory row of an observed instance, which package provider owns and writes.
type instanceRow struct{}

func (instanceRow) TableName() string { return "provider_instances" }

// clusterRow is the enrolled cluster, owned by package provider like instanceRow.
type clusterRow struct {
	ID                      string `gorm:"primaryKey"`
	Connected               bool
	EnrollmentVerified      bool
	RegisteredEnrollmentUID string
	CurrentEnrollmentUID    string
}

func (clusterRow) TableName() string { return "provider_clusters" }

var sourceKey = []clause.Column{{Name: "project_id"}, {Name: "cluster_id"}, {Name: "instance_name"}}

const (
	figureEvents   = "eventsIngested"
	figureDevices  = "registeredDevices"
	figureCommands = "commandsAccepted"
)

// Sources lists the instances to collect from on one cluster: those present under its verified,
// current enrollment.
func (s *Store) Sources(ctx context.Context, project, cluster string) ([]Source, error) {
	var out []Source
	err := s.db.WithContext(ctx).Model(&instanceRow{}).
		Select("provider_instances.project_id, provider_instances.cluster_id, provider_instances.instance_name, provider_instances.enrollment_uid").
		Joins("JOIN provider_clusters AS c ON c.project_id = provider_instances.project_id AND c.id = provider_instances.cluster_id").
		Where("provider_instances.project_id = ? AND provider_instances.cluster_id = ? AND provider_instances.instance_uid IS NOT NULL AND NOT provider_instances.deleting", project, cluster).
		Where("c.enrollment_verified AND c.registered_enrollment_uid = c.current_enrollment_uid AND provider_instances.enrollment_uid = c.current_enrollment_uid").
		Order("provider_instances.instance_name").Scan(&out).Error
	return out, err
}

// errEnrollmentChanged means the cluster's enrollment is no longer the one the source was read
// under. What was read may come from another cluster and is not stored.
var errEnrollmentChanged = errors.New("the enrollment changed while usage was collected")

// maxHeld bounds one instance's day together with the tenants that later reports no longer name.
// It is far above what one report holds, so those do not block a correction. With the largest
// valid figures a full month still sums to 3.1e17, which is exact in 64 bits.
const maxHeld = 10 * usagereport.MaxTenants

var (
	errNotVerified = errors.New("the cluster's live enrollment could not be verified")
	// errRefused means the report can never be stored as it is.
	errRefused = errors.New("the usage report is refused")
)

// enrolled runs fn in a transaction that holds the source's enrollment in place. Reading a
// cluster takes up to instanceTimeout, so every write checks the enrollment again. An observation
// updates the cluster's row before anything else, so it waits here.
func (s *Store) enrolled(ctx context.Context, source Source, fn func(tx *gorm.DB) error) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var held []string
		if err := tx.Model(&clusterRow{}).Clauses(clause.Locking{Strength: "SHARE"}).
			Where("project_id = ? AND id = ? AND enrollment_verified", source.ProjectID, source.ClusterID).
			Where("current_enrollment_uid = ? AND registered_enrollment_uid = ?", source.EnrollmentUID, source.EnrollmentUID).
			Pluck("id", &held).Error; err != nil {
			return err
		}
		if len(held) == 0 {
			return errEnrollmentChanged
		}
		return fn(tx)
	})
}

// Register makes the source known before its first report. It leaves a known one as it is.
func (s *Store) Register(ctx context.Context, source Source) error {
	source.Problem = ProblemUnreachable // until the first collection says otherwise
	return s.enrolled(ctx, source, func(tx *gorm.DB) error {
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&source).Error
	})
}

// Checked records the outcome of one collection. Only a complete one moves CollectedAt.
func (s *Store) Checked(ctx context.Context, source Source, problem Problem) error {
	return s.enrolled(ctx, source, func(tx *gorm.DB) error {
		now, err := rdb.WallNow(tx, s.now)
		if err != nil {
			return err
		}
		source.CheckedAt, source.CollectedAt, source.Problem = now, nil, problem
		update := []string{"checked_at", "problem"}
		if problem == ProblemNone {
			source.CollectedAt = &now
			update = append(update, "collected_at")
		}
		return tx.Model(&source).Select(update).Updates(&source).Error
	})
}

// Apply stores one day's report unless the store already holds this publication or a later one.
// A sealed figure is only ever replaced by another sealed figure, and the change is recorded.
// The source must be registered. A report from the future is refused, and so is one with more
// than usagereport.MaxTenants tenants or one that would take the day past maxHeld.
func (s *Store) Apply(ctx context.Context, source Source, report usagereport.Report) error {
	return s.enrolled(ctx, source, func(tx *gorm.DB) error {
		now, err := rdb.WallNow(tx, s.now)
		if err != nil {
			return err
		}
		if err := report.CheckTime(now); err != nil {
			return errors.Join(errRefused, err)
		}
		// Taking the report's row also makes a second collector of the same day wait here.
		claimed := tx.Clauses(clause.OnConflict{
			Columns:   append(slices.Clone(sourceKey), clause.Column{Name: "day"}),
			DoUpdates: clause.AssignmentColumns([]string{"published_at", "collected_at"}),
			Where:     clause.Where{Exprs: []clause.Expression{clause.Expr{SQL: "provider_usage_reports.published_at < excluded.published_at"}}},
		}).Create(&reportRow{ProjectID: source.ProjectID, ClusterID: source.ClusterID, InstanceName: source.InstanceName, Day: report.Day,
			PublishedAt: report.PublishedAt, CollectedAt: now})
		if claimed.Error != nil || claimed.RowsAffected == 0 {
			return claimed.Error
		}
		if len(report.Tenants) > usagereport.MaxTenants {
			return errRefused
		}
		day := func() *gorm.DB {
			return tx.Model(&dayRow{}).Where("project_id = ? AND cluster_id = ? AND instance_name = ? AND day = ?", source.ProjectID, source.ClusterID, source.InstanceName, report.Day)
		}
		var total int64
		if err := day().Count(&total).Error; err != nil {
			return err
		}
		tokens := make([]string, len(report.Tenants))
		for i, t := range report.Tenants {
			tokens[i] = t.Token
		}
		// Only the rows this report names: a day can hold ten times as many.
		stored, err := rdb.LoadByKeyBatches(tokens, func(batch []string) (rows []dayRow, err error) {
			err = day().Where("tenant IN ?", batch).Find(&rows).Error
			return rows, err
		})
		if err != nil {
			return err
		}
		type key struct{ tenant, epoch string }
		held := make(map[key]dayRow, len(stored))
		for _, row := range stored {
			held[key{row.Tenant, row.Epoch}] = row
		}
		added := int64(0)
		for _, t := range report.Tenants {
			if _, known := held[key{t.Token, t.Epoch}]; !known {
				added++
			}
		}
		if total+added > maxHeld {
			return errRefused
		}
		var rows []dayRow
		var corrections []correctionRow
		for _, t := range report.Tenants {
			old := held[key{t.Token, t.Epoch}]
			row := dayRow{ProjectID: source.ProjectID, ClusterID: source.ClusterID, InstanceName: source.InstanceName, Tenant: t.Token, Epoch: t.Epoch, Day: report.Day}
			for _, f := range []struct {
				name     string
				old, new *int64
				out      **int64
			}{
				{figureEvents, old.EventsIngested, t.EventsIngested, &row.EventsIngested},
				{figureDevices, old.RegisteredDevices, t.RegisteredDevices, &row.RegisteredDevices},
				{figureCommands, old.CommandsAccepted, t.CommandsAccepted, &row.CommandsAccepted},
			} {
				*f.out = f.new
				if f.new == nil {
					*f.out = f.old
				} else if f.old != nil && *f.old != *f.new {
					corrections = append(corrections, correctionRow{ProjectID: source.ProjectID, ClusterID: source.ClusterID, InstanceName: source.InstanceName,
						Tenant: t.Token, Epoch: t.Epoch, Day: report.Day, Figure: f.name, OldValue: *f.old, NewValue: *f.new,
						PublishedAt: report.PublishedAt, RecordedAt: now})
				}
			}
			rows = append(rows, row)
		}
		if len(rows) > 0 {
			if err := rdb.CreateChunked(tx.Clauses(clause.OnConflict{
				Columns:   append(slices.Clone(sourceKey), clause.Column{Name: "tenant"}, clause.Column{Name: "epoch"}, clause.Column{Name: "day"}),
				DoUpdates: clause.AssignmentColumns([]string{"events_ingested", "registered_devices", "commands_accepted"}),
			}), &rows).Error; err != nil {
				return err
			}
		}
		if len(corrections) == 0 {
			return nil
		}
		return rdb.CreateChunked(tx, &corrections).Error
	})
}
