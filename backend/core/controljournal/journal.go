// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package controljournal stores shadow observations in the effect owner's database.
package controljournal

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Stage string

const (
	StageCommandEnqueue       Stage = "command_enqueue"
	StageAttributeObservation Stage = "attribute_observation"
)

const BaselineCommitted = "COMMITTED"

var (
	ErrUnsupportedProtocol = errors.New("control admission evidence protocol is unsupported")
	ErrInvalidEvidence     = errors.New("control admission evidence is invalid")
)

func ClaimReadFailure(err error) control.Decision {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return control.UnknownDecision(control.ReasonTimeout)
	case errors.Is(err, ErrUnsupportedProtocol):
		return control.UnknownDecision(control.ReasonUnsupportedProtocol)
	case errors.Is(err, ErrInvalidEvidence):
		return control.UnknownDecision(control.ReasonInvalidEvidence)
	default:
		return control.UnknownDecision(control.ReasonClaimStoreUnavailable)
	}
}

// Row holds one observation of a tenant effect. The composite key also makes
// retrying an append safe when the first insert's acknowledgement was lost.
// TenantId is consumed by tenant scoping, the erasure fence and catalog purge.
type Row struct {
	TenantId       string `gorm:"primaryKey;size:128"`
	Stage          Stage  `gorm:"primaryKey;size:32"`
	EffectID       string `gorm:"column:effect_id;primaryKey;size:256"`
	Attempt        int64  `gorm:"primaryKey;autoIncrement:false"`
	Point          string `gorm:"primaryKey;size:256"`
	Device         string
	Class          control.Class
	Kind           control.Kind
	Writer         string
	Decision       control.Decision `gorm:"embedded"`
	Mode           control.Mode
	PolicyRevision int64
	Action         control.Action
	Baseline       string
	BaselineReason string
	Duration       time.Duration `gorm:"-"`
}

func (Row) TableName() string { return "control_admission_journal" }

// Policy is the local tenant policy projection. A missing row inherits the
// v1.12 instance default, SHADOW.
type Policy struct {
	TenantId  string `gorm:"primaryKey;size:128"`
	Requested control.Mode
	Effective control.Mode
	Revision  int64
	SyncedAt  time.Time
}

func (Policy) TableName() string { return "control_admission_policies" }

func readPolicy(ctx context.Context, db *rdb.RdbManager) (control.Mode, int64, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return control.ModeShadow, 0, core.ErrNoTenant
	}
	var policy Policy
	err := db.DB(ctx).Where("tenant_id = ?", tenant).Take(&policy).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return control.ModeShadow, 0, nil
	}
	if err != nil {
		return control.ModeShadow, 0, err
	}
	if policy.Requested == "" || policy.Revision < 0 {
		return control.ModeShadow, 0, control.ErrInvalidPolicyMode
	}
	mode, err := control.ResolveV112Mode(policy.Requested, policy.Effective)
	if err != nil {
		return mode, 0, err
	}
	return mode, policy.Revision, nil
}

const (
	queueSize  = 4096
	writeBatch = 64
	dbTimeout  = time.Second
	retryDelay = 25 * time.Millisecond
)

type Journal struct {
	db      *rdb.RdbManager
	source  PolicySource
	metrics *metrics
	queue   chan Row
	done    chan struct{}
	cancel  context.CancelFunc

	mu     sync.RWMutex
	closed bool
}

func New(ms *core.Microservice, db *rdb.RdbManager, stage Stage, source PolicySource) *Journal {
	ctx, cancel := context.WithCancel(context.Background())
	j := &Journal{db: db, source: source, metrics: newMetrics(ms, stage), queue: make(chan Row, queueSize),
		done: make(chan struct{}), cancel: cancel}
	go j.run(ctx)
	return j
}

// Try offers a receipt after the baseline outcome is known. The caller never
// waits for a database connection, a mode read, a retry or queue capacity.
func (j *Journal) Try(row Row) bool {
	if j == nil {
		return false
	}
	j.metrics.record(row)
	j.mu.RLock()
	defer j.mu.RUnlock()
	if j.closed {
		j.metrics.drop(row.Stage, "shutdown")
		return false
	}
	select {
	case j.queue <- row:
		return true
	default:
		j.metrics.drop(row.Stage, "queue_full")
		return false
	}
}

func (j *Journal) run(ctx context.Context) {
	defer close(j.done)
	defer j.cancel()
	for row := range j.queue {
		rows := make([]Row, 1, writeBatch)
		rows[0] = row
		for remaining := min(len(j.queue), writeBatch-1); remaining > 0; remaining-- {
			rows = append(rows, <-j.queue)
		}
		byTenant := make(map[string][]Row)
		for _, row := range rows {
			byTenant[row.TenantId] = append(byTenant[row.TenantId], row)
		}
		for tenant, rows := range byTenant {
			if ctx.Err() != nil {
				for _, row := range rows {
					j.metrics.drop(row.Stage, "shutdown")
				}
				continue
			}
			j.persist(ctx, tenant, rows)
		}
	}
}

func (j *Journal) Close(ctx context.Context) error {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	if !j.closed {
		j.closed = true
		close(j.queue)
	}
	j.mu.Unlock()
	select {
	case <-j.done:
		return nil
	case <-ctx.Done():
		j.cancel()
		return ctx.Err()
	}
}

func (j *Journal) persist(ctx context.Context, tenant string, rows []Row) {
	ctx = core.WithTenant(ctx, tenant)
	if err := j.refreshPolicy(ctx, tenant); err != nil {
		j.metrics.modeError(rows[0].Stage)
	}
	readCtx, cancel := context.WithTimeout(ctx, dbTimeout)
	mode, revision, err := readPolicy(readCtx, j.db)
	cancel()
	if err != nil {
		j.metrics.modeError(rows[0].Stage)
	}
	for i := range rows {
		row := &rows[i]
		row.Mode, row.PolicyRevision = mode, revision
		row.Action = control.V112Action(mode, row.Decision)
		j.metrics.action(row.Stage, row.Action)
	}
	err = retryAppend(ctx, func(writeCtx context.Context) error {
		return j.db.DB(writeCtx).Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error
	})
	if err != nil {
		for _, row := range rows {
			j.metrics.drop(row.Stage, "write_failed")
		}
	}
}

func retryAppend(ctx context.Context, appendRow func(context.Context) error) error {
	attempt := func() error {
		writeCtx, cancel := context.WithTimeout(ctx, dbTimeout)
		defer cancel()
		return appendRow(writeCtx)
	}
	if err := attempt(); err == nil {
		return nil
	}
	timer := time.NewTimer(retryDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return attempt()
	}
}
