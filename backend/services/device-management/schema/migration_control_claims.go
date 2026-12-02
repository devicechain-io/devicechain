// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"
	"errors"
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// The three snapshots below are THIS migration's own shapes. They are not model.ControlClaim*,
// not core/control types and not core/rdb mixins, and they must never be replaced by any of
// them: a migration's shapes are a point in time, and pointing one at a live model silently
// rewrites an already-applied migration whenever that model changes, which breaks FRESH
// installs while every existing database applies cleanly and looks healthy.
// TestControlClaimsMigrationOwnsItsShapes reads this file and refuses anything else.
//
// The vocabulary columns (holder_kind, purpose, class, scope_kind, release_reason, outcome) are
// plain varchars with NO CHECK on purpose: a later release adds values, and widening a CHECK
// races the pods of the release before it. The vocabulary is refused in code instead.
//
// There is no foreign key, no trigger, no function and no seed. A claim names its scope by
// value (scope_ref), so a previous-release pod can still delete a device or a group a claim
// names; the claim then no longer resolves, which a reader reports rather than hides.

// controlClaimSnapshot is one claim: this holder owns these points on this scope, at this
// class, until this time. It is stored per SCOPE, never per device.
type controlClaimSnapshot struct {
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

	AcquiredAt         time.Time `gorm:"not null"`
	LeaseUntil         time.Time `gorm:"not null"`
	MaxUntil           time.Time `gorm:"not null"`
	AcquiredGeneration int64     `gorm:"not null"`

	ReleasedAt         sql.NullTime
	ReleasedBy         sql.NullString `gorm:"size:320"`
	ReleaseReason      sql.NullString `gorm:"size:16"`
	ReleasedGeneration sql.NullInt64

	ScopeAnchors string `gorm:"type:text[]"` // a text[] in the database; the snapshot only names its type
	CreatedBy    string `gorm:"not null;size:320"`
}

func (controlClaimSnapshot) TableName() string { return "control_claims" }

// controlClaimHeadSnapshot is the tenant's claim generation: one row per tenant, created by the
// tenant's first claim change. A tenant with no row has never held a claim.
type controlClaimHeadSnapshot struct {
	TenantId         string `gorm:"primaryKey;size:128"`
	Generation       int64  `gorm:"not null"`
	RequiredProtocol int32  `gorm:"not null"`
	UpdatedAt        time.Time
}

func (controlClaimHeadSnapshot) TableName() string { return "control_claim_heads" }

// controlClaimEventSnapshot is aggregated admission evidence: how many effects of one path and
// class met one outcome against one claim in one hour. claim_token is empty for an outcome
// no claim decided.
type controlClaimEventSnapshot struct {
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

func (controlClaimEventSnapshot) TableName() string { return "control_claim_events" }

// NewControlClaimsSchema adds the control-claim store: the claims, the per-tenant generation
// head and the aggregated admission evidence. Nothing reads these tables to refuse an effect.
//
// It only creates: three tables and their indexes, each skipped when it already exists, so the
// migration is re-runnable after a partial first pass (migrations run with
// UseTransaction:false and replay from the top after a failure). No existing table is touched,
// so a pod of the previous release neither sees nor needs any of it.
func NewControlClaimsSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270107120000",
		Migrate: func(tx *gorm.DB) error {
			return tx.AutoMigrate(&controlClaimSnapshot{}, &controlClaimHeadSnapshot{}, &controlClaimEventSnapshot{})
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("the control claim tables cannot be rolled back during a rolling upgrade")
		},
	}
}
