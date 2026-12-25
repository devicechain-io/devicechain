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
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type pausedContinuityKeys struct {
	fixtureKeys
	prepare, signing func()
	calls            int
}

func (k *pausedContinuityKeys) WithContinuitySigner(db *gorm.DB, issue func(continuitySignature) error) error {
	if k.prepare != nil {
		k.prepare()
	}
	return fixtureContinuity(db, k, func(sign continuitySignature) error {
		return issue(func(purpose cj.ActivationPurpose, b []byte) ([]byte, error) {
			k.calls++
			if k.signing != nil {
				k.signing()
			}
			return sign(purpose, b)
		})
	})
}

func TestClaimsV20ContinuityFence(t *testing.T) {
	for _, phase := range []string{commitActivation, completeActivation} {
		for _, first := range []string{"sign", "fence"} {
			t.Run(phase+"/"+first, func(t *testing.T) {
				s, db, initial, _ := intervalFixture(t)
				c := policyEpochCoordinator(s, db)
				resumeUntil(t, c, initial.TenantId, phase)
				var row journalRequest
				require.NoError(t, initial.key().request(db).Take(&row).Error)
				_, hash, err := c.proofs(db, row)
				require.NoError(t, err)
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				var lease int64
				if phase == commitActivation {
					lease, err = claimJournalLease(db, row.key(), c.worker, 0, time.Minute)
					require.NoError(t, err)
				}
				issue := func() ([]byte, error) {
					if phase == completeActivation {
						return c.ReleasedContinuity(ctx, row.TenantId)
					}
					return c.continuity(ctx, row, lease, row.proof(hash), &cj.ErasureFloors{})
				}
				fence := func() error {
					if phase == completeActivation {
						return c.fenceRelease(ctx, row, "PARTICIPATION_LOST")
					}
					return c.withLeasedRequest(ctx, row, lease, func(tx *gorm.DB, _ ControlAdmissionPolicyRevision, _ time.Time) error {
						return c.recordDeliveryLoss(tx, row, "PARTICIPATION_LOST")
					})
				}
				k := &pausedContinuityKeys{fixtureKeys: c.keys.(fixtureKeys)}
				c.keys = k
				if first == "sign" {
					done := make(chan error, 1)
					k.signing = func() {
						go func() { done <- fence() }()
						awaitLock(t, ctx, s, "iam_tenants", done)
					}
					raw, err := issue()
					require.NoError(t, err)
					require.Equal(t, 1, k.calls)
					require.NoError(t, <-done)
					purpose := cj.PurposeContinuity
					if phase == completeActivation {
						purpose = cj.PurposeReleasedContinuity
					}
					_, err = k.Verify(db, purpose, raw)
					require.NoError(t, err)
					k.signing = nil
				} else {
					// Key preparation must have no admission lock. The competing
					// decision commits before the actual signature is attempted.
					k.prepare = func() { require.NoError(t, fence()) }
					raw, err := issue()
					require.Error(t, err)
					require.Nil(t, raw)
					require.Zero(t, k.calls)
					k.prepare = nil
				}
				held, err := row.deliveryFenced(db)
				require.NoError(t, err)
				require.True(t, held)
				if phase == commitActivation {
					// Even a new worker lease cannot bypass outstanding holds.
					lease, err = claimJournalLease(db, row.key(), c.worker, 0, time.Minute)
					require.NoError(t, err)
				}
				before := k.calls
				raw, err := issue()
				require.ErrorIs(t, err, errActivationFenced)
				require.Nil(t, raw)
				require.Equal(t, before, k.calls)
			})
		}
	}
}

func TestClaimsV20ContinuityDormant(t *testing.T) {
	s, db, row, _ := intervalFixture(t)
	c := policyEpochCoordinator(s, db)
	c.canEnforce = control.Enforced
	k := &pausedContinuityKeys{fixtureKeys: c.keys.(fixtureKeys)}
	k.prepare = func() { t.Fatal("opened the key") }
	c.keys = k
	c.scan = func(context.Context, string, string) cr.Census {
		t.Fatal("contacted discovery")
		return cr.Census{}
	}
	counter := rdbtest.NewStatementCounter("")
	s.db.Database = s.db.Database.Session(&gorm.Session{Logger: counter})
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	conn, err := pool.Conn(t.Context())
	require.NoError(t, err)
	defer conn.Close()
	before := pool.Stats().WaitCount
	logs := returnLogs.Capture(t)
	log.Info().Msg("continuity capture active")
	beforeLogs := logs.String()
	require.Contains(t, beforeLogs, "continuity capture active")
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	raw, err := c.continuity(ctx, row, 1, row.proof(nil), nil)
	require.Equal(t, errActivationFenced, err)
	require.Nil(t, raw)
	raw, err = c.ReleasedContinuity(ctx, row.TenantId)
	require.Equal(t, errOwnersNeeded, err)
	require.Nil(t, raw)
	require.Equal(t, before, pool.Stats().WaitCount, "attempted to take a connection")
	all, _ := counter.Counts()
	require.Zero(t, all)
	require.Zero(t, k.calls)
	require.Equal(t, beforeLogs, logs.String())
}

// Cancel the transaction at the signature. Even a successful local
// signature must not escape a failed commit.
func TestClaimsV20ContinuityRollback(t *testing.T) {
	s, db, row, _ := intervalFixture(t)
	c := policyEpochCoordinator(s, db)
	resumeUntil(t, c, row.TenantId, completeActivation)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	k := &pausedContinuityKeys{fixtureKeys: c.keys.(fixtureKeys), signing: cancel}
	c.keys = k
	raw, err := c.ReleasedContinuity(ctx, row.TenantId)
	require.Error(t, err)
	require.Equal(t, 1, k.calls)
	require.Nil(t, raw)
}
