// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"testing"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type activationPostgres struct{ gorm.Dialector }

func (activationPostgres) Name() string { return "postgres" }

type activationPool struct {
	*sql.DB
	isolation sql.IsolationLevel
}

func (p *activationPool) BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error) {
	if opts != nil {
		p.isolation = opts.Isolation
	}
	return p.DB.BeginTx(ctx, nil)
}

// Exercise the PostgreSQL transaction boundary over SQLite. Losing the table
// lock must abort the step even when the requested revision still matches.
func TestActivationRequiresFreshSnapshotAndInstanceLock(t *testing.T) {
	s, req := activationFixture(t)
	require.NoError(t, s.ReadSnapshot(t.Context(), func(ctx context.Context) error {
		p, err := s.advanceActivation(ctx, req)
		require.ErrorIs(t, err, ErrOutsideSnapshot)
		require.True(t, p.fenced())
		return nil
	}))
	require.NoError(t, s.InTransaction(t.Context(), func(tx *Store) error {
		p, err := tx.advanceActivation(t.Context(), req)
		require.ErrorIs(t, err, errActivationFenced)
		require.Zero(t, p)
		return nil
	}))
	db := s.db.Database
	sqlDB, err := db.DB()
	require.NoError(t, err)
	pool := &activationPool{DB: sqlDB}
	db.Dialector = activationPostgres{db.Dialector}
	db.ConnPool, db.Statement.ConnPool = pool, pool
	lockFailed := errors.New("instance writer holds the policy table")
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("test:instance_lock", func(tx *gorm.DB) {
		if tx.Statement.SQL.String() == "LOCK TABLE iam_control_admission_policy_revisions IN SHARE MODE" {
			tx.AddError(lockFailed)
		}
	}))
	p, err := s.advanceActivation(t.Context(), req)
	require.ErrorIs(t, err, lockFailed)
	require.True(t, p.fenced())
	require.Equal(t, sql.LevelReadCommitted, pool.isolation)
}

func activationFixture(t *testing.T) (*Store, activationRequest) {
	t.Helper()
	s := newTestStore(t)
	ctx := t.Context()
	db := s.sys(ctx)
	require.NoError(t, db.AutoMigrate(&ControlAdmissionPolicyRevision{}))
	require.NoError(t, schema.NewControlActivationSchema().Migrate(db))
	tenant := Tenant{Token: "acme", Enabled: true}
	require.NoError(t, db.Create(&tenant).Error)
	_, err := s.SetControlAdmissionPolicy(ctx, tenant.Token, control.ModeShadow, 0, "operator", "default")
	require.NoError(t, err)
	var count int64
	require.NoError(t, db.Model(&activationEvent{}).Count(&count).Error)
	require.Zero(t, count)
	return s, activationRequest{
		PolicyStamp: control.PolicyStamp{Tenant: tenant.Token, Revision: 1},
		Incarnation: tenant.ID, Step: prepareActivation, Actor: "operator", Reason: "  fixture  ",
	}
}

func TestActivationRestartAndAcknowledgements(t *testing.T) {
	for _, first := range []string{controljournal.DeviceManagement, controljournal.CommandDelivery} {
		t.Run(first, func(t *testing.T) {
			s, req := activationFixture(t)
			ctx := t.Context()
			second := controljournal.DeviceManagement
			if first == second {
				second = controljournal.CommandDelivery
			}
			for _, step := range []string{prepareActivation, quiesceActivation, commitActivation, first, second} {
				req.Step = step
				req.WritersIdle, req.GrantsClear = true, true
				p, err := s.advanceActivation(ctx, req)
				require.NoError(t, err)
				require.Equal(t, control.PolicyStamp{Tenant: "acme", Revision: 1, Epoch: 1}, p.PolicyStamp)
				require.Equal(t, step != second, p.fenced())
				// Crash after persistence, before the caller gets the reply.
				s = NewStore(s.db)
				require.NoError(t, schema.NewControlActivationSchema().Migrate(s.sys(ctx)))
				retry := req
				retry.Actor = "retry"
				got, err := s.advanceActivation(ctx, retry)
				require.NoError(t, err)
				require.Equal(t, p, got)
				req.Epoch = p.Epoch
			}
			var events []activationEvent
			require.NoError(t, s.sys(ctx).Find(&events).Error)
			require.Len(t, events, 5)
			for _, e := range events {
				require.Equal(t, "operator", e.Actor)
				require.Equal(t, "fixture", e.Reason)
				require.False(t, e.CreatedAt.IsZero())
			}
			policy, err := s.ControlAdmissionPolicy(ctx, req.Tenant)
			require.NoError(t, err)
			require.Equal(t, control.ModeShadow, policy.Requested)
			require.EqualValues(t, 1, policy.Revision)
			require.Equal(t, control.Resolution{Mode: control.ModeShadow, Action: control.ActionContinue},
				control.ResolveAction(control.Activation{PolicyStamp: req.PolicyStamp, Mode: control.ModeEnforce, Verified: true},
					req.PolicyStamp, control.Decision{}))
		})
	}
}

func TestActivationRejectsIncompleteAndForeignReceipts(t *testing.T) {
	s, req := activationFixture(t)
	ctx := t.Context()
	reject := func(r activationRequest) {
		t.Helper()
		p, err := s.advanceActivation(ctx, r)
		require.Error(t, err)
		require.True(t, p.fenced())
	}
	bad := req
	bad.Actor = " "
	reject(bad)
	bad = req
	bad.Reason = " "
	reject(bad)
	bad = req
	bad.Incarnation++
	reject(bad)
	p, err := s.advanceActivation(ctx, req)
	require.NoError(t, err)
	req.Epoch = p.Epoch
	req.Step = commitActivation
	reject(req)
	req.Step = quiesceActivation
	req.WritersIdle = true
	reject(req)
	req.GrantsClear, req.WritersIdle = true, false
	reject(req)
	req.WritersIdle = true
	_, err = s.advanceActivation(ctx, req)
	require.NoError(t, err)
	req.Step = controljournal.DeviceManagement
	reject(req)
	req.Step = commitActivation
	_, err = s.advanceActivation(ctx, req)
	require.NoError(t, err)
	req.Step = "unknown"
	reject(req)
	req.Step = controljournal.DeviceManagement
	bad = req
	bad.Epoch++
	reject(bad)
	bad = req
	bad.Tenant = "other"
	reject(bad)
	bad = req
	bad.Revision++
	reject(bad)
	require.NoError(t, s.sys(ctx).Model(&Tenant{}).Where("token = ?", req.Tenant).Update("purge_state", PurgePurging).Error)
	_, err = s.advanceActivation(ctx, req)
	require.ErrorIs(t, err, ErrTenantPurging)
	var count int64
	require.NoError(t, s.sys(ctx).Model(&activationEvent{}).Count(&count).Error)
	require.EqualValues(t, 3, count)
}

func TestActivationSupersession(t *testing.T) {
	s, req := activationFixture(t)
	ctx := t.Context()
	for _, step := range []string{prepareActivation, quiesceActivation, commitActivation, controljournal.DeviceManagement} {
		req.Step, req.WritersIdle, req.GrantsClear = step, true, true
		p, err := s.advanceActivation(ctx, req)
		require.NoError(t, err)
		req.Epoch = p.Epoch
	}
	_, err := s.SetControlAdmissionPolicy(ctx, req.Tenant, control.ModeInherit, 1, "operator", "supersede")
	require.NoError(t, err)
	req.Step = controljournal.CommandDelivery
	p, err := s.advanceActivation(ctx, req)
	require.ErrorIs(t, err, ErrControlAdmissionPolicyRevision)
	require.True(t, p.fenced())
	req.Revision++
	_, err = s.advanceActivation(ctx, req)
	require.ErrorIs(t, err, errActivationFenced)
	req.Step, req.Epoch = prepareActivation, 0
	p, err = s.advanceActivation(ctx, req)
	require.NoError(t, err)
	require.EqualValues(t, 2, p.Epoch)
	require.True(t, p.fenced())
	require.False(t, p.Quiesced)
	_, err = s.SetInstanceControlAdmissionPolicy(ctx, control.ModeShadow, 0, "operator", "new default")
	require.NoError(t, err)
	_, err = s.advanceActivation(ctx, req)
	require.ErrorIs(t, err, ErrControlAdmissionPolicyRevision)
	req.Revision++
	p, err = s.advanceActivation(ctx, req)
	require.NoError(t, err)
	require.EqualValues(t, 3, p.Epoch)
	require.True(t, p.fenced())
}

func TestActivationEpochExhaustion(t *testing.T) {
	s, req := activationFixture(t)
	ctx := t.Context()
	require.NoError(t, s.sys(ctx).Create(&activationEvent{TenantId: req.Tenant, Incarnation: req.Incarnation,
		Epoch: math.MaxInt64, Revision: 1, Step: prepareActivation, Actor: "operator", Reason: "last"}).Error)
	_, err := s.SetControlAdmissionPolicy(ctx, req.Tenant, control.ModeShadow, 1, "operator", "next")
	require.NoError(t, err)
	req.Revision++
	_, err = s.advanceActivation(ctx, req)
	require.ErrorIs(t, err, errActivationFenced)
}

func TestActivationFailedFinalReceiptStaysFenced(t *testing.T) {
	s, req := activationFixture(t)
	ctx := t.Context()
	for _, step := range []string{prepareActivation, quiesceActivation, commitActivation, controljournal.DeviceManagement} {
		req.Step, req.WritersIdle, req.GrantsClear = step, true, true
		p, err := s.advanceActivation(ctx, req)
		require.NoError(t, err)
		req.Epoch = p.Epoch
	}
	require.NoError(t, s.sys(ctx).Exec(`CREATE TRIGGER fail_receipt BEFORE INSERT ON iam_control_activation_events
BEGIN SELECT RAISE(ABORT, 'injected failure'); END`).Error)
	req.Step = controljournal.CommandDelivery
	p, err := s.advanceActivation(ctx, req)
	require.Error(t, err)
	require.True(t, p.fenced())
	req.Step = prepareActivation
	req.Epoch = 0
	p, err = NewStore(s.db).advanceActivation(ctx, req)
	require.NoError(t, err)
	require.True(t, p.fenced())
	require.True(t, p.DeviceAck)
	require.False(t, p.CommandAck)
}

// A tenant that never wrote an override inherits the instance default at its implicit tenant
// revision zero. The effective revision the admin plane publishes for it is the instance's, and
// the coordinator prepares exactly that one; an effective revision of zero names no written
// policy at all and stays refused.
func TestActivationAcceptsAnInheritedEffectiveRevision(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	db := s.sys(ctx)
	require.NoError(t, db.AutoMigrate(&ControlAdmissionPolicyRevision{}))
	require.NoError(t, schema.NewControlActivationSchema().Migrate(db))
	tenant := Tenant{Token: "acme", Enabled: true}
	require.NoError(t, db.Create(&tenant).Error)
	req := activationRequest{PolicyStamp: control.PolicyStamp{Tenant: tenant.Token},
		Incarnation: tenant.ID, Step: prepareActivation, Actor: "operator", Reason: "inherit"}
	_, err := s.advanceActivation(ctx, req)
	require.ErrorIs(t, err, errActivationFenced, "no policy has been written yet")
	_, err = s.SetInstanceControlAdmissionPolicy(ctx, control.ModeShadow, 0, "operator", "default")
	require.NoError(t, err)
	policy, err := s.ControlAdmissionPolicy(ctx, tenant.Token)
	require.NoError(t, err)
	require.Zero(t, policy.Revision, "the tenant inherits")
	req.Revision = policy.Revision + policy.InstanceRevision
	require.EqualValues(t, 1, req.Revision)
	p, err := s.advanceActivation(ctx, req)
	require.NoError(t, err)
	require.Equal(t, control.PolicyStamp{Tenant: tenant.Token, Epoch: 1, Revision: 1}, p.PolicyStamp)
	require.True(t, p.fenced())
	bad := req
	bad.Revision++
	_, err = s.advanceActivation(ctx, bad)
	require.ErrorIs(t, err, ErrControlAdmissionPolicyRevision)
}
