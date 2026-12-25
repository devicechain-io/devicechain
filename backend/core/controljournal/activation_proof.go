// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"crypto/sha256"
	"math"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
)

const (
	UserManagement   = "user-management"
	UpdateManagement = "update-management"
	StoreSubject     = "store"
)

// ActivationBinding identifies one operation across the four databases.
// Incarnation is the UM tenant row ID. ErasureEpoch is the owner's completed
// purge time in Unix microseconds (zero initially, nil only at UM). Both
// placement coordinates may legitimately be zero. Migrations own snapshots.
type ActivationBinding struct {
	TenantId       string `gorm:"primaryKey"`
	Incarnation    uint   `gorm:"primaryKey;autoIncrement:false"`
	PlacementGroup int32
	PlacementEpoch int64
	ErasureEpoch   *int64
	Epoch          int64 `gorm:"primaryKey;autoIncrement:false"`
	Revision       int64
	RequestID      string
	Target         control.Mode
}

// ActivationProof pins the census for every receipt in this operation's
// round. A changed census requires a fresh round, preserving the old rows.
type ActivationProof struct {
	ActivationBinding
	ProofRound int64 `gorm:"primaryKey;autoIncrement:false"`
	CensusHash []byte
}

type ReceiptKind string

const (
	ReceiptCreationClean ReceiptKind = "CREATION_CLEAN"
	ReceiptCensus        ReceiptKind = "CENSUS"
	ReceiptStaged        ReceiptKind = "STAGED"
	ReceiptWritersIdle   ReceiptKind = "WRITERS_IDLE"
	ReceiptGrantsClear   ReceiptKind = "GRANTS_CLEAR"
	ReceiptHandoffsClear ReceiptKind = "HANDOFFS_CLEAR"
	ReceiptIssuerIdle    ReceiptKind = "ISSUER_IDLE"
	ReceiptAck           ReceiptKind = "ACK"
	ReceiptRelease       ReceiptKind = "RELEASE"
	ReceiptAbort         ReceiptKind = "ABORT"
	ReceiptAborted       ReceiptKind = "ABORTED"
	ReceiptReleased      ReceiptKind = "RELEASED"
)

// ActivationReceipt carries the signed envelope, excluding UM's local
// insertion time and derived evidence digest. Subject identifies a process key for handoffs,
// a pod UID for issuers, and the store for all other receipts.
type ActivationReceipt struct {
	ActivationProof
	Owner      string      `gorm:"primaryKey"`
	Kind       ReceiptKind `gorm:"primaryKey"`
	Subject    string      `gorm:"primaryKey"`
	Evidence   []byte
	ObservedAt time.Time
	ValidUntil *time.Time
}

// ValidShape checks the storage contract only. The coordinator must still
// authenticate the envelope, verify freshness and authorize each barrier.
func (r ActivationReceipt) ValidShape() bool {
	return r.validSlot() && ((r.Kind != ReceiptAborted && r.Kind != ReceiptAbort) || r.ValidUntil == nil) && len(r.Evidence) > 0 && len(r.Evidence) <= maxActivationEvidence &&
		!r.ObservedAt.IsZero() && r.ObservedAt.Nanosecond()%1000 == 0 &&
		(r.ValidUntil == nil || (r.ValidUntil.Nanosecond()%1000 == 0 && r.ValidUntil.After(r.ObservedAt)))
}

// validSlot checks the columns a request already has, before any evidence exists.
func (r ActivationReceipt) validSlot() bool {
	if r.TenantId == "" || r.Incarnation == 0 || uint64(r.Incarnation) > math.MaxInt64 ||
		r.PlacementGroup < 0 || r.PlacementEpoch < 0 || r.Epoch <= 0 || r.Revision <= 0 ||
		strings.TrimSpace(r.RequestID) == "" || (r.Target != control.ModeShadow && r.Target != control.ModeEnforce) ||
		r.ProofRound <= 0 || len(r.CensusHash) != sha256.Size ||
		(r.Owner == UserManagement) != (r.ErasureEpoch == nil) || (r.ErasureEpoch != nil && *r.ErasureEpoch < 0) {
		return false
	}
	pod := r.Kind == ReceiptHandoffsClear || r.Kind == ReceiptIssuerIdle
	if r.Subject == "" || strings.TrimSpace(r.Subject) != r.Subject || pod == (r.Subject == StoreSubject) {
		return false
	}
	switch r.Owner {
	case UserManagement:
		return r.Kind == ReceiptCensus || r.Kind == ReceiptRelease || r.Kind == ReceiptAbort
	case DeviceManagement, CommandDelivery:
		return r.Kind == ReceiptStaged || r.Kind == ReceiptWritersIdle || r.Kind == ReceiptAck || r.Kind == ReceiptReleased || r.Kind == ReceiptAborted ||
			(r.Owner == CommandDelivery && (r.Kind == ReceiptGrantsClear || r.Kind == ReceiptHandoffsClear ||
				r.Kind == ReceiptCreationClean && r.Target == control.ModeShadow && *r.ErasureEpoch == 0))
	case UpdateManagement:
		return r.Kind == ReceiptStaged || r.Kind == ReceiptIssuerIdle || r.Kind == ReceiptGrantsClear || r.Kind == ReceiptReleased
	}
	return false
}

// OwnerState belongs to the independent activation identity (DM/CD) or
// issuer fence (OTA). ABORTED is a tombstone outside this state machine.
// An abort restores the previous identity. An absent projection is never evidence of release.
type OwnerState string

const (
	OwnerPrepared  OwnerState = "PREPARED"
	OwnerFenced    OwnerState = "FENCED"
	OwnerQuiesced  OwnerState = "QUIESCED"
	OwnerCommitted OwnerState = "COMMITTED"
	OwnerReleased  OwnerState = "RELEASED"
)

// ValidFor distinguishes DM/CD PREPARED from OTA FENCED and QUIESCED.
func (s OwnerState) ValidFor(owner string) bool {
	switch owner {
	case DeviceManagement, CommandDelivery:
		return s == OwnerPrepared || s == OwnerCommitted || s == OwnerReleased
	case UpdateManagement:
		return s == OwnerFenced || s == OwnerQuiesced || s == OwnerCommitted || s == OwnerReleased
	}
	return false
}
