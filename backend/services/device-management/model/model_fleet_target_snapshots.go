// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
)

// A fleet target snapshot is a FROZEN set of devices: the members of one device group as they
// were walked, stored once so that everything which acts on or counts the set afterwards reads
// the same devices. Its DDL is the appended migration schema.NewFleetTargetSnapshotsSchema, which
// declares its own literal copy of both shapes below; TestFleetTargetSnapshotModelsMatchTheMigration
// keeps the two in step, and a change to a model is a new appended migration, never an edit of
// that one.
//
// There is deliberately no foreign key: a frozen set must not block or cascade a device or group
// delete. A device deleted after it was walked stays in the set with the identity it had, which is
// what lets a reader tell "this device" from replacement hardware registered under its token.

// FleetTargetSnapshot is the header of one frozen target set.
type FleetTargetSnapshot struct {
	ID        uint `gorm:"primarykey"`
	CreatedAt time.Time
	UpdatedAt time.Time
	TenantId  string `gorm:"not null;size:128;uniqueIndex:uix_fleet_target_snapshots_tenant_token,priority:1"`
	Token     string `gorm:"not null;size:128;uniqueIndex:uix_fleet_target_snapshots_tenant_token,priority:2"`

	// GroupId is the row the walk reads; GroupToken is what the snapshot answers with, also
	// after the group is deleted.
	GroupId    int64  `gorm:"not null;type:bigint"`
	GroupToken string `gorm:"not null;size:128"`
	// RequestedVersion is the version the caller pinned, NULL when it asked for the published
	// one: it is what a repeated create is compared on. GroupVersion is the version the walk
	// reads, NULL for a static group.
	RequestedVersion sql.NullInt32
	GroupVersion     sql.NullInt32

	// ScopeAnchors is the one anchor "group:<token>" of the group the set was walked from. A
	// member limited to part of the tenant reads the header only while its scope names that
	// group, the same test that lets it read the group's own record.
	ScopeAnchors rdb.Anchors `gorm:"type:text[]"`

	// WalkCursor is the row id of the last device walked and DeviceCount the number of members
	// stored. Both are read and written only inside the transaction that stores a chunk, under
	// the header's row lock, so two walkers of one snapshot can never store the same device
	// twice or skip one.
	WalkCursor  int64 `gorm:"not null;type:bigint;default:0"`
	DeviceCount int32 `gorm:"not null;default:0"`
	// CompletedAt is set by the transaction that stores the LAST chunk, and by nothing else.
	// Until then the snapshot is not a target set: its members are refused to every reader.
	CompletedAt sql.NullTime
	// ExpiresAt never moves later. Past it the snapshot reads as absent, a walker stops, and
	// the sweep deletes it.
	ExpiresAt time.Time `gorm:"not null;index:idx_fleet_target_snapshots_expires"`

	CreatedBy string `gorm:"not null;size:320;default:''"`
}

func (FleetTargetSnapshot) TableName() string { return "fleet_target_snapshots" }

// Complete reports whether the whole walk finished.
func (s *FleetTargetSnapshot) Complete() bool { return s != nil && s.CompletedAt.Valid }

// AuditExempt: a snapshot is derived from the groups, rewritten once per chunk while it is walked
// and deleted a day later. Journalling each of those writes would record no decision anyone made.
func (FleetTargetSnapshot) AuditExempt() bool { return true }

// ScopedBy: a member limited to a group reads the snapshots walked from that group, and no other.
// The members it then reads are filtered again, by the devices it can see NOW (see
// FleetTargetSnapshotMembers), so the header opens nothing by itself.
func (FleetTargetSnapshot) ScopedBy() rdb.ScopeRule { return rdb.AnchorColumn("scope_anchors") }

// FleetTargetSnapshotMember is one device of a frozen target set, with the identity it had when it
// was walked.
//
// 🔴 THE IDENTITY IS (DeviceId, DeviceIncarnation, DeviceToken), NEVER THE TOKEN ALONE. A token is
// free again once its device is deleted, and replacement hardware registered under it is a
// different device. DeviceId is this service's row; DeviceIncarnation is the number every other
// area knows that row by (the ownership facts carry it), stored beside the id so a reader in
// another area joins on what it holds without knowing how this service derives it.
//
// It declares no scope rule on purpose: a scoped read of this table is refused by the store. A
// scoped caller's page is read through the Device model instead, whose own rule decides.
type FleetTargetSnapshotMember struct {
	SnapshotId int64  `gorm:"primaryKey;autoIncrement:false;type:bigint;uniqueIndex:uix_fleet_target_snapshot_members_device,priority:1"`
	Ordinal    int32  `gorm:"primaryKey;autoIncrement:false"`
	TenantId   string `gorm:"not null;size:128;index:idx_fleet_target_snapshot_members_tenant"`

	DeviceId          int64  `gorm:"not null;type:bigint;uniqueIndex:uix_fleet_target_snapshot_members_device,priority:2"`
	DeviceIncarnation int64  `gorm:"not null;type:bigint"`
	DeviceToken       string `gorm:"not null;size:128"`
}

func (FleetTargetSnapshotMember) TableName() string { return "fleet_target_snapshot_members" }

// AuditExempt: one row per device per snapshot, written in bulk and never changed.
func (FleetTargetSnapshotMember) AuditExempt() bool { return true }
