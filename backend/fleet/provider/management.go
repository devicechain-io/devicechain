// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"net/http"
	"strings"
	"time"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// Management states. An instance is changed only when both sides agreed: its owner on the
// instance's own cluster, and the provider here.
const (
	ManagementNotAdopted = "notAdopted"
	// ManagementNotApproved waits for the instance's owner (dcctl executor manage).
	ManagementNotApproved = "awaitingInstance"
	// ManagementApproved waits for the provider.
	ManagementApproved = "awaitingProvider"
	ManagementActive   = "managed"
	// ManagementRemoved is an approval the provider used and then lost: the owner must approve again.
	ManagementRemoved = "approvalSpent"
)

// Management is where the two approvals of one instance stand.
type Management struct {
	State string `json:"state"`
	// PlanDigest is the accepted adoption plan, which the instance's owner approves by name.
	PlanDigest string     `json:"planDigest,omitempty"`
	ApprovedAt *time.Time `json:"approvedAt,omitempty"`
}

type managementRow struct {
	PlanDigest, ApprovalID, Authorized string
	ApprovedAt, ConsumedAt             *time.Time
}

func (r managementRow) view() Management {
	m := Management{State: ManagementNotAdopted, PlanDigest: r.PlanDigest}
	switch {
	case r.PlanDigest == "":
	case r.ApprovalID == "":
		m.State = ManagementNotApproved
	case r.ConsumedAt == nil:
		m.State = ManagementApproved
	case r.Authorized != r.ApprovalID:
		m.State = ManagementRemoved
	default:
		m.State = ManagementActive
	}
	if r.ApprovalID != "" && r.ApprovedAt != nil {
		at := r.ApprovedAt.UTC()
		m.ApprovedAt = &at
	}
	return m
}

// Management reads both approvals of one instance under the project's adoption key.
func (s *PostgresStore) Management(ctx context.Context, project, instance string) (Management, error) {
	var out Management
	err := s.inProject(ctx, project, func(tx *gorm.DB) error {
		var rows []managementRow
		if err := tx.Raw(`SELECT coalesce(a.plan_digest, '') AS plan_digest, coalesce(p.id, '') AS approval_id,
			coalesce(m.approval_id, '') AS authorized, p.approved_at, p.consumed_at
			FROM provider_instances LEFT `+adoptionJoin+` LEFT `+approvalJoin+`
			LEFT JOIN provider_management_authorizations m ON m.plan_digest = a.plan_digest
			WHERE provider_instances.project_id = ? AND provider_instances.id = ?`, project, instance).Scan(&rows).Error; err != nil {
			return err
		}
		if len(rows) != 1 {
			return ErrNotFound
		}
		out = rows[0].view()
		return nil
	})
	return out, err
}

// storeManagedInstances records the owner's decisions carried by the verified enrollment, in the
// observation's transaction. An entry that is gone or changed is revoked for good, with the
// authorization that used it. An entry counts only for an instance this cluster listed under this
// enrollment; whether its plan is the accepted one is checked when it is used.
func (s *PostgresStore) storeManagedInstances(tx *gorm.DB, project, cluster, enrollment string, managed []dcv1beta1.ManagedInstance) error {
	// An observer whose login row security applies to needs the project's key to see what it
	// recorded. Without one it keeps observing, and records no approval.
	var scoped bool
	if err := tx.Raw("SELECT row_security_active('provider_management_approvals')").Scan(&scoped).Error; err != nil {
		return err
	}
	if scoped {
		if s.adoptionKeys[project] == "" {
			return nil
		}
		if err := s.bindAdoptionProject(tx, project); err != nil {
			return err
		}
	}
	type approval struct{ ID, PlanDigest, InstanceUID string }
	listed := make(map[approval]bool, len(managed))
	for _, m := range managed {
		listed[approval{m.ApprovalID, strings.TrimPrefix(m.PlanDigest, "sha256:"), m.InstanceUID}] = true
	}
	var live []approval
	if err := tx.Raw(`SELECT id, plan_digest, instance_uid FROM provider_management_approvals
		WHERE enrollment_uid = ? AND revoked_at IS NULL ORDER BY id FOR UPDATE`, enrollment).Scan(&live).Error; err != nil {
		return err
	}
	now, err := rdb.WallNow(tx, time.Now)
	if err != nil {
		return err
	}
	for _, a := range live {
		if listed[a] {
			continue
		}
		if err := tx.Exec("UPDATE provider_management_approvals SET revoked_at = ? WHERE id = ?", now, a.ID).Error; err != nil {
			return err
		}
		if err := tx.Exec("DELETE FROM provider_management_authorizations WHERE approval_id = ?", a.ID).Error; err != nil {
			return err
		}
	}
	for _, m := range managed {
		// A repeated or spent id inserts nothing, so it can never restore access.
		if err := tx.Exec(`INSERT INTO provider_management_approvals (id, project_id, plan_digest, instance_uid, enrollment_uid, approved_at)
			SELECT ?, i.project_id, ?, i.instance_uid, i.enrollment_uid, ? FROM provider_instances i
			WHERE i.project_id = ? AND i.cluster_id = ? AND i.enrollment_uid = ? AND i.instance_uid = ? AND i.instance_name = ?
			ON CONFLICT DO NOTHING`, m.ApprovalID, strings.TrimPrefix(m.PlanDigest, "sha256:"), m.ApprovedAt.UTC(),
			project, cluster, enrollment, m.InstanceUID, m.Name).Error; err != nil {
			return err
		}
	}
	return nil
}

func (h *handler) management(w http.ResponseWriter, r *http.Request, project string, _ Actor) {
	view, err := h.store.Management(r.Context(), project, r.PathValue("id"))
	if err != nil {
		storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// manage is the provider's confirmation. It needs the instance's own approval first.
func (h *handler) manage(w http.ResponseWriter, r *http.Request, project string, actor Actor) {
	digest, ok := planDigest(w, r)
	if !ok {
		return
	}
	if err := h.store.AuthorizeManagement(r.Context(), project, r.PathValue("id"), digest, actor); err != nil {
		storeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
