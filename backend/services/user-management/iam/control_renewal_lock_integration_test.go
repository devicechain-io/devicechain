// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package iam

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const policyTable = "iam_control_admission_policy_revisions"

// Renewals of different tenants run side by side, and every writer of the policy table waits
// for them: an insert takes ROW EXCLUSIVE, every other transition SHARE ROW EXCLUSIVE.
func TestRenewalsShareThePolicyTablePostgres(t *testing.T) {
	s, db, key := claimsStore(t, false)
	_, err := s.EnsurePlacement(t.Context(), 4)
	require.NoError(t, err)
	peer, err := s.TenantByToken(t.Context(), "peer")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	take := func(mode string) error {
		return db.Transaction(func(tx *gorm.DB) error {
			return tx.Exec("LOCK TABLE " + policyTable + " IN " + mode + " MODE NOWAIT").Error
		})
	}
	require.NoError(t, s.renewActivation(ctx, key, func(tx *gorm.DB, _ ControlAdmissionPolicyRevision, _ activationPlace) error {
		var modes []string
		require.NoError(t, tx.Raw(`SELECT mode FROM pg_locks WHERE pid = pg_backend_pid() AND granted AND relation = ?::regclass ORDER BY mode`, policyTable).Scan(&modes).Error)
		require.Equal(t, []string{"AccessShareLock", "ShareLock"}, modes)
		for _, writer := range []string{"ROW EXCLUSIVE", "SHARE ROW EXCLUSIVE"} {
			require.True(t, rdb.IsLockNotAvailable(take(writer)), writer)
		}
		// An older release inserts without taking the table lock first.
		err := db.Transaction(func(old *gorm.DB) error {
			require.NoError(t, old.Exec("SET LOCAL lock_timeout = '200ms'").Error)
			_, err := appendControlAdmissionPolicy(old, ControlAdmissionPolicyRevision{TenantId: "peer", Revision: 1}, control.ModeShadow, 1, "operator", "slips in")
			return err
		})
		require.True(t, rdb.IsLockNotAvailable(err), "%v", err)
		return s.renewActivation(ctx, journalKey{tenant: "peer", incarnation: peer.ID}, func(*gorm.DB, ControlAdmissionPolicyRevision, activationPlace) error { return nil })
	}))
	require.NoError(t, take("SHARE ROW EXCLUSIVE"))
	// A renewal cannot go on to insert: two of them would wait for each other.
	err = s.renewActivation(ctx, key, func(tx *gorm.DB, p ControlAdmissionPolicyRevision, _ activationPlace) error {
		_, err := appendControlAdmissionPolicy(tx, p, control.ModeShadow, p.Revision, "operator", "from a renewal")
		return err
	})
	require.Equal(t, "25006", rdb.SQLState(err), "%v", err)
}

// Two pods that renew one tenant at once each sign a valid statement, and the later one was
// also issued later, so an owner that keeps the newest ends with one of them.
func TestTwoPodsRenewingOneTenantPostgres(t *testing.T) {
	s, db, initial, _ := intervalFixture(t)
	c := policyEpochCoordinator(s, db)
	resumeUntil(t, c, initial.TenantId, completeActivation)
	releases, err := c.releasedTenants(t.Context(), "", 0)
	require.NoError(t, err)
	require.Len(t, releases, 1)
	const each = 25
	var mu sync.Mutex
	var issued []time.Time
	var pods sync.WaitGroup
	for range 2 {
		pods.Go(func() {
			var last time.Time
			for range each {
				raw, err := c.releasedStatement(t.Context(), releases[0])
				if err != nil {
					t.Errorf("renewal: %v", err)
					return
				}
				payload, err := c.keys.Verify(db, cj.PurposeReleasedContinuity, raw)
				var got cj.Continuity
				if err != nil || json.Unmarshal(payload, &got) != nil || got.Epoch != releases[0].Epoch || !got.IssuedAt.After(last) {
					t.Errorf("statement %+v after %s: %v", got, last, err)
					return
				}
				last = got.IssuedAt
				mu.Lock()
				issued = append(issued, last)
				mu.Unlock()
			}
		})
	}
	pods.Wait()
	slices.SortFunc(issued, time.Time.Compare)
	require.Len(t, slices.CompactFunc(issued, time.Time.Equal), 2*each, "two statements share one issue time")
}
