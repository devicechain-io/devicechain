// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/maintwindow"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Refusal codes of the rollout plane.
const (
	CodeRolloutNotFound             = "ROLLOUT_NOT_FOUND"
	CodeRolloutExists               = "ROLLOUT_ALREADY_EXISTS"
	CodeRolloutStateConflict        = "ROLLOUT_STATE_CONFLICT"
	CodeInvalidRollout              = "INVALID_ROLLOUT"
	CodeRolloutGroupUnusable        = "ROLLOUT_GROUP_UNUSABLE"
	CodeRolloutGroupUnavailable     = "ROLLOUT_GROUP_LOOKUP_UNAVAILABLE"
	CodeRolloutTooLarge             = "ROLLOUT_TOO_LARGE"
	CodeRolloutThresholdReached     = "ROLLOUT_FAILURE_THRESHOLD_REACHED"
	CodeRolloutArtifactUnassignable = "ROLLOUT_ARTIFACT_NOT_ASSIGNABLE"
)

// Bounds on a rollout.
const (
	// MaxRolloutTargets is the largest target set a rollout freezes. A group that resolves to
	// more is REFUSED, never truncated: a rollout that silently covered the first ten thousand
	// devices of a larger group would report itself complete with the rest untouched.
	MaxRolloutTargets = 10_000
	// MaxRolloutInFlight bounds the concurrency cap.
	MaxRolloutInFlight = 1000
	// rolloutDispatchPerStep bounds how many devices one step looks up and dispatches, so the
	// rollout row is never held for a long run of device lookups.
	rolloutDispatchPerStep = 50
	// rolloutLookupSpare is how many targets past the free slots a step looks up, so devices the
	// assignment plane refuses do not leave a slot empty until the next step.
	rolloutLookupSpare = 10
	// rolloutGroupPage is how many members one group resolution call asks for (the owner's bound).
	rolloutGroupPage = 1000
	// maxBarrenGroupPages: consecutive group pages that add no device before the walk is an error.
	maxBarrenGroupPages = 5
	// maxRolloutsPerPass bounds how many RUNNING rollouts one driver pass steps.
	maxRolloutsPerPass = 200
	// legacyFreezeSkew allows for independent service clocks when no incarnation was frozen.
	legacyFreezeSkew = 5 * time.Minute
)

// GroupTargetPage is one keyset page of a group's device members, as device-management answers it.
type GroupTargetPage struct {
	// Rejected: the group cannot be a target at all (it does not exist, collects something other
	// than devices, was never published). Code and Reason say why; nothing else is meaningful.
	Rejected bool
	Code     string
	Reason   string

	DeviceTokens []string
	// NextCursor is empty when the group is exhausted.
	NextCursor string
	// ResolvedVersion is the published group version the page resolved, nil for a static group.
	ResolvedVersion *int32
}

// GroupResolver resolves an entity group to its devices, one keyset page at a time, at
// device-management. An error means the resolution could not be PERFORMED, and the caller fails
// closed on it; a group that cannot be a target is a Rejected page, not an error.
type GroupResolver interface {
	ResolveGroupTargets(ctx context.Context, groupToken string, version *int32, afterCursor string,
		limit int) (*GroupTargetPage, error)
}

// DeviceIncarnationLookup resolves bounded token sets to device-management row ids in batches.
// Omitted tokens are absent devices; an unknown or invalid identity must return an error.
type DeviceIncarnationLookup interface {
	DeviceIncarnations(ctx context.Context, tenant string, tokens []string) (map[string]uint64, error)
}

// DeviceUnitsLookup resolves bounded token sets to their physical units in batches. Omitted
// tokens are absent devices.
type DeviceUnitsLookup interface {
	DeviceUnitsOf(ctx context.Context, tenant string, tokens []string) (map[string]unitswap.ResolvedUnit, error)
}

// RolloutStepResult is what one step of one rollout did.
type RolloutStepResult struct {
	Dispatched int
	Skipped    int
	// Transition is the state the step moved the rollout to ("" when it did not move it), and
	// Reason the pause reason when that state is PAUSED.
	Transition string
	Reason     string
}

// rolloutByToken reads the tenant's rollout with the given token, or nil.
func (api *Api) rolloutByToken(db *gorm.DB, token string) (*UpdateRollout, error) {
	var found []UpdateRollout
	if err := db.Where("token = ?", token).Limit(1).Find(&found).Error; err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, nil
	}
	return &found[0], nil
}

// lockRollout reads a rollout FOR UPDATE inside tx (PostgreSQL). With skip, a row another
// transaction holds is not waited for: the read returns nothing and ok is false, which is how
// a driver replica learns another one is stepping this rollout. SQLite, which the unit suites
// run on, has no row locks; the clause is omitted there.
//
// 🔴 THIS LOCK IS THE WHOLE HA STORY. It is what makes the concurrency cap and pause/resume/abort
// exact: the in-flight count is taken and spent under it, and every operator transition takes
// it too, so a pause that has committed is seen by every later step and a step in progress
// finishes before the pause does. Lock order, everywhere: this row, then the rollout's target
// rows, then (per device) the assignment plane's rows. Physical-unit gates precede all three.
func (api *Api) lockRollout(tx *gorm.DB, id uint, skip bool) (*UpdateRollout, bool, error) {
	q := tx
	if tx.Dialector.Name() == "postgres" && !api.noRolloutLock {
		lock := clause.Locking{Strength: clause.LockingStrengthUpdate}
		if skip {
			lock.Options = clause.LockingOptionsSkipLocked
		}
		q = tx.Clauses(lock)
	}
	var found []UpdateRollout
	if err := q.Where("id = ?", id).Limit(1).Find(&found).Error; err != nil {
		return nil, false, err
	}
	if len(found) == 0 {
		return nil, false, nil
	}
	return &found[0], true, nil
}

// artifactAssignable is the gate assignArtifact applies to an artifact, as a refusal or nil.
func (api *Api) artifactAssignable(a *Artifact) error {
	if a.State != StateAvailable {
		return refuse(CodeArtifactNotAvailable, "artifact %q is %s; only an %s artifact can be assigned",
			a.Token, a.State, StateAvailable)
	}
	if a.Trust != TrustSigned && !api.AllowUnverified {
		return refuse(CodeUnverifiedRefused,
			"artifact %q is UNVERIFIED and this instance does not allow assigning unverified artifacts "+
				"(updates.allowUnverifiedArtifacts)", a.Token)
	}
	return nil
}

// CreateRollout declares a rollout in DRAFT. Nothing is resolved or dispatched until it starts.
func (api *Api) CreateRollout(ctx context.Context, req RolloutCreateRequest) (*UpdateRolloutView, error) {
	if err := api.RefuseDeletedTenant(ctx); err != nil {
		return nil, err
	}
	if _, ok := core.TenantFromContext(ctx); !ok {
		return nil, errors.New("creating a rollout requires a tenant")
	}
	if err := api.resolveCanaries(ctx, &req); err != nil {
		return nil, err
	}
	if err := validateSafety(req); err != nil {
		return nil, err
	}
	if err := api.validateSchedule(req); err != nil {
		return nil, err
	}
	if err := core.ValidateToken(req.Token); err != nil {
		return nil, refuse(CodeInvalidRollout, "token: %v", err)
	}
	if err := core.ValidateToken(req.GroupToken); err != nil {
		return nil, refuse(CodeInvalidRollout, "groupToken: %v", err)
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = req.Token
	}
	if len(name) > maxNameLen {
		return nil, refuse(CodeInvalidRollout, "name must be at most %d characters", maxNameLen)
	}
	if req.MaxInFlight < 1 || req.MaxInFlight > MaxRolloutInFlight {
		return nil, refuse(CodeInvalidRollout, "maxInFlight must be between 1 and %d (got %d)", MaxRolloutInFlight, req.MaxInFlight)
	}
	var threshold sql.NullInt32
	if req.FailureThreshold != nil {
		if *req.FailureThreshold < 1 || *req.FailureThreshold > MaxRolloutTargets {
			return nil, refuse(CodeInvalidRollout, "failureThreshold must be between 1 and %d (got %d)",
				MaxRolloutTargets, *req.FailureThreshold)
		}
		threshold = sql.NullInt32{Int32: int32(*req.FailureThreshold), Valid: true}
	}
	artifact, err := api.ArtifactByToken(ctx, req.ArtifactToken)
	if err != nil {
		return nil, err
	}
	if artifact == nil {
		return nil, ErrNotFound(req.ArtifactToken)
	}
	if err := api.artifactAssignable(artifact); err != nil {
		return nil, err
	}
	existing, err := api.rolloutByToken(api.RDB.DB(ctx), req.Token)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return nil, refuse(CodeRolloutExists, "a rollout with token %q already exists", req.Token)
	}
	r := UpdateRollout{Token: req.Token, Name: name, ArtifactId: artifact.ID, GroupToken: req.GroupToken,
		MaxInFlight: req.MaxInFlight, FailureThreshold: threshold, State: RolloutDraft, CreatedBy: actorOf(ctx)}
	if len(req.Cohorts) > 0 {
		r.CohortPlan = safetyJSON(req.Cohorts)
	}
	if req.FailureRate != nil {
		r.FailureRatePlan = safetyJSON(req.FailureRate)
	}
	if req.StartAt != nil {
		r.StartAt = sql.NullTime{Time: req.StartAt.UTC(), Valid: true}
	}
	if req.Window != nil {
		r.WindowPlan = safetyJSON(req.Window)
	}
	if req.StartAt != nil || req.Window != nil {
		r.MaxInFlight = -req.MaxInFlight
	}
	if err := api.RDB.DB(ctx).Create(&r).Error; err != nil {
		if again, qerr := api.rolloutByToken(api.RDB.DB(ctx), req.Token); qerr == nil && again != nil {
			return nil, refuse(CodeRolloutExists, "a rollout with token %q already exists", req.Token)
		}
		return nil, err
	}
	return &UpdateRolloutView{Rollout: r, Artifact: *artifact}, nil
}

// resolveRolloutGroup walks a group to its complete device set by keyset cursor (see command
// delivery's batch resolver, whose contract this follows): a device that stays in the group for
// the whole walk is visited exactly once. A non-nil version pins even the first page.
func (api *Api) resolveRolloutGroup(ctx context.Context, groupToken string, version *int32) ([]string, *int32, error) {
	seen := map[string]struct{}{}
	var tokens []string
	cursor, barren := "", 0
	for barren < maxBarrenGroupPages {
		// The first page resolves the group's ACTIVE published version; every later page is asked
		// for exactly that version, so a publish mid-walk cannot splice two versions' member sets
		// into one frozen target set. A static group has no version (and refuses one), so nothing
		// is pinned for it.
		page, err := api.Groups.ResolveGroupTargets(ctx, groupToken, version, cursor, rolloutGroupPage)
		if err != nil {
			return nil, nil, refuse(CodeRolloutGroupUnavailable, "the group could not be resolved in device-management: %v", err)
		}
		if page.Rejected {
			return nil, nil, refuse(CodeRolloutGroupUnusable, "group %q cannot be a rollout target [%s]: %s",
				groupToken, page.Code, page.Reason)
		}
		if version == nil {
			if page.ResolvedVersion != nil {
				v := *page.ResolvedVersion
				version = &v
			}
		} else if page.ResolvedVersion == nil || *page.ResolvedVersion != *version {
			// Asked for the pinned version and answered with another (or none): mixing it in
			// would record a target set no single group version ever had.
			return nil, nil, refuse(CodeRolloutGroupUnavailable,
				"group %q changed version while it was being resolved (pinned %d, a later page reported %s); retry the start",
				groupToken, *version, versionLabel(page.ResolvedVersion))
		}
		before := len(tokens)
		for _, t := range page.DeviceTokens {
			if _, dup := seen[t]; dup {
				continue
			}
			seen[t] = struct{}{}
			tokens = append(tokens, t)
		}
		if len(tokens) > MaxRolloutTargets {
			return nil, nil, refuse(CodeRolloutTooLarge, "group %q resolves to more than %d devices; narrow the group or split the rollout",
				groupToken, MaxRolloutTargets)
		}
		if page.NextCursor == "" {
			return tokens, version, nil
		}
		if len(tokens) == before {
			barren++
		} else {
			barren = 0
		}
		cursor = page.NextCursor
	}
	return nil, nil, refuse(CodeRolloutGroupUnavailable, "the resolution of group %q did not terminate", groupToken)
}

// versionLabel renders an optional group version for an error message.
func versionLabel(v *int32) string {
	if v == nil {
		return "none"
	}
	return fmt.Sprint(*v)
}

// StartRollout freezes the group's current membership as the rollout's target set and moves the
// rollout to RUNNING, then takes the first step at once. A device that joins the group afterwards
// is not part of this rollout, and one that leaves it stays a target.
func (api *Api) StartRollout(ctx context.Context, token string) (*UpdateRolloutView, error) {
	if err := api.RefuseDeletedTenant(ctx); err != nil {
		return nil, err
	}
	if err := api.requireUpdatePlane(); err != nil {
		return nil, err
	}
	if api.Groups == nil {
		return nil, refuse(CodeRolloutGroupUnavailable,
			"groups cannot be resolved: the device-management endpoint or service secret is not configured")
	}
	if api.Incarnations == nil {
		return nil, refuse(CodeRolloutGroupUnavailable, "device incarnations cannot be resolved: the lookup is not configured")
	}
	r, err := api.rolloutByToken(api.RDB.DB(ctx), token)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, refuse(CodeRolloutNotFound, "no rollout with token %q", token)
	}
	if r.State != RolloutDraft {
		return nil, refuse(CodeRolloutStateConflict, "rollout %q is %s; only a %s rollout can be started", token, r.State, RolloutDraft)
	}
	artifact, err := api.artifactByID(ctx, r.ArtifactId)
	if err != nil {
		return nil, err
	}
	if artifact == nil {
		return nil, fmt.Errorf("rollout %q names an artifact that does not exist", token)
	}
	if err := api.artifactAssignable(artifact); err != nil {
		return nil, err
	}
	devices, version, err := api.resolveRolloutGroup(ctx, r.GroupToken, nil)
	if err != nil {
		return nil, err
	}
	if len(devices) == 0 {
		return nil, refuse(CodeInvalidRollout, "group %q has no devices", r.GroupToken)
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return nil, errors.New("starting a rollout requires a tenant")
	}
	identities, err := api.Incarnations.DeviceIncarnations(ctx, tenant, devices)
	if err != nil {
		return nil, refuse(CodeRolloutGroupUnavailable, "device incarnations could not be resolved: %v", err)
	}
	if identities == nil {
		return nil, refuse(CodeRolloutGroupUnavailable, "device incarnation lookup returned no answer")
	}
	// Validate before opening the write transaction, including responses from alternate lookups.
	for _, d := range devices {
		if id, found := identities[d]; found && (id == 0 || id > math.MaxInt64) {
			return nil, refuse(CodeRolloutGroupUnavailable, "device %q has an invalid incarnation %d", d, id)
		}
	}
	confirmed, confirmedVersion, err := api.resolveRolloutGroup(ctx, r.GroupToken, version)
	if err != nil {
		return nil, err
	}
	if (version == nil) != (confirmedVersion == nil) {
		return nil, refuse(CodeRolloutGroupUnavailable, "group %q changed version during rollout freeze; retry the start", r.GroupToken)
	}
	// A token in R2 after the incarnation lookup L is a member under whatever device holds it
	// at R2. If that is not the device L saw, its incarnation is newer than the frozen one and
	// dispatch skips it as DEVICE_REPLACED, so no non-member can be frozen. Tokens in R1 but
	// not R2 left during the start and are not targets. Keep the intersection in R1 order.
	members := make(map[string]bool, len(confirmed))
	for _, d := range confirmed {
		members[d] = true
	}
	devices = slices.DeleteFunc(devices, func(d string) bool { return !members[d] })
	if len(devices) == 0 {
		return nil, refuse(CodeInvalidRollout, "group %q has no devices throughout rollout freeze", r.GroupToken)
	}
	cohorts, err := freezeCohorts(*r, devices)
	if err != nil {
		return nil, err
	}
	generations := make(map[string]sql.NullInt64)
	units := make(map[uint]unitswap.ResolvedUnit)
	if api.PhysicalUnits {
		lookup, ok := api.Devices.(DeviceUnitsLookup)
		if !ok {
			return nil, unitswap.ErrUnavailable
		}
		resolved, err := lookup.DeviceUnitsOf(ctx, tenant, devices)
		if err != nil {
			return nil, refuse(CodeRolloutGroupUnavailable, "could not freeze the physical units of group %q", r.GroupToken)
		}
		for _, device := range devices {
			id, known := identities[device]
			unit, found := resolved[device]
			if known != found || found && uint64(unit.DeviceID) != id {
				return nil, refuse(CodeRolloutGroupUnavailable, "could not freeze the physical unit of %q", device)
			}
			if found {
				generations[device] = sql.NullInt64{Int64: int64(unit.Generation), Valid: true}
				units[unit.DeviceID] = unit
			}
		}
	}
	now := api.now()
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		blocked, err := admitRolloutUnits(tx, units)
		if err != nil {
			return err
		}
		if len(blocked) > 0 {
			return unitswap.ErrBlocked
		}
		cur, ok, err := api.lockRollout(tx, r.ID, false)
		if err != nil {
			return err
		}
		if !ok || cur.State != RolloutDraft {
			return refuse(CodeRolloutStateConflict, "rollout %q was started or aborted at the same moment", token)
		}
		targets := make([]UpdateRolloutTarget, 0, len(devices))
		for _, d := range devices {
			t := UpdateRolloutTarget{RolloutId: r.ID, DeviceToken: d, Status: TargetPending, Cohort: cohorts[d], UnitGeneration: generations[d]}
			if id, found := identities[d]; found {
				t.DeviceIncarnation = sql.NullInt64{Int64: int64(id), Valid: true}
			} else {
				t.Status, t.SkipCode, t.SkipDetail = TargetSkipped, CodeDeviceNotFound,
					fmt.Sprintf("no device with token %q at rollout freeze", d)
			}
			targets = append(targets, t)
		}
		insert := tx
		if !api.PhysicalUnits {
			insert = tx.Omit("UnitGeneration")
		}
		if err := insert.CreateInBatches(&targets, 500).Error; err != nil {
			return err
		}
		cols := map[string]any{
			"state": RolloutRunning, "target_count": len(devices), "started_at": now,
			"state_changed_by": actorOf(ctx), "state_changed_at": now, "updated_at": now,
		}
		if version != nil {
			cols["group_version"] = sql.NullInt32{Int32: *version, Valid: true}
		}
		return tx.Model(&UpdateRollout{ID: r.ID, Token: r.Token}).Where("id = ?", r.ID).Updates(cols).Error
	})
	if err != nil {
		return nil, err
	}
	api.stepInline(ctx, r.ID)
	return api.RolloutByToken(ctx, token)
}

// stepInline takes one step right after an operator started or resumed a rollout, so the first
// devices go out at once instead of at the driver's next pass. A failure is only logged: the
// driver retries it.
func (api *Api) stepInline(ctx context.Context, id uint) {
	res, err := api.StepRollout(ctx, id)
	if api.OnRolloutStep != nil {
		api.OnRolloutStep(res, err)
	}
	if err != nil {
		log.Warn().Err(err).Uint("rollout", id).Msg("The first step of a rollout failed; the rollout driver retries it.")
	}
}

// transition applies an operator transition under the rollout's lock. decide returns the columns
// to write, nil for "already there" (idempotent), or a refusal.
func (api *Api) transition(ctx context.Context, token string,
	decide func(tx *gorm.DB, r *UpdateRollout) (map[string]any, error)) (*UpdateRollout, error) {
	if err := api.RefuseDeletedTenant(ctx); err != nil {
		return nil, err
	}
	var out *UpdateRollout
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		r, err := api.rolloutByToken(tx, token)
		if err != nil {
			return err
		}
		if r == nil {
			return refuse(CodeRolloutNotFound, "no rollout with token %q", token)
		}
		cur, ok, err := api.lockRollout(tx, r.ID, false)
		if err != nil {
			return err
		}
		if !ok {
			return refuse(CodeRolloutNotFound, "no rollout with token %q", token)
		}
		cols, err := decide(tx, cur)
		if err != nil || cols == nil {
			out = cur
			return err
		}
		now := api.now()
		cols["state_changed_by"] = actorOf(ctx)
		cols["state_changed_at"] = now
		cols["updated_at"] = now
		if err := tx.Model(&UpdateRollout{ID: cur.ID, Token: cur.Token}).Where("id = ?", cur.ID).Updates(cols).Error; err != nil {
			return err
		}
		out = cur
		return nil
	})
	return out, err
}

// PauseRollout stops a RUNNING rollout from dispatching to more devices. Devices already working
// on the update carry on: pausing does not recall them. Pausing a PAUSED rollout is a no-op.
func (api *Api) PauseRollout(ctx context.Context, token string) (*UpdateRolloutView, error) {
	_, err := api.transition(ctx, token, func(_ *gorm.DB, r *UpdateRollout) (map[string]any, error) {
		switch r.State {
		case RolloutPaused:
			return nil, nil
		case RolloutRunning:
			return map[string]any{"state": RolloutPaused, "pause_reason": PauseOperator}, nil
		}
		return nil, refuse(CodeRolloutStateConflict, "rollout %q is %s; only a %s rollout can be paused", token, r.State, RolloutRunning)
	})
	if err != nil {
		return nil, err
	}
	return api.RolloutByToken(ctx, token)
}

// ResumeRollout moves a PAUSED rollout back to RUNNING and takes a step at once. A rollout paused
// because it reached its failure threshold stays paused unless the caller raises the threshold
// past the failures counted: the accounting is never reset by resuming. failureThreshold, when
// given, replaces the rollout's threshold (journaled with the resume).
func (api *Api) ResumeRollout(ctx context.Context, token string, failureThreshold *int) (*UpdateRolloutView, error) {
	return api.resumeRollout(ctx, token, failureThreshold, nil)
}

func (api *Api) resumeRollout(ctx context.Context, token string, failureThreshold *int, haltSequence *int) (*UpdateRolloutView, error) {
	if err := api.requireUpdatePlane(); err != nil {
		return nil, err
	}
	if failureThreshold != nil && (*failureThreshold < 1 || *failureThreshold > MaxRolloutTargets) {
		return nil, refuse(CodeInvalidRollout, "failureThreshold must be between 1 and %d (got %d)", MaxRolloutTargets, *failureThreshold)
	}
	// The artifact is read before the rollout is locked: a read on a second connection while the
	// lock's transaction holds the first would queue behind it on a one-connection pool.
	pre, err := api.rolloutByToken(api.RDB.DB(ctx), token)
	if err != nil {
		return nil, err
	}
	if pre == nil {
		return nil, refuse(CodeRolloutNotFound, "no rollout with token %q", token)
	}
	artifact, err := api.artifactByID(ctx, pre.ArtifactId)
	if err != nil {
		return nil, err
	}
	if artifact == nil {
		return nil, fmt.Errorf("rollout %q names an artifact that does not exist", token)
	}
	var resumed *UpdateRollout
	_, err = api.transition(ctx, token, func(tx *gorm.DB, r *UpdateRollout) (map[string]any, error) {
		if haltSequence != nil && (*haltSequence < 1 || *haltSequence != r.HaltSequence) {
			return nil, refuse(CodeRolloutStateConflict, "haltSequence does not match the current halt")
		}
		switch r.State {
		case RolloutCompleted:
			if haltSequence == nil || !r.RateOverrideAt.Valid {
				return nil, refuse(CodeRolloutStateConflict, "rollout %q is %s; only a %s rollout can be resumed", token, r.State, RolloutPaused)
			}
			// A successful explicit override may complete inline before its caller retries.
			// Validate any repeated threshold just as for a still-running override.
			fallthrough
		case RolloutRunning:
			// Already running: a repeated resume is a no-op, but only if it asks for nothing more. A
			// threshold the caller passed and this answer did not apply would read as accepted.
			if failureThreshold != nil && (!r.FailureThreshold.Valid || int(r.FailureThreshold.Int32) != *failureThreshold) {
				return nil, refuse(CodeRolloutStateConflict,
					"rollout %q is already %s; its failure threshold can only be changed by resuming it from %s",
					token, RolloutRunning, RolloutPaused)
			}
			return nil, nil
		case RolloutPaused:
		default:
			return nil, refuse(CodeRolloutStateConflict, "rollout %q is %s; only a %s rollout can be resumed", token, r.State, RolloutPaused)
		}
		cols := map[string]any{"state": RolloutRunning, "pause_reason": ""}
		if r.PauseReason == PauseCohortReady {
			return nil, refuse(CodeRolloutStateConflict, "use promoteUpdateRollout to advance the cohort")
		}
		if r.PauseReason == PauseCohortFailed {
			cohort, err := cohortProgress(tx, r)
			if err != nil {
				return nil, err
			}
			// An UNKNOWN at the cap can pause before the cohort is fully dispatched.
			// Once resolved or abandoned, resume may finish those pending targets.
			if cohort.Failures() > 0 || cohort.Pending == 0 {
				return nil, refuse(CodeRolloutStateConflict, "use promoteUpdateRollout with overrideFailure for settled failures; resolve or abandon UNKNOWN attempts before resuming pending cohort targets")
			}
		}
		if r.PauseReason == PauseFailureRate {
			if haltSequence == nil {
				return nil, refuse(CodeRolloutStateConflict, "use resumeHaltedUpdateRollout with the current haltSequence")
			}
			cols["rate_override_at"] = api.now()
		} else if haltSequence != nil {
			return nil, refuse(CodeRolloutStateConflict, "this is not a failure-rate halt")
		}
		threshold := r.FailureThreshold
		if failureThreshold != nil {
			threshold = sql.NullInt32{Int32: int32(*failureThreshold), Valid: true}
			cols["failure_threshold"] = threshold
		}
		if threshold.Valid {
			p, err := api.progressIn(tx, r.ID)
			if err != nil {
				return nil, err
			}
			if p.Failures() >= int(threshold.Int32) {
				return nil, refuse(CodeRolloutThresholdReached,
					"rollout %q has %d failed or unknown devices, which reaches its failure threshold of %d; "+
						"pass a higher failureThreshold to resume", token, p.Failures(), threshold.Int32)
			}
		}
		if r.ArtifactId != artifact.ID {
			return nil, fmt.Errorf("rollout %q changed its artifact", token)
		}
		if err := api.artifactAssignable(artifact); err != nil {
			return nil, refuse(CodeRolloutArtifactUnassignable, "rollout %q cannot resume: %v", token, err)
		}
		resumed = r
		return cols, nil
	})
	if err != nil {
		return nil, err
	}
	if resumed != nil {
		api.stepInline(ctx, resumed.ID)
	}
	return api.RolloutByToken(ctx, token)
}

// AbortRollout ends a rollout for good. Devices not yet dispatched are CANCELLED, and so is an update
// that waits for a maintenance window and that its device has not answered; devices already
// working on the update are LEFT TO FINISH, and the progress keeps reporting them, because the
// platform cannot claim to have stopped an installer it did not stop. Cancel any one of them with
// cancelUpdate. Aborting an ABORTED rollout is a no-op; a COMPLETED one cannot be aborted.
func (api *Api) AbortRollout(ctx context.Context, token string) (*UpdateRolloutView, error) {
	_, err := api.transition(ctx, token, func(tx *gorm.DB, r *UpdateRollout) (map[string]any, error) {
		switch r.State {
		case RolloutAborted:
			return nil, nil
		case RolloutDraft, RolloutRunning, RolloutPaused:
		default:
			return nil, refuse(CodeRolloutStateConflict, "rollout %q is %s and cannot be aborted", token, r.State)
		}
		if err := tx.Model(&UpdateRolloutTarget{}).Where("rollout_id = ? AND status = ?", r.ID, TargetPending).
			Updates(map[string]any{"status": TargetCancelled, "updated_at": api.now()}).Error; err != nil {
			return nil, err
		}
		if err := api.cancelUnanswered(tx, r.ID); err != nil {
			return nil, err
		}
		api.rolloutTargetAfter.Delete(r.ID)
		return map[string]any{"state": RolloutAborted, "pause_reason": "", "finished_at": api.now()}, nil
	})
	if err != nil {
		return nil, err
	}
	return api.RolloutByToken(ctx, token)
}

// progressRow is one group of the progress aggregate.
type progressRow struct {
	RolloutId    uint
	Cohort       int
	Status       string
	AttemptState sql.NullString
	N            int
}

// progressQuery joins a rollout's targets to the attempts their assignments name. The attempt is
// the device's outcome; the rollout never copies it.
func progressQuery(db *gorm.DB, ids []uint) *gorm.DB {
	return db.Model(&UpdateRolloutTarget{}).
		Select("update_rollout_targets.rollout_id AS rollout_id, update_rollout_targets.cohort AS cohort, update_rollout_targets.status AS status, "+
			"update_attempts.state AS attempt_state, COUNT(*) AS n").
		Joins("LEFT JOIN update_attempts ON update_attempts.assignment_id = update_rollout_targets.assignment_id "+
			"AND update_attempts.tenant_id = update_rollout_targets.tenant_id").
		Where("update_rollout_targets.rollout_id IN ?", ids).
		Group("update_rollout_targets.rollout_id, update_rollout_targets.cohort, update_rollout_targets.status, update_attempts.state")
}

type rolloutProgressCounts struct {
	Total   RolloutProgress
	Cohorts map[int]RolloutProgress
}

// progressCounts reads all requested rollouts and cohorts in one tenant-scoped aggregate.
// Both views use the same outcome classifier and counter, including missing attempts.
func progressCounts(db *gorm.DB, ids []uint) (map[uint]rolloutProgressCounts, error) {
	out := map[uint]rolloutProgressCounts{}
	if len(ids) == 0 {
		return out, nil
	}
	var rows []progressRow
	if err := progressQuery(db, ids).Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		p := out[row.RolloutId]
		if p.Cohorts == nil {
			p.Cohorts = map[int]RolloutProgress{}
		}
		outcome := outcomeOf(row.Status, row.AttemptState)
		p.Total.add(outcome, row.N)
		cohort := p.Cohorts[row.Cohort]
		cohort.add(outcome, row.N)
		p.Cohorts[row.Cohort] = cohort
		out[row.RolloutId] = p
	}
	return out, nil
}

func (api *Api) progressOf(db *gorm.DB, ids []uint) (map[uint]RolloutProgress, error) {
	counts, err := progressCounts(db, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[uint]RolloutProgress, len(counts))
	for id, p := range counts {
		out[id] = p.Total
	}
	return out, nil
}

func (api *Api) progressIn(tx *gorm.DB, id uint) (RolloutProgress, error) {
	m, err := api.progressOf(tx, []uint{id})
	if err != nil {
		return RolloutProgress{}, err
	}
	return m[id], nil
}

// viewsOfRollouts joins rollouts to their artifacts and progress with two reads.
func (api *Api) viewsOfRollouts(ctx context.Context, rs []UpdateRollout) ([]UpdateRolloutView, error) {
	ids := make([]uint, 0, len(rs))
	artIDs := make([]uint, 0, len(rs))
	for _, r := range rs {
		ids = append(ids, r.ID)
		artIDs = append(artIDs, r.ArtifactId)
	}
	var artifacts []Artifact
	if len(artIDs) > 0 {
		if err := rdb.FindByKeys(api.RDB.DB(ctx), &artifacts, "id", artIDs); err != nil {
			return nil, err
		}
	}
	ptrs := make([]*Artifact, len(artifacts))
	for i := range artifacts {
		ptrs[i] = &artifacts[i]
	}
	if err := api.fillTrust(ctx, ptrs...); err != nil {
		return nil, err
	}
	byID := make(map[uint]Artifact, len(artifacts))
	for _, a := range artifacts {
		byID[a.ID] = a
	}
	progress, err := progressCounts(api.RDB.DB(ctx), ids)
	if err != nil {
		return nil, err
	}
	out := make([]UpdateRolloutView, 0, len(rs))
	for _, r := range rs {
		out = append(out, UpdateRolloutView{Rollout: r, Artifact: byID[r.ArtifactId],
			Progress: progress[r.ID].Total, CohortProgress: progress[r.ID].Cohorts})
	}
	return out, nil
}

// RolloutByToken returns the tenant's rollout with its artifact and progress, or nil.
func (api *Api) RolloutByToken(ctx context.Context, token string) (*UpdateRolloutView, error) {
	r, err := api.rolloutByToken(api.RDB.DB(ctx), token)
	if err != nil || r == nil {
		return nil, err
	}
	views, err := api.viewsOfRollouts(ctx, []UpdateRollout{*r})
	if err != nil {
		return nil, err
	}
	return &views[0], nil
}

// Rollouts searches the tenant's rollouts, newest first.
func (api *Api) Rollouts(ctx context.Context, c RolloutSearchCriteria) (*RolloutSearchResults, error) {
	if c.State != nil && !slices.Contains(RolloutStates, *c.State) {
		return nil, refuse(CodeInvalidRollout, "state must be one of %s", strings.Join(RolloutStates, ", "))
	}
	results := make([]UpdateRollout, 0)
	db, pag := api.RDB.ListOf(ctx, &UpdateRollout{}, func(q *gorm.DB) *gorm.DB {
		if c.State != nil {
			q = q.Where("state = ?", *c.State)
		}
		return q
	}, c.Pagination)
	if err := db.Find(&results).Error; err != nil {
		return nil, err
	}
	views, err := api.viewsOfRollouts(ctx, results)
	if err != nil {
		return nil, err
	}
	return &RolloutSearchResults{Results: views, Pagination: pag}, nil
}

// outcomeFilter is the SQL predicate (over the targets joined to their attempts) for one outcome.
func outcomeFilter(q *gorm.DB, outcome string) *gorm.DB {
	finished := append(terminalAttemptStates(), ota.StateUnknown)
	dispatched := "update_rollout_targets.status = '" + TargetDispatched + "'"
	switch outcome {
	case OutcomePending:
		return q.Where("update_rollout_targets.status = ?", TargetPending)
	case OutcomeSkipped:
		return q.Where("update_rollout_targets.status = ?", TargetSkipped)
	case OutcomeCancelled:
		return q.Where("update_rollout_targets.status = ? OR ("+dispatched+" AND update_attempts.state = ?)",
			TargetCancelled, string(ota.StateCancelled))
	case OutcomeSucceeded:
		return q.Where(dispatched+" AND update_attempts.state = ?", string(ota.StateUpdated))
	case OutcomeFailed:
		return q.Where(dispatched+" AND update_attempts.state IN ?", []string{string(ota.StateFailed), string(ota.StateTimedOut)})
	case OutcomeUnknown:
		return q.Where(dispatched+" AND update_attempts.state = ?", string(ota.StateUnknown))
	default: // OutcomeInFlight
		return q.Where(dispatched+" AND (update_attempts.state IS NULL OR update_attempts.state NOT IN ?)", finished)
	}
}

type targetRow struct {
	UpdateRolloutTarget
	AttemptState    sql.NullString
	AssignmentToken sql.NullString
}

// RolloutTargets pages a rollout's targets in the order they were frozen, optionally by outcome and cohort.
// It answers nil for a rollout the tenant does not have.
func (api *Api) RolloutTargets(ctx context.Context, token string, c RolloutTargetCriteria) (*RolloutTargetResults, error) {
	if c.Cohort != nil && *c.Cohort < 0 {
		return nil, refuse(CodeInvalidRollout, "cohort must be nonnegative (got %d)", *c.Cohort)
	}
	if c.Outcome != nil && !slices.Contains(Outcomes, *c.Outcome) {
		return nil, refuse(CodeInvalidRollout, "outcome must be one of %s", strings.Join(Outcomes, ", "))
	}
	r, err := api.rolloutByToken(api.RDB.DB(ctx), token)
	if err != nil || r == nil {
		return nil, err
	}
	rows := make([]targetRow, 0)
	db, pag := api.RDB.ListOf(ctx, &UpdateRolloutTarget{}, func(q *gorm.DB) *gorm.DB {
		q = q.Select("update_rollout_targets.*, update_attempts.state AS attempt_state, update_assignments.token AS assignment_token").
			Joins("LEFT JOIN update_attempts ON update_attempts.assignment_id = update_rollout_targets.assignment_id "+
				"AND update_attempts.tenant_id = update_rollout_targets.tenant_id").
			Joins("LEFT JOIN update_assignments ON update_assignments.id = update_rollout_targets.assignment_id "+
				"AND update_assignments.tenant_id = update_rollout_targets.tenant_id").
			Where("update_rollout_targets.rollout_id = ?", r.ID)
		if c.Cohort != nil {
			q = q.Where("update_rollout_targets.cohort = ?", *c.Cohort)
		}
		if c.Outcome != nil {
			q = outcomeFilter(q, *c.Outcome)
		}
		return q
	}, c.Pagination)
	if err := db.Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]RolloutTargetView, 0, len(rows))
	for _, row := range rows {
		out = append(out, RolloutTargetView{Target: row.UpdateRolloutTarget, Outcome: outcomeOf(row.Status, row.AttemptState),
			AssignmentToken: row.AssignmentToken.String, AttemptState: row.AttemptState.String})
	}
	return &RolloutTargetResults{Results: out, Pagination: pag}, nil
}

// candidate is a PENDING target looked up before the step takes the rollout's lock.
type candidate struct {
	target UpdateRolloutTarget
	facts  DeviceFacts
	found  bool
	// The rollout's window in the zone settled for this device, nil without one; badTimezone names
	// a zone the device carries that does not exist.
	window      *RolloutWindow
	schedule    *maintwindow.Schedule
	badTimezone string
}

// errTargetTaken: another writer moved the target out of PENDING first.
var errTargetTaken = errors.New("the rollout target is no longer pending")

// errTargetHeld is an undecidable identity, not a dispatch or a rollout failure.
var errTargetHeld = errors.New("the rollout target identity is not yet known")

// Acquire all admission gates before any rollout row, in the same order on every replica.
func admitRolloutUnits(tx *gorm.DB, units map[uint]unitswap.ResolvedUnit) (map[uint]bool, error) {
	set := slices.Collect(maps.Values(units))
	admitted, err := unitswap.AdmitResolvedSet(tx, set)
	if err != nil {
		return nil, err
	}
	blocked := make(map[uint]bool)
	for i, ok := range admitted {
		if !ok {
			blocked[set[i].DeviceID] = true
		}
	}
	return blocked, nil
}

// StepRollout advances one rollout by one step. ctx carries the rollout's tenant.
//
//  1. Outside any lock: read the rollout and some of its PENDING targets, and look each device up
//     in device-management. A lookup that fails leaves its target PENDING for the next step.
//  2. In one transaction, holding the rollout row (SKIP LOCKED: a replica that cannot take it
//     returns at once, because another is stepping): re-check RUNNING, count the targets in flight
//     and failed from their attempts, auto-pause at the failure threshold, pause if the artifact is
//     no longer assignable, dispatch the looked-up targets that are STILL PENDING up to the free
//     slots, and complete the rollout when nothing is pending or in flight.
//  3. After commit: put each new assignment on its device's desired channel, as assignArtifact does.
//
// Every write of a step is in that one transaction, so a replica that dies mid-step leaves
// nothing half-done, and the next step by any replica recomputes from the rows.
func (api *Api) StepRollout(ctx context.Context, id uint) (RolloutStepResult, error) {
	var res RolloutStepResult
	if err := api.RefuseDeletedTenant(ctx); err != nil {
		return res, err
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return res, errors.New("stepping a rollout requires a tenant")
	}
	if err := api.requireUpdatePlane(); err != nil {
		return res, err
	}
	issuers := api.issuers()
	scope, err := issuers.capture(ctx)
	if err != nil {
		return res, err
	}
	var pre []UpdateRollout
	if err := rdb.FindByKeys(api.RDB.DB(ctx), &pre, "id", []uint{id}); err != nil {
		return res, err
	}
	if len(pre) == 0 || pre[0].State != RolloutRunning {
		api.rolloutTargetAfter.Delete(id)
		return res, nil
	}
	if pre[0].StartAt.Valid && api.now().Before(pre[0].StartAt.Time) {
		return res, nil
	}
	window, err := pre[0].Window()
	if err != nil {
		return res, err
	}
	p, err := api.progressIn(api.RDB.DB(ctx), id)
	if err != nil {
		return res, err
	}
	// The free slots and a few spare, so a run of refusals still fills them; none when there are none.
	want := 0
	if free := pre[0].InFlightLimit() - p.Occupied(); free > 0 {
		want = min(free+rolloutLookupSpare, rolloutDispatchPerStep)
	}
	look := want
	switch {
	case want == 0 || window == nil:
	case window.UseDeviceTimezone:
		// Devices whose own window is closed take no slot, so look past them quickly.
		look = rolloutDispatchPerStep
	default:
		s, err := window.schedule(window.Timezone)
		if err != nil {
			return res, err
		}
		if !s.OpenAt(api.now()) {
			want, look = 0, 0 // the step still pauses and completes the rollout below
		}
	}
	var cands []candidate
	units := make(map[uint]unitswap.ResolvedUnit)
	// lookupErr is the last device-lookup failure of a step in which EVERY lookup failed. A step that
	// looked up nothing dispatches nothing, and read as a silent success it would hide an
	// unreachable device-management behind a rollout that reads as running; it is returned as the
	// step's error below so the failure counter sees it.
	var lookupErr error
	if want > 0 {
		var pending []UpdateRolloutTarget
		after := uint(0)
		if v, ok := api.rolloutTargetAfter.Load(id); ok {
			after = v.(rolloutCursor).after
		}
		// Rotate even when the window holds or fails lookup. At most look <= 50 targets per
		// step, and at most MaxRolloutTargets rows per circuit; a held prefix cannot starve
		// later targets. A replica restart merely starts a new circuit from the oldest row.
		for {
			q := api.RDB.DB(ctx).Where("rollout_id = ? AND status = ? AND id > ? AND (not_before IS NULL OR not_before <= ?)",
				id, TargetPending, after, api.now())
			if pre[0].CohortPlan.Valid {
				q = q.Where("cohort = ?", pre[0].CurrentCohort)
			}
			if err := q.Order("id ASC").Limit(look).Find(&pending).Error; err != nil {
				return res, err
			}
			if len(pending) != 0 || after == 0 {
				break
			}
			after = 0
		}
		open := make([]candidate, 0, len(pending))
		var lastErr error
		if window != nil && window.UseDeviceTimezone && len(pending) > 0 {
			var held map[time.Time][]uint
			open, held, lastErr = api.openTargets(ctx, tenant, window, pending)
			for at, ids := range held {
				if err := holdTargets(api.RDB.DB(ctx), ids, at); err != nil {
					return res, err
				}
			}
		} else {
			for _, t := range pending {
				c := candidate{target: t}
				if window != nil {
					c.settleWindow(window, "")
				}
				open = append(open, c)
			}
		}
		// The rest of the open ones are looked at again when these have been dealt with.
		if len(open) > want {
			open, pending = open[:want], slices.DeleteFunc(pending, func(t UpdateRolloutTarget) bool { return t.ID > open[want-1].target.ID })
		}
		if len(pending) > 0 {
			api.rolloutTargetAfter.Store(id, rolloutCursor{tenant: tenant, after: pending[len(pending)-1].ID})
		}
		for _, c := range open {
			t := c.target
			facts, found, err := api.deviceOf(ctx, tenant, t.DeviceToken)
			if err != nil {
				lastErr = err
				log.Warn().Err(err).Str("device", t.DeviceToken).Uint("rollout", id).
					Msg("A rollout target could not be looked up; it is tried again at the next step.")
				continue
			}
			if api.PhysicalUnits && found && t.UnitGeneration == facts.unitGeneration() &&
				t.DeviceIncarnation.Valid && uint64(t.DeviceIncarnation.Int64) == facts.Incarnation {
				units[facts.Unit.DeviceID] = *facts.Unit
			}
			c.facts, c.found = facts, found
			cands = append(cands, c)
		}
		if len(pending) > 0 && len(cands) == 0 && lastErr != nil {
			lookupErr = fmt.Errorf("none of the %d rollout targets looked up this step could be read from device-management: %w",
				len(pending), lastErr)
		}
	}

	// Read before the lock for the same reason as the lookups; the assignment plane re-checks the
	// trust under its own share lock on the signer, and a loss there pauses the rollout below.
	artifact, err := api.artifactByID(ctx, pre[0].ArtifactId)
	if err != nil {
		return res, err
	}

	var toPublish []*UpdateAssignmentView
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := issuers.admitInTx(tx, api.issuerBoot, scope); err != nil {
			return err
		}
		blocked, err := admitRolloutUnits(tx, units)
		if err != nil {
			return err
		}
		r, locked, err := api.lockRollout(tx, id, true)
		if err != nil || !locked || r.State != RolloutRunning {
			return err
		}
		pause := func(reason string) error {
			res.Transition, res.Reason = RolloutPaused, reason
			return tx.Model(&UpdateRollout{ID: r.ID, Token: r.Token}).Where("id = ?", r.ID).
				Updates(map[string]any{"state": RolloutPaused, "pause_reason": reason, "updated_at": api.now(),
					"state_changed_by": "", "state_changed_at": api.now()}).Error
		}
		p, err := api.progressIn(tx, r.ID)
		if err != nil {
			return err
		}
		if r.FailureThreshold.Valid && p.Failures() >= int(r.FailureThreshold.Int32) {
			return pause(PauseFailureThreshold)
		}
		halted, err := api.rateHalt(tx, r)
		if err != nil {
			return err
		}
		if halted {
			return pause(PauseFailureRate)
		}
		plan, err := r.Cohorts()
		if err != nil {
			return err
		}
		if len(plan) > 0 && r.CurrentCohort < len(plan)-1 {
			cohort, err := cohortProgress(tx, r)
			if err != nil {
				return err
			}
			if cohort.Unknown > 0 && cohort.InFlight == 0 && p.Occupied() >= r.InFlightLimit() {
				return pause(PauseCohortFailed)
			}
			if cohort.Total > 0 && cohort.Pending == 0 && cohort.InFlight == 0 {
				if cohort.Failures() > 0 {
					return pause(PauseCohortFailed)
				}
				if plan[r.CurrentCohort].ManualPromotion {
					return pause(PauseCohortReady)
				}
				r.CurrentCohort++
				if err := tx.Model(&UpdateRollout{ID: r.ID, Token: r.Token}).Where("id = ?", r.ID).
					Updates(map[string]any{"current_cohort": r.CurrentCohort, "state_changed_by": "", "state_changed_at": api.now()}).Error; err != nil {
					return err
				}
			}
		}
		if p.Pending == 0 && p.Occupied() == 0 {
			res.Transition = RolloutCompleted
			return tx.Model(&UpdateRollout{ID: r.ID, Token: r.Token}).Where("id = ?", r.ID).
				Updates(map[string]any{"state": RolloutCompleted, "finished_at": api.now(), "updated_at": api.now(),
					"state_changed_by": "", "state_changed_at": api.now()}).Error
		}
		slots := r.InFlightLimit() - p.Occupied()
		if api.beforeDispatch != nil {
			api.beforeDispatch()
		}
		if slots <= 0 || len(cands) == 0 {
			return nil
		}
		if artifact == nil || artifact.ID != r.ArtifactId || api.artifactAssignable(artifact) != nil {
			return pause(PauseArtifactNotAssignable)
		}
		available, err := lockAvailableArtifact(tx, r.ArtifactId)
		if err != nil {
			return err
		}
		if !available {
			return pause(PauseArtifactNotAssignable)
		}
		var compatible []string
		if err := json.Unmarshal(artifact.CompatibleProfiles, &compatible); err != nil {
			return fmt.Errorf("artifact %q has an unreadable compatibleProfiles document: %w", artifact.Token, err)
		}
		for _, c := range cands {
			if blocked[uint(c.facts.Incarnation)] || len(plan) > 0 && c.target.Cohort != r.CurrentCohort {
				continue
			}
			if slots == 0 {
				break
			}
			// Asked again under the lock: the window may have closed during the lookups.
			if c.schedule != nil {
				if now := api.now(); !c.schedule.OpenAt(now) {
					if window.UseDeviceTimezone {
						if err := holdTargets(tx, []uint{c.target.ID}, c.schedule.Next(now).Start); err != nil {
							return err
						}
					}
					continue
				}
			}
			v, skipCode, _, err := api.dispatchOne(ctx, tx, artifact, compatible, c, r.StartedAt)
			switch {
			case errors.Is(err, errTargetTaken), errors.Is(err, errTargetHeld):
				continue
			case err != nil:
				var re *RefusalError
				if errors.As(err, &re) && re.Code == CodeUnverifiedRefused {
					// The trust the gate read was derived outside the savepoint; the signer behind it
					// was revoked in between. The target stays PENDING and the rollout pauses.
					return pause(PauseArtifactNotAssignable)
				}
				return err
			case skipCode != "":
				res.Skipped++
			default:
				res.Dispatched++
				slots--
				if v != nil && !v.Assignment.WindowDueAt.Valid {
					toPublish = append(toPublish, v)
				}
			}
		}
		left, err := api.progressIn(tx, r.ID)
		if err != nil {
			return err
		}
		if left.Pending == 0 && left.Occupied() == 0 {
			res.Transition = RolloutCompleted
			return tx.Model(&UpdateRollout{ID: r.ID, Token: r.Token}).Where("id = ?", r.ID).
				Updates(map[string]any{"state": RolloutCompleted, "finished_at": api.now(), "updated_at": api.now(),
					"state_changed_by": "", "state_changed_at": api.now()}).Error
		}
		return nil
	})
	if err != nil {
		return RolloutStepResult{}, err
	}
	if res.Transition == RolloutCompleted {
		api.rolloutTargetAfter.Delete(id)
	}
	for _, v := range toPublish {
		_ = api.publishCurrentAssignment(ctx, v, scope) // logged; a device not told asks when it connects
	}
	if lookupErr != nil {
		return res, lookupErr
	}
	return res, nil
}

// A rolled-back savepoint can restore an older current assignment. Its presence
// alone proves nothing about why dispatch failed.
func currentAssignmentConflict(err error) bool {
	c, ok := conflict.As(err)
	return ok && c.Constraint == "uix_update_assignments_current"
}

// dispatchOne decides one target inside the step's transaction. It returns the assignment to
// publish (nil when an existing one was adopted), or a skip code and detail, or errTargetTaken.
//
// The dispatch runs in a savepoint, so a refusal from the assignment plane rolls back only this
// target's writes and the step carries on with the next. Inside it the target row is taken FIRST
// (UPDATE … WHERE status = PENDING), so the lock order is the rollout row, the target row, then the
// assignment plane's rows.
func (api *Api) dispatchOne(ctx context.Context, tx *gorm.DB, artifact *Artifact, compatible []string,
	c candidate, startedAt sql.NullTime) (*UpdateAssignmentView, string, string, error) {
	if api.PhysicalUnits && (!c.target.UnitGeneration.Valid || !c.target.DeviceIncarnation.Valid) {
		return nil, "", "", errTargetHeld
	}
	// Unknown identity cannot justify either adoption or a permanent skip; retry without writes.
	if c.found && c.facts.Incarnation == 0 {
		log.Warn().Str("device", c.target.DeviceToken).Uint("rollout", c.target.RolloutId).
			Msg("A rollout target has no known incarnation; it is tried again at the next step.")
		return nil, "", "", errTargetTaken
	}
	skip := func(code, detail string) (*UpdateAssignmentView, string, string, error) {
		return nil, code, detail, api.markSkipped(tx, c.target, code, detail)
	}
	if c.found {
		code, detail, hold := rolloutTargetIdentity(c.target, c.facts, startedAt)
		if hold {
			log.Warn().Str("device", c.target.DeviceToken).Uint("rollout", c.target.RolloutId).
				Uint64("liveIncarnation", c.facts.Incarnation).Int64("frozenIncarnation", c.target.DeviceIncarnation.Int64).
				Msg("A rollout target identity is unknown or older than frozen; holding PENDING for retry.")
			return nil, "", "", errTargetHeld
		}
		if code != "" {
			return skip(code, detail)
		}
	}
	switch {
	case !c.found:
		return skip(CodeDeviceNotFound, fmt.Sprintf("no device with token %q", c.target.DeviceToken))
	case c.facts.Disabled:
		return skip(CodeDeviceDisabled, fmt.Sprintf("device %q is disabled", c.target.DeviceToken))
	case c.facts.Profile == "" || !slices.Contains(compatible, c.facts.Profile):
		return skip(CodeIncompatibleProfile, fmt.Sprintf("device %q (profile %q) is not on artifact %q's compatible profile list",
			c.target.DeviceToken, c.facts.Profile, artifact.Token))
	case c.badTimezone != "":
		return skip(CodeInvalidTimezone, fmt.Sprintf("device %q has the time zone %q, which is not an IANA zone name",
			c.target.DeviceToken, c.badTimezone))
	}
	now := api.now()
	var view *UpdateAssignmentView
	body := func(sp *gorm.DB) error {
		// Check before the target CAS, including adoption and savepoint retry.
		if err := api.admitUpdate(ctx, c.target.DeviceToken, artifact.Token); err != nil {
			return err
		}
		res := sp.Model(&UpdateRolloutTarget{ID: c.target.ID, DeviceToken: c.target.DeviceToken}).
			Where("id = ? AND status = ?", c.target.ID, TargetPending).
			Updates(map[string]any{"status": TargetDispatched, "dispatched_at": now, "updated_at": now})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return errTargetTaken
		}
		assignmentID, err := api.adoptCurrent(sp, c.target.DeviceToken, artifact, c.facts)
		if err != nil {
			return err
		}
		if assignmentID == 0 {
			v, err := api.assignInTx(ctx, sp, c.target.DeviceToken, artifact, c.facts, assignmentReuseCurrent, c.window)
			if err != nil {
				return err
			}
			view, assignmentID = v, v.Assignment.ID
		}
		return sp.Model(&UpdateRolloutTarget{ID: c.target.ID, DeviceToken: c.target.DeviceToken}).Where("id = ?", c.target.ID).
			Update("assignment_id", sql.NullInt64{Int64: int64(assignmentID), Valid: true}).Error
	}
	err := tx.Transaction(body)
	var re *RefusalError
	if currentAssignmentConflict(err) || (errors.As(err, &re) && re.Code == CodeUpdateInProgress) {
		// Lost a race to a concurrent assignment of THIS artifact to the device (a hand assign, or
		// another rollout of it): the unique index or the supersede refused the dispatch, and the
		// savepoint rolled it back. The device is on its way to the rollout's target, so it is
		// adopted rather than reported busy: the retry finds the winner's assignment and takes it.
		var same []UpdateAssignment
		if q := tx.Where("device_token = ? AND component = ? AND superseded_at IS NULL AND artifact_id = ?",
			c.target.DeviceToken, artifact.Component, artifact.ID).Limit(1).Find(&same); q.Error == nil && len(same) == 1 {
			view = nil
			err = tx.Transaction(body)
		}
	}
	if err == nil || errors.Is(err, errTargetTaken) {
		return view, "", "", err
	}
	if errors.As(err, &re) {
		if re.Code == CodeUnverifiedRefused {
			return nil, "", "", err
		}
		return skip(re.Code, re.Msg)
	}
	if !currentAssignmentConflict(err) {
		return nil, "", "", err
	}
	// The savepoint has rolled back, so we can now read the concurrent winner.
	var current []UpdateAssignment
	if q := tx.Where("device_token = ? AND component = ? AND superseded_at IS NULL", c.target.DeviceToken, artifact.Component).
		Limit(1).Find(&current); q.Error == nil && len(current) == 1 {
		return skip(CodeUpdateInProgress, fmt.Sprintf("device %q was assigned an update at the same moment", c.target.DeviceToken))
	}
	return nil, "", "", err
}

func (api *Api) markSkipped(tx *gorm.DB, target UpdateRolloutTarget, code, detail string) error {
	if len(detail) > 512 {
		detail = detail[:512]
	}
	res := tx.Model(&UpdateRolloutTarget{ID: target.ID, DeviceToken: target.DeviceToken}).
		Where("id = ? AND status = ?", target.ID, TargetPending).
		Updates(map[string]any{"status": TargetSkipped, "skip_code": code, "skip_detail": detail, "updated_at": api.now()})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errTargetTaken
	}
	return nil
}

// adoptCurrent returns the id of the device's current assignment for the artifact's component when
// it already names THIS artifact and is either still live or ended UPDATED: the device is already
// on (or on its way to) the rollout's target, so no second assignment is made. 0 means none.
func (api *Api) adoptCurrent(tx *gorm.DB, deviceToken string, artifact *Artifact, facts DeviceFacts) (uint, error) {
	q := tx
	if tx.Dialector.Name() == "postgres" {
		// Wait for a concurrent supersede and recheck currentness before binding the target.
		q = tx.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var current []UpdateAssignment
	if err := q.Where("device_token = ? AND component = ? AND superseded_at IS NULL", deviceToken, artifact.Component).
		Limit(1).Find(&current).Error; err != nil {
		return 0, err
	}
	if len(current) == 0 || !assignmentIsForDevice(current[0], facts) || current[0].ArtifactId != artifact.ID {
		return 0, nil
	}
	var at []UpdateAttempt
	if err := tx.Where("assignment_id = ?", current[0].ID).Limit(1).Find(&at).Error; err != nil {
		return 0, err
	}
	if len(at) == 0 {
		return 0, fmt.Errorf("update assignment %q has no attempt row", current[0].Token)
	}
	st := ota.State(at[0].State)
	if !st.Terminal() || st == ota.StateUpdated {
		return current[0].ID, nil
	}
	return 0, nil
}

// AdvanceResult counts what one driver pass did.
type AdvanceResult struct {
	Stepped    int
	Dispatched int
	Skipped    int
	Failed     int
}

// AdvanceRollouts steps every RUNNING rollout once. It reads which rollouts are RUNNING across
// every tenant under a system context, then steps each under its own tenant's context, so every
// write a step makes carries the tenant predicate. Safe on every replica at once: a step skips a
// rollout another replica is stepping.
func (api *Api) AdvanceRollouts(ctx context.Context) (AdvanceResult, error) {
	var out AdvanceResult
	// 🔴 A TENANT-ISOLATION BYPASS, and it is one SELECT of ids and tenants, as the deadline sweep's.
	// Which rollouts are running is a question across every tenant; every change is made by
	// StepRollout under core.WithTenant(that rollout's own tenant).
	//
	// The walk is bounded per pass and RESUMES where the last pass stopped. Starting from the oldest
	// every time would step the same first rollouts forever once more than the bound are running,
	// and a rollout can stay RUNNING indefinitely (an UNKNOWN device holds its slot), so the newer
	// ones would never be stepped again after their inline first step.
	limit := maxRolloutsPerPass
	if api.rolloutsPerPass > 0 {
		limit = api.rolloutsPerPass
	}
	after := uint(api.rolloutPassAfter.Load())
	var running []UpdateRollout
	for {
		if err := api.RDB.DB(core.WithSystemContext(ctx)).Select("id", "tenant_id").
			Where("state = ? AND id > ? AND (start_at IS NULL OR start_at <= ?)", RolloutRunning, after, api.now()).
			Order("id ASC").Limit(limit).Find(&running).Error; err != nil {
			if api.OnRolloutListFailed != nil {
				api.OnRolloutListFailed(err)
			}
			return out, err
		}
		if len(running) > 0 || after == 0 {
			break
		}
		after = 0 // the last pass ended exactly at the end: start over now rather than idle a pass
	}
	if len(running) == limit {
		api.rolloutPassAfter.Store(uint64(running[len(running)-1].ID))
	} else {
		api.rolloutPassAfter.Store(0)
	}
	for _, r := range running {
		if api.TenantDeleted != nil && api.TenantDeleted(r.TenantId) {
			continue
		}
		res, err := api.StepRollout(core.WithTenant(ctx, r.TenantId), r.ID)
		if api.OnRolloutStep != nil {
			api.OnRolloutStep(res, err)
		}
		out.Stepped++
		if err != nil {
			out.Failed++
			log.Warn().Err(err).Uint("rollout", r.ID).Msg("A rollout step failed; it is retried at the next pass.")
			continue
		}
		out.Dispatched += res.Dispatched
		out.Skipped += res.Skipped
		if res.Transition == RolloutPaused {
			log.Warn().Uint("rollout", r.ID).Str("reason", res.Reason).Msg("A rollout paused itself.")
		}
	}
	return out, api.pruneRolloutTargetAfter(ctx)
}

// rolloutCursor is one rollout's lookup-window position, with the tenant that owns the rollout so
// pruning can ask about it under that tenant's own isolation instead of across all tenants.
type rolloutCursor struct {
	tenant string
	after  uint
}

// pruneRolloutTargetAfter retires advisory cursors even when another replica ended the rollout.
// Query cached IDs, not just this pass's bounded page; an off-page RUNNING rollout must keep its
// cursor so held targets cannot starve later ones. A failed query proves nothing: keep all entries.
func (api *Api) pruneRolloutTargetAfter(ctx context.Context) error {
	byTenant := map[string][]uint{}
	api.rolloutTargetAfter.Range(func(key, value any) bool {
		c := value.(rolloutCursor)
		byTenant[c.tenant] = append(byTenant[c.tenant], key.(uint))
		return true
	})
	// Each tenant's cursors are checked under that tenant, never across tenants: the rollout ids
	// came from that tenant's own steps, and a failed query keeps its cursors (advisory state).
	var errs []error
	for tenant, ids := range byTenant {
		var running []uint
		if err := api.RDB.DB(core.WithTenant(ctx, tenant)).Model(&UpdateRollout{}).
			Where("id IN ? AND state = ?", ids, RolloutRunning).Pluck("id", &running).Error; err != nil {
			errs = append(errs, err)
			continue
		}
		live := make(map[uint]bool, len(running))
		for _, id := range running {
			live[id] = true
		}
		for _, id := range ids {
			if !live[id] {
				api.rolloutTargetAfter.Delete(id)
			}
		}
	}
	return errors.Join(errs...)
}

// rolloutTargetIdentity applies the rolling-upgrade rule to a found device before any write.
// A valid frozen incarnation must match the live incarnation: newer means DEVICE_REPLACED;
// older or zero means HOLD. Invalid non-NULL frozen identities also HOLD.
// For legacy NULL targets (including targets inserted by old pods during the rolling upgrade),
// unknown/zero DeviceFacts.CreatedAt or NULL/zero rollout StartedAt means HOLD. With independent
// service clocks, CreatedAt after StartedAt+legacyFreezeSkew (5 minutes) is SKIPPED as
// DEVICE_REPLACED; CreatedAt before StartedAt-legacyFreezeSkew may proceed. Within that margin,
// including either boundary, HOLD leaves the target PENDING without writes for a later retry.
// A held legacy target keeps the rollout RUNNING; an operator may abort it and start a new rollout.
func rolloutTargetIdentity(target UpdateRolloutTarget, facts DeviceFacts, startedAt sql.NullTime) (code, detail string, hold bool) {
	if target.DeviceIncarnation.Valid {
		if target.DeviceIncarnation.Int64 <= 0 || facts.Incarnation == 0 {
			return "", "", true
		}
		frozen := uint64(target.DeviceIncarnation.Int64)
		if facts.Incarnation == frozen {
			if target.UnitGeneration.Valid {
				live := facts.unitGeneration()
				if live.Valid && live.Int64 > target.UnitGeneration.Int64 {
					return CodeDeviceReplaced, "the frozen physical unit was replaced", false
				}
				return "", "", live != target.UnitGeneration
			}
			return "", "", false
		}
		if facts.Incarnation > frozen {
			return CodeDeviceReplaced, fmt.Sprintf("device %q incarnation %d replaced frozen incarnation %d", target.DeviceToken, facts.Incarnation, frozen), false
		}
		return "", "", true
	}
	if facts.CreatedAt.IsZero() || !startedAt.Valid || startedAt.Time.IsZero() {
		return "", "", true
	}
	if facts.CreatedAt.After(startedAt.Time.Add(legacyFreezeSkew)) {
		return CodeDeviceReplaced, fmt.Sprintf("device %q was created at %s after rollout freeze at %s", target.DeviceToken,
			facts.CreatedAt.UTC().Format(time.RFC3339Nano), startedAt.Time.UTC().Format(time.RFC3339Nano)), false
	}
	return "", "", !facts.CreatedAt.Before(startedAt.Time.Add(-legacyFreezeSkew))
}
