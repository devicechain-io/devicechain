// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"crypto/sha256"
	"testing"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The identity package imports this one, so the coordinator meets the real signer only in
// an external test. These are the fixtures that test needs.

var ErrActivationFencedForTest = errActivationFenced

const (
	PrepareActivationForTest  = prepareActivation
	CompleteActivationForTest = completeActivation
)

func ActivationStoreForTest(t *testing.T) (*Store, *rdb.RdbManager, ControlRequest) {
	t.Helper()
	c, in := placedCoordinatorFixture(t)
	return c.store, c.store.db, in
}

func ArmedCoordinatorForTest(s *Store, keys cr.Keys) *Coordinator {
	c := testCoordinator(s)
	c.keys = keys
	// The coordinator refuses a receipt from the database's future, and a container's clock
	// can run behind the host's.
	c.owners = func(ctx context.Context, v cr.Census, p cj.ActivationProof, w cr.Requirement, d *cj.ActivationReceipt) (cj.ActivationReceipt, error) {
		r, err := ownerFixture(ctx, v, p, w, d)
		if err != nil {
			return r, err
		}
		now, err := rdb.WallNow(s.sys(ctx), time.Now)
		r.ObservedAt = now.UTC().Truncate(time.Microsecond)
		return r, err
	}
	return c
}

// WithUserManagementPodsForTest copies c with another answer about user-management's pods.
func WithUserManagementPodsForTest(c *Coordinator, pods []cr.Writer) *Coordinator {
	out := *c
	out.scan = func(context.Context, string, string) cr.Census {
		census := cleanCensus()
		census.Writers[cj.UserManagement] = pods
		return census
	}
	return &out
}

func OnOwnerCallForTest(c *Coordinator, called func()) {
	owners := c.owners
	c.owners = func(ctx context.Context, v cr.Census, p cj.ActivationProof, w cr.Requirement, d *cj.ActivationReceipt) (cj.ActivationReceipt, error) {
		called()
		return owners(ctx, v, p, w, d)
	}
}

// ExpireLeaseForTest lets the next pass start without waiting out the last one's lease.
func ExpireLeaseForTest(t *testing.T, s *Store) {
	t.Helper()
	require.NoError(t, s.sys(t.Context()).Model(&journalRequest{}).Where("finished_at IS NULL").
		UpdateColumns(map[string]any{"lease_owner": nil, "lease_until": nil}).Error)
}

// StoredReceiptForTest reads one receipt, and ReplaceEvidenceForTest rewrites its evidence
// with a matching digest, as a writer with direct database access could.
func StoredReceiptForTest(t *testing.T, s *Store, owner string, kind cj.ReceiptKind) cj.ActivationReceipt {
	t.Helper()
	var r journalReceipt
	require.NoError(t, s.sys(t.Context()).Where("owner = ? AND kind = ?", owner, kind).Take(&r).Error)
	return r.ActivationReceipt
}

func ReplaceEvidenceForTest(t *testing.T, s *Store, owner string, kind cj.ReceiptKind, evidence []byte) {
	t.Helper()
	sum := sha256.Sum256(evidence)
	out := s.sys(t.Context()).Model(&journalReceipt{}).Where("owner = ? AND kind = ?", owner, kind).
		UpdateColumns(map[string]any{"evidence": evidence, "evidence_hash": sum[:]})
	require.NoError(t, out.Error)
	require.EqualValues(t, 1, out.RowsAffected)
}

func SystemDBForTest(ctx context.Context, s *Store) *gorm.DB { return s.sys(ctx) }
