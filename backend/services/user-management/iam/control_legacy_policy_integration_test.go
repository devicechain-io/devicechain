// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package iam

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/partition"
	"github.com/devicechain-io/dc-microservice/rdb"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// v118TenantPolicy and v118InstancePolicy issue the statements that v1.18.0's setters issue.
// They lock only the tenant row, or nothing, and know nothing of an open activation.
func v118TenantPolicy(db *gorm.DB, tenant string) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`SELECT * FROM "iam_tenants" WHERE token = ? AND "iam_tenants"."deleted_at" IS NULL ORDER BY "iam_tenants"."id" LIMIT 1 FOR UPDATE`, tenant).Error; err != nil {
			return err
		}
		return v118Append(tx, tenant)
	})
}

func v118InstancePolicy(db *gorm.DB) error { return v118Append(db, "") }

func v118Append(db *gorm.DB, tenant string) error {
	current, err := newestControlAdmissionPolicy(db, tenant)
	if err != nil {
		return err
	}
	return db.Exec(`INSERT INTO "iam_control_admission_policy_revisions" ("tenant_id","revision","requested","actor","reason","created_at")
		VALUES (?,?,?,?,?,?) ON CONFLICT DO NOTHING`, tenant, current.Revision+1, "SHADOW", "old-operator", "overlap", time.Now()).Error
}

// A v1.18 user-management pod can write policy while an activation is open. Nothing commits
// over it: every step compares both revisions under the policy table lock. The operation then
// stays open, with the reason in its status. user-management may not close it alone: an owner
// that staged it refuses every other operation until it has released that stage.
func TestClaimsV20OldPolicyWriteStopsAnOpenActivation(t *testing.T) {
	for _, phase := range []string{prepareActivation, drainActivation, quiesceActivation, commitActivation, ackActivation, releaseActivation} {
		for _, scope := range []string{"tenant", "instance"} {
			t.Run(phase+"/"+scope, func(t *testing.T) {
				s, db, key := claimsStore(t, false)
				ctx := t.Context()
				_, err := s.EnsurePlacement(ctx, partition.DefaultP)
				require.NoError(t, err)
				c := testCoordinator(s)
				// The fixture dates answers with this host's clock. An owner uses its database's.
				owners := c.owners
				c.owners = func(ctx context.Context, census cr.Census, proof cj.ActivationProof, need cr.Requirement, release *cj.ActivationReceipt) (cj.ActivationReceipt, error) {
					r, err := owners(ctx, census, proof, need, release)
					if err != nil {
						return r, err
					}
					r.ObservedAt, err = rdb.WallNow(db, time.Now)
					r.ObservedAt = r.ObservedAt.UTC().Truncate(time.Microsecond)
					return r, err
				}
				status, err := c.Request(ctx, requested(key.tenant))
				require.NoError(t, err)
				for status.Phase != phase {
					require.Empty(t, status.Blockers)
					require.NoError(t, c.Resume(ctx))
					status, err = c.Status(ctx, key.tenant)
					require.NoError(t, err)
				}
				if scope == "tenant" {
					require.NoError(t, v118TenantPolicy(db, key.tenant))
				} else {
					require.NoError(t, v118InstancePolicy(db))
				}
				before, err := s.ControlAdmissionPolicy(ctx, key.tenant)
				require.NoError(t, err)
				var row journalRequest
				require.NoError(t, db.Take(&row).Error)
				for range 2 {
					require.ErrorIs(t, c.resume(ctx, row), ErrControlAdmissionPolicyRevision)
					// A failed pass keeps its lease until it expires.
					require.NoError(t, db.Exec("UPDATE iam_control_activation_requests SET lease_owner = NULL, lease_until = NULL").Error)
				}
				after, err := s.ControlAdmissionPolicy(ctx, key.tenant)
				require.NoError(t, err)
				require.Equal(t, before, after, "a refused step wrote policy")
				stopped := []cj.ReadinessBlocker{{Area: cj.UserManagement, Code: "POLICY_CHANGED"}}
				status, err = c.Status(ctx, key.tenant)
				require.NoError(t, err)
				require.Equal(t, phase, status.Phase)
				require.Equal(t, stopped, status.Blockers)
				require.True(t, status.Fenced)
				require.False(t, status.Active)
				require.Equal(t, control.ModeShadow, status.Effective)
				// A return queues behind it, and says that it waits for the same reason.
				status, err = c.Request(ctx, ControlRequest{Tenant: key.tenant, Target: control.ModeShadow, RequestID: "back", Reason: "stop", Actor: "operator",
					ExpectedRevision: after.Revision, ExpectedEffectiveRevision: after.Revision + after.InstanceRevision})
				require.NoError(t, err)
				require.Equal(t, "QUEUED", status.Phase)
				require.Equal(t, stopped, status.Blockers)
			})
		}
	}
}
