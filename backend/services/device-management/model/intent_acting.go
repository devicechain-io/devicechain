// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"time"
)

// IntentExecutionPolicy is the tenant's own switch. No row reads as off.
type IntentExecutionPolicy struct {
	TenantId  string    `gorm:"primaryKey;size:128;not null"`
	Enabled   bool      `gorm:"not null"`
	ChangedAt time.Time `gorm:"not null"`
	ChangedBy string    `gorm:"size:320;not null"`
}

func (IntentExecutionPolicy) TableName() string { return "intent_execution_policies" }

// IntentTerms are what people reviewed, and what a permit lets happen: this publication, this value,
// these devices, under this approval.
type IntentTerms struct {
	IntentToken    string    `gorm:"size:128;not null"`
	IntentId       int64     `gorm:"not null"`
	Version        int32     `gorm:"not null"`
	Epoch          int64     `gorm:"not null"`
	CompilerBuild  string    `gorm:"size:64;not null"`
	Spec           string    `gorm:"type:text;not null"`
	SpecDigest     string    `gorm:"size:71;not null"`
	ApprovalDigest string    `gorm:"size:71;not null"`
	ApprovalRound  int32     `gorm:"not null"`
	Reviewers      string    `gorm:"type:text;not null"` // sign-in names with the identity incarnation that voted
	TermsDigest    string    `gorm:"size:71;not null"`
	DeviceCount    int32     `gorm:"not null"`
	ExpiresAt      time.Time `gorm:"not null"`
	OfferedAt      time.Time `gorm:"not null"`
}

// IntentOffer is terms that wait for a person to start them. It permits nothing.
type IntentOffer struct {
	TenantId string `gorm:"primaryKey;size:128;not null"`
	Token    string `gorm:"primaryKey;size:128;not null"`
	IntentTerms
	Reviewed string `gorm:"type:text;not null"` // the reviewed devices, id and token, ascending
}

func (IntentOffer) TableName() string    { return "intent_offers" }
func (o IntentOffer) AuditLabel() string { return o.Token }

// IntentPermit is one person's decision to let one approval act. Every bulk change of the intent, and
// each of its lines, names the permit it runs under, and the statement that marks a line posted requires
// that permit to be open and to hold the line's device. A permit is never reopened and an approval
// never opens a second one.
type IntentPermit struct {
	ID       uint   `gorm:"primarykey"`
	TenantId string `gorm:"size:128;not null"`
	IntentTerms
	DailyLimit     int64     `gorm:"not null"`
	StartedBy      string    `gorm:"size:320;not null"`
	StartedSession string    `gorm:"size:128;not null"`
	StartedAt      time.Time `gorm:"not null"`
	// LeaseUntil is null until the approval was first confirmed after the start.
	LeaseUntil *time.Time

	LastWaveAt    *time.Time
	LastWaveToken string `gorm:"size:128;not null;default:''"`
	// LastCode is why the latest request for a wave made none, or empty when it made one.
	LastCode string `gorm:"size:64;not null;default:''"`

	ClosedAt *time.Time
	StopCode string `gorm:"size:64;not null;default:''"`
	ClosedBy string `gorm:"size:320;not null;default:''"`
}

func (IntentPermit) TableName() string    { return "intent_permits" }
func (p IntentPermit) AuditLabel() string { return p.IntentToken }

// intentPermitRuntime is the part of a permit that changes every minute and decides nothing new, so it
// is not journaled.
type intentPermitRuntime struct {
	ID         uint
	TenantId   string
	LeaseUntil *time.Time
	LastCode   string
}

func (intentPermitRuntime) TableName() string { return "intent_permits" }
func (intentPermitRuntime) AuditExempt() bool { return true }

// IntentPermitDevice is one reviewed device of an open permit. Closing the permit deletes them.
type IntentPermitDevice struct {
	TenantId    string `gorm:"primaryKey;size:128;not null"`
	PermitId    int64  `gorm:"primaryKey;autoIncrement:false"`
	DeviceId    int64  `gorm:"primaryKey;autoIncrement:false"`
	Incarnation int64  `gorm:"not null"`
	Token       string `gorm:"size:128;not null"`
}

func (IntentPermitDevice) TableName() string { return "intent_permit_devices" }
func (IntentPermitDevice) AuditExempt() bool { return true }
