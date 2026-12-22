// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/datatypes"
)

// ControlScopeKind is what a claim's scope names. The set is closed in code, not by a CHECK.
type ControlScopeKind string

const (
	// ControlScopeDevice is one device. Its scope_ref is the device's row id in decimal, never
	// its token: a device token can be issued again after a delete, and a claim on the device
	// that was deleted must not cover the device that took its name.
	ControlScopeDevice ControlScopeKind = "DEVICE"
	// ControlScopeGroupVersion is one published version of a dynamic group of devices. Its
	// scope_ref is "<group token>@<version>"; a group token is retired with its group, so the
	// reference can never come to name another group.
	ControlScopeGroupVersion ControlScopeKind = "GROUP_VERSION"
)

// ControlHolderPrincipal is the only holder kind this build places: a person, named by the
// writer reference their own sign-in records ("principal:<sign-in name>").
const ControlHolderPrincipal = "PRINCIPAL"

// Why a claim stopped being live before its lease ran out, or was found lapsed.
const (
	ControlReleaseReleased = "RELEASED"
	ControlReleaseExpired  = "EXPIRED"
)

// ControlClaim is one control claim: this holder owns these points on this scope, at this
// class, until this time. It is stored per SCOPE and resolved to a device only when an effect
// is judged. The only claim this build places is a control hold (purpose HOLD, class MANUAL,
// a person as holder).
//
// 🔴 A CLAIM RECORDS; IT DOES NOT REFUSE. Nothing in this build reads this table to stop,
// delay or re-route an effect (control.Enforced is a constant false).
//
// A claim is LIVE while it is unreleased and its lease has not run out on the database's
// clock. Expiry is passive: a lapsed claim stops being live the instant its lease passes,
// with no write, and is only later marked EXPIRED (SweepExpiredControlClaims).
//
// The row is never deleted and its identifying columns never change, so the audit journal's
// entries for it stay readable. ScopeAnchors is stamped at placement and decides which members
// with limited access can see the claim (ScopedBy).
type ControlClaim struct {
	ID       uint   `gorm:"primarykey"`
	TenantId string `gorm:"not null;size:128;uniqueIndex:uix_control_claims_tenant_token,priority:1;index:idx_control_claims_live_scope,priority:1,where:released_at IS NULL"`
	Token    string `gorm:"not null;size:128;uniqueIndex:uix_control_claims_tenant_token,priority:2"`

	HolderKind string `gorm:"not null;size:16"`
	HolderRef  string `gorm:"not null;size:512"`
	Purpose    string `gorm:"not null;size:16"`
	Class      string `gorm:"not null;size:16"`

	ScopeKind string         `gorm:"not null;size:16;index:idx_control_claims_live_scope,priority:2"`
	ScopeRef  string         `gorm:"not null;size:160;index:idx_control_claims_live_scope,priority:3"`
	Points    datatypes.JSON `gorm:"type:jsonb;not null"`
	Reason    string         `gorm:"not null;type:text"`

	AcquiredAt time.Time `gorm:"not null"`
	// LeaseUntil is when the claim stops being live unless renewed; MaxUntil is the latest a
	// renewal may move it to. Both are judged on the database's clock.
	LeaseUntil time.Time `gorm:"not null"`
	MaxUntil   time.Time `gorm:"not null"`
	// AcquiredGeneration is the tenant's claim generation the placement moved the head to. It
	// orders claims of equal class: the earlier acquisition wins.
	AcquiredGeneration int64 `gorm:"not null"`

	ReleasedAt         sql.NullTime
	ReleasedBy         sql.NullString `gorm:"size:320"`
	ReleaseReason      sql.NullString `gorm:"size:16"`
	ReleasedGeneration sql.NullInt64

	ScopeAnchors rdb.Anchors `gorm:"type:text[]"`
	CreatedBy    string      `gorm:"not null;size:320"`
}

func (ControlClaim) TableName() string { return "control_claims" }

// DefaultOrder implements rdb.Sortable: newest acquisition first, the id for a stable page.
func (ControlClaim) DefaultOrder() string {
	return "control_claims.acquired_generation DESC, control_claims.id DESC"
}

// AuditLabel names the claim in the audit journal by its token.
func (c ControlClaim) AuditLabel() string { return c.Token }

// ScopedBy: a member whose access is limited to part of the tenant reads, places, renews and
// releases the claims whose scope it could see when they were placed, by the anchors stamped
// then. A placement outside its scope is refused by the scope callback, as is any update that
// would rewrite the stamp.
func (ControlClaim) ScopedBy() rdb.ScopeRule {
	return rdb.AnchorColumn("scope_anchors", rdb.AllowScopedCreate, rdb.AllowScopedUpdate)
}

// LiveAt reports whether the claim is live at now, which must be the database's clock.
func (c ControlClaim) LiveAt(now time.Time) bool {
	return !c.ReleasedAt.Valid && c.LeaseUntil.After(now)
}

// PointPatterns decodes the stored points. A stored document this build cannot read is an
// error, never an empty set: an empty set would cover nothing and read as "not held".
func (c *ControlClaim) PointPatterns() ([]control.Point, error) {
	var stored []controlPointDoc
	if err := json.Unmarshal(c.Points, &stored); err != nil {
		return nil, fmt.Errorf("control claim %q: unreadable points: %w", c.Token, err)
	}
	if len(stored) == 0 {
		return nil, fmt.Errorf("control claim %q: no points", c.Token)
	}
	out := make([]control.Point, 0, len(stored))
	for _, p := range stored {
		point := control.Point{Kind: control.PointPattern(p.Kind), Name: p.Name}
		if err := point.Validate(); err != nil {
			return nil, fmt.Errorf("control claim %q: %w", c.Token, err)
		}
		out = append(out, point)
	}
	return out, nil
}

// Covers reports whether the claim's points include the effect key. Unreadable points are an
// error: the caller records the admission as unavailable rather than as not covered.
func (c *ControlClaim) Covers(key string) (bool, error) {
	points, err := c.PointPatterns()
	if err != nil {
		return false, err
	}
	for _, p := range points {
		if p.Matches(key) {
			return true, nil
		}
	}
	return false, nil
}

// Claim is the arbitration value of this row for core/control: the holder is the stored writer
// reference, in the same namespace as an effect's stamp. A stored class or purpose this build
// does not know is passed through unchanged, and control.Admit fails closed on it.
func (c *ControlClaim) Claim() control.Claim {
	return control.Claim{
		Token:              c.Token,
		Holder:             c.HolderRef,
		Purpose:            control.Purpose(c.Purpose),
		Class:              control.Class(c.Class),
		LeaseUntil:         c.LeaseUntil,
		AcquiredGeneration: c.AcquiredGeneration,
	}
}

// controlPointDoc is the stored form of one point pattern.
type controlPointDoc struct {
	Kind string `json:"kind"`
	Name string `json:"name,omitempty"`
}

// controlDeviceScopeRef is a DEVICE claim's scope_ref.
func controlDeviceScopeRef(deviceID uint) string { return strconv.FormatUint(uint64(deviceID), 10) }

// controlGroupScopeRef is a GROUP_VERSION claim's scope_ref.
func controlGroupScopeRef(groupToken string, version int32) string {
	return groupToken + "@" + strconv.FormatInt(int64(version), 10)
}

// ControlClaimHead is a tenant's claim generation: one row per tenant, created by the tenant's
// first claim change and moved by every later one. A tenant with no row has never held a claim.
//
// A reader that caches the tenant's claims validates the cache against Generation. A lease
// running out moves nothing, so such a reader still checks each lease against the clock.
//
// RequiredProtocol is the lowest admission protocol a reader must speak to judge this tenant's
// claims. This build writes controlClaimProtocol and never lowers a stored value.
type ControlClaimHead struct {
	TenantId               string `gorm:"primaryKey;size:128;index:idx_control_claim_heads_pending,where:published_generation < generation OR published_coverage_epoch < coverage_epoch"`
	Generation             int64  `gorm:"not null"`
	RequiredProtocol       int32  `gorm:"not null"`
	CoverageEpoch          int64  `gorm:"not null;default:0"`
	PublishedGeneration    int64  `gorm:"not null;default:0"`
	PublishedCoverageEpoch int64  `gorm:"not null;default:0"`
	UpdatedAt              time.Time
}

func (ControlClaimHead) TableName() string { return "control_claim_heads" }

// AuditExempt: the head is a counter moved by every claim change; the change itself is the
// audited record.
func (ControlClaimHead) AuditExempt() bool { return true }

// ControlClaimEvent is aggregated admission evidence: how many effects of one path and class
// met one outcome against one claim in one hour. ClaimToken is empty for an outcome no claim
// decided. It is a lower bound: a replica that stops before it flushes loses what it buffered.
type ControlClaimEvent struct {
	ID         uint      `gorm:"primarykey"`
	TenantId   string    `gorm:"not null;size:128;uniqueIndex:uix_control_claim_events_bucket,priority:1"`
	ClaimToken string    `gorm:"not null;size:128;default:'';uniqueIndex:uix_control_claim_events_bucket,priority:2"`
	Path       string    `gorm:"not null;size:32;uniqueIndex:uix_control_claim_events_bucket,priority:3"`
	Class      string    `gorm:"not null;size:16;uniqueIndex:uix_control_claim_events_bucket,priority:4"`
	Outcome    string    `gorm:"not null;size:24;uniqueIndex:uix_control_claim_events_bucket,priority:5"`
	BucketHour time.Time `gorm:"not null;uniqueIndex:uix_control_claim_events_bucket,priority:6"`
	Effects    int64     `gorm:"not null"`
	UpdatedAt  time.Time
}

func (ControlClaimEvent) TableName() string { return "control_claim_events" }

// AuditExempt: the rows are counts of effects, each of which is recorded where it was made.
// Journaling every increment would write one audit row per counted effect.
func (ControlClaimEvent) AuditExempt() bool { return true }
