// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import "time"

// DiagnosticRequest records a crash offer or a log grant. A grant can precede
// the device's declaration of content. CurrentAttemptID fences publication.
type DiagnosticRequest struct {
	TenantId         string    `gorm:"primaryKey;not null;size:128"`
	TenantEpoch      time.Time `gorm:"not null"`
	DeviceID         uint      `gorm:"not null"`
	UnitGeneration   uint      `gorm:"not null"`
	RequestID        string    `gorm:"primaryKey;not null;size:128"`
	RetryID          string    `gorm:"not null;size:128"`
	Kind             string    `gorm:"not null;size:32"`
	Status           string    `gorm:"not null;size:32"`
	CreatedAt        time.Time `gorm:"not null"`
	ExpiresAt        time.Time `gorm:"not null"`
	RequestedBy      *string   `gorm:"size:320"`
	CommandToken     *string   `gorm:"size:128;check:chk_diagnostic_request,command_token <> ''"`
	SHA256           *string   `gorm:"column:sha256;size:64"`
	CurrentAttemptID *string   `gorm:"size:128"`
	CommandID        *uint
	SizeBytes        *int64
	AcceptedAt       *time.Time
}

// DiagnosticAttempt owns one upload lease and its exact storage references.
// SecretName names a tenant secret. A retry gets a fresh attempt and object.
type DiagnosticAttempt struct {
	TenantId       string    `gorm:"primaryKey;not null;size:128"`
	TenantEpoch    time.Time `gorm:"not null"`
	DeviceID       uint      `gorm:"not null"`
	UnitGeneration uint      `gorm:"not null"`
	AttemptID      string    `gorm:"primaryKey;not null;size:128"`
	RequestID      string    `gorm:"not null;size:128"`
	CredentialID   uint      `gorm:"not null"`
	CreatedAt      time.Time `gorm:"not null"`
	ObjectRef      string    `gorm:"not null;type:text"`
	SecretName     string    `gorm:"not null;size:256"`
	ChargedBytes   int64     `gorm:"not null;check:chk_diagnostic_attempt,charged_bytes >= 0"`
	LeaseUntil     *time.Time
}

// DiagnosticQuota is the per-tenant admission lock. Charges include ciphertext
// overhead and objects still awaiting deletion.
type DiagnosticQuota struct {
	TenantId     string    `gorm:"primaryKey;not null;size:128"`
	TenantEpoch  time.Time `gorm:"not null"`
	ChargedFiles int64     `gorm:"not null;check:chk_diagnostic_quota,charged_files >= 0 AND charged_bytes >= 0"`
	ChargedBytes int64     `gorm:"not null"`
}

func (DiagnosticQuota) TableName() string { return "diagnostic_quotas" }

// DiagnosticDeletion survives removal of the device, request and secret.
// Keep the exact reference and charge until deletion is confirmed.
type DiagnosticDeletion struct {
	TenantId      string    `gorm:"primaryKey;not null;size:128"`
	TenantEpoch   time.Time `gorm:"not null"`
	AttemptID     string    `gorm:"primaryKey;not null;size:128"`
	ObjectRef     string    `gorm:"not null;type:text"`
	ChargedBytes  int64     `gorm:"not null;check:chk_diagnostic_deletion,charged_bytes >= 0"`
	NextAttemptAt time.Time `gorm:"not null"`
	LeaseUntil    *time.Time
}

func (DiagnosticQuota) AuditExempt() bool    { return true }
func (DiagnosticAttempt) AuditExempt() bool  { return true }
func (DiagnosticDeletion) AuditExempt() bool { return true }

func (r DiagnosticRequest) AuditLabel() string { return r.RequestID }
