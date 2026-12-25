// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package controljournal stores shadow observations in the effect owner's database.
//
// Pattern: hold off a tenant purge until a transaction that read the incarnation commits
// Use: LockCaptureFence
// Replaces: checking the purge fence without a lock, or waiting behind a running purge
// Example: backend/services/device-management/model/control_floor.go acknowledgeControlFloor
// Not for: refusing writes to a purged tenant; the write path already checks its fence
// Tags: tenant purge, fence, incarnation, lock, NOWAIT
package controljournal

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"slices"
	"sync"
	"sync/atomic"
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
	StageCommandDispatch      Stage = "command_dispatch"
	StageCampaignFiring       Stage = "campaign_firing"
	StageAttributeObservation Stage = "attribute_observation"
)

const BaselineCommitted = "COMMITTED"

var (
	ErrUnsupportedProtocol = errors.New("control admission evidence protocol is unsupported")
	ErrStoreUnavailable    = errors.New("control admission claim store is unavailable")
	ErrInvalidEvidence     = errors.New("control admission evidence is invalid")
	errCapacityBusy        = errors.New("control journal capacity is busy")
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
	TenantId             string `gorm:"primaryKey;size:128"`
	Stage                Stage  `gorm:"primaryKey;size:32"`
	EffectID             string `gorm:"column:effect_id;primaryKey;size:256"`
	Attempt              int64  `gorm:"primaryKey;autoIncrement:false"`
	Point                string `gorm:"primaryKey;size:256"`
	Device               string
	Class                control.Class
	Kind                 control.Kind
	Writer               string
	Decision             control.Decision `gorm:"embedded"`
	Mode                 control.Mode
	PolicyRevision       int64
	PolicyRevisionSource string
	Action               control.Action
	Baseline             string
	BaselineReason       string
	RelatedEffectID      string
	FloorCoverageEpoch   *int64
	FloorObservedAt      *time.Time
	FloorSyncedAt        *time.Time
	InsertedAt           *time.Time            `gorm:"default:CURRENT_TIMESTAMP"`
	CapturedAt           time.Time             `gorm:"-"`
	ExpiresAt            time.Time             `gorm:"-"`
	Incarnation          rdb.TenantIncarnation `gorm:"-"`
	Placement            rdb.EvidencePlacement `gorm:"-"`
	Duration             time.Duration         `gorm:"-"`
}

func (Row) TableName() string { return "control_admission_journal" }
func (Row) AuditExempt() bool { return true }

// ObserveInterlock keeps the raw S5 decision separate from the claims
// receipt. It records a check, never a claim that the transaction committed.
func (j *Journal) ObserveInterlock(row Row) {
	if j == nil {
		return
	}
	row.EffectID = "interlock/" + row.EffectID
	if row.CapturedAt.IsZero() {
		row.CapturedAt = time.Now()
	}
	row.Attempt = row.CapturedAt.UnixNano()
	row.Baseline = "CHECKED"
	j.Try(row)
}

// Policy is the local tenant policy projection. A missing row inherits the
// v1.13 instance default, SHADOW.
type Policy struct {
	TenantId  string `gorm:"primaryKey;size:128"`
	Requested control.Mode
	Effective control.Mode
	Revision  int64
	SyncedAt  time.Time
}

func (Policy) TableName() string { return "control_admission_policies" }
func (Policy) AuditExempt() bool { return true }

func readPolicy(ctx context.Context, db *rdb.RdbManager) (control.Mode, int64, error) {
	return readPolicyOn(ctx, db.DB(ctx))
}

func readPolicyOn(ctx context.Context, db *gorm.DB) (control.Mode, int64, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return control.ModeShadow, 0, core.ErrNoTenant
	}
	var policy Policy
	err := db.Where("tenant_id = ?", tenant).Take(&policy).Error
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
	queueSize       = 4096
	writeBatch      = 64
	pendingLimit    = queueSize / writeBatch // groups, with at most queueSize rows in total
	dbTimeout       = time.Second
	retryDelay      = 25 * time.Millisecond
	receiptLifetime = 30 * time.Second
	retention       = 7 * 24 * time.Hour
	durableLimit    = 100_000 // per tenant on each evidence shard
)

type Journal struct {
	db           *rdb.RdbManager
	live         *rdb.RdbManager
	storesMu     sync.Mutex
	stores       map[int]*gorm.DB
	floorStores  map[int]*gorm.DB
	storesClosed bool
	pools        []*sql.DB
	source       PolicySource
	metrics      *metrics
	queue        chan Row
	done         chan struct{}
	cancel       context.CancelFunc
	maxRows      int64
	writeTimeout time.Duration
	jobs         chan func(context.Context, func(Row))
	dispatch     chan func(context.Context, func(Row))
	expanded     chan []Row
	dispatchRows chan Row
	policySlots  chan struct{}
	policyMu     sync.Mutex
	policyNext   map[policyCapture]time.Time
	policyWG     sync.WaitGroup

	// These admit one readiness evidence read at a time (admitReadiness). The
	// holder of the turn owns readinessNext.
	readinessOnce   sync.Once
	readinessTurn   chan struct{}
	readinessQueued atomic.Int32
	readinessNext   time.Time
	// releaseCatalogUntil ends the use of the last clean guard inspection (CheckRelease).
	releaseCatalogUntil atomic.Int64

	mu     sync.RWMutex
	closed bool
}

func New(ms *core.Microservice, db *rdb.RdbManager, stage Stage, source PolicySource) *Journal {
	return newJournal(ms, db, stage, source, dbTimeout)
}

func newJournal(ms *core.Microservice, db *rdb.RdbManager, stage Stage, source PolicySource, writeTimeout time.Duration) *Journal {
	ctx, cancel := context.WithCancel(context.Background())
	j := &Journal{live: db, stores: make(map[int]*gorm.DB), floorStores: make(map[int]*gorm.DB), source: source, metrics: newMetrics(ms, stage), queue: make(chan Row, queueSize),
		done: make(chan struct{}), cancel: cancel, maxRows: durableLimit, writeTimeout: writeTimeout, jobs: make(chan func(context.Context, func(Row)), 16),
		dispatch: make(chan func(context.Context, func(Row)), queueSize), expanded: make(chan []Row, 1), dispatchRows: make(chan Row, queueSize),
		policySlots: make(chan struct{}, 4), policyNext: make(map[policyCapture]time.Time)}
	go j.run(ctx)
	return j
}

// Try offers a receipt after the baseline outcome is known. The caller never
// waits for a database connection, a mode read, a retry or queue capacity.
func (j *Journal) Try(row Row) bool {
	if j == nil {
		return false
	}
	if row.CapturedAt.IsZero() {
		row.CapturedAt = time.Now()
	}
	row = j.prepare(row)
	if !j.mu.TryRLock() {
		j.metrics.drop(row.Stage, "shutdown")
		return false
	}
	defer j.mu.RUnlock()
	if j.closed {
		j.metrics.drop(row.Stage, "shutdown")
		return false
	}
	return j.offer(row, j.queue)
}

func (j *Journal) prepare(row Row) Row {
	if row.CapturedAt.IsZero() {
		row.CapturedAt = time.Now()
	}
	if !row.Placement.Known && j.live != nil {
		row.Placement = j.live.EvidencePlacementOf(core.WithTenant(context.Background(), row.TenantId))
	}
	row.ExpiresAt = row.CapturedAt.Add(receiptLifetime)
	j.metrics.record(row)
	return row
}

func (j *Journal) offer(row Row, queue chan<- Row) bool {
	select {
	case queue <- row:
		return true
	default:
		j.metrics.drop(row.Stage, "queue_full")
		return false
	}
}

// TryWork queues a bounded receipt expansion over immutable inputs.
func (j *Journal) TryWork(stage Stage, count int, work func(context.Context, func(Row))) bool {
	if j == nil || count == 0 {
		return false
	}
	if !j.mu.TryRLock() {
		j.metrics.drops(stage, "shutdown", count)
		return false
	}
	defer j.mu.RUnlock()
	if !j.closed {
		jobs := j.jobs
		if stage == StageCommandDispatch {
			jobs = j.dispatch
		}
		select {
		case jobs <- work:
			return true
		default:
		}
	}
	j.metrics.drops(stage, "queue_full", count)
	return false
}

func (j *Journal) run(ctx context.Context) {
	defer close(j.done)
	defer j.cancel()
	defer func() {
		j.storesMu.Lock()
		defer j.storesMu.Unlock()
		j.storesClosed = true
		for _, pool := range j.pools {
			_ = pool.Close()
		}
	}()
	defer j.policyWG.Wait()
	go func() {
		defer close(j.expanded)
		for work := range j.jobs {
			j.expand(ctx, work)
		}
	}()
	go func() {
		defer close(j.dispatchRows)
		for work := range j.dispatch {
			work(ctx, func(row Row) { j.offer(j.prepare(row), j.dispatchRows) })
		}
	}()
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	// Groups whose tenant capacity lock was contended wait here, each until its own deadline,
	// and are retried between batches rather than holding the writer.
	var pending []pendingGroup
	retry := time.NewTimer(time.Hour)
	retry.Stop()
	defer retry.Stop()
	var retryC <-chan time.Time
	arm := func() {
		if len(pending) == 0 {
			retryC = nil
		} else if retryC == nil {
			retry.Reset(nextRetry(pending, time.Now()))
			retryC = retry.C
		}
	}
	retryGroups := func() {
		retryC = nil
		pending = j.retryPending(ctx, pending)
		arm()
	}
	defer func() { j.settle(ctx, pending) }()
	queue, dispatch, expanded := j.queue, j.dispatchRows, j.expanded
	for queue != nil || dispatch != nil || expanded != nil {
		// Dispatch can stay ready indefinitely, so check the timer before its fast path.
		select {
		case <-retryC:
			retryGroups()
		default:
		}
		var rows []Row
		select {
		case row, ok := <-dispatch:
			if !ok {
				dispatch = nil
				continue
			}
			rows = drainRows(row, dispatch)
		default:
			select {
			case row, ok := <-dispatch:
				if !ok {
					dispatch = nil
					continue
				}
				rows = drainRows(row, dispatch)
			case row, ok := <-queue:
				if !ok {
					queue = nil
					continue
				}
				rows = drainRows(row, queue)
			case batch, ok := <-expanded:
				if !ok {
					expanded = nil
					continue
				}
				rows = batch
			case <-tick.C:
				j.pruneStores(ctx)
				continue
			case <-retryC:
				retryGroups()
				continue
			}
		}
		for _, group := range j.persistTurn(ctx, rows) {
			if len(pending) >= pendingLimit {
				for _, row := range group.rows {
					j.metrics.drop(row.Stage, "queue_full")
				}
				continue
			}
			pending = append(pending, group)
		}
		arm()
	}
}

func drainRows(first Row, queue <-chan Row) []Row {
	rows := make([]Row, 1, writeBatch)
	rows[0] = first
	for remaining := min(len(queue), writeBatch-1); remaining > 0; remaining-- {
		rows = append(rows, <-queue)
	}
	return rows
}

// persistTurn writes each tenant/placement group once, in a stable order, each with a budget
// of its own, so a slow or contended group cannot spend the budget of the groups after it. The
// groups whose capacity lock was contended are returned to be retried until their own deadline.
func (j *Journal) persistTurn(ctx context.Context, rows []Row) []pendingGroup {
	type tenantPlacement struct {
		tenant    string
		placement rdb.EvidencePlacement
	}
	byTenant := make(map[tenantPlacement][]Row)
	for _, row := range rows {
		key := tenantPlacement{row.TenantId, row.Placement}
		byTenant[key] = append(byTenant[key], row)
	}
	groups := make([]writeGroup, 0, len(byTenant))
	for key, rows := range byTenant {
		groups = append(groups, writeGroup{key.tenant, rows})
	}
	// A stable order, so which group writes first in a turn does not depend on map iteration.
	slices.SortFunc(groups, func(a, b writeGroup) int {
		pa, pb := a.rows[0].Placement, b.rows[0].Placement
		return cmp.Or(cmp.Compare(a.tenant, b.tenant), cmp.Compare(pa.Group, pb.Group), cmp.Compare(pa.Generation, pb.Generation))
	})
	var pending []pendingGroup
	for _, g := range groups {
		if ctx.Err() != nil {
			j.dropGroup(g.rows)
			continue
		}
		deadline := time.Now().Add(max(dbTimeout, j.writeTimeout))
		groupCtx, cancel := context.WithDeadline(ctx, deadline)
		j.schedulePolicy(core.WithTenant(ctx, g.tenant), g.rows[0])
		contended := j.persist(groupCtx, g.tenant, g.rows)
		cancel()
		if contended {
			pending = append(pending, pendingGroup{g, deadline})
		}
	}
	return pending
}

// writeGroup is one tenant's rows for one evidence placement, written in one append.
type writeGroup struct {
	tenant string
	rows   []Row
}

func (j *Journal) pruneStores(ctx context.Context) {
	if j.live == nil || j.maxRows <= 0 {
		return
	}
	for group := range j.live.EvidenceStores() {
		pruneCtx, cancel := context.WithTimeout(core.WithSystemContext(ctx), dbTimeout)
		if db := j.evidenceStore(pruneCtx, group); db != nil {
			_ = prune(db, time.Now())
		}
		cancel()
	}
}

func (j *Journal) expand(ctx context.Context, work func(context.Context, func(Row))) {
	rows := make([]Row, 0, writeBatch)
	flush := func() {
		if len(rows) > 0 {
			select {
			case j.expanded <- rows:
			case <-ctx.Done():
				j.metrics.drops(rows[0].Stage, "shutdown", len(rows))
			}
			rows = make([]Row, 0, writeBatch)
		}
	}
	work(ctx, func(row Row) {
		if len(rows) == writeBatch || (len(rows) > 0 && rows[0].TenantId != row.TenantId) {
			flush()
		}
		rows = append(rows, j.prepare(row))
	})
	flush()
}

// EvidenceDB is for the observational worker only.
func (j *Journal) EvidenceDB(ctx context.Context, captured ...rdb.EvidencePlacement) *gorm.DB {
	if j == nil {
		return nil
	}
	if j.live == nil {
		if j.db == nil {
			return nil
		}
		return j.db.DB(ctx)
	}
	current := j.live.EvidencePlacementOf(ctx)
	if current.Group < 0 || (len(captured) > 0 && captured[0].Known && current != captured[0]) {
		return nil
	}
	return j.evidenceStore(ctx, current.Group)
}

func (j *Journal) evidenceStore(ctx context.Context, group int) *gorm.DB {
	return j.auxiliaryStore(ctx, group, false)
}

// WithFloorRefresh isolates short-lived replica claims from the journal connection.
// A policy upsert stalled on a dispatcher's SHARE lock cannot consume the floor tick.
func (j *Journal) WithFloorRefresh(ctx context.Context, group int, run func(*gorm.DB) error) error {
	db := j.auxiliaryStore(core.WithSystemContext(ctx), group, true)
	if db == nil {
		return ErrStoreUnavailable
	}
	return db.Transaction(run)
}

func (j *Journal) auxiliaryStore(ctx context.Context, group int, floors bool) *gorm.DB {
	if j == nil || j.live == nil {
		return nil
	}
	j.storesMu.Lock()
	defer j.storesMu.Unlock()
	if j.storesClosed {
		return nil
	}
	stores := j.stores
	if floors {
		stores = j.floorStores
	}
	if db := stores[group]; db != nil {
		return db.WithContext(ctx)
	}
	base := j.live.EvidenceStores()[group]
	if base == nil {
		return nil
	}
	if base.Dialector.Name() == "sqlite" {
		stores[group] = base
		return base.WithContext(ctx)
	}
	db, pool, err := rdb.OpenAuxiliaryPostgres(base, 1)
	if err != nil {
		return nil
	}
	stores[group] = db
	j.pools = append(j.pools, pool)
	return db.WithContext(ctx)
}

// OpenStores opens the journal's read pools and starts their first connections, so that the
// first read does not have to. It does not wait for them.
func (j *Journal) OpenStores() {
	for group := range j.live.EvidenceStores() {
		for _, floors := range []bool{false, true} {
			if db := j.auxiliaryStore(context.Background(), group, floors); db != nil {
				rdb.ConnectInBackground(db)
			}
		}
	}
}

// EvidenceShardDB opens a tenant-scoped handle on the specified shard. Expired
// verdicts may remain on a former shard after a tenant moves.
func (j *Journal) EvidenceShardDB(ctx context.Context, group int) *gorm.DB {
	if _, ok := core.TenantFromContext(ctx); !ok || core.IsSystemContext(ctx) {
		return nil
	}
	return j.evidenceStore(ctx, group)
}

// ControlFloorTenant identifies a tenant with commands or a previously observed floor.
// Total is the number of matching tenants after the cursor, before the page limit.
type ControlFloorTenant struct {
	TenantId string
	Total    int
}

// ControlFloorTenants returns a page of tenant keys for corrective floor sync.
func (j *Journal) ControlFloorTenants(ctx context.Context, group int, after string, limit int) ([]ControlFloorTenant, error) {
	db := j.evidenceStore(core.WithSystemContext(ctx), group)
	if db == nil {
		return nil, ErrStoreUnavailable
	}
	var page []ControlFloorTenant
	err := db.Raw(`SELECT tenant_id, count(*) OVER () AS total FROM (
		SELECT DISTINCT tenant_id FROM commands WHERE deleted_at IS NULL AND tenant_id > ?
		UNION SELECT DISTINCT tenant_id FROM command_control_floors WHERE tenant_id > ?
	) AS tenants ORDER BY tenant_id LIMIT ?`, after, after, limit).Scan(&page).Error
	return page, err
}

// DispatchCommandLocator holds only the tenant and row key of a candidate command.
type DispatchCommandLocator struct {
	TenantId string
	ID       uint
}

func (DispatchCommandLocator) TableName() string { return "commands" }

// DispatchCommandUpperID freezes the end of one shard sweep. The system
// query reads only the high key, including terminal and deleted commands,
// so the primary key suffices even when no command needs work.
func (j *Journal) DispatchCommandUpperID(ctx context.Context, group int) (uint, error) {
	db := j.evidenceStore(core.WithSystemContext(ctx), group)
	if db == nil {
		return 0, ErrStoreUnavailable
	}
	var upper uint
	err := db.Model(&DispatchCommandLocator{}).Select("COALESCE(MAX(id), 0)").Scan(&upper).Error
	return upper, err
}

// DispatchCommandLocators discovers active commands and commands missing a legacy enqueue receipt
// in the half-open range (after, through].
func (j *Journal) DispatchCommandLocators(ctx context.Context, group int, after, through uint, limit int, active []string) ([]DispatchCommandLocator, error) {
	db := j.evidenceStore(core.WithSystemContext(ctx), group)
	if db == nil {
		return nil, ErrStoreUnavailable
	}
	legacy := db.Session(&gorm.Session{NewDB: true}).Table("control_admission_journal AS j").Select("1").
		Where("j.tenant_id = commands.tenant_id AND j.effect_id = commands.token AND j.attempt = commands.id AND j.stage = ?",
			StageCommandEnqueue)
	var page []DispatchCommandLocator
	err := db.Select("id", "tenant_id").
		Where("deleted_at IS NULL AND id > ? AND id <= ?", after, through).
		Where("status IN ? OR (control_kind IS NULL AND NOT EXISTS (?))", active, legacy).
		Order("id").Limit(limit).Find(&page).Error
	return page, err
}

// DispatchVerdictCursor belongs to one replica's shard worker. The token
// range is only a scheduling hint. It never authorizes a read or a write.
type DispatchVerdictCursor struct {
	Turn          int                  // Commands that fit in the worker's first turn.
	EmptyThrough  string               // Resume here when the whole tenant page had no work.
	positions     map[string][2]string // tenant -> (exclusive lower, inclusive upper)
	next          map[uint][2]string
	seen, wrapped map[string]bool
}

// Advance consumes only a turn the worker reached, never a later page
// that happened to fit in discovery. A failed turn also yields its place.
func (c *DispatchVerdictCursor) Advance(tenant string, id uint) {
	if pos, ok := c.next[id]; ok {
		if pos[0] == pos[1] {
			delete(c.positions, tenant)
		} else {
			c.positions[tenant] = pos
		}
	}
}

// EnforcingDispatchLocators rotates tenants before LIMIT. Share the command
// budget among them BEFORE probing verdicts, including for an entirely fresh
// campaign. The tenant worker rechecks the full key, effect, activation and floor.
// Callers inspecting just the first page can omit the continuation.
func (j *Journal) EnforcingDispatchLocators(ctx context.Context, group int, after string, limit int, active []string, keep time.Time, continuation ...*DispatchVerdictCursor) ([]DispatchCommandLocator, error) {
	db := j.evidenceStore(core.WithSystemContext(ctx), group)
	if db == nil {
		return nil, ErrStoreUnavailable
	}
	cursor := &DispatchVerdictCursor{Turn: limit}
	if len(continuation) != 0 {
		cursor = continuation[0]
	}
	args := []any{control.ModeEnforce, active, after, limit, after, limit}
	// SQLite fixtures lack LATERAL. Rank all their active commands.
	source := `SELECT t.*, c.id, c.status, c.dispatch_nonce, c.token, '' AS upper_token, false AS rotating
		FROM tenants t JOIN commands c ON c.tenant_id = t.tenant_id AND c.deleted_at IS NULL`
	filter := "WHERE due"
	if db.Dialector.Name() == "postgres" {
		// Seek on the live (tenant_id, token) unique index. Freeze the high
		// key for a sweep. Limit even terminal rows before filtering, so a
		// sparse campaign cannot turn a short page into a full scan.
		positions, err := json.Marshal(cursor.positions)
		if err != nil {
			return nil, err
		}
		filter = "" // Include non-due rows to advance even an entirely fresh window.
		source = `WITH bounds AS MATERIALIZED (
			SELECT t.*, pos->>0 AS lower_token, COALESCE(pos->>1,
				(SELECT max(token) FROM commands WHERE tenant_id = t.tenant_id AND deleted_at IS NULL)) AS upper_token
			FROM tenants t CROSS JOIN LATERAL (SELECT ?::jsonb -> t.tenant_id AS pos) s
		) SELECT b.*, c.id, c.status, c.dispatch_nonce, c.token,
			b.lower_token IS NOT NULL OR count(*) OVER w > ? OR max(c.token) OVER w < b.upper_token AS rotating
		FROM bounds b LEFT JOIN LATERAL (
			SELECT id, status, dispatch_nonce, token FROM commands
			WHERE tenant_id = b.tenant_id AND deleted_at IS NULL
				AND token >= COALESCE(b.lower_token, '') AND token IS DISTINCT FROM b.lower_token
				AND token <= b.upper_token
			ORDER BY token LIMIT (SELECT ?::bigint / NULLIF(count(*), 0) FROM tenants)
		) c ON true WINDOW w AS (PARTITION BY b.tenant_id)`
		args = append(args, string(positions), cursor.Turn, limit)
	}

	// Only the small windows that fit a turn can use expiry order. A
	// rotating window must advance in key order even when a missing prefix
	// would otherwise always outrank an expiring verdict at the tail.
	var rows []struct {
		TenantId, Token, UpperToken string
		ID                          uint
		Rotating, Due, Wrapped      bool
	}
	err := db.Raw(`WITH eligible AS NOT MATERIALIZED (
		SELECT p.tenant_id, p.activation_epoch, p.revision, f.placement_epoch, f.incarnation,
			f.generation, f.coverage_epoch, f.source_epoch FROM control_admission_policies p
		LEFT JOIN control_activation_identities i ON i.tenant_id = p.tenant_id
		JOIN command_control_floors f ON f.tenant_id = p.tenant_id AND f.synced_at IS NOT NULL
			AND f.placement_epoch = COALESCE(i.placement_epoch, 0) AND f.incarnation = COALESCE(i.erasure_epoch, 0)
		WHERE p.effective = ? AND (SELECT 1 FROM commands WHERE tenant_id = p.tenant_id
			AND deleted_at IS NULL AND status IN ? LIMIT 1) = 1
	), ahead AS MATERIALIZED (
		SELECT * FROM eligible WHERE tenant_id > ? ORDER BY tenant_id LIMIT ?
	), wrapped AS (
		SELECT * FROM eligible WHERE tenant_id <= ? ORDER BY tenant_id LIMIT (? - (SELECT count(*) FROM ahead))
	), tenants AS MATERIALIZED (
		SELECT * FROM ahead UNION ALL SELECT * FROM wrapped
	), candidates AS (`+source+`), observed AS MATERIALIZED (
		SELECT c.*, (SELECT v.refresh_after FROM command_control_verdicts v
			WHERE v.tenant_id = c.tenant_id AND v.command_id = c.id
			AND v.placement_epoch = c.placement_epoch AND v.incarnation = c.incarnation
			AND v.activation_epoch = c.activation_epoch AND v.policy_revision = c.revision
			AND v.status = c.status AND v.dispatch_nonce IS NOT DISTINCT FROM c.dispatch_nonce
			AND v.generation = c.generation AND v.coverage_epoch = c.coverage_epoch AND v.source_epoch = c.source_epoch
		) AS refresh_after FROM candidates c
	), ranked AS (
		SELECT *, status IN ? AND (refresh_after IS NULL OR refresh_after <= ?) AS due FROM observed
	)
	SELECT tenant_id, id, token, upper_token, rotating, due, tenant_id <= ? AS wrapped FROM ranked `+filter+`
	ORDER BY row_number() OVER (PARTITION BY tenant_id ORDER BY
		CASE WHEN rotating THEN token END, refresh_after NULLS FIRST, id),
		wrapped, tenant_id LIMIT ?`, append(args, active, keep, after, limit)...).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	if cursor.positions == nil {
		cursor.positions = make(map[string][2]string)
		cursor.seen = make(map[string]bool)
	}
	// Retire positions of tenants that disappeared. Only the worker's
	// consumed prefix can complete a sweep. Keep the part of the next
	// sweep already seen on the page that crossed the shard boundary.
	if cursor.wrapped[after] {
		for tenant := range cursor.positions {
			if !cursor.seen[tenant] {
				delete(cursor.positions, tenant)
			}
		}
		cursor.seen = cursor.wrapped
	}
	if len(rows) == 0 {
		clear(cursor.positions)
		clear(cursor.seen)
	}
	cursor.wrapped = make(map[string]bool)
	cursor.next = make(map[uint][2]string)
	cursor.EmptyThrough = after
	// Fresh and terminal rows have already had their turn. Consume the
	// leading ones now and attach later ones to the preceding due command.
	last := make(map[string]uint)
	var page []DispatchCommandLocator
	for _, row := range rows {
		tenant := row.TenantId
		if _, seen := last[tenant]; !seen {
			cursor.EmptyThrough = tenant
			last[tenant] = 0
			cursor.seen[tenant] = true
			if row.Wrapped {
				cursor.wrapped[tenant] = true
			}
		}
		if row.ID == 0 { // The saved range was emptied between ticks.
			delete(cursor.positions, tenant)
			continue
		}
		if row.Due {
			page = append(page, DispatchCommandLocator{TenantId: tenant, ID: row.ID})
			last[tenant] = row.ID
		}
		if row.Rotating {
			id := last[tenant]
			cursor.next[id] = [2]string{row.Token, row.UpperToken}
			if id == 0 {
				cursor.Advance(tenant, id)
			}
		}
	}
	return page, nil
}

type dispatchVerdictTenant struct {
	TenantId string
}

func (dispatchVerdictTenant) TableName() string { return "command_control_verdicts" }

// StaleDispatchVerdictTenants returns the owning tenant once per row in the bounded expiry page.
// Skip locked rows here too, so even a whole page of locked tenants cannot hide the next one.
// These locks end with the statement. The tenant-scoped delete must lock and check expiry again.
func (j *Journal) StaleDispatchVerdictTenants(ctx context.Context, group int, cutoff time.Time, limit int, skip []string) ([]string, error) {
	db := j.evidenceStore(core.WithSystemContext(ctx), group)
	if db == nil {
		return nil, ErrStoreUnavailable
	}
	var tenants []string
	query := db.Model(&dispatchVerdictTenant{}).Where("refresh_after < ?", cutoff)
	if len(skip) != 0 {
		query = query.Where("tenant_id NOT IN ?", skip)
	}
	err := query.Order("refresh_after").Limit(limit).
		Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).Pluck("tenant_id", &tenants).Error
	return tenants, err
}

func (j *Journal) Close(ctx context.Context) error {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	if !j.closed {
		j.closed = true
		close(j.queue)
		if j.jobs != nil {
			close(j.jobs)
			close(j.dispatch)
		}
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

// pendingGroup is a group whose tenant capacity lock was contended, retried until deadline:
// the end of the budget its first attempt started.
type pendingGroup struct {
	writeGroup
	deadline time.Time
}

func (j *Journal) dropGroup(rows []Row) {
	for _, row := range rows {
		j.metrics.drop(row.Stage, "write_failed")
	}
}

// nextRetry is how long to wait before retrying pending: retryDelay with jitter, so replicas
// contending for one tenant's lock do not retry in step. The earliest deadline caps the wait
// so the last lock probe can run as soon as the group's budget ends.
func nextRetry(pending []pendingGroup, now time.Time) time.Duration {
	wait := retryDelay/2 + rand.N(retryDelay)
	for _, p := range pending {
		wait = min(wait, max(p.deadline.Sub(now), 0))
	}
	return wait
}

// retryPending gives each pending group one more append and returns those still contended.
func (j *Journal) retryPending(ctx context.Context, pending []pendingGroup) []pendingGroup {
	var still []pendingGroup
	for _, p := range pending {
		if ctx.Err() != nil {
			j.dropGroup(p.rows)
			continue
		}
		if !time.Now().Before(p.deadline) {
			// The last poll may have missed a release just before the deadline. Give one
			// append a short, fixed grace period to reach the nonblocking capacity lock.
			attemptCtx, cancel := context.WithDeadline(core.WithTenant(ctx, p.tenant), p.deadline.Add(retryDelay))
			if attemptCtx.Err() != nil || j.append(attemptCtx, p.tenant, p.rows) != nil {
				j.dropGroup(p.rows)
			}
			cancel()
			continue
		}
		attemptCtx, cancel := context.WithDeadline(ctx, p.deadline)
		contended := j.write(attemptCtx, p.tenant, p.rows)
		cancel()
		if contended {
			still = append(still, p)
		}
	}
	return still
}

// settle retries pending until every group is written or past its deadline. The writer calls it
// once no more work can arrive; ctx ending drops what is left.
func (j *Journal) settle(ctx context.Context, pending []pendingGroup) {
	for len(pending) > 0 {
		timer := time.NewTimer(nextRetry(pending, time.Now()))
		select {
		case <-ctx.Done():
			timer.Stop()
			for _, p := range pending {
				j.dropGroup(p.rows)
			}
			return
		case <-timer.C:
		}
		pending = j.retryPending(ctx, pending)
	}
}

// persist fills in a flush observation only for receipts without a decision-time
// policy. It reports whether the
// write found the tenant's capacity lock contended, leaving the rows for the caller to retry;
// any other failure drops them.
func (j *Journal) persist(ctx context.Context, tenant string, rows []Row) (contended bool) {
	ctx = core.WithTenant(ctx, tenant)
	readCtx, cancel := context.WithTimeout(ctx, dbTimeout)
	db := j.EvidenceDB(readCtx, rows[0].Placement)
	if db == nil {
		cancel()
		for _, row := range rows {
			j.metrics.drop(row.Stage, "write_failed")
		}
		return false
	}
	mode, revision, err := readPolicyOn(readCtx, db)
	cancel()
	if err != nil {
		j.metrics.modeError(rows[0].Stage)
	}
	for i := range rows {
		row := &rows[i]
		if row.Mode == "" {
			row.Mode = mode
		}
		if row.PolicyRevisionSource != revisionDecision {
			row.PolicyRevision = revision
			row.PolicyRevisionSource = revisionFlush
		}
		if row.Action == "" {
			row.Action = j.Boundary(row.Stage, row.Decision)
		}
	}
	return j.write(ctx, tenant, rows)
}

// write appends rows already stamped by persist. It reports a contended capacity lock to the
// caller and drops the rows on any other failure.
func (j *Journal) write(ctx context.Context, tenant string, rows []Row) (contended bool) {
	err := retryAppend(core.WithTenant(ctx, tenant), max(dbTimeout, j.writeTimeout), func(writeCtx context.Context) error {
		return j.append(writeCtx, tenant, rows)
	})
	if errors.Is(err, errCapacityBusy) {
		return true
	}
	if err != nil {
		for _, row := range rows {
			j.metrics.drop(row.Stage, "write_failed")
		}
	}
	return false
}

func prune(tx *gorm.DB, now time.Time) error {
	return tx.Where("inserted_at < ?", now.Add(-retention)).Delete(&Row{}).Error
}

func checkCaptureTenant(ctx context.Context, tenant string) error {
	scoped, ok := core.TenantFromContext(ctx)
	if !ok || core.IsSystemContext(ctx) {
		return core.ErrNoTenant
	}
	if scoped != tenant {
		return rdb.ErrTenantMismatch
	}
	return nil
}

func (j *Journal) append(ctx context.Context, tenant string, rows []Row) error {
	if err := checkCaptureTenant(ctx, tenant); err != nil {
		return err
	}
	db := j.EvidenceDB(ctx, rows[0].Placement)
	if db == nil {
		return ErrStoreUnavailable
	}
	return db.Transaction(func(tx *gorm.DB) error {
		now := time.Now()
		var latest *rdb.PurgedTenant
		for _, row := range rows {
			if !row.CapturedAt.IsZero() {
				var err error
				latest, err = captureFence(tx, tenant)
				if err != nil {
					return err
				}
				break
			}
		}
		eligible := make([]Row, 0, len(rows))
		for _, row := range rows {
			if !row.ExpiresAt.IsZero() && !now.Before(row.ExpiresAt) {
				j.metrics.drop(row.Stage, "expired")
				continue
			}
			if !row.CapturedAt.IsZero() && !captureSurvives(latest, row.CapturedAt, row.Incarnation) {
				j.metrics.drop(row.Stage, "erased")
				continue
			}
			inserted := now.UTC()
			row.InsertedAt = &inserted
			eligible = append(eligible, row)
		}
		if len(eligible) == 0 {
			return nil
		}
		if j.maxRows > 0 {
			if tx.Dialector.Name() == "postgres" {
				var won bool
				// Serialize capacity checks for this tenant in this schema within the insert transaction.
				if err := tx.Raw("SELECT pg_try_advisory_xact_lock(hashtextextended(quote_ident(current_schema()) || '/' || CAST(? AS text), 2473821))",
					tenant).Scan(&won).Error; err != nil {
					return err
				}
				if !won {
					// The transaction rolls back; the writer retries the group between batches.
					return errCapacityBusy
				}
			}
			capacity := tx.Model(&Row{}).Where("tenant_id = ?", tenant).Session(&gorm.Session{})
			var count int64
			if err := capacity.Count(&count).Error; err != nil {
				return err
			}
			if count+int64(len(eligible)) > j.maxRows {
				var err error
				eligible, err = newReceipts(tx, tenant, eligible)
				if err != nil {
					return err
				}
			}
			if len(eligible) > 0 && count+int64(len(eligible)) > j.maxRows {
				if err := prune(tx.Where("tenant_id = ?", tenant), now); err != nil {
					return err
				}
				if err := capacity.Count(&count).Error; err != nil {
					return err
				}
				room := min(int64(len(eligible)), max(0, j.maxRows-count))
				for _, row := range eligible[room:] {
					j.metrics.drop(row.Stage, "retention_limit")
				}
				eligible = eligible[:room]
			}
		}
		if len(eligible) == 0 {
			return nil
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&eligible).Error
	})
}

type receiptKey struct {
	Stage    Stage
	EffectID string
	Attempt  int64
	Point    string
}

// newReceipts filters stored keys and repeated keys in the batch, keeping the first
// new receipt for each key in the original order. The caller holds the tenant capacity lock.
func newReceipts(tx *gorm.DB, tenant string, rows []Row) ([]Row, error) {
	keys := make([][]any, 0, len(rows))
	for _, row := range rows {
		keys = append(keys, []any{row.Stage, row.EffectID, row.Attempt, row.Point})
	}
	var stored []receiptKey
	if err := tx.Model(&Row{}).Select("stage", "effect_id", "attempt", "point").Where("tenant_id = ?", tenant).
		Where("(stage, effect_id, attempt, point) IN ?", keys).Find(&stored).Error; err != nil {
		return nil, err
	}
	seen := make(map[receiptKey]bool, len(rows))
	for _, key := range stored {
		seen[key] = true
	}
	fresh := rows[:0]
	for _, row := range rows {
		key := receiptKey{row.Stage, row.EffectID, row.Attempt, row.Point}
		if !seen[key] {
			seen[key] = true
			fresh = append(fresh, row)
		}
	}
	return fresh, nil
}

// LockCaptureFence keeps every purge of this store from planting or lifting its
// fence until tx ends, so an incarnation read under it still holds at commit.
// It never waits: while a purge is changing the fence it fails.
func LockCaptureFence(tx *gorm.DB) error {
	if tx.Dialector.Name() != "postgres" {
		return nil
	}
	return tx.Exec("LOCK TABLE purged_tenants IN SHARE MODE NOWAIT").Error
}

// A completed purge is the durable incarnation boundary for reuse of a token.
// A NOWAIT lock serializes with planting and lifting the fence.
func captureFence(tx *gorm.DB, tenant string) (*rdb.PurgedTenant, error) {
	if err := LockCaptureFence(tx); err != nil {
		return nil, err
	}
	if tx.Dialector.Name() != "postgres" && !tx.Migrator().HasTable(&rdb.PurgedTenant{}) {
		return nil, nil
	}
	var latest rdb.PurgedTenant
	res := tx.Where("token = ?", tenant).Order("(completed_at IS NULL) DESC").Order("epoch DESC").Limit(1).Find(&latest)
	if res.Error != nil || res.RowsAffected == 0 {
		return nil, res.Error
	}
	return &latest, nil
}

func captureSurvives(latest *rdb.PurgedTenant, capturedAt time.Time, incarnation rdb.TenantIncarnation) bool {
	if latest == nil {
		return !incarnation.Known || incarnation.Epoch.IsZero()
	}
	if latest.CompletedAt == nil {
		return false
	}
	if incarnation.Known {
		return latest.Epoch.Equal(incarnation.Epoch) && (capturedAt.IsZero() || capturedAt.After(*latest.CompletedAt))
	}
	return capturedAt.After(*latest.CompletedAt)
}

// WithCapture lets a legacy aggregate share the isolated sink and atomically
// apply its conservative capture cutoff against tenant erasure. Its
// transaction runs at the database's default isolation.
func (j *Journal) WithCapture(ctx context.Context, tenant string, placement rdb.EvidencePlacement,
	run func(*gorm.DB, func(time.Time, rdb.TenantIncarnation) bool) error) error {
	return j.withCapture(ctx, tenant, placement, false, run)
}

// WithActivationCapture is WithCapture for a run that reads an activation
// under its owner fence. On postgres its transaction opens at READ COMMITTED
// whatever the database default: a snapshot taken before that lock wait would
// miss the transition it waited for, and the read defers at any other level.
// Every other capture keeps the default through WithCapture.
func (j *Journal) WithActivationCapture(ctx context.Context, tenant string, placement rdb.EvidencePlacement,
	run func(*gorm.DB, func(time.Time, rdb.TenantIncarnation) bool) error) error {
	return j.withCapture(ctx, tenant, placement, true, run)
}

func (j *Journal) withCapture(ctx context.Context, tenant string, placement rdb.EvidencePlacement, readCommitted bool,
	run func(*gorm.DB, func(time.Time, rdb.TenantIncarnation) bool) error) error {
	if err := checkCaptureTenant(ctx, tenant); err != nil {
		return err
	}
	db := j.EvidenceDB(ctx, placement)
	if db == nil {
		return ErrStoreUnavailable
	}
	var opts []*sql.TxOptions
	if readCommitted && db.Dialector.Name() == "postgres" {
		opts = append(opts, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	}
	return db.Transaction(func(tx *gorm.DB) error {
		latest, err := captureFence(tx, tenant)
		if err != nil {
			return err
		}
		return run(tx, func(at time.Time, incarnation rdb.TenantIncarnation) bool {
			return captureSurvives(latest, at, incarnation)
		})
	}, opts...)
}

// EvidenceIncarnation resolves a capture on an auxiliary store. Callers use
// this to associate independently sampled observations with the tenant epoch.
func EvidenceIncarnation(db *gorm.DB, tenant string, at time.Time) (rdb.TenantIncarnation, error) {
	var latest rdb.PurgedTenant
	if db.Dialector.Name() == "sqlite" && !db.Migrator().HasTable(&latest) {
		return rdb.TenantIncarnation{}, nil
	}
	res := db.Where("token = ?", tenant).Order("(completed_at IS NULL) DESC").Order("epoch DESC").Limit(1).Find(&latest)
	if res.Error != nil {
		return rdb.TenantIncarnation{}, res.Error
	}
	if res.RowsAffected != 0 && (latest.CompletedAt == nil || !at.After(*latest.CompletedAt)) {
		return rdb.TenantIncarnation{}, rdb.ErrTenantPurged
	}
	return rdb.TenantIncarnation{Known: true, Epoch: latest.Epoch}, nil
}

func retryAppend(ctx context.Context, timeout time.Duration, appendRow func(context.Context) error) error {
	attempt := func() error {
		writeCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		return appendRow(writeCtx)
	}
	// A contended capacity lock is returned at once: the writer retries the group between
	// batches, within its own deadline. Any other failure gets one more attempt.
	if err := attempt(); err == nil || errors.Is(err, errCapacityBusy) {
		return err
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
