// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// GrantOperator uses a separate operator login. It deliberately is not a
// method of PostgresStore or part of the HTTP server's store interface.
type GrantOperator struct {
	// BeforePrepareCommit fences the project and verifier as one write.
	// BeforeCommit covers the project-locked transactions, including restore.
	BeforeCommit                                                       func(context.Context) error
	BeforePrepareCommit                                                func(context.Context) error
	DB                                                                 *gorm.DB
	Project, Binding, Operator, Issuer, ExternalIssuer, ExternalClient string
}

type providerProject struct{ ID string }
type providerAdoptionKey struct {
	ProjectID string
	KeyHash   []byte
}

type providerBootstrap struct {
	ID, Binding, Subject, Incarnation, Operator string
	CreatedAt                                   time.Time
}

type providerGrantAction struct {
	Request, Operator, Operation, ProjectID, Issuer, Subject, Incarnation, Permission string
	CreatedAt                                                                         time.Time
}

// grantable are the permissions an operator may grant.
var grantable = []string{PermissionRead, PermissionPlan, PermissionAccept, PermissionUsage, PermissionManage, PermissionRequest, PermissionApprove, PermissionPlace}

// firstAdministrator are the permissions Finalize gives the first administrator. It is a list of
// its own, so that a new grantable permission is never handed out by default: acting on an
// instance is always an explicit grant.
var firstAdministrator = []string{PermissionRead, PermissionPlan, PermissionAccept, PermissionUsage}

var errGrant = errors.New("invalid provider grant operation or stale bootstrap")

func (g GrantOperator) locked(ctx context.Context, fn func(*gorm.DB) error) error {
	if g.Project == "" || g.Operator == "" || g.Binding == "" || g.Issuer == "" || g.Issuer == g.ExternalIssuer {
		return errGrant
	}
	return g.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row providerProject
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", g.Project).Take(&row).Error; err != nil || row.ID != g.Project {
			return errGrant
		}
		if err := fn(tx); err != nil {
			return err
		}
		if g.BeforeCommit != nil {
			return g.BeforeCommit(ctx)
		}
		return nil
	})
}

// Prepare creates the project and stores only its adoption key verifier.
// A retry may find the exact pair, never attach a key to a different project.
func (g GrantOperator) Prepare(ctx context.Context, hash []byte, resume bool) error {
	if len(hash) != 32 || g.Project == "" || g.Operator == "" || g.Binding == "" {
		return errGrant
	}
	return g.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if tx.Dialector.Name() == "postgres" {
			if err := tx.Exec("LOCK TABLE provider_projects IN EXCLUSIVE MODE").Error; err != nil {
				return err
			}
		}
		var n int64
		if err := tx.Model(&providerProject{}).Count(&n).Error; err != nil {
			return err
		}
		if n != 0 {
			if !resume || n != 1 || !g.matchesVerifier(tx, hash) {
				return errGrant
			}
		} else {
			if err := tx.Create(&providerProject{ID: g.Project}).Error; err != nil {
				return err
			}
			if err := tx.Create(&providerAdoptionKey{ProjectID: g.Project, KeyHash: hash}).Error; err != nil {
				return err
			}
		}
		if g.BeforePrepareCommit != nil {
			return g.BeforePrepareCommit(ctx)
		}
		return nil
	})
}

func (g GrantOperator) matchesVerifier(tx *gorm.DB, hash []byte) bool {
	var keys []providerAdoptionKey
	return len(hash) == 32 && tx.Limit(2).Find(&keys).Error == nil && len(keys) == 1 &&
		keys[0].ProjectID == g.Project && bytes.Equal(keys[0].KeyHash, hash)
}

// Restore only accepts an existing preparation. Finalization is optional.
// Keep the old tuples outside every live authorization query, including
// older readers. The receipt makes replay safe after a lost commit reply.
func (g GrantOperator) Restore(ctx context.Context, request, cluster string, hash []byte) error {
	if request == "" || cluster == "" {
		return errGrant
	}
	return g.locked(ctx, func(tx *gorm.DB) error {
		var n int64
		if tx.Model(&providerProject{}).Count(&n).Error != nil || n != 1 || !g.matchesVerifier(tx, hash) {
			return errGrant
		}
		if _, err := g.receipt(tx); err != nil {
			return err
		}
		var prior []providerGrantAction
		if err := tx.Where("request = ?", request).Find(&prior).Error; err != nil {
			return err
		}
		if len(prior) != 0 {
			a := prior[0]
			if a.Operation != "restore" || a.Subject != cluster || a.ProjectID != g.Project || a.Incarnation != g.Binding {
				return errGrant
			}
			return nil
		}
		if err := tx.Create(&providerGrantAction{Request: request, Operator: g.Operator, Operation: "restore", ProjectID: g.Project, Issuer: g.Issuer, Subject: cluster, Incarnation: g.Binding}).Error; err != nil {
			return err
		}
		if err := tx.Exec(`INSERT INTO provider_quarantines (project_id, issuer, subject, incarnation, permission)
SELECT project_id, issuer, subject, incarnation, permission FROM provider_project_grants
WHERE project_id = ? AND issuer <> ? ON CONFLICT DO NOTHING`, g.Project, g.Issuer).Error; err != nil {
			return err
		}
		return tx.Exec("DELETE FROM provider_project_grants WHERE project_id = ? AND issuer <> ?", g.Project, g.Issuer).Error
	})
}

// Restored proves this database holds the restore that quarantined its
// external grants: the prepared project, no conflicting receipt (a restore
// may precede finalization) and the restore action this request recorded
// for the new cluster. A snapshot from before the restore matches on
// everything else.
func (g GrantOperator) Restored(ctx context.Context, request, cluster string) error {
	if request == "" || cluster == "" {
		return errGrant
	}
	tx := g.DB.WithContext(ctx)
	var n int64
	if tx.Model(&providerProject{}).Where("id = ?", g.Project).Count(&n).Error != nil || n != 1 {
		return errGrant
	}
	if _, err := g.receipt(tx); err != nil {
		return errGrant
	}
	var actions []providerGrantAction
	if err := tx.Where("request = ?", request).Limit(2).Find(&actions).Error; err != nil || len(actions) != 1 {
		return errGrant
	}
	if a := actions[0]; a.Operation != "restore" || a.Subject != cluster || a.ProjectID != g.Project || a.Incarnation != g.Binding {
		return errGrant
	}
	return nil
}

func (g GrantOperator) receipt(tx *gorm.DB) (bool, error) {
	var rows []providerBootstrap
	if err := tx.Limit(2).Find(&rows).Error; err != nil {
		return false, err
	}
	if len(rows) == 0 {
		return false, nil
	}
	if len(rows) != 1 || rows[0].Binding != g.Binding || rows[0].ID != g.Project {
		return false, errGrant
	}
	return true, nil
}

func (g GrantOperator) Completed(ctx context.Context) (bool, error) {
	return g.receipt(g.DB.WithContext(ctx))
}

// Finalize is called while UM holds the original, enrolled identity row.
// The project lock serializes it with explicit revocations. A receipt is
// final even when every grant has since been removed.
func (g GrantOperator) Finalize(ctx context.Context, subject, incarnation string) error {
	if subject == "" || incarnation == "" {
		return errGrant
	}
	return g.locked(ctx, func(tx *gorm.DB) error {
		done, err := g.receipt(tx)
		if err != nil {
			return err
		}
		if done {
			return nil
		}
		for _, permission := range firstAdministrator {
			if err := g.insert(tx, Actor{Issuer: g.Issuer, Subject: subject, Incarnation: incarnation}, permission); err != nil {
				return err
			}
		}
		return tx.Create(&providerBootstrap{ID: g.Project, Binding: g.Binding, Operator: g.Operator, Subject: subject, Incarnation: incarnation}).Error
	})
}

func (g GrantOperator) insert(tx *gorm.DB, a Actor, permission string) error {
	return tx.Exec(`INSERT INTO provider_project_grants (project_id,issuer,subject,incarnation,permission)
VALUES (?,?,?,?,?) ON CONFLICT DO NOTHING`, g.Project, a.Issuer, a.Subject, a.Incarnation, permission).Error
}

// Change accepts only a pinned built-in incarnation, or an exact external
// subject in the configured client namespace. Revoke may name a past epoch.
func (g GrantOperator) Change(ctx context.Context, request, op, issuer, subject, incarnation, permission string) error {
	if request == "" || subject == "" || (op != "grant" && op != "regrant" && op != "revoke") || !slices.Contains(grantable, permission) {
		return errGrant
	}
	switch issuer {
	case g.Issuer:
		if incarnation == "" || op == "regrant" {
			return errGrant
		}
	case g.ExternalIssuer:
		if issuer == "" || g.ExternalClient == "" || incarnation != "" {
			return errGrant
		}
		incarnation = ExternalIdentityIncarnationPrefix + g.ExternalClient
	default:
		return errGrant
	}
	return g.locked(ctx, func(tx *gorm.DB) error {
		if done, err := g.receipt(tx); err != nil || !done {
			return errGrant
		}
		action := providerGrantAction{Request: request, Operator: g.Operator, Operation: op, ProjectID: g.Project, Issuer: issuer, Subject: subject, Incarnation: incarnation, Permission: permission}
		if err := tx.Create(&action).Error; err != nil {
			return err
		}
		if op == "grant" || op == "regrant" {
			if issuer == g.ExternalIssuer {
				// A plain grant cannot bypass review. Consuming the exact entry,
				// auditing the decision and restoring access commit together.
				res := tx.Exec("DELETE FROM provider_quarantines WHERE project_id = ? AND issuer = ? AND subject = ? AND incarnation = ? AND permission = ?", g.Project, issuer, subject, incarnation, permission)
				if res.Error != nil || (res.RowsAffected == 1) != (op == "regrant") {
					return errGrant
				}
			}
			return g.insert(tx, Actor{Issuer: issuer, Subject: subject, Incarnation: incarnation}, permission)
		}
		res := tx.Exec("DELETE FROM provider_project_grants WHERE project_id = ? AND issuer = ? AND subject = ? AND incarnation = ? AND permission = ?", g.Project, issuer, subject, incarnation, permission)
		if res.Error != nil || res.RowsAffected != 1 {
			return errGrant
		}
		return nil
	})
}
