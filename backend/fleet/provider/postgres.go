// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"maps"
	"time"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-k8s/executor"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type PostgresStore struct {
	db           *gorm.DB
	adoptionKeys map[string]string
}

func NewPostgresStore(db *gorm.DB) *PostgresStore {
	return &PostgresStore{db: db}
}

// WithAdoptionKeys returns a store that binds an adoption transaction to the
// configured key for the authorized project. Use a non-transactional pool
// with SQL bind parameters to keep keys out of statement text. Each request
// must open a top-level transaction because releasing a savepoint leaves the
// key set until the outer transaction ends.
func (s *PostgresStore) WithAdoptionKeys(keys map[string]string) *PostgresStore {
	return &PostgresStore{db: s.db, adoptionKeys: maps.Clone(keys)}
}

// providerInstance binds the inventory query to the stored model. inventoryRow
// holds the projection from the instance and its project-scoped cluster.
type providerInstance struct {
	ID string
}

func (providerInstance) TableName() string { return "provider_instances" }

type inventoryRow struct {
	ID, Project, ClusterProject                         string
	ClusterID, EnrollmentUID, InstanceName, InstanceUID string
	CurrentEnrollmentUID                                string
	Adopted, PendingLaunch, Deleting, Connected         bool
	EnrollmentVerified                                  bool
	Generation                                          int64
	ObservedAt                                          time.Time
	Spec, Status                                        datatypes.JSON
	ManagementDigest, ApprovalID                        string
}

const inventorySelect = `provider_instances.id, provider_instances.project_id AS project,
	c.project_id AS cluster_project, provider_instances.cluster_id, provider_instances.enrollment_uid,
	provider_instances.instance_name, provider_instances.instance_uid, provider_instances.adopted, provider_instances.deleting,
	(provider_instances.instance_uid IS NULL) AS pending_launch, provider_instances.generation,
	provider_instances.observed_at, provider_instances.spec, provider_instances.status,
	c.connected, c.current_enrollment_uid,
	(c.enrollment_verified AND c.registered_enrollment_uid = c.current_enrollment_uid) AS enrollment_verified`

func (s *PostgresStore) inventory(ctx context.Context, project string) *gorm.DB {
	return s.db.WithContext(ctx).Model(&providerInstance{}).Select(inventorySelect).
		Joins("JOIN provider_clusters AS c ON c.project_id = provider_instances.project_id AND c.id = provider_instances.cluster_id").
		Where("provider_instances.project_id = ?", project)
}

func (s *PostgresStore) Authorized(ctx context.Context, project string, actor Actor, permission string) (bool, error) {
	var allowed bool
	err := s.db.WithContext(ctx).Raw(`SELECT EXISTS (
		SELECT 1 FROM provider_project_grants
		WHERE project_id = ? AND issuer = ? AND subject = ? AND incarnation = ? AND permission = ?
	)`, project, actor.Issuer, actor.Subject, actor.Incarnation, permission).Scan(&allowed).Error
	return allowed, err
}

func (s *PostgresStore) List(ctx context.Context, project, cluster, after string, limit int) ([]InventoryRecord, error) {
	query := s.inventory(ctx, project).Where("provider_instances.id > ?", after)
	if cluster != "" {
		query = query.Where("provider_instances.cluster_id = ?", cluster)
	}
	return records(query.Order("provider_instances.id").Limit(limit))
}

func records(query *gorm.DB) ([]InventoryRecord, error) {
	var rows []inventoryRow
	if err := query.Scan(&rows).Error; err != nil {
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
	return oneRecord(s.inventory(ctx, project).Where("provider_instances.id = ?", id))
}

// AdoptionTarget returns the project's record for a named Instance on a cluster, preferring
// one observed under the cluster's current enrollment. A record left by a replaced enrollment
// is still returned when no current one exists, so planning against it answers StaleBinding
// (it can never pass checkAdoption, whose binding must name the current enrollment) rather
// than NotFound for an Instance the same caller can still read in inventory.
func (s *PostgresStore) AdoptionTarget(ctx context.Context, project, cluster, name string) (InventoryRecord, error) {
	return oneRecord(s.inventory(ctx, project).
		Where("provider_instances.cluster_id = ? AND provider_instances.instance_name = ?", cluster, name).
		Order("(provider_instances.enrollment_uid = c.current_enrollment_uid) DESC, provider_instances.deleting ASC, " +
			"provider_instances.observed_at DESC NULLS LAST, provider_instances.id"))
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
		managementDigest: r.ManagementDigest, approvalID: r.ApprovalID,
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
	return s.observe(ctx, project, cluster, "", "", startedAt, enrollment, instances)
}

// ObserveInventory requires the binding captured with the credential.
func (s *PostgresStore) ObserveInventory(ctx context.Context, project, cluster, generation, pinned string, startedAt time.Time,
	enrollment *dcv1beta1.ExecutorEnrollment, instances *dcv1beta1.InstanceList) error {
	if generation == "" || pinned == "" {
		return ErrRegistration
	}
	if enrollment != nil && string(enrollment.UID) != pinned {
		enrollment, instances = nil, nil
	}
	return s.observe(ctx, project, cluster, generation, pinned, startedAt, enrollment, instances)
}

// EndInventory shows a cluster disconnected once its credential has ended. It
// does not require a newer time than the last observation: after a clock step
// back that would leave the cluster connected for good.
func (s *PostgresStore) EndInventory(ctx context.Context, project, cluster, generation, pinned string, at time.Time) error {
	if generation == "" || pinned == "" {
		return ErrRegistration
	}
	return s.db.WithContext(ctx).Exec(`UPDATE provider_clusters
		SET current_enrollment_uid = '', enrollment_verified = false, connected = false, executor = NULL,
			checked_at = CASE WHEN checked_at > ? THEN checked_at ELSE ? END
		WHERE project_id = ? AND id = ? AND registration_generation = ? AND registration_state = 'active'
			AND registered_enrollment_uid = ?`,
		at, at, project, cluster, generation, pinned).Error
}

// Empty generation belongs only to legacy readers. The update holds the
// cluster lock through the inventory write, including the deletion sweep.
func (s *PostgresStore) observe(ctx context.Context, project, cluster, generation, pinned string, startedAt time.Time,
	enrollment *dcv1beta1.ExecutorEnrollment, instances *dcv1beta1.InstanceList) error {
	state := ""
	if generation != "" {
		state = "active"
	}
	if startedAt.IsZero() {
		return errors.New("observation start time is required")
	}
	uid, verified := enrollmentIdentity(enrollment)
	executor, err := executorFacts(enrollment)
	if err != nil {
		return err
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Exec(`UPDATE provider_clusters
			SET current_enrollment_uid = ?, enrollment_verified = ?, connected = ?, checked_at = ?,
				executor = CAST(? AS jsonb)
			WHERE project_id = ? AND id = ? AND (checked_at IS NULL OR checked_at < ?)
				AND registration_generation = ? AND registration_state = ?
				AND (? = '' OR registered_enrollment_uid = ?)`,
			uid, verified, instances != nil, startedAt, executor, project, cluster, startedAt, generation, state, pinned, pinned)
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
		if generation != "" {
			return nil
		}
		return s.storeManagedInstances(tx, project, cluster, uid, enrollment.Spec.ManagedInstances)
	})
}

// executorFacts is the enrollment as preflight reads it, in a process with no cluster credential.
func executorFacts(e *dcv1beta1.ExecutorEnrollment) (*string, error) {
	if e == nil {
		return nil, nil
	}
	raw, err := json.Marshal(dcv1beta1.ExecutorEnrollment{
		ObjectMeta: metav1.ObjectMeta{Name: e.Name, UID: e.UID, Generation: e.Generation, DeletionTimestamp: e.DeletionTimestamp},
		Spec:       e.Spec, Status: e.Status,
	})
	facts := string(raw)
	return &facts, err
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
