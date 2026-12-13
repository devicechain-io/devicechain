// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"time"

	"gorm.io/gorm"

	"github.com/devicechain-io/dc-fleet/commitpoint"
	"github.com/devicechain-io/dc-fleet/opjournal"
)

type delivery struct {
	DispatchDigest string
	Revision       int64
	Attempted      bool
	ObservedUID    string
	Failures       int64
	RetryAt        *time.Time
	Quarantine     string
}

type requesterStore interface {
	load(context.Context, string, string) (opjournal.Operation, commitpoint.Dispatch, delivery, error)
	Get(context.Context, string, string) (InventoryRecord, error)
	save(context.Context, opjournal.Operation, *delivery, *opjournal.Change) error
	// reserve is save for the reservation before Create, refused with ErrStaleBinding
	// when the instance is marked deleting under the instance lock.
	reserve(context.Context, opjournal.Operation, *delivery) error
}

type deliveryStore struct {
	*PostgresStore
}

func (s deliveryStore) load(ctx context.Context, project, id string) (opjournal.Operation, commitpoint.Dispatch, delivery, error) {
	var d delivery
	op, err := opjournal.New(s.db).Get(ctx, project, id)
	if err != nil || op.State != opjournal.StateDispatched {
		return op, commitpoint.Dispatch{}, d, err
	}
	// No issuer or standing client: the requester can only recover the existing dispatch.
	dispatch, err := commitpoint.New(s.db, "", nil).Dispatched(ctx, project, id)
	if err != nil {
		return op, dispatch, d, err
	}
	err = s.db.WithContext(ctx).Raw(`SELECT dispatch_digest, revision, attempted, observed_uid,
		failures, retry_at, quarantine FROM provider_instance_operation_deliveries
		WHERE operation_id = ?`, id).Scan(&d).Error
	return op, dispatch, d, err
}

// Commit the intent before Create. A replica that loses the revision race must
// reload, including after an uncertain database commit. No transaction spans
// Kubernetes I/O. The last checkpoint and journal append commit together.
func (s deliveryStore) save(ctx context.Context, op opjournal.Operation, d *delivery, terminal *opjournal.Change) error {
	return s.write(ctx, op, d, terminal, false)
}

// reserve commits the reservation only while the instance is not being deleted. The
// eligibility read before it is unlocked, and the inventory can mark the instance
// deleting in between; LockIn holds the instance row FOR UPDATE, so the flag read here
// is the one that stands until this reservation commits.
func (s deliveryStore) reserve(ctx context.Context, op opjournal.Operation, d *delivery) error {
	return s.write(ctx, op, d, nil, true)
}

func (s deliveryStore) write(ctx context.Context, op opjournal.Operation, d *delivery, terminal *opjournal.Change, reserving bool) error {
	journal := opjournal.New(s.db)
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		current, err := journal.LockIn(tx, op.Project, op.ID)
		if err != nil {
			return err
		}
		if current.State != opjournal.StateDispatched {
			return opjournal.ErrStale
		}
		if reserving {
			var deleting []bool
			if err := tx.Raw(`SELECT deleting FROM provider_instances WHERE project_id = ? AND id = ?`,
				current.Project, current.Instance).Scan(&deleting).Error; err != nil {
				return err
			}
			if len(deleting) != 1 {
				return opjournal.ErrNotFound
			}
			if deleting[0] {
				return ErrStaleBinding
			}
		}
		var result *gorm.DB
		if d.Revision == 0 {
			result = tx.Exec(`INSERT INTO provider_instance_operation_deliveries
				(operation_id, dispatch_digest, revision, attempted, observed_uid, failures, retry_at, quarantine)
				VALUES (?, ?, 1, ?, ?, ?, ?, ?) ON CONFLICT (operation_id) DO NOTHING`,
				op.ID, d.DispatchDigest, d.Attempted, d.ObservedUID, d.Failures, d.RetryAt, d.Quarantine)
		} else {
			result = tx.Exec(`UPDATE provider_instance_operation_deliveries
				SET revision = revision + 1, attempted = ?, observed_uid = ?, failures = ?, retry_at = ?, quarantine = ?
				WHERE operation_id = ? AND dispatch_digest = ? AND revision = ? AND quarantine = ''
				AND (observed_uid = '' OR observed_uid = ?)`,
				d.Attempted, d.ObservedUID, d.Failures, d.RetryAt, d.Quarantine,
				op.ID, d.DispatchDigest, d.Revision, d.ObservedUID)
		}
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return opjournal.ErrStale
		}
		if terminal != nil {
			_, err = journal.TransitionIn(tx, *terminal)
		}
		return err
	})
	if err == nil {
		d.Revision++
	}
	return err
}
