// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// ParquetExpected is a precondition, never a grant. Writers recheck all
// applicable components under lock, including generation on enrollment.
type ParquetExpected struct {
	Incarnation time.Time
	Revision    int64
	Generation  int64
}

func (p ParquetExpected) Encode() (string, error) {
	raw, err := json.Marshal(p)
	return base64.RawURLEncoding.EncodeToString(raw), err
}

func DecodeParquetExpected(s string) (ParquetExpected, error) {
	var p ParquetExpected
	if len(s) <= 256 {
		raw, err := base64.RawURLEncoding.Strict().DecodeString(s)
		if err == nil && json.Unmarshal(raw, &p) == nil && p.Revision >= 0 && p.Generation >= 0 {
			if canonical, err := p.Encode(); err == nil && canonical == s {
				return p, nil
			}
		}
	}
	return ParquetExpected{}, ErrParquetRevision
}

type ParquetStatus struct {
	Export   ParquetExport
	Job      ParquetJob
	Target   ParquetTarget
	Prefix   string
	Ready    bool
	Tested   bool
	Expected ParquetExpected
	Pending  int64
	AtLeast  bool
	Last     ParquetPublication
	Missing  int64
	Hold     *string
}

// A closed export can outlive a change of destination. Use the destination
// pinned by the published run, even after the job has been deleted.
func (e ParquetExport) ManifestKey(destinationID string, relative *string) *string {
	if relative == nil || destinationID == "" || e.Token == "" {
		return nil
	}
	key := parquetPrefix(destinationID) + e.Token + "/" + *relative
	return &key
}

type ParquetPublication struct {
	DestinationID string
	FinishedAt    *time.Time
	RootKey       *string
	RootSHA256    []byte `gorm:"column:root_sha256"`
}

func (e ParquetExport) runs(q *gorm.DB) *gorm.DB {
	return q.Where("tenant_id = ? AND incarnation = ? AND export_id = ? AND revision = ?", e.TenantId, e.Incarnation, e.Token, e.Generation)
}

func (a *Api) ParquetStatus(ctx context.Context) (*ParquetStatus, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) {
		return nil, core.ErrNoTenant
	}
	var s ParquetStatus
	err := a.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{}, func(ctx context.Context, tx *gorm.DB) error {
		fresh, _ := rdb.ObserveFreshTenantIncarnation(ctx)
		epoch, err := usageTenantEpoch(tx.WithContext(fresh), tenant)
		if err != nil {
			return err
		}
		current := tx.Where("tenant_id = ? AND incarnation = ?", tenant, epoch).Session(&gorm.Session{})
		var d ParquetDestination
		if err := current.Find(&s.Export).Error; err != nil {
			return err
		}
		if err := current.Find(&d).Error; err != nil {
			return err
		}
		s.Expected = ParquetExpected{epoch.UTC(), s.Export.Revision, d.Generation}
		s.Target, s.Prefix, s.Ready = d.ParquetTarget, d.Prefix, d.DestinationID != "" && d.CredentialRef == d.credentialName()
		s.Tested = d.ProbedAt != nil && d.Generation > 0 && d.ProbedGeneration == d.Generation
		if s.Export.Token == "" {
			return nil
		}
		e := s.Export
		if err := e.runs(tx).Find(&s.Job).Error; err != nil {
			return err
		}
		// Include assigned markers until settlement deletes them. Seek the primary
		// key prefix and stop at one capture page plus a lookahead.
		const bound = 5_000
		var counts []int64
		if err := tx.Model(&ParquetMarker{}).Where("tenant_id = ? AND export_id = ?", tenant, e.Token).
			Order("batch_id").Limit(bound+1).Pluck("count", &counts).Error; err != nil {
			return err
		}
		s.AtLeast = len(counts) > bound
		for _, count := range counts[:min(len(counts), bound)] {
			s.Pending += count
		}
		published := e.runs(tx.Model(&ParquetRun{})).Where("state = ?", ParquetRunPublished).Session(&gorm.Session{})
		if err := published.Select("finished_at, destination_id, root_key, root_sha256").
			Order(ParquetRun{}.DefaultOrder()).Limit(1).Find(&s.Last).Error; err != nil {
			return err
		}
		s.Last.RootKey = e.ManifestKey(s.Last.DestinationID, s.Last.RootKey)
		if err := published.Select("COALESCE(SUM(missing), 0)").Find(&s.Missing).Error; err != nil {
			return err
		}
		var held ParquetRun
		if err := e.runs(tx).Select("error_class").Where("state = ?", ParquetRunHold).Limit(1).Find(&held).Error; err != nil {
			return err
		}
		if held.ErrorClass == "CONFLICT" || held.ErrorClass == "TRANSIENT" {
			s.Hold = &held.ErrorClass
		}
		return nil
	})
	return &s, err
}

func (ParquetRun) DefaultOrder() string { return "parquet_runs.cycle DESC, parquet_runs.part DESC" }
func (ParquetGap) DefaultOrder() string { return "parquet_gaps.batch_id" }

type ParquetHistory struct {
	ParquetRun
	NewRows, AlreadyPublished, Missing int64
	RootKey                            *string
}

type runPosition struct {
	Cycle time.Time
	Part  int
}

func (a *Api) ParquetRuns(ctx context.Context, e ParquetExport, page rdb.KeysetPage) ([]ParquetHistory, *string, error) {
	page.Feed, page.Filters, page.Empty = "parquet-runs", e.Token, e.Token == ""
	rows, pag, cursor, err := rdb.FindKeysetPage(ctx, a.RDB, ParquetRun{}, func(q *gorm.DB) *gorm.DB {
		return e.runs(q).Select("tenant_id, run_id, destination_id, cycle, part, state, new_rows, already_published, missing, finished_at, root_key")
	}, page, func(r ParquetHistory) runPosition {
		return runPosition{r.Cycle, r.Part}
	}, func(q *gorm.DB, k runPosition) *gorm.DB {
		return q.Where("(cycle, part) < (?, ?)", k.Cycle, k.Part)
	})
	if err == nil && !*pag.HasMore {
		cursor = nil
	}
	return rows, cursor, err
}

func (a *Api) ParquetGaps(ctx context.Context, e ParquetExport, run string, page rdb.KeysetPage) ([]ParquetGap, *string, error) {
	page.Feed, page.Filters = "parquet-gaps", []string{e.Token, run}
	rows, pag, cursor, err := rdb.FindKeysetPage(ctx, a.RDB, ParquetGap{}, func(q *gorm.DB) *gorm.DB {
		parent := e.runs(a.RDB.DB(ctx).Model(&ParquetRun{})).Where("run_id = ?", run).Select("run_id")
		return q.Where("tenant_id = ? AND run_id IN (?)", e.TenantId, parent)
	}, page, func(g ParquetGap) int64 { return g.BatchID }, func(q *gorm.DB, k int64) *gorm.DB {
		return q.Where("batch_id > ?", k)
	})
	if err == nil && !*pag.HasMore {
		cursor = nil
	}
	return rows, cursor, err
}
