// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// The snapshots below are THIS migration's own shapes. They are not model.FleetTargetSnapshot*
// and must never be replaced by them: a migration's shapes are a point in time, and pointing one
// at a live model silently rewrites an already-applied migration whenever that model changes.
// The tenant column is inlined, and there is deliberately NO foreign key anywhere: a frozen
// target set must not block or cascade a device or group delete, and the member rows are deleted
// in chunks before their header, which a cascade would turn into one statement over the whole set.
//
// Integer columns are int32 (integer) and int64 (bigint) on purpose: gorm maps a bare Go int to
// bigint.

// fleetTargetSnapshotHeader is one frozen target set: which group, at which version, how far the
// walk has got and whether it finished.
type fleetTargetSnapshotHeader struct {
	ID        uint `gorm:"primarykey"`
	CreatedAt time.Time
	UpdatedAt time.Time
	TenantId  string `gorm:"not null;size:128;uniqueIndex:uix_fleet_target_snapshots_tenant_token,priority:1"`
	Token     string `gorm:"not null;size:128;uniqueIndex:uix_fleet_target_snapshots_tenant_token,priority:2"`

	// The group the set was walked from. The row id is what the walk reads; the token is what
	// the snapshot answers with after the group is gone.
	GroupId    int64  `gorm:"not null;type:bigint"`
	GroupToken string `gorm:"not null;size:128"`
	// RequestedVersion is the version the caller pinned, NULL when it asked for the published
	// one. GroupVersion is the version the walk reads, NULL for a static group.
	RequestedVersion sql.NullInt32
	GroupVersion     sql.NullInt32

	// ScopeAnchors is who, among members limited to part of the tenant, may read the header.
	ScopeAnchors string `gorm:"type:text[]"` // a text[] in the database; the snapshot only names its type

	// WalkCursor is the row id of the last device walked; DeviceCount is how many members are
	// stored. Both move only in the transaction that stores a chunk of members.
	WalkCursor  int64 `gorm:"not null;type:bigint;default:0"`
	DeviceCount int32 `gorm:"not null;default:0"`
	// CompletedAt is set by the transaction that stores the last chunk, and by nothing else.
	CompletedAt sql.NullTime
	ExpiresAt   time.Time `gorm:"not null;index:idx_fleet_target_snapshots_expires"`

	CreatedBy string `gorm:"not null;size:320;default:''"`
}

// TableName names the table; the area's search_path supplies the schema.
func (fleetTargetSnapshotHeader) TableName() string { return "fleet_target_snapshots" }

// fleetTargetSnapshotMember is one device of a frozen target set, with the identity it had when
// it was walked: the device's row id, its incarnation and its token. The token alone is not an
// identity, because replacement hardware can be registered under a token a deleted device held.
type fleetTargetSnapshotMember struct {
	SnapshotId int64  `gorm:"primaryKey;autoIncrement:false;type:bigint;uniqueIndex:uix_fleet_target_snapshot_members_device,priority:1"`
	Ordinal    int32  `gorm:"primaryKey;autoIncrement:false"`
	TenantId   string `gorm:"not null;size:128;index:idx_fleet_target_snapshot_members_tenant"`

	DeviceId          int64  `gorm:"not null;type:bigint;uniqueIndex:uix_fleet_target_snapshot_members_device,priority:2"`
	DeviceIncarnation int64  `gorm:"not null;type:bigint"`
	DeviceToken       string `gorm:"not null;size:128"`
}

// TableName names the table; the area's search_path supplies the schema.
func (fleetTargetSnapshotMember) TableName() string { return "fleet_target_snapshot_members" }

// NewFleetTargetSnapshotsSchema creates the two tables of a frozen target set: the header and its
// members. Nothing reads them but the snapshot API, and no previous-release pod knows them.
//
// # Re-runnability
//
// Migrations run with UseTransaction:false and replay from the top after a failure. Both tables
// are AutoMigrate, which creates what is missing (a table, a column, an index named in a tag) and
// leaves what is present alone, so a replay after any partial failure completes the schema.
//
// # Tenant purge
//
// Both tables carry tenant_id, so the catalog-driven tenant purge classifies each directly. There
// is no foreign key between them, which leaves the purge ordering free.
func NewFleetTargetSnapshotsSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270106120000",
		Migrate: func(tx *gorm.DB) error {
			return tx.AutoMigrate(&fleetTargetSnapshotHeader{}, &fleetTargetSnapshotMember{})
		},
		// A snapshot is derived from the groups and expires on its own, so dropping the tables
		// loses nothing that cannot be walked again. Re-runnable in this direction too.
		Rollback: func(tx *gorm.DB) error {
			return tx.Migrator().DropTable(&fleetTargetSnapshotMember{}, &fleetTargetSnapshotHeader{})
		},
	}
}
