// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	api "github.com/devicechain-io/dc-k8s/api/v1beta1"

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
	// What the cluster last reported. Empty in a row an older build wrote.
	Phase, Step, Message string
	ReportedAt           *time.Time
}

const deliveryColumns = `dispatch_digest, revision, attempted, observed_uid, failures, retry_at, quarantine,
	coalesce(phase, '') AS phase, coalesce(step, '') AS step, coalesce(message, '') AS message, reported_at`

// maxMessage bounds what one report from a cluster may add to the journal.
const maxMessage = 2000

// observe copies the runner's last report. A NUL, which the store cannot keep, is dropped.
func (d *delivery) observe(s api.InstanceOperationStatus) {
	clean := func(text string) string {
		text = strings.ToValidUTF8(strings.ReplaceAll(text, "\x00", ""), "")
		if len(text) > maxMessage {
			text = strings.ToValidUTF8(text[:maxMessage], "")
		}
		return text
	}
	d.Phase, d.Step, d.Message, d.ReportedAt = clean(string(s.Phase)), clean(s.Step), clean(s.Message), nil
	if s.ReportedAt != nil {
		at := s.ReportedAt.UTC()
		d.ReportedAt = &at
	}
}

type requesterStore interface {
	load(context.Context, string, string) (opjournal.Operation, commitpoint.Dispatch, delivery, error)
	Get(context.Context, string, string) (InventoryRecord, error)
	save(context.Context, opjournal.Operation, *delivery, *opjournal.Change) error
	// reserve is save for the reservation before Create, refused with ErrStaleBinding
	// when the locked instance is deleting or observe-only.
	reserve(context.Context, opjournal.Operation, *delivery, InventoryRecord) error
}

// deliveryStore reads and holds the adoption under the project's adoption key, so delivery also
// works under a login that adoption row security applies to.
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
	err = s.db.WithContext(ctx).Raw(`SELECT `+deliveryColumns+`
		FROM provider_instance_operation_deliveries
		WHERE operation_id = ?`, id).Scan(&d).Error
	return op, dispatch, d, err
}

// Commit the intent before Create. A replica that loses the revision race must
// reload, including after an uncertain database commit. No transaction spans
// Kubernetes I/O. The last checkpoint and journal append commit together.
func (s deliveryStore) save(ctx context.Context, op opjournal.Operation, d *delivery, terminal *opjournal.Change) error {
	return s.write(ctx, op, d, terminal, nil)
}

func (t InventoryRecord) managed() bool {
	return t.Adopted && t.managementDigest != "" && t.approvalID != "" && !t.Deleting && t.Connected &&
		t.EnrollmentVerified && t.CurrentEnrollmentUID == t.Binding.EnrollmentUID
}

func (t InventoryRecord) stillManaged(before InventoryRecord) bool {
	return t.managed() && t.managementDigest == before.managementDigest && t.approvalID == before.approvalID &&
		t.Binding == before.Binding && t.Generation == before.Generation
}

func (s deliveryStore) Get(ctx context.Context, project, id string) (InventoryRecord, error) {
	var target InventoryRecord
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := s.bindAdoptionProject(tx, project); err != nil {
			return err
		}
		var err error
		target, err = (deliveryStore{NewPostgresStore(tx)}).managedTarget(ctx, project, id, false)
		return err
	})
	return target, err
}

// Hold the adoption, authorization and instance approval against revocation
// through reservation commit. Legacy authorizations have no approval ID.
func (s deliveryStore) managedQuery(ctx context.Context, project, id string, lock bool) *gorm.DB {
	query := s.inventory(ctx, project).Select(inventorySelect+", m.plan_digest AS management_digest, m.approval_id").
		Joins(adoptionJoin).Joins(approvalJoin).
		Joins(`JOIN provider_management_authorizations m ON m.plan_digest = a.plan_digest
			AND m.approval_id = p.id AND p.consumed_at IS NOT NULL`).
		Where("provider_instances.id = ?", id)
	if lock {
		query = query.Clauses(clause.Locking{Strength: "SHARE"})
	}
	return query
}

func (s deliveryStore) managedTarget(ctx context.Context, project, id string, lock bool) (InventoryRecord, error) {
	target, err := oneRecord(s.managedQuery(ctx, project, id, lock))
	if errors.Is(err, ErrNotFound) {
		return InventoryRecord{}, ErrStaleBinding
	}
	return target, err
}

func (s deliveryStore) reserve(ctx context.Context, op opjournal.Operation, d *delivery, target InventoryRecord) error {
	return s.write(ctx, op, d, nil, &target)
}

func (s deliveryStore) write(ctx context.Context, op opjournal.Operation, d *delivery, terminal *opjournal.Change, reserving *InventoryRecord) error {
	journal := opjournal.New(s.db)
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if reserving != nil {
			if err := s.bindAdoptionProject(tx, op.Project); err != nil {
				return err
			}
			if err := lockCluster(tx, op.Project, op.Cluster); err != nil {
				return err
			}
		}
		current, err := journal.LockIn(tx, op.Project, op.ID)
		if err != nil {
			return err
		}
		if current.State != opjournal.StateDispatched {
			return opjournal.ErrStale
		}
		if reserving != nil {
			target, err := (deliveryStore{NewPostgresStore(tx)}).managedTarget(ctx, current.Project, current.Instance, true)
			if err != nil {
				return err
			}
			if !target.stillManaged(*reserving) {
				return ErrStaleBinding
			}
		}
		var result *gorm.DB
		if d.Revision == 0 {
			result = tx.Exec(`INSERT INTO provider_instance_operation_deliveries
				(operation_id, dispatch_digest, revision, attempted, observed_uid, failures, retry_at, quarantine,
				phase, step, message, reported_at)
				VALUES (?, ?, 1, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (operation_id) DO NOTHING`,
				op.ID, d.DispatchDigest, d.Attempted, d.ObservedUID, d.Failures, d.RetryAt, d.Quarantine,
				d.Phase, d.Step, d.Message, d.ReportedAt)
		} else {
			result = tx.Exec(`UPDATE provider_instance_operation_deliveries
				SET revision = revision + 1, attempted = ?, observed_uid = ?, failures = ?, retry_at = ?, quarantine = ?,
				phase = ?, step = ?, message = ?, reported_at = ?
				WHERE operation_id = ? AND dispatch_digest = ? AND revision = ? AND quarantine = ''
				AND (observed_uid = '' OR observed_uid = ?)`,
				d.Attempted, d.ObservedUID, d.Failures, d.RetryAt, d.Quarantine,
				d.Phase, d.Step, d.Message, d.ReportedAt,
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
