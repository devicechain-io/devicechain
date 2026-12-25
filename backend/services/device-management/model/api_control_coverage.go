// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	"gorm.io/gorm"
)

// This file is the control-claim READER: which live claims cover a device, read for judging an
// effect. It is the only way an effect path or an admission query learns what covers a device.
//
// 🔴 IT TAKES NO LOCK. Not the claims lock, not the family lock, no row lock: it never calls
// runControlClaimTx, lockControlClaims, lockMembershipFamily or a device lock, and it writes
// nothing. A claim change holding both locks does not delay it, and it delays no claim change.
// On PostgreSQL it runs one READ ONLY, REPEATABLE READ transaction, so every statement in it
// reads the same committed snapshot.
//
// 🔴 ONE COHERENT OBSERVATION. The generation, the claims and the membership that resolves a
// group-version claim to a device all come from that one snapshot. Every claim change moves the
// generation in its own transaction, so a caller holding (generation, claims) from here holds
// exactly the claims as they stood at that generation. Membership is NOT versioned by the
// generation (an attribute write moves it without touching a claim), which is why it is read in
// the same snapshot rather than cached beside the generation.
//
// 🔴 IT REPAIRS NOTHING. A group version whose materialized membership is missing is reported as
// unresolved; rebuilding it is the claims pass's work (SweepExpiredControlClaims), never a read's.

// ControlScopeState says whether a claim's scope could be resolved to devices when it was read.
type ControlScopeState string

const (
	// ControlScopeResolved: the scope's members could be read.
	ControlScopeResolved ControlScopeState = "RESOLVED"
	// ControlScopeUnresolved: the scope could not be resolved, so whether it covers a given
	// device is not known. It is never read as "covers nothing".
	ControlScopeUnresolved ControlScopeState = "UNRESOLVED"
)

// MaxControlCoverageDevices bounds one coverage read.
const MaxControlCoverageDevices = 1000

// ErrControlProtocolUnsupported is a tenant whose claims need a reader newer than this build.
// Its claims cannot be judged here; the answer is "unavailable", never "nothing covers".
var ErrControlProtocolUnsupported = errors.New("the tenant's control claims need a newer admission protocol than this build speaks")

// ControlCoverage is one observation of what covers a set of devices.
type ControlCoverage struct {
	// Generation is the tenant's claim generation at the observation; 0 for a tenant that has
	// never held a claim.
	Generation    int64
	CoverageEpoch int64
	// At is the database's clock at the observation. Leases were judged against it.
	At time.Time
	// Devices has one entry for every device id asked about.
	Devices       map[uint]*ControlDeviceCoverage
	dynamicGroups bool
	groupScopes   []string
	groupClaims   []*ControlClaim
}

// ControlDeviceCoverage is what covers one device.
type ControlDeviceCoverage struct {
	MembershipVersion *int64
	// Claims are the live claims whose SCOPE covers the device: placed on the device itself, or
	// on a group version the device is a materialized member of. Their points are not matched
	// yet; Admit matches them against an effect's key. Rows are shared within
	// the observation and must be treated as immutable.
	Claims []*ControlClaim
	// Unresolved are the live claims whose scope could not be resolved, so they may or may not
	// cover the device.
	Unresolved []*ControlClaim
}

// ScopeState is UNRESOLVED when any live claim that might cover the device could not be
// resolved, and RESOLVED otherwise. A device no group claim names at all is RESOLVED.
func (d *ControlDeviceCoverage) ScopeState() ControlScopeState {
	if len(d.Unresolved) > 0 {
		return ControlScopeUnresolved
	}
	return ControlScopeResolved
}

// ControlAdmission is the raw verdict on one effect key against one device's coverage.
type ControlAdmission struct {
	// Verdict is control.Admit's raw answer over the claims that resolved. Nothing in this
	// build acts on it: it is evidence.
	Verdict control.Verdict
	// Undecided is true when the verdict is not a refusal and a claim that could not be
	// resolved names the key: the raw answer might have been a refusal. A refusal from a
	// resolved claim stands on its own and is never undecided.
	Undecided bool
	// ValidUntil bounds the observation by its freshness window and any live
	// lease transition among the covering claims.
	ValidUntil time.Time
}

// Admit judges one effect on one key against the coverage, on the observation's clock. A claim
// whose stored points cannot be read is an error: the answer is unavailable, not "not covered".
func (d *ControlDeviceCoverage) Admit(effect control.Effect, key string, at time.Time) (ControlAdmission, error) {
	return d.admit(context.Background(), effect, key, at, make([]control.Claim, 0, len(d.Claims)), (*ControlClaim).Covers)
}

func (d *ControlDeviceCoverage) admit(ctx context.Context, effect control.Effect, key string, at time.Time,
	scratch []control.Claim, coversKey func(*ControlClaim, string) (bool, error)) (ControlAdmission, error) {
	covering := scratch[:0]
	validUntil := at.Add(controlObservationReadTimeout)
	for _, claim := range d.Claims {
		if err := ctx.Err(); err != nil {
			return ControlAdmission{}, err
		}
		covers, err := coversKey(claim, key)
		if err != nil {
			return ControlAdmission{}, err
		}
		if covers {
			covering = append(covering, claim.Claim())
			if until := claim.LeaseUntil; until.After(at) && until.Before(validUntil) {
				validUntil = until
			}
		}
	}
	out := ControlAdmission{Verdict: control.Admit(effect, covering, at), ValidUntil: validUntil}
	if out.Verdict.Outcome == control.OutcomeWouldRefuse {
		return out, nil
	}
	for _, claim := range d.Unresolved {
		if err := ctx.Err(); err != nil {
			return ControlAdmission{}, err
		}
		covers, err := coversKey(claim, key)
		if err != nil || covers {
			out.Undecided = true
			break
		}
	}
	return out, nil
}

// controlCoverageReadHook runs inside the reader's transaction after its last statement (tests
// only): it is where a test reads what locks the reader's backend holds.
var controlCoverageReadHook func(tx *gorm.DB)

// controlReadTx runs fn in the reader's transaction: READ ONLY and REPEATABLE READ on
// PostgreSQL, so every statement reads one snapshot and none can write or take a row lock.
// The caller's limited scope is dropped: what covers a device is a fact about the device, and
// the caller decides what of it to show.
func (api *Api) controlReadTx(ctx context.Context, fn func(tx *gorm.DB) error) error {
	db := api.RDB.DB(controlFactContext(ctx))
	if db.Dialector.Name() != "postgres" {
		return db.Transaction(fn)
	}
	return db.Transaction(fn, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
}

// ControlCoverageOf reads, in one lock-free observation, the tenant's claim generation and the
// live claims covering each of deviceIDs (device row ids, at most MaxControlCoverageDevices).
// A device id that names no device simply has nothing placed on it; resolving tokens, and
// saying a device is missing, is the caller's.
//
// It answers ErrControlProtocolUnsupported for a tenant whose claims this build cannot judge.
func (api *Api) ControlCoverageOf(ctx context.Context, deviceIDs []uint) (*ControlCoverage, error) {
	if len(deviceIDs) > MaxControlCoverageDevices {
		return nil, fmt.Errorf("a control coverage read names at most %d devices, got %d", MaxControlCoverageDevices, len(deviceIDs))
	}
	var out *ControlCoverage
	err := api.controlReadTx(ctx, func(tx *gorm.DB) error {
		var err error
		out, err = controlCoverageOn(tx, deviceIDs)
		return err
	})
	return out, err
}

// Project mode in the existing snapshot statement. SHADOW must not
// issue a second query or depend on the hold table.
func holdMode(tx *gorm.DB) any {
	if !attributeClaimsEnabled {
		// A literal: PostgreSQL types a bare parameter in a select list as text.
		return gorm.Expr("FALSE")
	}
	return gorm.Expr("EXISTS (?)", tx.Model(&controlProjection{}).Select("1").Where("effective = ?", control.ModeEnforce))
}

func checkCoverageHold(tx *gorm.DB, enforcing bool) error {
	if enforcing {
		row, err := outstandingHold(tx)
		if err != nil || row.Phase == holdPending {
			return errControlDeferred
		}
	}
	return nil
}

func controlCoverageOn(tx *gorm.DB, deviceIDs []uint) (*ControlCoverage, error) {
	// The clock first: on PostgreSQL the snapshot is taken by this statement, so the leases
	// are judged at the instant the claims are read.
	now, err := controlClaimNow(tx)
	if err != nil {
		return nil, err
	}
	if attributeClaimsEnabled {
		var row struct {
			Enforcing                 bool
			Generation, CoverageEpoch int64
			RequiredProtocol          *int32
		}
		head := tx.Model(&ControlClaimHead{}).Select("generation", "required_protocol", "coverage_epoch")
		if err := tx.Raw("SELECT s.enforcing, h.* FROM (SELECT ? AS enforcing) s LEFT JOIN (?) h ON TRUE", holdMode(tx), head).Scan(&row).Error; err != nil {
			return nil, err
		}
		if err := checkCoverageHold(tx, row.Enforcing); err != nil {
			return nil, err
		}
		var h *ControlClaimHead
		if row.RequiredProtocol != nil {
			h = &ControlClaimHead{Generation: row.Generation, RequiredProtocol: *row.RequiredProtocol, CoverageEpoch: row.CoverageEpoch}
		}
		return controlCoverageForHead(tx, deviceIDs, now, h)
	}
	var heads []ControlClaimHead
	if err := tx.Limit(1).Find(&heads).Error; err != nil {
		return nil, err
	}
	if len(heads) == 0 {
		return controlCoverageForHead(tx, deviceIDs, now, nil)
	}
	return controlCoverageForHead(tx, deviceIDs, now, &heads[0])
}

// commandControlCoverage reads the visible devices, claim head and lease clock in the first
// statement of one snapshot. The left joins give an authoritative observation even when neither
// a device nor a head exists. Held tenants read claims and group membership in the same snapshot.
func (api *Api) commandControlCoverage(ctx context.Context, tokens []string, versioned ...bool) (map[string]uint, *ControlCoverage, error) {
	return api.commandControlCoverageWith(ctx, tokens, nil, versioned...)
}

// commandControlCoverageWith also reads the dispatch facts, in the same transaction and so the same
// snapshot, when asked. A nil request adds no statement.
func (api *Api) commandControlCoverageWith(ctx context.Context, tokens []string, facts *DispatchFacts, versioned ...bool) (map[string]uint, *ControlCoverage, error) {
	if tenant, ok := core.TenantFromContext(ctx); !ok || tenant == "" || core.IsSystemContext(ctx) {
		return nil, nil, errors.New("command control coverage requires a tenant")
	}
	var coverage *ControlCoverage
	ids := make(map[string]uint, len(tokens))
	readTx := api.commandControlReadTx
	if core.EvidenceWaitFromContext(ctx) {
		// Command-delivery asks to wait for a command it is enqueuing or sending. Its cached dispatch
		// refresh does not, and is refused at once.
		readTx = api.commandControlWaitTx
	}
	err := readTx(ctx, func(tx *gorm.DB) error {
		devices := tx.WithContext(ctx).Model(&Device{}).Select("id", "token").Where("token IN ?", tokens)
		head := tx.Model(&ControlClaimHead{}).Select("generation", "required_protocol", "coverage_epoch")
		clock := gorm.Expr("NULL")
		if tx.Dialector.Name() == "postgres" {
			clock = gorm.Expr("statement_timestamp()")
		}
		var rows []struct {
			Enforcing        bool
			DeviceID         *uint
			DeviceToken      string
			Generation       int64
			CoverageEpoch    int64
			RequiredProtocol *int32
			ObservedAt       *time.Time
		}
		if err := tx.Raw(`SELECT ? AS enforcing, devices.id AS device_id, devices.token AS device_token,
			head.generation, head.required_protocol, head.coverage_epoch, snapshot.observed_at
			FROM (SELECT ? AS observed_at) AS snapshot
			LEFT JOIN (?) AS head ON TRUE LEFT JOIN (?) AS devices ON TRUE`, holdMode(tx), clock, head, devices).Scan(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return errors.New("command control coverage returned no snapshot")
		}
		first := rows[0]
		if err := checkCoverageHold(tx, first.Enforcing); err != nil {
			return err
		}
		now := fleetClock().UTC()
		if first.ObservedAt != nil {
			now = first.ObservedAt.UTC()
		}
		var claimHead *ControlClaimHead
		if first.RequiredProtocol != nil {
			claimHead = &ControlClaimHead{Generation: first.Generation, RequiredProtocol: *first.RequiredProtocol, CoverageEpoch: first.CoverageEpoch}
		}
		deviceIDs := make([]uint, 0, len(rows))
		for _, row := range rows {
			if row.DeviceID != nil {
				ids[row.DeviceToken] = *row.DeviceID
				deviceIDs = append(deviceIDs, *row.DeviceID)
			}
		}
		var err error
		coverage, err = controlCoverageForHead(tx, deviceIDs, now, claimHead)
		if err == nil && len(versioned) != 0 && versioned[0] {
			err = commandMembershipVersions(tx, coverage, deviceIDs)
		}
		if err != nil || facts == nil {
			return err
		}
		return api.readDispatchFacts(ctx, tx, now, facts)
	})
	return ids, coverage, err
}

// The SHARED mutation maintains its attribute heads and membership under the
// same per-device writer lock. The maximum survives UNSET. The device ID
// fences token reuse and the tenant epoch covers rematerialization.
func commandMembershipVersions(tx *gorm.DB, coverage *ControlCoverage, deviceIDs []uint) error {
	if coverage.dynamicGroups && len(deviceIDs) != 0 {
		var versions []struct {
			DeviceId   uint
			Generation int64
		}
		if err := tx.Model(&AttributeGeneration{}).Select("device_id, MAX(generation) AS generation").
			Where("device_id IN ? AND scope = ?", deviceIDs, "SHARED").Group("device_id").Scan(&versions).Error; err != nil {
			return err
		}
		for _, row := range versions {
			coverage.Devices[row.DeviceId].MembershipVersion = &row.Generation
		}
	}
	for _, device := range coverage.Devices {
		if device.MembershipVersion == nil {
			device.MembershipVersion = new(int64)
		}
	}
	return nil
}

func controlCoverageForHead(tx *gorm.DB, deviceIDs []uint, now time.Time, head *ControlClaimHead) (*ControlCoverage, error) {
	ctx := tx.Statement.Context
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := &ControlCoverage{At: now, Devices: make(map[uint]*ControlDeviceCoverage, len(deviceIDs))}
	devicesByRef := make(map[string]*ControlDeviceCoverage, len(deviceIDs))
	for _, id := range deviceIDs {
		device := &ControlDeviceCoverage{}
		out.Devices[id] = device
		devicesByRef[controlDeviceScopeRef(id)] = device
	}
	if head == nil {
		return out, nil
	}
	if head.RequiredProtocol > controlClaimProtocol {
		return nil, fmt.Errorf("%w: needs %d, speaks %d", ErrControlProtocolUnsupported, head.RequiredProtocol, controlClaimProtocol)
	}
	out.Generation = head.Generation
	out.CoverageEpoch = head.CoverageEpoch
	if len(out.Devices) == 0 {
		return out, nil
	}
	refs := make([]string, 0, len(out.Devices))
	for ref := range devicesByRef {
		refs = append(refs, ref)
	}
	// Device claims by reference; every claim of any other scope kind, because whether one
	// covers a device is decided below (or cannot be).
	var claims []ControlClaim
	if err := tx.Where("released_at IS NULL AND lease_until > ?", now).
		Where("((scope_kind = ? AND scope_ref IN ?) OR scope_kind <> ?)", string(ControlScopeDevice), refs, string(ControlScopeDevice)).
		Order("id").Find(&claims).Error; err != nil {
		return nil, err
	}
	var tokens []string
	for i := range claims {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c := &claims[i]
		if c.ScopeKind != string(ControlScopeGroupVersion) {
			continue
		}
		out.dynamicGroups = true
		out.groupClaims = append(out.groupClaims, c)
		if token, _, ok := parseControlGroupScopeRef(c.ScopeRef); ok {
			if !slices.Contains(out.groupScopes, c.ScopeRef) {
				out.groupScopes = append(out.groupScopes, c.ScopeRef)
			}
			if !slices.Contains(tokens, token) {
				tokens = append(tokens, token)
			}
		}
	}
	member := map[uint]map[string]bool{}
	materialized := map[string]bool{}
	if len(tokens) > 0 {
		var rows []EntityGroupMembership
		if err := tx.Select("entity_id", "group_token", "selector_version").
			Where("entity_type = ? AND entity_id IN ? AND group_token IN ?", string(entity.TypeDevice), keysOf(out.Devices), tokens).
			Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, r := range rows {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if member[r.EntityId] == nil {
				member[r.EntityId] = map[string]bool{}
			}
			member[r.EntityId][controlGroupScopeRef(r.GroupToken, r.SelectorVersion)] = true
		}
		resolved, err := controlMaterializedScopes(tx, tokens)
		if err != nil {
			return nil, err
		}
		materialized = resolved
	}
	for i := range claims {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c := &claims[i]
		switch ControlScopeKind(c.ScopeKind) {
		case ControlScopeDevice:
			if d := devicesByRef[c.ScopeRef]; d != nil {
				d.Claims = append(d.Claims, c)
			}
		case ControlScopeGroupVersion:
			// 🔴 A group version with no member rows is NOT thereby unresolved: a
			// materialized version nobody belongs to has none either. Only the reverse
			// index says whether the membership is there to be read.
			if !materialized[c.ScopeRef] {
				for _, d := range out.Devices {
					d.Unresolved = append(d.Unresolved, c)
				}
				continue
			}
			for id, d := range out.Devices {
				if member[id][c.ScopeRef] {
					d.Claims = append(d.Claims, c)
				}
			}
		default:
			// A scope kind this build cannot resolve: it may cover any device.
			for _, d := range out.Devices {
				d.Unresolved = append(d.Unresolved, c)
			}
		}
	}
	if controlCoverageReadHook != nil {
		controlCoverageReadHook(tx)
	}
	return out, nil
}

func keysOf(m map[uint]*ControlDeviceCoverage) []uint {
	out := make([]uint, 0, len(m))
	for id := range m {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

// controlMaterializedScopes returns which versions of the named groups have their membership
// materialized, keyed by scope reference. The reverse index is the enrollment marker
// (scopeMaterializedOnTx): a compiled selector always references at least one facet, so a
// materialized version always has rows there, whether or not any device is a member.
func controlMaterializedScopes(tx *gorm.DB, groupTokens []string) (map[string]bool, error) {
	var enrolled []EntityGroupFacetRef
	if err := tx.Model(&EntityGroupFacetRef{}).Distinct("group_token", "selector_version").
		Where("group_token IN ?", groupTokens).Find(&enrolled).Error; err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(enrolled))
	for _, e := range enrolled {
		out[controlGroupScopeRef(e.GroupToken, e.SelectorVersion)] = true
	}
	return out, nil
}

// ControlClaimScopeStates says, for each claim by token, whether its scope resolves now FOR THE
// CALLER: a device claim while its device exists, a group-version claim while that version's
// membership is materialized. A scope kind this build does not know is UNRESOLVED. It is a
// read, on the reader's lock-free transaction, and repairs nothing.
//
// 🔴 A claim stays visible to a member with limited access by the anchors stamped at placement,
// so such a member can still read a claim whose device has since left its part of the tenant.
// The state must not tell it that device still exists: the device is looked up under the
// caller's own scope, and one it cannot see is UNRESOLVED exactly as a deleted one. A group
// version is likewise RESOLVED for a limited member only while the group is one of its anchors.
func (api *Api) ControlClaimScopeStates(ctx context.Context, claims []ControlClaim) (map[string]ControlScopeState, error) {
	out := make(map[string]ControlScopeState, len(claims))
	if len(claims) == 0 {
		return out, nil
	}
	limited, _ := auth.ScopeFromContext(ctx)
	groupHidden := func(token string) bool {
		return limited.IsScoped() && !slices.Contains(limited.Anchors(), groupAnchor(token))
	}
	err := api.controlReadTx(ctx, func(tx *gorm.DB) error {
		var deviceIDs []uint
		var tokens []string
		for _, c := range claims {
			out[c.Token] = ControlScopeUnresolved
			switch ControlScopeKind(c.ScopeKind) {
			case ControlScopeDevice:
				// A reference that is not a row id names nothing and stays unresolved.
				if id, err := strconv.ParseUint(c.ScopeRef, 10, strconv.IntSize); err == nil {
					deviceIDs = append(deviceIDs, uint(id))
				}
			case ControlScopeGroupVersion:
				// A group that is not this caller's is never looked up, so its version stays
				// unresolved, as one that is gone.
				if token, _, ok := parseControlGroupScopeRef(c.ScopeRef); ok && !groupHidden(token) && !slices.Contains(tokens, token) {
					tokens = append(tokens, token)
				}
			}
		}
		devices := map[string]bool{}
		if len(deviceIDs) > 0 {
			// Under the caller's own context, inside the reader's transaction: the scope rule
			// decides which of the devices this caller is told exist.
			var visible []Device
			if err := tx.WithContext(ctx).Select("id").Where("id IN ?", deviceIDs).Find(&visible).Error; err != nil {
				return err
			}
			for _, d := range visible {
				devices[controlDeviceScopeRef(d.ID)] = true
			}
		}
		materialized := map[string]bool{}
		if len(tokens) > 0 {
			var err error
			if materialized, err = controlMaterializedScopes(tx, tokens); err != nil {
				return err
			}
		}
		for _, c := range claims {
			switch ControlScopeKind(c.ScopeKind) {
			case ControlScopeDevice:
				if devices[c.ScopeRef] {
					out[c.Token] = ControlScopeResolved
				}
			case ControlScopeGroupVersion:
				if materialized[c.ScopeRef] {
					out[c.Token] = ControlScopeResolved
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
