// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// RecordPlan keeps proof of issuance. A hash of public fields alone would
// let a caller choose its own expiry. Expired receipts carry no authority.
func (s *PostgresStore) RecordPlan(ctx context.Context, record InventoryRecord, actor Actor, digest string, expires time.Time) error {
	db := s.db.WithContext(ctx)
	if err := db.Exec("DELETE FROM provider_adoption_plans WHERE project_id = ? AND expires_at <= statement_timestamp()", record.Project).Error; err != nil {
		return err
	}
	return db.Exec(`INSERT INTO provider_adoption_plans
		(digest, project_id, cluster_id, instance_id, actor_incarnation, expires_at)
		VALUES (?, ?, ?, ?, ?, ?)`, digest, record.Project, record.Binding.ClusterID, record.ID, actor.Incarnation, expires).Error
}

type issuedPlan struct {
	Digest, ProjectID, ClusterID, InstanceID, ActorIncarnation string
	ExpiresAt                                                  time.Time
}

// The digest pins the actor's issuer and subject, both UIDs, name,
// generation, declaration resolution and observed differences.
func (p issuedPlan) check(project string, actor Actor, granted bool, target InventoryRecord, now time.Time, areas ResolveAreas, maxAge time.Duration) error {
	if !granted || p.ProjectID != project || p.ActorIncarnation != actor.Incarnation || !target.belongsTo(project) {
		return ErrNotFound
	}
	if target.Adopted || target.ID != p.InstanceID || target.Binding.ClusterID != p.ClusterID ||
		!now.Before(p.ExpiresAt) || checkAdoption(project, target.Binding, target, now, maxAge) != nil {
		return ErrStaleBinding
	}
	current, err := buildPlan(target, actor, p.ExpiresAt, areas)
	if err != nil || current.Digest != p.Digest {
		return ErrStaleBinding
	}
	return nil
}

func (s *PostgresStore) adoptionQuery(ctx context.Context, project, instance string) *gorm.DB {
	return s.inventory(ctx, project).Where("provider_instances.id = ?", instance).
		Clauses(clause.Locking{Strength: "UPDATE", Table: clause.Table{Name: clause.CurrentTable}})
}

func lockedGrant(tx *gorm.DB, project string, actor Actor, permission string) (bool, error) {
	if actor.Issuer == "" || actor.Subject == "" || actor.Incarnation == "" || actor.Sid == "" {
		return false, nil
	}
	var granted bool
	err := tx.Raw(`SELECT true FROM provider_project_grants
		WHERE project_id = ? AND issuer = ? AND subject = ? AND incarnation = ? AND permission = ? FOR SHARE`,
		project, actor.Issuer, actor.Subject, actor.Incarnation, permission).Scan(&granted).Error
	return granted, err
}

// Observe updates the cluster before the instances. Take locks in that order
// so the current enrollment and its complete listing move together.
func lockCluster(tx *gorm.DB, project, cluster string) error {
	var id string
	q := tx.Raw("SELECT id FROM provider_clusters WHERE project_id = ? AND id = ? FOR SHARE", project, cluster).Scan(&id)
	if q.Error != nil {
		return q.Error
	}
	if q.RowsAffected != 1 {
		return ErrNotFound
	}
	return nil
}

// AcceptPlan serializes even different plans for the same inventory row.
// Keep adopted set for overlapping readers. It confers no management rights.
func (s *PostgresStore) AcceptPlan(ctx context.Context, project string, actor Actor, digest string, areas ResolveAreas, maxAge time.Duration) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var plan issuedPlan
		q := tx.Raw(`SELECT * FROM provider_adoption_plans WHERE project_id = ? AND digest = ? FOR SHARE`,
			project, digest).Scan(&plan)
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected != 1 {
			return ErrNotFound
		}
		if err := lockCluster(tx, project, plan.ClusterID); err != nil {
			return err
		}
		target, err := oneRecord(NewPostgresStore(tx).adoptionQuery(ctx, project, plan.InstanceID))
		if err != nil {
			return err
		}
		granted, err := lockedGrant(tx, project, actor, PermissionAccept)
		if err != nil {
			return err
		}
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		if err := plan.check(project, actor, granted, target, now, areas, maxAge); err != nil {
			return err
		}
		b := target.Binding
		if err := tx.Exec(`INSERT INTO provider_adoptions
			(plan_digest, project_id, cluster_id, enrollment_uid, instance_id, instance_name, instance_uid, generation,
			 actor_issuer, actor_subject, actor_incarnation, actor_sid, accepted_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			digest, project, b.ClusterID, b.EnrollmentUID, target.ID, b.InstanceName, b.InstanceUID, target.Generation,
			actor.Issuer, actor.Subject, actor.Incarnation, actor.Sid, now).Error; err != nil {
			if rdb.IsUniqueViolation(err) {
				return ErrStaleBinding
			}
			return err
		}
		return tx.Exec("UPDATE provider_instances SET adopted = true WHERE project_id = ? AND id = ?", project, target.ID).Error
	})
}

// The instance ID pins the inventory incarnation even if a name is reused.
// Both the legacy flag and the exact adoption must still be present.
const adoptionJoin = `JOIN provider_adoptions a ON a.project_id = provider_instances.project_id
	AND a.cluster_id = provider_instances.cluster_id AND a.instance_id = provider_instances.id
	AND a.enrollment_uid = provider_instances.enrollment_uid AND a.instance_uid = provider_instances.instance_uid
	AND a.instance_name = provider_instances.instance_name AND provider_instances.adopted`

// AuthorizeManagement is deliberately unserved. It binds a separate decision
// to one accepted plan. Removing that adoption cascades to its authorization.
func (s *PostgresStore) AuthorizeManagement(ctx context.Context, project, instance, digest string, actor Actor) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		granted, err := lockedGrant(tx, project, actor, "management:authorize")
		if err != nil {
			return err
		}
		if !granted {
			return ErrNotFound
		}
		var present bool
		if err := tx.Raw(`SELECT true FROM provider_instances `+adoptionJoin+`
			JOIN provider_clusters c ON c.id = a.cluster_id AND c.project_id = a.project_id
			WHERE a.project_id = ? AND a.instance_id = ? AND a.plan_digest = ? AND NOT provider_instances.deleting
			AND c.connected AND c.enrollment_verified AND c.registered_enrollment_uid = a.enrollment_uid
			AND c.current_enrollment_uid = a.enrollment_uid FOR SHARE`, project, instance, digest).Scan(&present).Error; err != nil {
			return err
		}
		if !present {
			return ErrStaleBinding
		}
		result := tx.Exec(`INSERT INTO provider_management_authorizations
			(plan_digest, actor_issuer, actor_subject, actor_incarnation, actor_sid, authorized_at)
			VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, digest, actor.Issuer, actor.Subject,
			actor.Incarnation, actor.Sid, rdb.WallNowExpr(tx, time.Now))
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrStaleBinding
		}
		return nil
	})
}
