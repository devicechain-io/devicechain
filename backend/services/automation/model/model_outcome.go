// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
)

type outcomeRuntime struct {
	TenantId   string    `gorm:"primaryKey;size:128;not null"`
	ClaimGen   int64     `gorm:"not null"`
	ClaimUntil time.Time `gorm:"not null"`
	DueAt      time.Time `gorm:"not null"`
	State      string    `gorm:"type:text;not null"`
}

func (outcomeRuntime) TableName() string { return "outcome_runtime" }
func (outcomeRuntime) AuditExempt() bool { return true }

// OutcomeVersion freezes the strict outcome document, including the device,
// profile, setting, timing and movement limits. A token names a separate
// version stream from v1. The migration owns the tenant-first composite keys.
type OutcomeVersion struct {
	rdb.TenantScoped
	Token         string    `gorm:"size:128;not null"`
	Version       int32     `gorm:"not null"`
	Spec          string    `gorm:"type:text;not null"`
	SpecDigest    string    `gorm:"size:71;not null"`
	CompilerBuild string    `gorm:"size:64;not null"`
	PublishedBy   string    `gorm:"size:320;not null"`
	PublishedAt   time.Time `gorm:"not null"`
}

// OutcomeDecision records one shadow evaluation. Evidence holds the exact
// replay inputs, including incarnation, baseline, samples and post history.
// The digest binds tenant, publication, inputs, clock and result.
type OutcomeDecision struct {
	rdb.TenantScoped
	Digest      string    `gorm:"size:71;not null"`
	Token       string    `gorm:"size:128;not null"`
	Version     int32     `gorm:"not null"`
	EvaluatedAt time.Time `gorm:"not null"`
	Evidence    string    `gorm:"type:text;not null"`
	Action      string    `gorm:"size:16;not null"`
	Next        *int64
	Reason      string `gorm:"size:64;not null"`
}

// OutcomeApproval mirrors the promotion review record. Evidence binds the
// frozen publication and shadow history to the review digest. DecisionDigest
// pins the supporting journal entry until this review is revoked.
type OutcomeApproval struct {
	rdb.TenantScoped
	Digest         string `gorm:"size:71;not null"`
	DecisionDigest string `gorm:"size:71;not null"`
	Evidence       string `gorm:"type:text;not null"`
	Reviews        string `gorm:"type:text;not null"`
	RevokedAt      *time.Time
	RevokedBy      *string `gorm:"size:320"`
}

// The shadow journal is itself evidence. Retention must also bound audit growth.
func (OutcomeDecision) AuditExempt() bool { return true }

func (v OutcomeVersion) AuditLabel() string  { return v.Token }
func (a OutcomeApproval) AuditLabel() string { return a.Digest }
