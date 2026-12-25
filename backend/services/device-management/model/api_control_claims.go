// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// This file is the control-claim STORE: placing, renewing, releasing and listing control holds,
// the tenant's claim generation, and the reference a held group version keeps on its
// materialized membership.
//
// 🔴 LOCK ORDER, BINDING: K_family (the device membership family, exclusive) BEFORE K_claims
// (the tenant's claims, exclusive), and NO device lock after K_claims. A group-scoped change
// registers or tears down the group version's membership, which is family work; an effect
// holds its device and then the family, so a claims-first change would wait on the family
// while an effect that held it waited behind the claims. runControlClaimTx takes K_claims
// exclusively. Attribute admission takes both locks shared under K_device. Lock helpers refuse a
// transaction that already holds K_claims (controlClaimLockOrderOK).

// The bounds of a control hold. They are constants of this build, not tenant settings.
const (
	// MaxControlHoldDuration is the longest a hold may run from its placement. A renewal moves
	// the expiry within it and never past it.
	MaxControlHoldDuration = 7 * 24 * time.Hour
	// MaxLiveControlClaims is the most live claims one tenant may have. A further placement is
	// refused with LIMIT_EXCEEDED.
	MaxLiveControlClaims = 1000
	// MaxControlHoldReasonBytes bounds the required reason.
	MaxControlHoldReasonBytes = 1024
	// MaxControlClaimPoints bounds the point patterns of one claim.
	MaxControlClaimPoints = 64
	// maxControlPointKeyBytes is the stored bound of an attribute key.
	maxControlPointKeyBytes = 256

	// controlClaimProtocol is the admission protocol this build's claims need a reader to speak.
	controlClaimProtocol = 1
	// controlClaimSweepBatch bounds one sweep transaction.
	controlClaimSweepBatch = 500
)

// controlClaimLockTimeout bounds how long a claim change waits for its locks. A variable only so
// a test that observes a wait can lengthen it.
var controlClaimLockTimeout = "2s"

var (
	// ErrInvalidControlHold refuses a hold request this build cannot place as asked.
	ErrInvalidControlHold = integrity.NewRefusal(integrity.ClassInvalid, "invalid control hold")
	// ErrControlScopeUnresolved refuses a scope that names nothing a hold can be resolved
	// against: no such device, or no such published version of a dynamic group of devices.
	ErrControlScopeUnresolved = integrity.NewRefusal(integrity.ClassReference, "the control hold's scope does not resolve")
	// ErrControlHoldNotLive refuses renewing a hold that was released or whose lease ran out.
	ErrControlHoldNotLive = integrity.NewRefusal(integrity.ClassInvalid, "the control hold is no longer live")
	// ErrControlClaimsBusy is a claim change that could not take its locks in time. Nothing was
	// written; the caller may retry.
	ErrControlClaimsBusy = errors.New("control claims are busy; nothing was changed")

	errControlClaimLockOrder = errors.New("lock order: a transaction holding the control claims lock may take no family or device lock")
)

// ControlScope names what a hold is placed on.
type ControlScope struct {
	Kind ControlScopeKind
	// Token is the device's token (DEVICE) or the group's (GROUP_VERSION).
	Token string
	// Version is the published group version (GROUP_VERSION only).
	Version int32
}

// ControlHoldPlaceRequest is one hold to place. The holder is the caller.
type ControlHoldPlaceRequest struct {
	RequestID string
	Scope     ControlScope
	Points    []control.Point
	Reason    string
	ExpiresAt time.Time
}

// ControlClaimSearchCriteria selects claims. Every facet is optional and they AND together.
type ControlClaimSearchCriteria struct {
	rdb.Pagination
	// Scope restricts to the claims placed on exactly this scope. A scope that does not
	// resolve finds nothing.
	Scope *ControlScope
	// LiveOnly leaves out released claims and claims whose lease has run out.
	LiveOnly bool
}

// ControlClaimSearchResults is one page of claims.
type ControlClaimSearchResults struct {
	Results    []ControlClaim
	Pagination rdb.SearchResultsPagination
}

type controlClaimTxKey struct{}

// controlClaimTxState is what one claim transaction holds. It rides on the transaction's
// context so the lock helpers can refuse an order the transaction must not take.
type controlClaimTxState struct {
	outbox     func() error
	activation *control.Activation
	drained    bool
	claims     bool
	families   map[string]bool
}

func (api *Api) claimActivation(tx *gorm.DB) (control.Activation, error) {
	state := controlClaimTxStateOf(tx)
	if state != nil && state.activation != nil {
		return *state.activation, nil
	}
	var active control.Activation
	var err error
	if attributeClaimsEnabled {
		active, err = api.readAttributeActivation(tx, api.RDB.EvidencePlacementOf(tx.Statement.Context), false)
	}
	if err == nil && state != nil {
		state.activation = &active
	}
	return active, err
}

func controlClaimTxStateOf(tx *gorm.DB) *controlClaimTxState {
	if tx == nil || tx.Statement == nil || tx.Statement.Context == nil {
		return nil
	}
	state, _ := tx.Statement.Context.Value(controlClaimTxKey{}).(*controlClaimTxState)
	return state
}

// controlClaimLockOrderOK is the lock-order rule, asked by the family and device lock helpers
// before they take anything. family is the member type for a family lock and "" for a device
// lock. A transaction holding K_claims may re-take a family it already holds (advisory locks
// are re-entrant, and registration re-locks) and nothing else. It runs on every dialect, so
// the SQLite unit tests exercise the order although they take no lock.
func controlClaimLockOrderOK(tx *gorm.DB, family string) error {
	state := controlClaimTxStateOf(tx)
	if state == nil {
		return nil
	}
	if state.claims && (family == "" || !state.families[family]) {
		return errControlClaimLockOrder
	}
	if family != "" {
		state.families[family] = true
	}
	return nil
}

func controlClaimsKey(tenant string) int64 {
	return rdb.AdvisoryLockKey(tenant + "\x00control-claims\x00")
}

// lockControlClaims takes K_claims, the tenant's exclusive claims lock, for the transaction.
// Only runControlClaimTx calls it.
func lockControlClaims(ctx context.Context, tx *gorm.DB) error {
	state := controlClaimTxStateOf(tx)
	if state == nil {
		return errors.New("the control claims lock requires runControlClaimTx")
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return core.ErrNoTenant
	}
	if tx.Dialector.Name() == "postgres" {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(?)", controlClaimsKey(tenant)).Error; err != nil {
			return err
		}
	}
	state.claims = true
	return nil
}

// controlFactContext drops only the caller's limited scope, for the bookkeeping a claim change
// does on tables a scoped member cannot write itself: the generation head, the live count and
// the group version's membership. Tenancy, deadlines and the lock-order state are kept. The
// claim row itself is always written under the caller's own context, so the scope rule
// decides whether the caller may place or change it.
func controlFactContext(ctx context.Context) context.Context {
	return auth.WithClaims(ctx, nil)
}

// controlClaimNow reads the database's clock on db, in UTC. The read is finished SQL, which the
// scope callback refuses to a member with limited access because it cannot add a predicate to
// it; the clock is nobody's data, so it is read as a fact.
func controlClaimNow(db *gorm.DB) (time.Time, error) {
	now, err := fleetDBNow(db.WithContext(controlFactContext(db.Statement.Context)))
	return now.UTC(), err
}

// runControlClaimTx runs one claim change: K_family first when the change is group-scoped,
// then K_claims, then fn with the database's clock read after both are held. A lock that
// cannot be taken in controlClaimLockTimeout fails the change with ErrControlClaimsBusy.
func (api *Api) runControlClaimTx(ctx context.Context, group bool, fn func(tx *gorm.DB, now time.Time) error) error {
	state := &controlClaimTxState{families: map[string]bool{}}
	txCtx := context.WithValue(ctx, controlClaimTxKey{}, state)
	db := api.passDB(txCtx)
	err := db.Transaction(func(tx *gorm.DB) error {
		fact := tx.WithContext(controlFactContext(txCtx))
		if err := fleetSetLockTimeout(fact, controlClaimLockTimeout); err != nil {
			return err
		}
		if group {
			if err := api.lockMembershipFamily(txCtx, fact, string(entity.TypeDevice)); err != nil {
				return err
			}
		}
		if err := lockControlClaims(txCtx, fact); err != nil {
			return err
		}
		now, err := controlClaimNow(tx)
		if err != nil {
			return err
		}
		return fn(tx, now)
	}, attributeActivationTx(db, attributeClaimsEnabled)...)
	if rdb.IsLockNotAvailable(err) {
		return fmt.Errorf("%w: %v", ErrControlClaimsBusy, err)
	}
	return err
}

// bumpControlClaimHeadTx moves the tenant's claim generation by one and returns the new value,
// creating the head on the tenant's first claim change. Claim row changes and sweep repairs of
// held group versions move the head in the same transaction, under K_claims, so readers can
// detect either change. The update names the generation it read: if the head moved under the
// lock, the change fails rather than reusing a generation.
func bumpControlClaimHeadTx(tx *gorm.DB, now time.Time) (int64, error) {
	if state := controlClaimTxStateOf(tx); state == nil || !state.claims {
		return 0, errors.New("the control claim generation moves only under the control claims lock")
	}
	var heads []ControlClaimHead
	if err := tx.Limit(1).Find(&heads).Error; err != nil {
		return 0, err
	}
	if len(heads) == 0 {
		head := ControlClaimHead{Generation: 1, RequiredProtocol: controlClaimProtocol, UpdatedAt: now}
		return 1, tx.Create(&head).Error
	}
	next := heads[0].Generation + 1
	res := tx.Model(&ControlClaimHead{}).Where("generation = ?", heads[0].Generation).
		Updates(map[string]any{"generation": next, "updated_at": now})
	if res.Error != nil {
		return 0, res.Error
	}
	if res.RowsAffected != 1 {
		return 0, errors.New("the control claim generation moved under the control claims lock")
	}
	return next, nil
}

// ControlClaimGeneration returns the tenant's claim generation, and 0 for a tenant that has
// never held a claim.
func (api *Api) ControlClaimGeneration(ctx context.Context) (int64, error) {
	var heads []ControlClaimHead
	if err := api.RDB.DB(controlFactContext(ctx)).Limit(1).Find(&heads).Error; err != nil {
		return 0, err
	}
	if len(heads) == 0 {
		return 0, nil
	}
	return heads[0].Generation, nil
}

// controlHoldActor answers who is acting on a hold: the caller's writer reference and sign-in
// name. A hold is a person's instrument, so only a person acting under their own first-party
// sign-in may place, renew or release one. An agent, a service account, a service, or a token
// that names nobody is refused: an empty writer is never a holder.
func controlHoldActor(ctx context.Context) (control.Stamp, string, error) {
	claims, _ := auth.ClaimsFromContext(ctx)
	stamp := control.Stamp{Class: control.FromClaims(claims, false), Writer: control.WriterFor(claims)}
	if stamp.Class != control.ClassManual || stamp.Validate() != nil ||
		!strings.HasPrefix(stamp.Writer, control.WriterPrincipalPrefix) {
		return control.Stamp{}, "", fmt.Errorf("%w: only a person signed in directly can hold control", ErrInvalidControlHold)
	}
	return stamp, claims.Username, nil
}

// controlPointsDocument validates the requested points and renders their stored form: either
// the single pattern ALL, or one to MaxControlClaimPoints distinct keys, sorted.
func controlPointsDocument(points []control.Point) (datatypes.JSON, error) {
	if len(points) == 0 || len(points) > MaxControlClaimPoints {
		return nil, fmt.Errorf("%w: a hold names between 1 and %d points", ErrInvalidControlHold, MaxControlClaimPoints)
	}
	docs := make([]controlPointDoc, 0, len(points))
	seen := map[string]bool{}
	for _, p := range points {
		if err := p.Validate(); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidControlHold, err)
		}
		if p.Kind == control.PointAll && len(points) != 1 {
			return nil, fmt.Errorf("%w: ALL covers every point and is named alone", ErrInvalidControlHold)
		}
		if len(p.Name) > maxControlPointKeyBytes || !utf8.ValidString(p.Name) {
			return nil, fmt.Errorf("%w: a point key is at most %d bytes of UTF-8", ErrInvalidControlHold, maxControlPointKeyBytes)
		}
		if seen[p.Name] {
			return nil, fmt.Errorf("%w: point %q is named twice", ErrInvalidControlHold, p.Name)
		}
		seen[p.Name] = true
		docs = append(docs, controlPointDoc{Kind: string(p.Kind), Name: p.Name})
	}
	slices.SortFunc(docs, func(a, b controlPointDoc) int { return strings.Compare(a.Name, b.Name) })
	out, err := json.Marshal(docs)
	return datatypes.JSON(out), err
}

func controlHoldReason(reason string) (string, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" || len(reason) > MaxControlHoldReasonBytes || !utf8.ValidString(reason) {
		return "", fmt.Errorf("%w: a reason of 1 to %d bytes is required", ErrInvalidControlHold, MaxControlHoldReasonBytes)
	}
	return reason, nil
}

// controlLease validates a requested expiry against the database's clock and the latest the
// hold may run to, and returns it at the stored precision.
func controlLease(expiresAt, now, maxUntil time.Time) (time.Time, error) {
	lease := expiresAt.UTC().Truncate(time.Microsecond)
	if expiresAt.IsZero() || !lease.After(now) {
		return time.Time{}, fmt.Errorf("%w: the expiry must be in the future", ErrInvalidControlHold)
	}
	if lease.After(maxUntil) {
		return time.Time{}, fmt.Errorf("%w: a hold runs at most %s from its placement", ErrInvalidControlHold, MaxControlHoldDuration)
	}
	return lease, nil
}

// resolvedControlScope is a scope checked against the tenant's data.
type resolvedControlScope struct {
	kind       ControlScopeKind
	ref        string
	anchors    rdb.Anchors
	groupToken string
	version    int32
}

func (s resolvedControlScope) group() bool { return s.kind == ControlScopeGroupVersion }

// resolveControlScope refuses a scope a hold cannot be resolved against, and returns the stored
// reference and the anchors to stamp. Only a device and a published version of a dynamic group
// of devices can be held in this build; every other kind is refused rather than stored for a
// reader that could not resolve it.
//
// The device is read under the CALLER's context, so a member with limited access cannot name
// a device it cannot see. Its anchors and the group are read as facts.
func (api *Api) resolveControlScope(ctx context.Context, db *gorm.DB, scope ControlScope) (*resolvedControlScope, error) {
	switch scope.Kind {
	case ControlScopeDevice:
		if scope.Token == "" || scope.Version != 0 {
			return nil, fmt.Errorf("%w: a device scope names a device token and no version", ErrInvalidControlHold)
		}
		var devices []Device
		if err := db.WithContext(ctx).Select("id").Where("token = ?", scope.Token).Limit(1).Find(&devices).Error; err != nil {
			return nil, err
		}
		if len(devices) == 0 {
			return nil, fmt.Errorf("%w: device %q", ErrControlScopeUnresolved, scope.Token)
		}
		anchors, err := api.deviceScopeAnchors(controlFactContext(ctx), devices[0].ID)
		if err != nil {
			return nil, err
		}
		return &resolvedControlScope{kind: scope.Kind, ref: controlDeviceScopeRef(devices[0].ID), anchors: anchors}, nil
	case ControlScopeGroupVersion:
		if scope.Token == "" || scope.Version < 1 {
			return nil, fmt.Errorf("%w: a group scope names a group token and a published version", ErrInvalidControlHold)
		}
		resolves, err := controlGroupVersionResolves(db.WithContext(controlFactContext(ctx)), scope.Token, scope.Version)
		if err != nil {
			return nil, err
		}
		if !resolves {
			return nil, fmt.Errorf("%w: no published version %d of a dynamic group of devices %q",
				ErrControlScopeUnresolved, scope.Version, scope.Token)
		}
		return &resolvedControlScope{kind: scope.Kind, ref: controlGroupScopeRef(scope.Token, scope.Version),
			anchors: rdb.Anchors{groupAnchor(scope.Token)}, groupToken: scope.Token, version: scope.Version}, nil
	default:
		return nil, fmt.Errorf("%w: scope kind %q cannot be held", ErrInvalidControlHold, scope.Kind)
	}
}

// controlGroupVersionResolves reports whether token@version is a published version of a
// dynamic group of devices.
func controlGroupVersionResolves(db *gorm.DB, token string, version int32) (bool, error) {
	var groups []EntityGroup
	if err := db.Where("token = ?", token).Limit(1).Find(&groups).Error; err != nil {
		return false, err
	}
	if len(groups) == 0 || groups[0].MemberType != string(entity.TypeDevice) ||
		MembershipMode(groups[0].MembershipMode) != MembershipDynamic {
		return false, nil
	}
	var n int64
	err := db.Model(&EntityGroupVersion{}).Where("entity_group_id = ? AND version = ?", groups[0].ID, version).Count(&n).Error
	return n > 0, err
}

// parseControlGroupScopeRef reads a GROUP_VERSION scope_ref back into its token and version.
func parseControlGroupScopeRef(ref string) (string, int32, bool) {
	i := strings.LastIndex(ref, "@")
	if i <= 0 {
		return "", 0, false
	}
	version, err := strconv.ParseInt(ref[i+1:], 10, 32)
	if err != nil || version < 1 {
		return "", 0, false
	}
	return ref[:i], int32(version), true
}

// controlHoldReferencesOnTx counts the unreleased claims placed on groupToken@version: the
// control half of the enrollment refcount (scopeRefcountOnTx). A lapsed claim counts until it
// is marked EXPIRED, deliberately: the count then changes only in a transaction that also
// reconciles the enrollment (a release, or the sweep that marks the lapse), so the read-model
// can never be left materialized by a reference that silently stopped counting.
func controlHoldReferencesOnTx(tx *gorm.DB, groupToken string, version int32) (int64, error) {
	var n int64
	err := tx.WithContext(controlFactContext(tx.Statement.Context)).Model(&ControlClaim{}).
		Where("scope_kind = ? AND scope_ref = ? AND released_at IS NULL",
			string(ControlScopeGroupVersion), controlGroupScopeRef(groupToken, version)).
		Count(&n).Error
	return n, err
}

// Immediate releases and expiry must never perform a restrictive repair
// as a side effect. In ENFORCE the sweep drains those repairs separately.
func (api *Api) immediateHoldScopes(tx *gorm.DB, refs []string, now time.Time) ([]string, error) {
	if !attributeClaimsEnabled || len(refs) == 0 || controlClaimTxStateOf(tx).drained {
		return refs, nil
	}
	active, err := api.claimActivation(tx)
	if err != nil || active.Mode != control.ModeEnforce {
		return refs, err
	}
	var live []string
	if err := tx.Model(&ControlClaim{}).Where("scope_kind = ? AND released_at IS NULL AND lease_until > ?", ControlScopeGroupVersion, now).Distinct().Pluck("scope_ref", &live).Error; err != nil {
		return nil, err
	}
	return slices.DeleteFunc(refs, func(ref string) bool { return slices.Contains(live, ref) }), nil
}

// reconcileControlHoldScopesOnTx brings the membership enrollment of each group-version scope
// into line after its hold reference changed: materialized while a claim or anything else
// references it, torn down when the last reference went. A scope whose group or version no
// longer exists is skipped: its rows went with the group, and a claim on it stays readable as
// unresolved rather than failing every later change of that claim.
//
// A scope that is also an access scope's published version and is rebuilt (the startup repair
// and the sweep restore a held version an older pod tore down) changes which devices carry its
// anchor: each device that gained or lost it is owed its new owners, queued LAST, as
// rebuildIncompleteEnrollment does. Every caller calls this last in its transaction.
func (api *Api) reconcileControlHoldScopesOnTx(ctx context.Context, tx *gorm.DB, refs []string) ([]membershipEviction, bool, error) {
	affected := make([]ruleScope, 0, len(refs))
	for _, ref := range refs {
		token, version, ok := parseControlGroupScopeRef(ref)
		if !ok {
			return nil, false, fmt.Errorf("control claim scope %q is not a group version", ref)
		}
		resolves, err := controlGroupVersionResolves(tx, token, version)
		if err != nil {
			return nil, false, err
		}
		if resolves && !slices.Contains(affected, ruleScope{Token: token, Version: version}) {
			affected = append(affected, ruleScope{Token: token, Version: version})
		}
	}
	if len(affected) == 0 {
		return nil, false, nil
	}
	// The families first (reconcileEnrollmentOnTx takes the same locks, re-entrantly), so the
	// access members read before the rebuild are the ones it starts from.
	if err := api.lockAffectedFamiliesOnTx(ctx, tx, affected); err != nil {
		return nil, false, err
	}
	before, err := api.accessMembersSnapshotOnTx(tx, affected)
	if err != nil {
		return nil, false, err
	}
	evictions, changed, err := api.reconcileEnrollmentOnTx(ctx, tx, affected)
	if err != nil {
		return nil, false, err
	}
	if changed {
		if err := tx.Model(&ControlClaimHead{}).Where("generation > 0").
			UpdateColumn("coverage_epoch", gorm.Expr("coverage_epoch + 1")).Error; err != nil {
			return nil, false, err
		}
	}
	// LAST: no more locks after taking ownership outbox row locks.
	if state := controlClaimTxStateOf(tx); state != nil && state.drained {
		state.outbox = func() error { return api.queueAccessMembershipChangesOnTx(tx, before) }
	} else if err := api.queueAccessMembershipChangesOnTx(tx, before); err != nil {
		return nil, false, err
	}
	return evictions, changed, nil
}

// PlaceControlHold places a control hold on a device or a published group version, held by the
// caller at class MANUAL until req.ExpiresAt. It returns the stored claim.
//
// 🔴 For a tenant in SHADOW the hold only RECORDS: it refuses, delays and cancels nothing.
//
// A group-version hold keeps that version's membership materialized (it is a reference in the
// enrollment refcount), in the same transaction as the claim, so a reader resolving the claim
// to devices never finds a claim whose members are not there.
func (api *Api) PlaceControlHold(ctx context.Context, req *ControlHoldPlaceRequest) (*ControlClaim, error) {
	if req == nil {
		return nil, fmt.Errorf("%w: no request", ErrInvalidControlHold)
	}
	if req.RequestID != "" {
		id, err := uuid.Parse(req.RequestID)
		if err != nil || id == uuid.Nil || id.String() != req.RequestID {
			return nil, ErrInvalidControlHold
		}
	}
	holder, actor, err := controlHoldActor(ctx)
	if err != nil {
		return nil, err
	}
	points, err := controlPointsDocument(req.Points)
	if err != nil {
		return nil, err
	}
	reason, err := controlHoldReason(req.Reason)
	if err != nil {
		return nil, err
	}
	// Before any lock: a request naming nothing fails without queueing on the family.
	scope, scopeErr := api.resolveControlScope(ctx, api.RDB.DB(ctx), req.Scope)
	if scopeErr != nil && (!attributeClaimsEnabled || !errors.Is(scopeErr, ErrControlScopeUnresolved)) {
		return nil, scopeErr
	}
	input := holdRequest{Operation: holdPlace, Target: req.Scope, Points: points, Reason: reason, Lease: req.ExpiresAt.UTC().Truncate(time.Microsecond)}
	var claim *ControlClaim
	var evictions []membershipEviction
	var changed bool
	round, err := api.runHold(ctx, req.Scope.Kind == ControlScopeGroupVersion, req.RequestID, func(tx *gorm.DB, now time.Time, round *holdRound) error {
		if done, err := round.resume(tx, input); done || err != nil {
			return err
		}
		if scopeErr != nil {
			return scopeErr
		}
		factCtx := controlFactContext(tx.Statement.Context)
		fact := tx.WithContext(factCtx)
		lease, err := controlLease(req.ExpiresAt, now, now.Add(MaxControlHoldDuration))
		if err != nil {
			return err
		}
		if scope.group() {
			// Again under the family lock: the group may have gone while this waited, and a
			// claim must not be stored against a version registration would then fail on. (A
			// device's row id is never reused, so a device deleted meanwhile leaves a claim
			// that resolves to nothing, which is what it would become anyway.)
			resolves, err := controlGroupVersionResolves(fact, scope.groupToken, scope.version)
			if err != nil {
				return err
			}
			if !resolves {
				return fmt.Errorf("%w: %q", ErrControlScopeUnresolved, scope.ref)
			}
		}
		var live int64
		if err := fact.Model(&ControlClaim{}).Where("released_at IS NULL AND lease_until > ?", now).Count(&live).Error; err != nil {
			return err
		}
		if live >= MaxLiveControlClaims {
			return limit.Exceeded("live control claims", int(live)+1, MaxLiveControlClaims)
		}
		active, err := api.claimActivation(tx)
		if err != nil {
			return err
		}
		if active.Mode == control.ModeEnforce && !scope.group() {
			var d Device
			if err := tx.Select("id").Where("token = ?", req.Scope.Token).Take(&d).Error; err != nil {
				return err
			}
			if controlDeviceScopeRef(d.ID) != scope.ref {
				return errHoldChanged
			}
			anchors, err := api.deviceScopeAnchorsOnTx(fact, d.ID)
			if err != nil {
				return err
			}
			if !slices.Equal(anchors, scope.anchors) {
				return errHoldChanged
			}
		}
		if ok, err := round.admit(tx, now, holdRequest{Operation: holdPlace, Target: req.Scope, ScopeKind: string(scope.kind), ScopeRef: scope.ref, Points: points, Reason: reason, Lease: lease, Anchors: scope.anchors}); err != nil || !ok {
			return err
		}
		generation, err := bumpControlClaimHeadTx(fact, now)
		if err != nil {
			return err
		}
		claim = &ControlClaim{
			Token:      uuid.New().String(),
			HolderKind: ControlHolderPrincipal, HolderRef: holder.Writer,
			Purpose: string(control.PurposeHold), Class: string(holder.Class),
			ScopeKind: string(scope.kind), ScopeRef: scope.ref, Points: points, Reason: reason,
			AcquiredAt: now, LeaseUntil: lease, MaxUntil: now.Add(MaxControlHoldDuration),
			AcquiredGeneration: generation, ScopeAnchors: scope.anchors, CreatedBy: actor,
		}
		round.token = claim.Token
		if err := tx.Create(claim).Error; err != nil {
			return err
		}
		if scope.group() {
			evictions, changed, err = api.reconcileControlHoldScopesOnTx(factCtx, fact, []string{scope.ref})
		}
		return err
	})
	if err != nil {
		if round != nil && round.row.Phase == "COMMITTED" {
			api.fireScopingEvictions(ctx, evictions, changed)
		}
		return nil, err
	}
	if claim == nil {
		return api.ControlClaimByToken(ctx, round.token)
	}
	api.fireScopingEvictions(ctx, evictions, changed)
	return claim, nil
}

// controlClaimByToken reads one claim under the caller's context, so a member with limited
// access finds only a claim in its scope. An unknown token is gorm.ErrRecordNotFound.
func controlClaimByToken(db *gorm.DB, token string) (*ControlClaim, error) {
	var claims []ControlClaim
	if err := db.Where("token = ?", token).Limit(1).Find(&claims).Error; err != nil {
		return nil, err
	}
	if len(claims) == 0 {
		return nil, fmt.Errorf("%w: control claim %q", gorm.ErrRecordNotFound, token)
	}
	return &claims[0], nil
}

// ControlClaimByToken returns the claim with this token, live or not.
func (api *Api) ControlClaimByToken(ctx context.Context, token string) (*ControlClaim, error) {
	return controlClaimByToken(api.RDB.DB(ctx), token)
}

// changeControlHold is the shared shape of a renewal and a release: read the claim to learn
// whether it is group-scoped (a claim's scope never changes, and the family lock has to be
// taken before the claims lock), then re-read it under the locks and apply change. change
// returns the columns to write, or nil to leave the claim exactly as it is.
func (api *Api) changeControlHold(ctx context.Context, token string, retry holdRequest,
	change func(tx *gorm.DB, claim *ControlClaim, now time.Time) (map[string]any, error)) (*ControlClaim, error) {
	seen, err := api.ControlClaimByToken(ctx, token)
	if err != nil {
		return nil, err
	}
	group := seen.ScopeKind == string(ControlScopeGroupVersion)
	var claim *ControlClaim
	var evictions []membershipEviction
	var changed bool
	round, err := api.runHold(ctx, group, "", func(tx *gorm.DB, now time.Time, round *holdRound) error {
		if retry.Operation != "" {
			if done, err := round.resume(tx, retry); done || err != nil {
				return err
			}
		}
		factCtx := controlFactContext(tx.Statement.Context)
		fact := tx.WithContext(factCtx)
		var err error
		if claim, err = controlClaimByToken(tx, token); err != nil {
			return err
		}
		if claim.Purpose != string(control.PurposeHold) {
			return fmt.Errorf("%w: claim %q is not a control hold", ErrInvalidControlHold, token)
		}
		updates, err := change(tx, claim, now)
		if err != nil || updates == nil {
			return err
		}
		request := holdRequest{Token: claim.Token, ScopeKind: claim.ScopeKind, ScopeRef: claim.ScopeRef, Points: claim.Points, Previous: claim.LeaseUntil.UTC(), Lease: claim.LeaseUntil.UTC(), Anchors: claim.ScopeAnchors}
		if lease, ok := updates["lease_until"].(time.Time); ok && lease.After(claim.LeaseUntil) {
			request.Operation, request.Lease = holdExtend, lease
		} else if _, loss := updates["holder_kind"]; loss {
			request.Operation, request.Actor = holdLoss, claim.HolderRef
		}
		if request.Operation != "" {
			if ok, err := round.admit(tx, now, request); err != nil || !ok {
				return err
			}
		}
		generation, err := bumpControlClaimHeadTx(fact, now)
		if err != nil {
			return err
		}
		if _, releasing := updates["released_at"]; releasing {
			updates["released_generation"] = generation
		}
		res := tx.Model(&ControlClaim{ID: claim.ID}).Where("id = ? AND released_at IS NULL", claim.ID).Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return fmt.Errorf("control claim %q changed under the control claims lock", token)
		}
		if claim, err = controlClaimByToken(tx, token); err != nil {
			return err
		}
		if group {
			refs, filterErr := api.immediateHoldScopes(fact, []string{claim.ScopeRef}, now)
			if filterErr != nil {
				return filterErr
			}
			evictions, changed, err = api.reconcileControlHoldScopesOnTx(factCtx, fact, refs)
		}
		return err
	})
	if err != nil {
		if round != nil && round.row.Phase == "COMMITTED" {
			api.fireScopingEvictions(ctx, evictions, changed)
		}
		return nil, err
	}
	if claim == nil {
		return api.ControlClaimByToken(ctx, token)
	}
	api.fireScopingEvictions(ctx, evictions, changed)
	return claim, nil
}

// convertControlHoldOnAccessLoss consumes a verified loss of access to this
// hold by its placer. Never infer loss from a failed lookup. The claim stays
// live with the same lease, acquisition order, creator and visibility. Moving
// the head invalidates any evidence granting the old holder an exception.
func (api *Api) convertControlHoldOnAccessLoss(ctx context.Context, token, principal string) (*ControlClaim, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) {
		return nil, core.ErrNoTenant
	}
	if principal == "" {
		return nil, ErrInvalidControlHold
	}
	return api.changeControlHold(ctx, token, holdRequest{Operation: holdLoss, Token: token, Actor: control.WriterPrincipalPrefix + principal}, func(_ *gorm.DB, claim *ControlClaim, now time.Time) (map[string]any, error) {
		if !claim.LiveAt(now) || claim.HolderKind != ControlHolderPrincipal ||
			claim.HolderRef != control.WriterPrincipalPrefix+principal {
			return nil, nil
		}
		return map[string]any{"holder_kind": "TENANT", "holder_ref": "tenant:" + tenant}, nil
	})
}

// RenewControlHold moves a live hold's expiry, earlier or later, never past the latest the hold
// may run to (MaxControlHoldDuration from its placement). A hold that was released or has
// lapsed is refused with ErrControlHoldNotLive: place a new one. Any person who can see the
// hold may renew it; who placed it does not matter.
//
// Renewing a group-version hold re-materializes the version's membership when it is not there
// (a pod of the previous release may have torn it down), and is refused with
// ErrControlScopeUnresolved when the group or the version no longer exists.
func (api *Api) RenewControlHold(ctx context.Context, token string, expiresAt time.Time) (*ControlClaim, error) {
	if _, _, err := controlHoldActor(ctx); err != nil {
		return nil, err
	}
	return api.changeControlHold(ctx, token, holdRequest{Operation: holdExtend, Token: token, Lease: expiresAt.UTC().Truncate(time.Microsecond)}, func(tx *gorm.DB, claim *ControlClaim, now time.Time) (map[string]any, error) {
		if !claim.LiveAt(now) {
			return nil, fmt.Errorf("%w: %q", ErrControlHoldNotLive, token)
		}
		lease, err := controlLease(expiresAt, now, claim.MaxUntil)
		if err != nil {
			return nil, err
		}
		if claim.ScopeKind == string(ControlScopeGroupVersion) {
			groupToken, version, ok := parseControlGroupScopeRef(claim.ScopeRef)
			resolves := false
			if ok {
				if resolves, err = controlGroupVersionResolves(tx.WithContext(controlFactContext(tx.Statement.Context)), groupToken, version); err != nil {
					return nil, err
				}
			}
			if !resolves {
				return nil, fmt.Errorf("%w: %q", ErrControlScopeUnresolved, claim.ScopeRef)
			}
		}
		return map[string]any{"lease_until": lease}, nil
	})
}

// ReleaseControlHold ends a hold now. Releasing a hold that is already released changes
// nothing and returns it as it is; releasing one whose lease has run out records the release.
// Any person who can see the hold may release it; who placed it does not matter.
//
// Releasing the last reference to a group version tears its materialized membership down in
// the same transaction.
func (api *Api) ReleaseControlHold(ctx context.Context, token string) (*ControlClaim, error) {
	_, actor, err := controlHoldActor(ctx)
	if err != nil {
		return nil, err
	}
	return api.changeControlHold(ctx, token, holdRequest{}, func(_ *gorm.DB, claim *ControlClaim, now time.Time) (map[string]any, error) {
		if claim.ReleasedAt.Valid {
			return nil, nil
		}
		return map[string]any{"released_at": now, "released_by": actor, "release_reason": ControlReleaseReleased}, nil
	})
}

// SweepExpiredControlClaims is the tenant's periodic claims pass. It does two things, in one
// transaction under the family and claims locks:
//
//  1. It marks up to controlClaimSweepBatch lapsed claims EXPIRED and tears down the membership
//     of each group version whose last reference that removes. Marking changes no verdict: a
//     lapsed claim stopped being live when its lease ran out. It keeps the unreleased set, which
//     the live-scope index and the enrollment refcount read, from growing without bound.
//  2. It re-asserts the enrollment of every group version an unreleased claim holds, and
//     rebuilds the membership of each one found torn down. A repair moves the claim generation
//     in the same transaction, sharing the bump if the sweep also marked any claims EXPIRED.
//
// 🔴 WHY 2 EXISTS: A POD OF THE PREVIOUS RELEASE DOES NOT COUNT A HOLD AS A REFERENCE. During a
// rolling upgrade such a pod that removes a group version's last rule or access reference sees
// a refcount of zero and deletes the version's membership and reverse index although a hold
// still stands on it. Nothing a claim READ does repairs that. This pass does, so the damage is
// bounded: a held version's membership can be missing for at most one sweep interval after an
// older pod tore it down (and is restored at once by a renewal or a new placement on it).
// Once no pod of the previous release remains, step 2 finds nothing to do and costs two reads
// plus one frozen-selector load per held version (tornDownHeldScopesOnTx).
//
// It returns how many claims it marked EXPIRED; a caller with more lapsed claims to mark calls
// again. A return of zero does NOT mean the tenant needs no further passes: step 2 has to run
// on every interval for every tenant with an unreleased group-version claim.
//
// ctx names the tenant; the sweep acts as the platform, not as a member.
func (api *Api) SweepExpiredControlClaims(ctx context.Context) (int, error) {
	var marked, restored int
	var evictions []membershipEviction
	var changed bool
	err := api.runControlClaimTx(controlFactContext(ctx), true, func(tx *gorm.DB, now time.Time) error {
		marked, restored, evictions, changed = 0, 0, nil, false
		var lapsed []ControlClaim
		if err := tx.Select("id", "scope_kind", "scope_ref").Where("released_at IS NULL AND lease_until <= ?", now).
			Order("id").Limit(controlClaimSweepBatch).Find(&lapsed).Error; err != nil {
			return err
		}
		var refs []string
		if len(lapsed) > 0 {
			generation, err := bumpControlClaimHeadTx(tx, now)
			if err != nil {
				return err
			}
			ids := make([]uint, 0, len(lapsed))
			for _, c := range lapsed {
				ids = append(ids, c.ID)
				if c.ScopeKind == string(ControlScopeGroupVersion) && !slices.Contains(refs, c.ScopeRef) {
					refs = append(refs, c.ScopeRef)
				}
			}
			res := tx.Model(&ControlClaim{}).Where("id IN ? AND released_at IS NULL", ids).Updates(map[string]any{
				"released_at": now, "release_reason": ControlReleaseExpired, "released_generation": generation})
			if res.Error != nil {
				return res.Error
			}
			marked = int(res.RowsAffected)
		}
		// Re-assert what is still held. Readers of the claim head must see a repair even when
		// no claim rows changed.
		torn, err := api.tornDownHeldScopesOnTx(tx.Statement.Context, tx)
		if err != nil {
			return err
		}
		for _, ref := range torn {
			if !slices.Contains(refs, ref) {
				refs = append(refs, ref)
			}
		}
		refs, err = api.immediateHoldScopes(tx, refs, now)
		if err != nil {
			return err
		}
		for _, ref := range torn {
			if slices.Contains(refs, ref) {
				restored++
			}
		}
		evictions, changed, err = api.reconcileControlHoldScopesOnTx(tx.Statement.Context, tx, refs)
		if err != nil || !changed || len(lapsed) > 0 {
			return err
		}
		_, err = bumpControlClaimHeadTx(tx, now)
		return err
	})
	if err != nil {
		return 0, err
	}
	recordControlClaimSweep(marked, restored) // committed work only
	api.fireScopingEvictions(ctx, evictions, changed)
	return marked, nil
}

// restoreHeldGroupVersions rebuilds, in full, the membership enrollment of every group version
// an unreleased claim of the tenant in ctx holds and whose reverse index is missing or holds
// only the creation marker: the same registration a placement does (reverse index for every
// selector key, the creation marker, the backfilled members), under the family lock and then
// the claims lock. It is step 2 of SweepExpiredControlClaims without step 1, for the startup
// enrollment repair, which must not rebuild a held version by its own marker-only path. It
// moves only the coverage epoch. It returns how many held versions it found torn down.
func (api *Api) restoreHeldGroupVersions(ctx context.Context) (int, error) {
	var restored int
	var evictions []membershipEviction
	var changed bool
	round, err := api.runHold(controlFactContext(ctx), true, "", func(tx *gorm.DB, now time.Time, round *holdRound) error {
		if done, err := round.resume(tx, holdRequest{Operation: holdRepair, Actor: "membership-repair"}); done || err != nil {
			return err
		}
		restored, evictions, changed = 0, nil, false
		torn, err := api.tornDownHeldScopesOnTx(tx.Statement.Context, tx)
		if err != nil || len(torn) == 0 {
			return err
		}
		data, err := json.Marshal(torn)
		if err != nil {
			return err
		}
		if ok, err := round.admit(tx, now, holdRequest{Operation: holdRepair, Actor: "membership-repair", Points: data}); err != nil || !ok {
			return err
		}
		restored = len(torn)
		evictions, changed, err = api.reconcileControlHoldScopesOnTx(tx.Statement.Context, tx, torn)
		if round.final && !changed && err == nil {
			return errHoldChanged
		}
		return err
	})
	if err == nil || round != nil && round.row.Phase == "COMMITTED" {
		api.fireScopingEvictions(ctx, evictions, changed)
	}
	return restored, err
}

// heldGroupScopeRefs returns the scope_ref of every group version an unreleased claim holds.
// The tenant's live claims are bounded (MaxLiveControlClaims), and lapsed ones leave this set
// as the sweep marks them.
func heldGroupScopeRefs(db *gorm.DB) ([]string, error) {
	var refs []string
	err := db.Model(&ControlClaim{}).Where("scope_kind = ? AND released_at IS NULL", string(ControlScopeGroupVersion)).
		Distinct().Order("scope_ref").Pluck("scope_ref", &refs).Error
	return refs, err
}

// tornDownHeldScopesOnTx returns the held group versions whose reverse index is not complete:
// the ones a pod that does not count holds tore down, or left with part of the index. Two reads
// whatever the tenant's size, then, for each held version that has any index row, its frozen
// selector (two reads and a compile) to learn which keys it must have; the rebuild is paid only
// for a version actually found incomplete.
//
// 🔴 Complete means a row for EVERY key the frozen selector references, as scopeMaterializedOnTx
// judges it. A row under one key is not enrollment of a selector that references two: attribute
// maintenance (recomputeMembershipForAttr) finds no row for the other, so a write to it would
// never move the membership. Nor is the creation marker (createEnrollFacetKey): a version
// holding only the marker, as an enrollment repair that does not rebuild leaves it, has no row
// for any of its selector's keys. Such versions are returned too, and reconcileEnrollmentOnTx
// (which applies the same scopeMaterializedOnTx judgement) rebuilds them in full.
func (api *Api) tornDownHeldScopesOnTx(ctx context.Context, tx *gorm.DB) ([]string, error) {
	held, err := heldGroupScopeRefs(tx)
	if err != nil || len(held) == 0 {
		return nil, err
	}
	var rows []EntityGroupFacetRef
	if err := tx.Model(&EntityGroupFacetRef{}).Where("facet_key <> ?", createEnrollFacetKey).
		Distinct("group_token", "selector_version", "facet_key").Find(&rows).Error; err != nil {
		return nil, err
	}
	indexed := make(map[string][]string, len(rows))
	for _, r := range rows {
		ref := controlGroupScopeRef(r.GroupToken, r.SelectorVersion)
		indexed[ref] = append(indexed[ref], r.FacetKey)
	}
	var torn []string
	for _, ref := range held {
		have := indexed[ref]
		if len(have) == 0 {
			torn = append(torn, ref)
			continue
		}
		token, version, ok := parseControlGroupScopeRef(ref)
		if !ok {
			torn = append(torn, ref) // reconcileControlHoldScopesOnTx reports it
			continue
		}
		_, _, want, err := api.loadGroupVersionForScoping(ctx, tx, token, version)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue // the group or version is gone; its teardown removes the rows
		}
		if err != nil {
			return nil, err
		}
		for _, key := range want {
			if key != createEnrollFacetKey && !slices.Contains(have, key) {
				torn = append(torn, ref)
				break
			}
		}
	}
	return torn, nil
}

// ControlClaims lists claims, newest acquisition first. A member with limited access sees the
// claims in its scope.
func (api *Api) ControlClaims(ctx context.Context, criteria ControlClaimSearchCriteria) (*ControlClaimSearchResults, error) {
	base := api.RDB.DB(ctx)
	var scopeKind, scopeRef string
	if criteria.Scope != nil {
		scope, err := api.resolveControlScope(ctx, base, *criteria.Scope)
		switch {
		case errors.Is(err, ErrControlScopeUnresolved):
			return &ControlClaimSearchResults{Results: []ControlClaim{}}, nil
		case err != nil:
			return nil, err
		}
		scopeKind, scopeRef = string(scope.kind), scope.ref
	}
	var now time.Time
	if criteria.LiveOnly {
		var err error
		if now, err = controlClaimNow(base); err != nil {
			return nil, err
		}
	}
	results := make([]ControlClaim, 0)
	db, pag := api.RDB.ListOf(ctx, &ControlClaim{}, func(q *gorm.DB) *gorm.DB {
		if criteria.Scope != nil {
			q = q.Where("control_claims.scope_kind = ? AND control_claims.scope_ref = ?", scopeKind, scopeRef)
		}
		if criteria.LiveOnly {
			q = q.Where("control_claims.released_at IS NULL AND control_claims.lease_until > ?", now)
		}
		return q
	}, criteria.Pagination)
	db.Find(&results)
	if db.Error != nil {
		return nil, db.Error
	}
	return &ControlClaimSearchResults{Results: results, Pagination: pag}, nil
}

// maxClaimsLookBytes keeps a page of claims inside one signed owner answer.
const maxClaimsLookBytes = 32 << 10

// LookAtClaims shows user-management the tenant's live claims and the generation they were
// read at, in one snapshot. The answer is signed for the operator who confirms a return.
func (api *Api) LookAtClaims(ctx context.Context, q controljournal.ClaimsLook) (controljournal.ClaimsSeen, error) {
	ctx = controlFactContext(core.WithTenant(ctx, q.Tenant))
	var out controljournal.ClaimsSeen
	err := api.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{Timeout: rdb.SnapshotTimeoutForCaller(ctx)}, func(ctx context.Context, tx *gorm.DB) error {
		var err error
		if out.Generation, err = api.ControlClaimGeneration(ctx); err != nil {
			return err
		}
		now, err := controlClaimNow(tx)
		if err != nil {
			return err
		}
		live := func() *gorm.DB {
			return tx.Model(&ControlClaim{}).Where("released_at IS NULL AND lease_until > ?", now)
		}
		if err := live().Count(&out.Live).Error; err != nil {
			return err
		}
		var rows []ControlClaim
		if err := live().Where("id > ?", q.After).Order("id").Limit(controljournal.MaxClaimsPage + 1).Find(&rows).Error; err != nil {
			return err
		}
		var ids []uint
		for _, c := range rows {
			if id, err := strconv.ParseUint(c.ScopeRef, 10, strconv.IntSize); err == nil && c.ScopeKind == string(ControlScopeDevice) {
				ids = append(ids, uint(id))
			}
		}
		devices, err := api.DevicesById(ctx, ids)
		if err != nil {
			return err
		}
		tokens := make(map[string]string, len(devices))
		for _, d := range devices {
			tokens[controlDeviceScopeRef(d.ID)] = d.Token
		}
		size := 0
		for i, c := range rows {
			seen := controljournal.LiveClaim{ID: uint64(c.ID), Token: c.Token, Holder: c.HolderRef, ScopeKind: c.ScopeKind,
				Scope: c.ScopeRef, Reason: c.Reason, ExpiresAt: c.LeaseUntil.UTC()}
			if token, ok := tokens[c.ScopeRef]; ok && c.ScopeKind == string(ControlScopeDevice) {
				seen.Scope = token
			}
			raw, err := json.Marshal(seen)
			if err != nil {
				return err
			}
			size += len(raw)
			if i == controljournal.MaxClaimsPage || i > 0 && size > maxClaimsLookBytes {
				out.Next = uint64(rows[i-1].ID)
				break
			}
			out.Claims = append(out.Claims, seen)
		}
		return nil
	})
	return out, err
}
