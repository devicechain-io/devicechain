// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

// RecordPlan builds the plan for record and keeps proof that it was issued. A hash of public
// fields alone would let a caller choose its own expiry. The planning grant is locked first, so
// one revoked since the request was admitted issues nothing. The expiry is the database's clock,
// the one acceptance reads. Expired receipts carry no authority and are removed here; one an
// acceptance holds is skipped, for the next plan to remove.
func (s *PostgresStore) RecordPlan(ctx context.Context, record InventoryRecord, actor Actor, areas ResolveAreas) (plan adoptionPlan, err error) {
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := requireGrant(tx, record.Project, actor, PermissionPlan); err != nil {
			return err
		}
		if err := s.bindAdoptionProject(tx, record.Project); err != nil {
			return err
		}
		if err := tx.Exec(`DELETE FROM provider_adoption_plans WHERE digest IN (
			SELECT digest FROM provider_adoption_plans WHERE project_id = ? AND expires_at <= statement_timestamp()
			FOR UPDATE SKIP LOCKED)`, record.Project).Error; err != nil {
			return err
		}
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		// PostgreSQL stores the expiry at microsecond precision. Rebuilding the exact
		// document at acceptance must produce the same public digest.
		if plan, err = buildPlan(record, actor, now.Add(planLifetime).Truncate(time.Microsecond), areas); err != nil {
			return err
		}
		return storeReceipt(tx, record, actor, plan)
	})
	return plan, err
}

// storeReceipt keeps the proof of one issued plan. Two requests for the same plan in the same
// microsecond are the same plan, and share the receipt. Should the instance row or the identity's
// incarnation, which the digest omits, differ between them, acceptance compares both with the
// receipt and refuses the plan that did not store it.
func storeReceipt(tx *gorm.DB, record InventoryRecord, actor Actor, plan adoptionPlan) error {
	return tx.Exec(`INSERT INTO provider_adoption_plans
		(digest, project_id, cluster_id, instance_id, actor_incarnation, expires_at)
		VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (digest) DO NOTHING`,
		plan.Digest, record.Project, record.Binding.ClusterID, record.ID, actor.Incarnation, plan.ExpiresAt).Error
}

type issuedPlan struct {
	Digest, ProjectID, ClusterID, InstanceID, ActorIncarnation string
	ExpiresAt                                                  time.Time
	ConsumedAt                                                 *time.Time
}

// ErrAdoptionKeyLogging also protects the verifier used for password rotation.
var ErrAdoptionKeyLogging = errors.New("database login may log bind parameters. Set log_parameter_max_length and log_parameter_max_length_on_error to 0, set debug_print_parse, debug_print_rewritten and debug_print_plan to off, and set auto_explain.log_min_duration to -1 when loaded")

// A custom plan can include parameter values even when parameter logging
// is off. Auditing extensions and proxies need operational controls.
const unsafePlanLoggingSetting = `CASE
	WHEN current_setting('debug_print_parse') <> 'off' THEN 'debug_print_parse'
	WHEN current_setting('debug_print_rewritten') <> 'off' THEN 'debug_print_rewritten'
	WHEN current_setting('debug_print_plan') <> 'off' THEN 'debug_print_plan'
	WHEN COALESCE(current_setting('auto_explain.log_min_duration', true), '-1') <> '-1' THEN 'auto_explain.log_min_duration'
	ELSE '' END`

const plansDisabled = `(` + unsafePlanLoggingSetting + `) = ''`

// Every path that binds an adoption key or a password verifier turns off
// these user-settable settings in the same transaction, and verifies the
// effective values afterward.
func suppressAdoptionDebugLogging(exec func(string) error) error {
	for _, q := range []string{
		"SET LOCAL debug_print_parse = off",
		"SET LOCAL debug_print_rewritten = off",
		"SET LOCAL debug_print_plan = off",
	} {
		if err := exec(q); err != nil {
			return ErrAdoptionKeyLogging
		}
	}
	return nil
}

// Suppress core error parameters locally. The runtime role cannot change
// successful-statement logging, so check it before binding in the same tx.
func (s *PostgresStore) bindAdoptionProject(tx *gorm.DB, project string) error {
	if err := suppressAdoptionDebugLogging(func(q string) error { return tx.Exec(q).Error }); err != nil {
		return err
	}
	if err := tx.Exec("SET LOCAL log_parameter_max_length_on_error = 0").Error; err != nil {
		return ErrAdoptionKeyLogging
	}
	var safe bool
	if err := tx.Raw(`SELECT ` + plansDisabled + ` AND current_setting('log_parameter_max_length_on_error') = '0' AND
		(current_setting('log_parameter_max_length')::integer = 0 OR (
		current_setting('log_statement') IN ('none', 'ddl') AND
		current_setting('log_min_duration_statement') = '-1' AND
		current_setting('log_min_duration_sample') = '-1' AND
		current_setting('log_transaction_sample_rate')::numeric = 0))`).Row().Scan(&safe); err != nil || !safe {
		return ErrAdoptionKeyLogging
	}
	return s.setAdoptionKey(tx, project)
}

// inProject runs f in a transaction bound to the project's rows.
func (s *PostgresStore) inProject(ctx context.Context, project string, f func(*gorm.DB) error) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := s.bindAdoptionProject(tx, project); err != nil {
			return err
		}
		return f(tx)
	})
}

var errBindAdoptionScope = errors.New("cannot bind adoption scope")

// Only bindAdoptionProject calls this, after checking the same transaction.
// Keep the sensitive argument out of GORM logging and discard server errors.
func (s *PostgresStore) setAdoptionKey(tx *gorm.DB, project string) error {
	if err := tx.Session(&gorm.Session{Logger: logger.Discard}).
		Exec("SELECT pg_catalog.set_config('devicechain.adoption_key', ?, true)", s.adoptionKeys[project]).Error; err != nil {
		return errBindAdoptionScope
	}
	return nil
}

// The digest pins the actor's issuer and subject, both UIDs, name,
// generation, declaration resolution and observed differences.
func (p issuedPlan) check(project string, actor Actor, target InventoryRecord, now time.Time, areas ResolveAreas, maxAge time.Duration) error {
	if p.ProjectID != project || p.ActorIncarnation != actor.Incarnation || !target.belongsTo(project) {
		return ErrNotFound
	}
	if p.ConsumedAt != nil || target.Adopted || target.ID != p.InstanceID || target.Binding.ClusterID != p.ClusterID ||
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

// requireGrant holds the grant until the transaction ends, so a revocation either precedes the
// decision it allows, which is then refused, or waits for it.
func requireGrant(tx *gorm.DB, project string, actor Actor, permission string) error {
	if actor.Issuer == "" || actor.Subject == "" || actor.Incarnation == "" || actor.Sid == "" {
		return ErrNotFound
	}
	var granted bool
	err := tx.Raw(`SELECT true FROM provider_project_grants
		WHERE project_id = ? AND issuer = ? AND subject = ? AND incarnation = ? AND permission = ? FOR SHARE`,
		project, actor.Issuer, actor.Subject, actor.Incarnation, permission).Scan(&granted).Error
	if err != nil || granted {
		return err
	}
	return ErrNotFound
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

// AcceptPlan serializes even different plans for the same inventory row, and consumes the plan's
// receipt: a digest is accepted once, even if its adoption is removed before it would expire.
// Locks are taken in one order by every writer here: grant, receipt, cluster, instance.
// Keep adopted set for overlapping readers. It confers no management rights.
func (s *PostgresStore) AcceptPlan(ctx context.Context, project string, actor Actor, digest string, areas ResolveAreas, maxAge time.Duration) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := requireGrant(tx, project, actor, PermissionAccept); err != nil {
			return err
		}
		if err := s.bindAdoptionProject(tx, project); err != nil {
			return err
		}
		var plan issuedPlan
		q := tx.Raw(`SELECT * FROM provider_adoption_plans WHERE project_id = ? AND digest = ? FOR UPDATE`,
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
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		if err := plan.check(project, actor, target, now, areas, maxAge); err != nil {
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
		consumed := tx.Exec("UPDATE provider_adoption_plans SET consumed_at = ? WHERE project_id = ? AND digest = ?", now, project, digest)
		if consumed.Error != nil {
			return consumed.Error
		}
		if consumed.RowsAffected != 1 {
			return ErrNotFound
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

// Only the instance side can issue an approval. Both authorization and
// submission require the same live decision on the exact adopted instance.
const approvalJoin = `JOIN provider_management_approvals p ON p.plan_digest = a.plan_digest
	AND p.instance_uid = a.instance_uid AND p.enrollment_uid = a.enrollment_uid
	AND p.revoked_at IS NULL`

type managementApproval struct {
	ID         string
	ConsumedAt *time.Time
}

func (a managementApproval) available() bool {
	return a.ID != "" && a.ConsumedAt == nil
}

// AuthorizeManagement is the provider's half of management. It consumes the
// instance's approval in the same transaction as the provider decision. Removing
// the authorization (including by cascade) never makes that approval usable again.
func (s *PostgresStore) AuthorizeManagement(ctx context.Context, project, instance, digest string, actor Actor) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := requireGrant(tx, project, actor, PermissionManage); err != nil {
			return err
		}
		if err := s.bindAdoptionProject(tx, project); err != nil {
			return err
		}
		var cluster string
		if err := tx.Raw(`SELECT cluster_id FROM provider_adoptions WHERE project_id = ? AND instance_id = ? AND plan_digest = ?`,
			project, instance, digest).Scan(&cluster).Error; err != nil {
			return err
		}
		if cluster == "" {
			return ErrStaleBinding
		}
		if err := lockCluster(tx, project, cluster); err != nil {
			return err
		}
		// The adoption is not locked: the authorization's reference to it takes that lock.
		var approval managementApproval
		if err := tx.Raw(`SELECT p.id, p.consumed_at FROM provider_instances `+adoptionJoin+" "+approvalJoin+`
			JOIN provider_clusters c ON c.id = a.cluster_id AND c.project_id = a.project_id
			WHERE a.project_id = ? AND a.instance_id = ? AND a.plan_digest = ? AND NOT provider_instances.deleting
			AND c.connected AND c.enrollment_verified AND c.registered_enrollment_uid = a.enrollment_uid
			AND c.current_enrollment_uid = a.enrollment_uid
			FOR SHARE OF provider_instances, c FOR UPDATE OF p`, project, instance, digest).Scan(&approval).Error; err != nil {
			return err
		}
		if !approval.available() {
			return ErrStaleBinding
		}
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		if err := tx.Exec("UPDATE provider_management_approvals SET consumed_at = ? WHERE id = ?", now, approval.ID).Error; err != nil {
			return err
		}
		result := tx.Exec(`INSERT INTO provider_management_authorizations
			(plan_digest, approval_id, actor_issuer, actor_subject, actor_incarnation, actor_sid, authorized_at)
			VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, digest, approval.ID, actor.Issuer, actor.Subject,
			actor.Incarnation, actor.Sid, now)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrStaleBinding
		}
		return nil
	})
}
