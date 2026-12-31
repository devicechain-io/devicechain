// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"crypto/rand"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrRegistration = errors.New("invalid or superseded cluster registration")

// RegistrationRequest pins the enrollment verified by the operator. Claim is
// explicit takeover of a legacy row. Renew and remove pin the generation too.
type RegistrationRequest struct {
	Request, ClusterID, EnrollmentUID, Operation, ExpectedGeneration string
}

type Registration struct {
	Generation, State string
}

type providerRegistration struct {
	RegistrationRequest          `gorm:"embedded"`
	Registration                 `gorm:"embedded"`
	Operator, Binding, ProjectID string
}

type providerCluster struct {
	ID, ProjectID, RegisteredEnrollmentUID, RegistrationGeneration, RegistrationState string
}

// ClusterRegistration reads the live fence and all distinct reader intents in
// one statement. An interrupted renewal can leave any earlier account in use.
func (g GrantOperator) ClusterRegistration(ctx context.Context, id string) (string, Registration, []string, error) {
	var rows []struct{ UID, Generation, State, Intent string }
	err := g.DB.WithContext(ctx).Raw(`SELECT DISTINCT c.registered_enrollment_uid AS uid,
		c.registration_generation AS generation, c.registration_state AS state, COALESCE(r.generation,'') AS intent
		FROM provider_clusters c LEFT JOIN provider_registrations r
		ON r.project_id = c.project_id AND r.cluster_id = c.id AND r.enrollment_uid = c.registered_enrollment_uid
		WHERE c.project_id = ? AND c.id = ? ORDER BY intent`, g.Project, id).Scan(&rows).Error
	if err != nil || len(rows) == 0 || rows[0].UID == "" {
		return "", Registration{}, nil, ErrRegistration
	}
	var generations []string
	for _, row := range rows {
		if row.Intent != "" {
			generations = append(generations, row.Intent)
		}
	}
	first := rows[0]
	return first.UID, Registration{first.Generation, first.State}, generations, nil
}

// ClusterRemoval names the request that removed the cluster, which alone can be
// repeated. Its result has a generation of its own that no request accepts.
func (g GrantOperator) ClusterRemoval(ctx context.Context, id string) (request, expected string, err error) {
	var row struct{ Request, ExpectedGeneration string }
	err = g.DB.WithContext(ctx).Raw(`SELECT r.request, r.expected_generation
		FROM provider_clusters c JOIN provider_registrations r
		ON r.project_id = c.project_id AND r.cluster_id = c.id AND r.generation = c.registration_generation
		WHERE c.project_id = ? AND c.id = ? AND c.registration_state = 'removed' AND r.operation = 'remove'`,
		g.Project, id).Scan(&row).Error
	if err != nil || row.Request == "" {
		return "", "", ErrRegistration
	}
	return row.Request, row.ExpectedGeneration, nil
}

// RegisterCluster commits intent before credential publication, or disables
// immediately on remove. A finished replay reports history, not authority.
func (g GrantOperator) RegisterCluster(ctx context.Context, q RegistrationRequest) (Registration, error) {
	return g.registration(ctx, q, "")
}

// ActivateCluster commits only after the restricted credential was verified
// and published. Even an activation retry must still own the live generation.
func (g GrantOperator) ActivateCluster(ctx context.Context, q RegistrationRequest, generation string) error {
	if generation == "" {
		return ErrRegistration
	}
	_, err := g.registration(ctx, q, generation)
	return err
}

func (g GrantOperator) registration(ctx context.Context, q RegistrationRequest, activate string) (Registration, error) {
	if !validRequestID(q.Request) || q.ClusterID == "" || q.EnrollmentUID == "" {
		return Registration{}, ErrRegistration
	}
	r := providerRegistration{RegistrationRequest: q, Operator: g.Operator, Binding: g.Binding, ProjectID: g.Project}
	err := g.locked(ctx, func(tx *gorm.DB) error {
		if done, err := g.receipt(tx); err != nil || !done {
			return errGrant
		}
		var saved providerRegistration
		find := tx.Where("request = ?", q.Request).Limit(1).Find(&saved)
		if find.Error != nil {
			return find.Error
		}
		if find.RowsAffected == 0 {
			if activate != "" {
				return ErrRegistration
			}
			return r.reserve(tx)
		}
		r.Registration = saved.Registration
		if saved != r {
			return ErrRegistration
		}
		if activate == "" && r.State != "preparing" {
			return nil
		}
		if r.Generation == "" || (activate != "" && activate != r.Generation) {
			return ErrRegistration
		}
		target := tx.Model(&providerCluster{ID: q.ClusterID}).Where("id = ? AND project_id = ? AND registered_enrollment_uid = ? AND registration_generation = ? AND registration_state = ?",
			q.ClusterID, g.Project, q.EnrollmentUID, r.Generation, r.State)
		if activate == "" || r.State == "active" {
			var n int64
			if err := target.Count(&n).Error; err != nil {
				return err
			}
			if n != 1 {
				return ErrRegistration
			}
			return nil
		}
		if r.State != "preparing" {
			return ErrRegistration
		}
		res := target.Update("registration_state", "active")
		if res.Error != nil || res.RowsAffected != 1 {
			return ErrRegistration
		}
		return tx.Model(&providerRegistration{}).Where("request = ?", q.Request).Update("state", "active").Error
	})
	if err != nil {
		return Registration{}, err
	}
	return r.Registration, nil
}

func (r *providerRegistration) reserve(tx *gorm.DB) error {
	q := r.RegistrationRequest
	r.Registration = Registration{rand.Text(), "preparing"}
	var row providerCluster
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ?", q.ClusterID).Take(&row).Error
	missing := errors.Is(err, gorm.ErrRecordNotFound)
	if err != nil && !missing {
		return err
	}
	// The unique index covers only preparing and active registrations.
	// A legacy enrollment in any project requires an explicit claim first.
	add := q.Operation == "add" && q.ExpectedGeneration == ""
	if add && (missing || row.RegistrationState == "removed") {
		var legacy providerCluster
		found := tx.Clauses(clause.Locking{Strength: "SHARE"}).
			Where("registered_enrollment_uid = ? AND registration_state = '' AND id <> ?", q.EnrollmentUID, q.ClusterID).
			Limit(1).Find(&legacy)
		if found.Error != nil {
			return found.Error
		}
		if found.RowsAffected != 0 {
			return ErrRegistration
		}
	}
	if missing && add {
		if err := tx.Exec(`INSERT INTO provider_clusters
			(id, project_id, registered_enrollment_uid, registration_generation, registration_state)
			VALUES (?,?,?,?,?)`, q.ClusterID, r.ProjectID, q.EnrollmentUID, r.Generation, r.State).Error; err != nil {
			return err
		}
		return tx.Create(r).Error
	}
	if missing || row.ProjectID != r.ProjectID || row.RegisteredEnrollmentUID != q.EnrollmentUID {
		return ErrRegistration
	}
	current := Registration{row.RegistrationGeneration, row.RegistrationState}
	target := tx.Model(&row).Where("id = ? AND project_id = ? AND registration_generation = ?", q.ClusterID, r.ProjectID, current.Generation)
	switch {
	case add && current.State == "active":
		r.Registration = current
		return tx.Create(r).Error
	case q.Operation == "claim" && current == (Registration{}) && q.ExpectedGeneration == "":
	case add && current.State == "removed":
	case q.Operation == "renew" && current.State == "active" && q.ExpectedGeneration == current.Generation:
	case q.Operation == "remove" && (current.State == "active" || current.State == "preparing") && q.ExpectedGeneration == current.Generation:
		r.State = "removed"
	default:
		return ErrRegistration
	}
	res := target.Updates(map[string]any{"registration_generation": r.Generation, "registration_state": r.State,
		"connected": false, "enrollment_verified": false, "current_enrollment_uid": "", "checked_at": nil, "executor": nil})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return ErrRegistration
	}
	return tx.Create(r).Error
}
