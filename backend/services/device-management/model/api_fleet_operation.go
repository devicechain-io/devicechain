// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/governance"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Dispatch, evidence and posting values the model writes.
const (
	FleetDispatchPlanning = string(ledger.DispatchPlanning)
	FleetDispatchReady    = string(ledger.DispatchReady)
	FleetEvidenceOpen     = string(ledger.EvidenceOpen)
	FleetPostingPlanned   = string(ledger.PostingPlanned)
	FleetPostingRefused   = string(ledger.PostingRefused)

	fleetTargetKindDeviceList = "DEVICE_LIST"
	fleetEventCreate          = "CREATE"
	fleetLinesPerInsert       = 1000
)

// fleetKindExecutable reports whether this build can execute a kind. It is a variable only so a
// test can open or shut a kind regardless of the registry: create refuses a kind the build cannot
// execute, and never accepts one on the strength of a plan alone.
var fleetKindExecutable = ledger.Executable

// fleetOpKey is the fence key of one operation (K_op): shared by posting transactions, exclusive
// for every control transition and for the planning step that inserts lines.
func fleetOpKey(tenant string, id uint) int64 {
	return rdb.FleetOperationLockKey(tenant, id)
}

func fleetAdmissionTenantKey(tenant string) int64 {
	return rdb.AdvisoryLockKey(tenant + "\x00fleet-adm\x00")
}

func fleetAdmissionInstanceKey() int64 { return rdb.AdvisoryLockKey("\x00fleet-adm-instance\x00") }

func fleetLockAdmission(tx *gorm.DB, tenant string) error {
	if err := fleetLock(tx, fleetAdmissionTenantKey(tenant), false); err != nil {
		return err
	}
	return fleetLock(tx, fleetAdmissionInstanceKey(), false)
}

// fleetLock takes a transaction-scoped advisory lock. PostgreSQL only: the SQLite unit fixtures have
// one writer at a time, so there is nothing to serialise.
func fleetLock(tx *gorm.DB, key int64, shared bool) error {
	if tx.Dialector.Name() != "postgres" {
		return nil
	}
	// Two constant statements, so the SQL is readable statically (the raw-SQL guard needs that).
	if shared {
		return tx.Exec("SELECT pg_advisory_xact_lock_shared(?)", key).Error
	}
	return tx.Exec("SELECT pg_advisory_xact_lock(?)", key).Error
}

// fleetAdmissionLockTimeout bounds how long create waits for the admission locks.
const fleetAdmissionLockTimeout = "2s"

func fleetSetLockTimeout(tx *gorm.DB, d string) error {
	if tx.Dialector.Name() != "postgres" {
		return nil
	}
	return tx.Exec("SELECT set_config('lock_timeout', ?, true)", d).Error
}

// CreateFleetOperation normally uses a two-step create. OTA seals in step one so
// a crash cannot leave an operation token whose replay resolves a new incarnation.
// The same request replays the original and writes nothing. A different request
// under the token is a CONFLICT. For the other kinds, replay finishes a header
// a crashed earlier call left in PLANNING.
//
//	Step 1, a short transaction under the admission locks: count the quotas, insert the header as
//	PLANNING with its target count, insert the runtime row. The reservation is what stops two
//	replicas both admitting the last slot.
//	Step 2, a second transaction under the operation's fence, with no admission lock: insert the
//	lines, the first contract version and the CREATE event, then set the digests and READY.
func (api *Api) CreateFleetOperation(ctx context.Context, req *FleetOperationCreateRequest, actor string) (*FleetOperation, error) {
	n, err := normalizeFleetRequest(req)
	if err != nil {
		return nil, err
	}
	if !fleetKindExecutable(n.kind) {
		return nil, fleetErr(FleetCodeKindNotExecutable, "kind %q cannot be executed by this build", n.kind)
	}
	if req.Token == "" || len(req.Token) > 128 || req.Name == "" || len(req.Name) > 128 || actor == "" {
		return nil, fleetErr(FleetCodeInvalidRequest, "token and name (1-128 characters) and an initiator are required")
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return nil, errors.New("a fleet operation needs a tenant in the context")
	}

	if err := checkFleetHandoffWriter(ctx, n.kind, actor); err != nil {
		return nil, err
	}
	// The replay probe comes first, before any target is resolved or any quota counted.
	existing, err := api.fleetOperationByToken(ctx, req.Token)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		if err := n.validateNewIntent(req); err != nil {
			return nil, err
		}
		if fleetServerAppliedKind(n.kind) {
			if err := api.fleetCheckOrphans(ctx); err != nil {
				return nil, err
			}
		}
		plan, err := api.planFleetAdmission(ctx, n)
		if err != nil {
			return nil, err
		}
		existing, err = api.fleetCreateStepOne(ctx, tenant, req, n, plan, actor)
		if err != nil {
			bulkMetrics.refused(err) // QUOTA_EXCEEDED and ADMISSION_BUSY come from this step
			return nil, err
		}
		if isFleetHandoffKind(n.kind) {
			return sealedHandoffReplay(existing)
		}
		return api.fleetCreateStepTwo(ctx, tenant, existing, plan, actor)
	}
	if !n.matchesRequest(existing) {
		return nil, fleetErr(FleetCodeConflict, "operation token %q is already used by a different request", req.Token)
	}
	if isFleetHandoffKind(n.kind) {
		return sealedHandoffReplay(existing)
	}
	if existing.Dispatch != FleetDispatchPlanning {
		return existing, nil
	}
	// Finish an existing reservation using its original admission rules. The digest
	// still has to match, even for a request a newer build would refuse to admit.
	plan, err := api.planNormalized(ctx, n)
	if err != nil {
		return nil, err
	}
	return api.fleetCreateStepTwo(ctx, tenant, existing, plan, actor)
}

func (api *Api) fleetOperationByToken(ctx context.Context, token string) (*FleetOperation, error) {
	var op FleetOperation
	err := api.passDB(ctx).Where("token = ?", token).First(&op).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &op, nil
}

func (api *Api) fleetCreateStepOne(ctx context.Context, tenant string, req *FleetOperationCreateRequest, n *fleetNormalized,
	plan *FleetPlan, actor string) (*FleetOperation, error) {
	var created *FleetOperation
	db := api.RDB.DB(ctx)
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := fleetSetLockTimeout(tx, fleetAdmissionLockTimeout); err != nil {
			return err
		}
		// A reversal first holds its original's fence, shared: it is the lower lock in the one order, and
		// holding it until the header commits is what keeps retention and a resume off the original.
		var reversalOf sql.NullInt64
		if n.reversal != nil {
			if err := fleetReversalFenceOnTx(tx, tenant, n.reversal); err != nil {
				return err
			}
			reversalOf = sql.NullInt64{Int64: int64(n.reversal.original.ID), Valid: true}
		}
		// Tenant lock first, then instance: the one order everything takes them in.
		if err := fleetLockAdmission(tx, tenant); err != nil {
			return err
		}
		// A racing create of the same request may have finished while this one waited for the locks: it is
		// a replay and must be answered as one, not refused for the budget its twin just used.
		var twin FleetOperation
		if err := tx.Where("token = ?", req.Token).First(&twin).Error; err == nil {
			if !n.matchesRequest(&twin) {
				return fleetErr(FleetCodeConflict, "operation token %q is already used by a different request", req.Token)
			}
			created = &twin
			return nil
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if n.outcome != nil {
			if _, err := n.outcome.lockStep(tx, *n.outcome.PermitId); err != nil {
				return err
			}
			var count int64
			if err := intentWaveCount(tx, &count); err != nil {
				return err
			}
			if count >= intentWavesPerTenantDay {
				return fleetErr(IntentWaveTenantLimit, IntentWaveTenantLimit)
			}
		}
		if n.permit != nil {
			if err := admitIntentWave(tx, n.permit, req.Token); err != nil {
				return err
			}
		}
		if err := api.fleetAdmit(ctx, tx, len(plan.Lines), nil); err != nil {
			return err
		}
		if fleetServerAppliedKind(n.kind) {
			if err := fleetActivationCheck(tx); err != nil {
				if errors.Is(err, ErrFleetOperationNotActivated) {
					return fleetErr(FleetCodeNotActivated, "%s", err.Error())
				}
				return err
			}
		}
		// Only new reservations acquire a protocol. Never restamp a replay.
		var active control.Activation
		if n.kind == FleetKindConfigSet || n.kind == FleetKindFacetsSet {
			var err error
			active, err = api.attributeActivation(tx, api.RDB.EvidencePlacementOf(tx.Statement.Context))
			if err != nil {
				return err
			}
		}
		if n.kind == FleetKindFacetsSet && active.Mode == control.ModeEnforce && !facetClaimsEnabled {
			return fleetErr(FleetCodeNotActivated, "facets.set requires a newer claims protocol")
		}
		if (n.permit != nil || n.outcome != nil) && active.Mode == control.ModeEnforce {
			return fleetErr(IntentExecutionClosed, "desired configuration is closed while the tenant enforces claims")
		}
		protocol := fleetProtocolFor(n.kind, fleetTargetKindDeviceList, active.Mode == control.ModeEnforce)
		var permitID sql.NullInt64
		if n.outcome != nil {
			protocol, permitID = ledger.RequiredProtocol(ledger.ProtocolFeatures{Outcome: true}), sql.NullInt64{Int64: *n.outcome.PermitId, Valid: true}
		}
		if n.permit != nil {
			protocol, permitID = fleetProtocolIntent, sql.NullInt64{Int64: int64(n.permit.ID), Valid: true}
		}
		op := &FleetOperation{
			Token: req.Token, Name: req.Name, Kind: n.kind, ReversalOf: reversalOf, IntentPermitId: permitID,
			Dispatch: FleetDispatchPlanning, Evidence: FleetEvidenceOpen,
			RequestDigest: n.requestDigest, Intent: plan.Intent, ContractVersion: 1,
			ClaimsRequired: sql.NullBool{Bool: active.Mode == control.ModeEnforce, Valid: true},
			DriverProtocol: int32(protocol),
			TargetKind:     fleetTargetKindDeviceList, TargetCount: int32(len(plan.Lines)),
			MaxPostsPerSecond: int32(*n.safety.MaxPostsPerSecond), EffPostsPerSecond: int32(*n.safety.MaxPostsPerSecond),
			FailureThreshold: nullInt32(n.safety.FailureThreshold), EffFailureThreshold: nullInt32(n.safety.FailureThreshold),
			AmbiguityThreshold: nullInt32(n.safety.AmbiguityThreshold), EffAmbiguityThreshold: nullInt32(n.safety.AmbiguityThreshold),
			SettleDeadlineS: int32(n.safety.SettleDeadlineSeconds), Initiator: actor,
			CreatedBy: sql.NullString{String: actor, Valid: true},
		}
		tx = fleetOperationAudit(tx, op.Kind)
		op.hideCommands(plan.ContractBody)
		if err := tx.Create(op).Error; err != nil {
			return err
		}
		op.Intent = plan.Intent
		if err := tx.Create(&FleetOperationRuntime{OperationId: int64(op.ID)}).Error; err != nil {
			return err
		}
		created = op
		if isFleetHandoffKind(n.kind) {
			// This header is private until commit. No second fence or lookup by token.
			if err := lockFleetOTATargets(tx, plan); err != nil {
				return err
			}
			return sealFleetOperation(tx, op, plan, actor)
		}
		return nil
	}, attributeActivationTx(db, attributeClaimsEnabled && (n.kind == FleetKindConfigSet || n.kind == FleetKindFacetsSet))...)
	if err != nil {
		if rdb.IsLockNotAvailable(err) {
			return nil, fleetErr(FleetCodeAdmissionBusy, "fleet operation admission is busy; retry")
		}
		// A racing create of the same token won the unique index: it is a replay, not an error.
		for _, v := range integrity.All(err) {
			if v.Class == integrity.ClassUnique {
				if again, perr := api.fleetOperationByToken(ctx, req.Token); perr == nil && again != nil {
					if !n.matchesRequest(again) {
						return nil, fleetErr(FleetCodeConflict, "operation token %q is already used by a different request", req.Token)
					}
					return again, nil
				}
			}
		}
		return nil, err
	}
	return created, nil
}

func nullInt32(v *int64) sql.NullInt32 {
	if v == nil {
		return sql.NullInt32{}
	}
	return sql.NullInt32{Int32: int32(*v), Valid: true}
}

// fleetAdmit counts the admission budgets inside step 1, under the tenant and instance locks.
// A PLANNING header already counts its lines (its target count), so a created-then-abandoned
// operation cannot be used to run past the retained-lines budget.
func (api *Api) fleetAdmit(ctx context.Context, tx *gorm.DB, lines int, snapshot *governance.FleetCeilings) error {
	type scope struct {
		name                 string
		db                   *gorm.DB
		unstarted, hour, day int
		unposted, retained   int
		evidence             int64
	}
	sysCtx := core.WithSystemContext(ctx)
	scopes := []scope{
		{"tenant", tx, ledger.TenantUnstartedOperations, ledger.TenantCreatesPerHour, ledger.TenantCreatesPerDay, ledger.TenantUnpostedLines, ledger.TenantRetainedLines, 0},
		// Instance counts select counts only, under a system context: no row of any tenant is read. They run
		// on the SAME transaction as the tenant counts, so the connection that holds the admission locks
		// never waits for a second one from the pool.
		{"instance", tx.WithContext(sysCtx), ledger.InstanceUnstartedOperations, 0, 0, ledger.InstanceUnpostedLines, ledger.InstanceRetainedLines, fleetAdmissionBudgets.instanceEvidenceOpen},
	}
	if snapshot != nil {
		scopes[0].unposted = snapshot.UnpostedLines
		scopes[0].retained = snapshot.RetainedLines
		scopes[0].evidence = int64(snapshot.EvidenceOpenLines)
	}
	// A replica without a snapshot writer cannot drain snapshot work. Keep
	// the tenant's ordinary budgets independent there, even for a partially
	// copied plan. An opted-in replica waiting for its census still shares
	// them. The instance ceilings are physical (database size), so they always
	// count every operation, snapshot work included.
	tenantListsOnly := snapshot == nil && api.snapshotSource() == nil
	for _, s := range scopes {
		db := s.db
		listsOnly := tenantListsOnly && s.name == "tenant"
		headers := fleetAdmissionHeaders(db, listsOnly)
		var unstarted int64
		if err := headers.Where("dispatch IN ?", []string{FleetDispatchPlanning, FleetDispatchReady}).Count(&unstarted).Error; err != nil {
			return err
		}
		if int(unstarted)+1 > s.unstarted {
			return fleetUsageExceeded(db.Statement.Context, s.name+".unstartedOperations", "the %s already has %d operations waiting to start (limit %d)", s.name, unstarted, s.unstarted)
		}
		if err := fleetCheckLineBudgets(db, s.name, lines, s.unposted, s.retained, listsOnly); err != nil {
			return err
		}
		if snapshot != nil {
			open, err := fleetSnapshotExposure(db, 0)
			if err != nil {
				return err
			}
			if open+int64(lines) > s.evidence {
				return fleetQuotaExceeded(s.name+".evidenceOpenLines", "the tenant evidence-open line limit is reached; retry after evidence settles")
			}
		}
		if s.hour > 0 {
			now := time.Now()
			for _, w := range []struct {
				since time.Duration
				limit int
				name  string
			}{{time.Hour, s.hour, "createsPerHour"}, {24 * time.Hour, s.day, "createsPerDay"}} {
				var created int64
				if err := headers.Where("created_at > ?", now.Add(-w.since)).Count(&created).Error; err != nil {
					return err
				}
				if int(created) >= w.limit {
					return fleetUsageExceeded(db.Statement.Context, s.name+"."+w.name, "the %s created %d operations in the last %s (limit %d)", s.name, created, w.since, w.limit)
				}
			}
		}
	}
	return nil
}

// Count every contributor under the admission locks. Only callers who can
// read the whole ledger may see tenant usage. Instance usage stays private.
func fleetUsageExceeded(ctx context.Context, quota, format string, args ...any) error {
	if strings.HasPrefix(quota, "tenant.") && (auth.Authorize(ctx, auth.DeviceRead) != nil || auth.Authorize(ctx, auth.ArtifactRead) != nil) {
		return fleetQuotaExceeded(quota, "the tenant limit %s is reached; retry later", strings.TrimPrefix(quota, "tenant."))
	}
	return fleetQuotaExceeded(quota, format, args...)
}

func fleetQuotaExceeded(quota string, format string, args ...any) error {
	e := fleetErr(FleetCodeQuotaExceeded, format, args...)
	if strings.HasPrefix(quota, "instance.") {
		// Instance usage belongs to other tenants. Reveal only the limit.
		e.Message = "the instance-wide limit " + strings.TrimPrefix(quota, "instance.") + " is reached; retry later"
	}
	e.Quota = quota
	return e
}

func fleetAdmissionHeaders(db *gorm.DB, listsOnly bool) *gorm.DB {
	headers := db.Model(&FleetOperation{})
	if listsOnly {
		headers = headers.Where("NOT (" + fleetSnapshotPlanSQL + ")")
	}
	return headers.Session(&gorm.Session{})
}

// A new reservation adds its entire target count. Start and resume add zero:
// the sealed candidate is already in both counts.
func fleetCheckLineBudgets(db *gorm.DB, scope string, added, unposted, retained int, listsOnly bool) error {
	var usage struct{ Reserved, Unposted int64 }
	headers := fleetAdmissionHeaders(db, listsOnly)
	reservations := headers.Select("COALESCE(SUM(target_count), 0)").Where("dispatch = ?", FleetDispatchPlanning)
	// One MVCC snapshot sees either the full reservation or the sealed lines,
	// even when another transaction seals between admission's other queries.
	if err := db.Raw("SELECT (?) AS reserved, (?) AS unposted", reservations, fleetUnpostedQuery(db, listsOnly)).Scan(&usage).Error; err != nil {
		return err
	}
	if held := usage.Unposted + usage.Reserved; held+int64(added) > int64(unposted) {
		return fleetUsageExceeded(db.Statement.Context, scope+".unpostedLines", "the %s already has %d lines waiting to post (limit %d)", scope, held, unposted)
	}
	held, err := fleetRetainedLines(headers)
	if err != nil {
		return err
	}
	if held+int64(added) > int64(retained) {
		return fleetUsageExceeded(db.Statement.Context, scope+".retainedLines", "the %s already retains %d operation lines (limit %d)", scope, held, retained)
	}
	return nil
}

// fleetRetainedLines is the retained-lines budget's count: the lines every operation in db's scope
// holds, plus the target count a PLANNING header has reserved, read from the operation headers.
//
// 🔴 NOT A COUNT OF THE LINES TABLE. That count ran under the admission locks (the instance one
// included) and read every retained line, up to the instance's whole budget, on every create. The
// headers give the same number. A staged prefix, even during abandoned-plan cleanup, is covered
// by the full reservation until the header leaves PLANNING. Only sealed operations deduct
// retention's committed purges. An older writer that omits the deduction can only overstate usage.
func fleetRetainedLines(db *gorm.DB) (int64, error) {
	var held struct{ N sql.NullInt64 }
	err := db.Model(&FleetOperation{}).Select("COALESCE(SUM(CASE WHEN dispatch = 'PLANNING' THEN target_count ELSE target_count - purged_line_count END), 0) AS n").
		Where("lines_purged_at IS NULL AND (dispatch = ? OR plan_digest <> '')", FleetDispatchPlanning).Scan(&held).Error
	return held.N.Int64, err
}

func (api *Api) fleetCreateStepTwo(ctx context.Context, tenant string, op *FleetOperation, plan *FleetPlan, actor string) (*FleetOperation, error) {
	var out *FleetOperation
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		// The fence, exclusive: nothing posts or controls this operation while its lines go in.
		if err := fleetFence(tx, fleetOpKey(tenant, op.ID), false, "CREATE"); err != nil {
			return err
		}
		var current FleetOperation
		if err := tx.First(&current, op.ID).Error; err != nil {
			return err
		}
		if current.Dispatch != FleetDispatchPlanning {
			// A concurrent finisher (or the abandoned-planning sweep) got here first.
			out = &current
			return nil
		}
		if !fleetOperationDrivable(&current) {
			return fleetErr(FleetCodeNewerThanServer, "this bulk change cannot be planned by this build")
		}
		out = &current
		return sealFleetOperation(tx, out, plan, actor)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func sealFleetOperation(tx *gorm.DB, op *FleetOperation, plan *FleetPlan, actor string) error {
	lines := make([]FleetOperationLine, 0, len(plan.Lines))
	for _, l := range plan.Lines {
		row := FleetOperationLine{OperationId: int64(op.ID), Ordinal: l.Ordinal, Posting: FleetPostingPlanned, OverrideChanged: l.OverrideChanged, IntentPermitId: op.IntentPermitId}
		if isFleetHandoffKind(op.Kind) {
			row.WaveNo = sql.NullInt32{Valid: true}
			if l.TargetId != nil {
				if l.TargetIncarnation <= 0 {
					return errors.New("missing frozen device incarnation")
				}
				row.TargetIncarnation = sql.NullInt64{Int64: l.TargetIncarnation, Valid: true}
				// A handoff line's image stores its sealed physical generation, present
				// even for generation zero. It is never a configuration value.
				if l.UnitGeneration != nil {
					row.PostedValue = sql.NullString{String: strconv.FormatInt(*l.UnitGeneration, 10), Valid: true}
				}
			}
		}
		if l.TargetId != nil {
			// A refused input of a create has no target, so it stores no identifier: the token is
			// returned only in the plan and create responses, and the operator's own file maps the
			// ordinal back to it. A later duplicate is refused here too, so the unique index on the
			// device is never surfaced. A reversal's refused line names the original's device.
			row.TargetId = sql.NullInt64{Int64: int64(*l.TargetId), Valid: true}
			row.TargetKey = l.Token
			if op.IntentPermitId.Valid {
				row.TargetIncarnation = sql.NullInt64{Int64: deviceIncarnationOf(*l.TargetId), Valid: true}
			}
		}
		if l.ReversesLineId != nil {
			row.ReversesLineId = sql.NullInt64{Int64: int64(*l.ReversesLineId), Valid: true}
		}
		if l.Code != "" {
			row.Posting, row.Code, row.RefusedAtPlan = FleetPostingRefused, l.Code, true
			if l.Posting != "" {
				row.Posting = l.Posting
			}
		}
		lines = append(lines, row)
	}
	// INSERTs participate in lock ordering too. These rows all have zero IDs:
	// the sequence allocates increasing fresh IDs, and this transaction never
	// locks an existing line afterwards. The private OTA header or exclusive fence keeps
	// another creator out of its ordinal/target unique keys; there are no
	// line foreign keys that could acquire locks on older journal rows.
	if err := tx.CreateInBatches(&lines, fleetLinesPerInsert).Error; err != nil {
		return err
	}
	// expires_at is what the expiry sweep and a start compare with the database's clock.
	now, err := fleetDBNow(tx)
	if err != nil {
		return err
	}
	body := plan.ContractBody
	if op.Kind == FleetKindCommandsSend {
		body = fleetCommandsHidden
	}
	if err := tx.Create(&FleetOperationContract{
		OperationId: int64(op.ID), Version: 1, Digest: plan.ContractDigest, Body: body,
		ApprovalKind: plan.ApprovalKind, PolicyVersion: 1, ProposedBy: actor,
		ExpiresAt: sql.NullTime{Time: now.Add(ledger.ReadyExpiry), Valid: true},
	}).Error; err != nil {
		return err
	}
	if err := tx.Create(&FleetOperationEvent{
		OperationId: int64(op.ID), At: now, Kind: fleetEventCreate, Actor: sql.NullString{String: actor, Valid: true},
		ContractVersion: sql.NullInt32{Int32: 1, Valid: true},
	}).Error; err != nil {
		return err
	}
	if err := tx.Model(&FleetOperation{ID: op.ID}).Where("dispatch = ?", FleetDispatchPlanning).Updates(map[string]any{
		"dispatch": FleetDispatchReady, "plan_digest": plan.PlanDigest, "contract_digest": plan.ContractDigest,
		"expires_at":       sql.NullTime{Time: now.Add(ledger.ReadyExpiry), Valid: true},
		"state_changed_by": actor, "state_changed_at": now,
	}).Error; err != nil {
		return err
	}
	return tx.First(op, op.ID).Error
}

// FleetOperationByToken reads one operation, or nil when the token names none in the tenant.
func (api *Api) FleetOperationByToken(ctx context.Context, token string) (*FleetOperation, error) {
	op, err := api.fleetOperationByToken(ctx, token)
	if err == nil && op != nil {
		err = checkFleetHandoffRead(ctx, op)
	}
	if err != nil {
		return nil, err
	}
	return op, nil
}

// FleetOperationSearchCriteria filters the operation list.
type FleetOperationSearchCriteria struct {
	rdb.Pagination
	Dispatch *string
	Evidence *string
	Kind     *string
}

// FleetOperationSearchResults is one page of operations.
type FleetOperationSearchResults struct {
	Results    []FleetOperation
	Pagination rdb.SearchResultsPagination
}

func (api *Api) FleetOperations(ctx context.Context, c FleetOperationSearchCriteria) (*FleetOperationSearchResults, error) {
	if c.Dispatch != nil && !fleetDispatchFilterable(ledger.Dispatch(*c.Dispatch)) {
		return nil, fleetFilterRefused("dispatch", *c.Dispatch)
	}
	if c.Evidence != nil && !ledger.Evidence(*c.Evidence).Valid() {
		return nil, fleetFilterRefused("evidence", *c.Evidence)
	}
	results := make([]FleetOperation, 0)
	db, pag := api.RDB.ListOf(ctx, &FleetOperation{}, func(r *gorm.DB) *gorm.DB {
		r = fleetVisibleOperations(ctx, r)
		if c.Dispatch != nil {
			r = r.Where("dispatch = ?", *c.Dispatch)
		}
		if c.Evidence != nil {
			r = r.Where("evidence = ?", *c.Evidence)
		}
		if c.Kind != nil {
			r = r.Where("kind = ?", *c.Kind)
		}
		return r
	}, c.Pagination)
	if err := db.Find(&results).Error; err != nil {
		return nil, err
	}
	return &FleetOperationSearchResults{Results: results, Pagination: pag}, nil
}

// FleetLineSearchCriteria filters one operation's lines.
type FleetLineSearchCriteria struct {
	rdb.Pagination
	Posting    *string
	Settlement *string
	Code       *string
	// AfterOrdinal keeps only the lines after this ordinal. Paging on it is a keyset: a line that
	// leaves the filtered set between two pages cannot shift a later one past the reader, as it can
	// with a page number over a set the driver and the reconciler keep changing.
	AfterOrdinal *int32
}

// The posting, settlement, dispatch and evidence filters name closed vocabularies the database
// constrains, so a value outside them can never match a row. It is refused rather than answered with an
// empty page, which would read as "there are none". The values a later release reserves (and the served
// enums already list) are accepted: they are names, and nothing holds them yet. Kind and code are open
// vocabularies, filtered as given.
func fleetDispatchFilterable(v ledger.Dispatch) bool {
	return v.Valid() || v == ledger.DispatchDraft
}

func fleetPostingFilterable(v ledger.Posting) bool {
	return v.Valid() || v == ledger.PostingDispatching || v == ledger.PostingUnknown
}

func fleetFilterRefused(field, value string) error {
	return fleetErr(FleetCodeInvalidRequest, "%q is not a bulk change %s state", value, field)
}

// FleetLineSearchResults is one page of lines.
type FleetLineSearchResults struct {
	Kind       string // the operation's
	Results    []FleetOperationLine
	Pagination rdb.SearchResultsPagination
}

// FleetOperationLines pages one operation's lines in ordinal order.
func (api *Api) FleetOperationLines(ctx context.Context, token string, c FleetLineSearchCriteria) (*FleetLineSearchResults, error) {
	if c.Posting != nil && !fleetPostingFilterable(ledger.Posting(*c.Posting)) {
		return nil, fleetFilterRefused("posting", *c.Posting)
	}
	if c.Settlement != nil && !ledger.Settlement(*c.Settlement).Valid() {
		return nil, fleetFilterRefused("settlement", *c.Settlement)
	}
	op, err := api.FleetOperationByToken(ctx, token)
	if err != nil {
		return nil, err
	}
	if op == nil {
		return nil, gorm.ErrRecordNotFound
	}
	results := make([]FleetOperationLine, 0)
	db, pag := api.RDB.ListOf(ctx, &FleetOperationLine{}, func(r *gorm.DB) *gorm.DB {
		r = r.Where("operation_id = ?", op.ID)
		if c.AfterOrdinal != nil {
			r = r.Where("ordinal > ?", *c.AfterOrdinal)
		}
		if c.Posting != nil {
			r = r.Where("posting = ?", *c.Posting)
		}
		if c.Settlement != nil {
			r = r.Where("settlement = ?", *c.Settlement)
		}
		if c.Code != nil {
			r = r.Where("code = ?", *c.Code)
		}
		return r
	}, c.Pagination)
	if err := db.Find(&results).Error; err != nil {
		return nil, err
	}
	return &FleetLineSearchResults{Kind: op.Kind, Results: results, Pagination: pag}, nil
}

// FleetOperationProgress is the grouped count of one operation's lines.
type FleetOperationProgress struct {
	Planned, Posted, Refused, Skipped, Cancelled       int32
	Confirmed, Failed, Superseded, Ambiguous, Resolved int32
	ServerApplied                                      int32
	AwaitingEvidence                                   int32
	Retrying                                           int32
	Dispatching                                        int32
}

// FleetOperationProgressOf counts the lines of an operation by state with one grouped query.
func (api *Api) FleetOperationProgressOf(ctx context.Context, op *FleetOperation) (*FleetOperationProgress, error) {
	var rows []struct {
		Posting    string
		Settlement sql.NullString
		N          int64
		Retries    int64
	}
	if err := api.RDB.DB(ctx).Model(&FleetOperationLine{}).
		Select("posting, settlement, count(*) AS n, count(next_attempt_at) AS retries").
		Where("operation_id = ?", op.ID).Group("posting, settlement").Scan(&rows).Error; err != nil {
		return nil, err
	}
	p := &FleetOperationProgress{}
	for _, r := range rows {
		n := int32(r.N)
		switch ledger.Posting(r.Posting) {
		case ledger.PostingPlanned:
			p.Planned += n
			p.Retrying += int32(r.Retries)
		case ledger.PostingDispatching:
			p.Dispatching += n
		case ledger.PostingRefused:
			p.Refused += n
		case ledger.PostingSkipped:
			p.Skipped += n
		case ledger.PostingCancelled:
			p.Cancelled += n
		case ledger.PostingPosted:
			p.Posted += n
			switch ledger.Settlement(r.Settlement.String) {
			case ledger.SettlementConfirmed:
				p.Confirmed += n
			case ledger.SettlementServerApplied:
				p.ServerApplied += n
			case ledger.SettlementFailed:
				p.Failed += n
			case ledger.SettlementSuperseded:
				p.Superseded += n
			case ledger.SettlementAmbiguous:
				p.Ambiguous += n
			case ledger.SettlementResolvedConfirmed, ledger.SettlementResolvedFailed:
				p.Resolved += n
			default:
				p.AwaitingEvidence += n
			}
		default:
			return nil, fmt.Errorf("fleet operation %d has a line in an unknown posting state %q", op.ID, r.Posting)
		}
	}
	return p, nil
}

// FleetOperationContractBody returns the canonical JSON of the contract version in force.
func (api *Api) FleetOperationContractBody(ctx context.Context, op *FleetOperation) (string, error) {
	if op.Kind == FleetKindCommandsSend {
		return op.PlanningSpec.String, nil
	}
	var c FleetOperationContract
	if err := api.RDB.DB(ctx).Where("operation_id = ? AND version = ?", op.ID, op.ContractVersion).First(&c).Error; err != nil {
		return "", err
	}
	return c.Body, nil
}

// FleetOperationRuntimeOf returns the runtime row of an operation, or nil when it has none.
func (api *Api) FleetOperationRuntimeOf(ctx context.Context, op *FleetOperation) (*FleetOperationRuntime, error) {
	var r FleetOperationRuntime
	err := api.RDB.DB(ctx).Where("operation_id = ?", op.ID).First(&r).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// OpenFleetKindsForTest replaces the build's "can this kind be executed" test and returns the
// function that restores it. It exists for tests of the served surface in other packages, which
// cannot reach the unexported variable: create must refuse a kind the build cannot execute.
func OpenFleetKindsForTest(executable func(kind string) bool) (restore func()) {
	prev := fleetKindExecutable
	fleetKindExecutable = executable
	return func() { fleetKindExecutable = prev }
}

// fleetUnpostedLines counts the PLANNED lines in the session's scope: the tenant's, or every tenant's
// under the system context. The posting value is the literal predicate, for the reason
// fleetPlannedRemains gives.
//
// On PostgreSQL the count is the two disjoint halves of the PLANNED lines, first attempts and
// retries, each spelled as the predicate of its partial index (ix_fleet_operation_lines_due_first,
// ix_fleet_operation_lines_due_retry). Both lead with the tenant, so the tenant's count seeks its
// own planned lines, and both lead with the operation after it, so no index keyed by the tenant
// alone exists for an operation's line reads to mistake for a cheap path. The halves are one
// statement, so they are counted in one snapshot.
func fleetUnpostedLines(db *gorm.DB) (int64, error) {
	var n int64
	err := fleetUnpostedQuery(db, false).Scan(&n).Error
	return n, err
}

func fleetUnpostedQuery(db *gorm.DB, listsOnly bool) *gorm.DB {
	// Staged lines use the same uniqueness and posting state as sealed lines.
	// Their PLANNING header already charges the whole target count.
	excluded := db.Model(&FleetOperation{}).Select("id")
	if listsOnly {
		excluded = excluded.Where("(" + fleetSnapshotPlanSQL + ")")
	} else {
		excluded = excluded.Where("dispatch = 'PLANNING' AND snapshot_id IS NOT NULL")
	}
	lines := db.Model(&FleetOperationLine{}).Select("COUNT(*)").Where("operation_id NOT IN (?)", excluded)
	if db.Dialector.Name() == "postgres" {
		planned := db.Session(&gorm.Session{}).Model(&FleetOperationLine{}).Select("tenant_id", "operation_id")
		first := planned.Session(&gorm.Session{}).Where(fleetPlannedPredicate + " AND next_attempt_at IS NULL")
		retries := planned.Session(&gorm.Session{}).Where(fleetPlannedPredicate + " AND next_attempt_at IS NOT NULL")
		// The alias matches the model so the tenant callback can qualify the outer predicate.
		source := fleetDueLineUnion{clause.Expr{
			SQL: "((?) UNION ALL (?)) AS fleet_operation_lines", Vars: []any{first, retries},
		}}
		return lines.Clauses(source)
	}
	return lines.Where("true AND " + fleetPlannedPredicate)
}
