// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"time"
)

// What became of one text message. A send is stored as SENDING before the provider is called, so a
// pod that dies meanwhile leaves the row behind and nobody sends that text again.
const (
	SMSSending  = "SENDING"
	SMSAccepted = "ACCEPTED"
	SMSRefused  = "REFUSED"
	// SMSUnknown is a text the provider may or may not have taken. It is final: a text that is
	// missing, and visible as unknown, is better than one sent twice.
	SMSUnknown = "UNKNOWN"
	// SMSCapped is a text the tenant's daily limit left no room for. It is stored so that the same
	// step, tried again tomorrow, is not sent then.
	SMSCapped = "CAPPED"
)

// SMSSend is one step of one alarm through one SMS channel: at most one text, ever. Rows are kept
// until the tenant is erased, because the row is what stops a later replay. It names the channel,
// never the number.
type SMSSend struct {
	ID       uint   `gorm:"primarykey"`
	TenantId string `gorm:"not null;size:128;uniqueIndex:uix_sms_sends_step,priority:1"`
	// ChannelID is never reused, not even by a tenant created again under the same token.
	ChannelID  uint   `gorm:"not null;uniqueIndex:uix_sms_sends_step,priority:2"`
	AlarmToken string `gorm:"not null;size:128;uniqueIndex:uix_sms_sends_step,priority:3"`
	// CycleUs is when the alarm's cycle was raised, in microseconds: an alarm keeps its token when
	// it is raised again.
	CycleUs int64  `gorm:"not null;uniqueIndex:uix_sms_sends_step,priority:4"`
	Step    string `gorm:"not null;size:16;uniqueIndex:uix_sms_sends_step,priority:5"`
	// StepRef tells steps of one kind apart: the time of a raise or an escalation, a reminder's tier.
	StepRef    int64     `gorm:"not null;uniqueIndex:uix_sms_sends_step,priority:6"`
	ReservedAt time.Time `gorm:"not null"`
	Status     string    `gorm:"not null;size:16"`
	Reason     *string   `gorm:"size:32"`
	SettledAt  sql.NullTime
}

// TableName keeps the acronym in one piece.
func (SMSSend) TableName() string { return "sms_sends" }

// AuditExempt: the row is itself the record of what the service did, and no person's change.
func (SMSSend) AuditExempt() bool { return true }

// SMSDaily is what a tenant has used of its limit on one UTC day.
type SMSDaily struct {
	TenantId string `gorm:"primaryKey;size:128"`
	// Day is YYYY-MM-DD in UTC.
	Day string `gorm:"primaryKey;size:10"`
	// Ceiling is the limit in force that day. It may fall during the day and never rises.
	Ceiling int64 `gorm:"not null"`
	Used    int64 `gorm:"not null"`
}

func (SMSDaily) TableName() string { return "sms_daily" }

func (SMSDaily) AuditExempt() bool { return true }
