// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"time"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-k8s/executor"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type PostgresStore struct {
	db *gorm.DB
}

func NewPostgresStore(db *gorm.DB) *PostgresStore {
	return &PostgresStore{db: db}
}

type inventoryRow struct {
	ID, Project, ClusterProject                         string
	ClusterID, EnrollmentUID, InstanceName, InstanceUID string
	CurrentEnrollmentUID                                string
	Adopted, PendingLaunch, Deleting, Connected         bool
	EnrollmentVerified                                  bool
	Generation                                          int64
	ObservedAt                                          time.Time
	Spec, Status                                        datatypes.JSON
}

const inventorySelect = `i.id, i.project_id AS project, c.project_id AS cluster_project, i.cluster_id,
	i.enrollment_uid, i.instance_name, i.instance_uid, i.adopted, i.deleting,
	(i.instance_uid IS NULL) AS pending_launch, i.generation, i.observed_at, i.spec, i.status,
	c.connected, c.current_enrollment_uid,
	(c.enrollment_verified AND c.registered_enrollment_uid = c.current_enrollment_uid) AS enrollment_verified`

func (s *PostgresStore) inventory(ctx context.Context, project string) *gorm.DB {
	return s.db.WithContext(ctx).Table("provider_instances AS i").Select(inventorySelect).
		Joins("JOIN provider_clusters AS c ON c.project_id = i.project_id AND c.id = i.cluster_id").
		Where("i.project_id = ?", project)
}

func (s *PostgresStore) Authorized(ctx context.Context, project string, actor Actor, permission string) (bool, error) {
	var allowed bool
	err := s.db.WithContext(ctx).Raw(`SELECT EXISTS (
		SELECT 1 FROM provider_project_grants
		WHERE project_id = ? AND issuer = ? AND subject = ? AND permission = ?
	)`, project, actor.Issuer, actor.Subject, permission).Scan(&allowed).Error
	return allowed, err
}

func (s *PostgresStore) List(ctx context.Context, project, cluster, after string, limit int) ([]InventoryRecord, error) {
	query := s.inventory(ctx, project).Where("i.id > ?", after)
	if cluster != "" {
		query = query.Where("i.cluster_id = ?", cluster)
	}
	var rows []inventoryRow
	if err := query.Order("i.id").Limit(limit).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]InventoryRecord, 0, len(rows))
	for _, row := range rows {
		record, err := row.record()
		if err != nil {
			return nil, err
		}
		out = append(out, record)
	}
	return out, nil
}

func (s *PostgresStore) Get(ctx context.Context, project, id string) (InventoryRecord, error) {
	return oneRecord(s.inventory(ctx, project).Where("i.id = ?", id))
}

func (s *PostgresStore) AdoptionTarget(ctx context.Context, project, cluster, name string) (InventoryRecord, error) {
	return oneRecord(s.inventory(ctx, project).
		Where("i.cluster_id = ? AND i.instance_name = ? AND i.enrollment_uid = c.current_enrollment_uid", cluster, name).
		Order("i.deleting ASC, i.observed_at DESC NULLS LAST, i.id"))
}

func oneRecord(query *gorm.DB) (InventoryRecord, error) {
	var row inventoryRow
	result := query.Limit(1).Scan(&row)
	if result.Error != nil {
		return InventoryRecord{}, result.Error
	}
	if result.RowsAffected == 0 {
		return InventoryRecord{}, ErrNotFound
	}
	return row.record()
}

func (r inventoryRow) record() (InventoryRecord, error) {
	out := InventoryRecord{
		ID: r.ID, Project: r.Project, ClusterProject: r.ClusterProject,
		Binding: Binding{
			ClusterID: r.ClusterID, EnrollmentUID: r.EnrollmentUID,
			InstanceName: r.InstanceName, InstanceUID: r.InstanceUID,
		},
		CurrentEnrollmentUID: r.CurrentEnrollmentUID, EnrollmentVerified: r.EnrollmentVerified,
		Connected: r.Connected, Adopted: r.Adopted, PendingLaunch: r.PendingLaunch, Deleting: r.Deleting,
		Generation: r.Generation, ObservedAt: r.ObservedAt,
	}
	if len(r.Spec) > 0 {
		if err := json.Unmarshal(r.Spec, &out.Spec); err != nil {
			return InventoryRecord{}, err
		}
	}
	if len(r.Status) > 0 {
		if err := json.Unmarshal(r.Status, &out.Status); err != nil {
			return InventoryRecord{}, err
		}
	}
	return out, nil
}

// Observe records a complete list from a trusted, registered cluster client using
// the time at which the read began. A connection failure supplies nil for the list.
// The enrollment and Instances are read through their beta endpoints in this slice.
func (s *PostgresStore) Observe(ctx context.Context, project, cluster string, startedAt time.Time,
	enrollment *dcv1beta1.ExecutorEnrollment, instances *dcv1beta1.InstanceList) error {
	if startedAt.IsZero() {
		return errors.New("observation start time is required")
	}
	uid, verified := enrollmentIdentity(enrollment)
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Exec(`UPDATE provider_clusters
			SET current_enrollment_uid = ?, enrollment_verified = ?, connected = ?, checked_at = ?
			WHERE project_id = ? AND id = ? AND (checked_at IS NULL OR checked_at < ?)`,
			uid, verified, instances != nil, startedAt, project, cluster, startedAt)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 || instances == nil || !verified {
			return nil
		}
		var registered string
		if err := tx.Raw(`SELECT registered_enrollment_uid FROM provider_clusters WHERE project_id = ? AND id = ?`,
			project, cluster).Scan(&registered).Error; err != nil {
			return err
		}
		if uid != registered {
			return nil
		}
		if err := tx.Exec(`UPDATE provider_instances SET deleting = true
			WHERE project_id = ? AND cluster_id = ? AND enrollment_uid = ? AND instance_uid IS NOT NULL`,
			project, cluster, uid).Error; err != nil {
			return err
		}
		for _, instance := range instances.Items {
			if err := storeObservation(tx, project, cluster, uid, startedAt, instance); err != nil {
				return err
			}
		}
		return nil
	})
}

func enrollmentIdentity(e *dcv1beta1.ExecutorEnrollment) (string, bool) {
	if e == nil {
		return "", false
	}
	condition := meta.FindStatusCondition(e.Status.Conditions, dcv1beta1.ExecutorConditionReady)
	verified := e.Name == "cluster" && e.UID != "" && e.Generation > 0 && e.DeletionTimestamp == nil &&
		e.Status.ObservedGeneration == e.Generation && condition != nil &&
		condition.ObservedGeneration == e.Generation && condition.Status == metav1.ConditionTrue &&
		condition.Reason == dcv1beta1.ExecutorReasonEnrolled &&
		e.Status.ObservedImage == e.Spec.ExecutorImage && e.Status.ObservedImageID != "" &&
		e.Spec.ProtocolVersion == executor.CompiledProtocolVersion && e.Status.Capability != nil &&
		e.Status.Capability.ProtocolVersion == executor.CompiledProtocolVersion
	return string(e.UID), verified
}

func storeObservation(tx *gorm.DB, project, cluster, enrollment string, at time.Time, inst dcv1beta1.Instance) error {
	if inst.Name == "" || inst.UID == "" || inst.Generation <= 0 {
		return errors.New("incomplete Instance identity in cluster observation")
	}
	spec, err := json.Marshal(inst.Spec)
	if err != nil {
		return err
	}
	status, err := json.Marshal(inst.Status)
	if err != nil {
		return err
	}
	return tx.Exec(`INSERT INTO provider_instances
		(id, project_id, cluster_id, enrollment_uid, instance_name, instance_uid, deleting, generation, observed_at, spec, status)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?::jsonb, ?::jsonb)
		ON CONFLICT (cluster_id, enrollment_uid, instance_uid) DO UPDATE SET
			deleting = EXCLUDED.deleting, generation = EXCLUDED.generation, observed_at = EXCLUDED.observed_at,
			spec = EXCLUDED.spec, status = EXCLUDED.status`,
		rand.Text(), project, cluster, enrollment, inst.Name, string(inst.UID), inst.DeletionTimestamp != nil,
		inst.Generation, at, string(spec), string(status)).Error
}
