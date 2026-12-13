// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"gorm.io/gorm"
)

const (
	prepareActivation = "PREPARE"
	quiesceActivation = "QUIESCE"
	commitActivation  = "COMMIT"
)

var errActivationFenced = errors.New("control activation fenced")

// An epoch's events are both its durable progress and its append-only audit.
// The two owner names are distinct acknowledgement keys, in either order.
type activationEvent struct {
	TenantId    string
	Epoch       int64
	Step        string
	Incarnation uint
	Revision    int64
	Actor       string
	Reason      string
	CreatedAt   time.Time
}

func (activationEvent) TableName() string { return "iam_control_activation_events" }

type activationRequest struct {
	control.PolicyStamp
	Incarnation uint
	Step        string
	Actor       string
	Reason      string
	WritersIdle bool
	GrantsClear bool
}

type activationProgress struct {
	control.PolicyStamp
	Quiesced, Committed   bool
	DeviceAck, CommandAck bool
}

// A missing result (including any transaction error) never releases writers.
func (p activationProgress) fenced() bool {
	return !p.Committed || !p.DeviceAck || !p.CommandAck
}

// advanceActivation is deliberately private and has no served caller. Each
// call persists one barrier or one owner's receipt. Only PREPARE uses epoch
// zero. Retrying it recovers the same stamp, even after a lost commit reply.
// The revision is the effective revision seen by both owning stores.
func (s *Store) advanceActivation(ctx context.Context, req activationRequest) (activationProgress, error) {
	var progress activationProgress
	reason, err := controlAuditReason(req.Actor, req.Reason)
	if err != nil {
		return progress, err
	}
	if req.Tenant == "" || req.Incarnation == 0 || req.Revision <= 0 || strings.TrimSpace(req.Actor) == "" {
		return progress, errActivationFenced
	}
	if InSnapshot(ctx) {
		return progress, ErrOutsideSnapshot
	}
	db := s.sys(ctx)
	// A nested GORM transaction uses a savepoint and inherits the outer
	// snapshot, ignoring the READ COMMITTED option below.
	if _, inTx := db.Statement.ConnPool.(gorm.TxCommitter); inTx {
		return progress, errActivationFenced
	}
	var opts *sql.TxOptions
	if db.Dialector.Name() == "postgres" {
		// Keep the tenant-first lock order of policy writers. At REPEATABLE READ
		// the tenant lookup would freeze the snapshot before the SHARE lock
		// waits for an old pod's instance insert to commit.
		opts = &sql.TxOptions{Isolation: sql.LevelReadCommitted}
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		id, err := lockControlTenant(tx, req.Tenant)
		if err != nil {
			return err
		}
		if id != req.Incarnation {
			return errActivationFenced
		}
		// Instance revisions append without locking a tenant. Serialize with
		// those inserts too, including an old pod writing the first default.
		if tx.Dialector.Name() == "postgres" {
			if err := tx.Exec("LOCK TABLE iam_control_admission_policy_revisions IN SHARE MODE").Error; err != nil {
				return err
			}
		}
		policy, err := newestControlAdmissionPolicy(tx, req.Tenant)
		if err != nil {
			return err
		}
		instance, err := readInstanceControlAdmissionPolicy(tx)
		if err != nil {
			return err
		}
		if _, err := control.ResolveV112Mode(policy.Requested, instance.Requested); err != nil {
			return err
		}
		// A tenant that never wrote an override inherits at its implicit revision zero; only
		// the combined effective revision, checked positive above, must name a written policy.
		if policy.Revision < 0 || instance.Revision < 0 || policy.Revision > math.MaxInt64-instance.Revision ||
			policy.Revision+instance.Revision != req.Revision {
			return ErrControlAdmissionPolicyRevision
		}

		var last activationEvent
		err = tx.Where("tenant_id = ?", req.Tenant).Order("epoch DESC").Take(&last).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		progress.PolicyStamp = req.PolicyStamp
		if req.Step == prepareActivation {
			if req.Epoch != 0 || last.Revision > req.Revision {
				return errActivationFenced
			}
			progress.Epoch = last.Epoch
			if last.Revision != req.Revision {
				if last.Epoch == math.MaxInt64 {
					return errActivationFenced
				}
				progress.Epoch++
				return progress.append(tx, req, reason)
			}
		}
		if progress.Epoch <= 0 || progress.Epoch != last.Epoch || last.Revision != req.Revision {
			return errActivationFenced
		}
		var events []activationEvent
		if err := tx.Where("tenant_id = ? AND epoch = ?", req.Tenant, progress.Epoch).Find(&events).Error; err != nil {
			return err
		}
		done := make(map[string]bool)
		for _, event := range events {
			if event.Incarnation != id || event.Revision != req.Revision {
				return errActivationFenced
			}
			done[event.Step] = true
		}
		progress.Quiesced, progress.Committed = done[quiesceActivation], done[commitActivation]
		progress.DeviceAck, progress.CommandAck = done[controljournal.DeviceManagement], done[controljournal.CommandDelivery]
		if !done[prepareActivation] || (progress.Committed && !progress.Quiesced) ||
			((progress.DeviceAck || progress.CommandAck) && !progress.Committed) {
			return errActivationFenced
		}
		if done[req.Step] {
			return nil
		}
		switch req.Step {
		case quiesceActivation:
			if !req.WritersIdle || !req.GrantsClear {
				return errActivationFenced
			}
			progress.Quiesced = true
		case commitActivation:
			if !progress.Quiesced {
				return errActivationFenced
			}
			progress.Committed = true
		case controljournal.DeviceManagement, controljournal.CommandDelivery:
			if !progress.Committed {
				return errActivationFenced
			}
			if req.Step == controljournal.DeviceManagement {
				progress.DeviceAck = true
			} else {
				progress.CommandAck = true
			}
		default:
			return errActivationFenced
		}
		return progress.append(tx, req, reason)
	}, opts)
	if err != nil {
		return activationProgress{}, err
	}
	return progress, nil
}

func (p activationProgress) append(tx *gorm.DB, req activationRequest, reason string) error {
	return tx.Create(&activationEvent{TenantId: p.Tenant, Epoch: p.Epoch, Step: req.Step,
		Incarnation: req.Incarnation, Revision: p.Revision, Actor: req.Actor, Reason: reason}).Error
}
