// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/stretchr/testify/require"
)

func TestControlAdmissionPolicyRevisionAndTenantIsolation(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	require.NoError(t, s.sys(ctx).AutoMigrate(&ControlAdmissionPolicyRevision{}, &journalRequest{}))
	for _, tenant := range []string{"a", "b"} {
		require.NoError(t, s.sys(ctx).Create(&Tenant{Token: tenant, Enabled: true}).Error)
	}
	before, err := s.ControlAdmissionPolicy(ctx, "a")
	require.NoError(t, err)
	require.Equal(t, control.ModeInherit, before.Requested)
	require.Zero(t, before.Revision)
	_, err = s.SetControlAdmissionPolicy(ctx, "a", control.Mode("ENFORCE"), 0, "operator", "reason")
	require.ErrorIs(t, err, control.ErrInvalidPolicyMode)
	saved, err := s.SetControlAdmissionPolicy(ctx, "a", control.ModeShadow, 0, "operator", "maintenance")
	require.NoError(t, err)
	require.Equal(t, int64(1), saved.Revision)
	require.Equal(t, "operator", saved.Actor)
	require.Equal(t, "maintenance", saved.Reason)
	_, err = s.SetControlAdmissionPolicy(ctx, "a", control.ModeInherit, 0, "operator", "stale")
	require.ErrorIs(t, err, ErrControlAdmissionPolicyRevision)
	other, err := s.ControlAdmissionPolicy(ctx, "b")
	require.NoError(t, err)
	require.Equal(t, control.ModeInherit, other.Requested)
	require.Zero(t, other.Revision)
}

func TestUnknownInstanceModeCannotProduceInheritedPolicy(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	db := s.sys(ctx)
	require.NoError(t, db.AutoMigrate(&ControlAdmissionPolicyRevision{}))
	require.NoError(t, db.Create(&Tenant{Token: "acme", Enabled: true}).Error)
	require.NoError(t, db.Create(&ControlAdmissionPolicyRevision{Revision: 1, Requested: "FUTURE_MODE"}).Error)

	_, err := s.InstanceControlAdmissionPolicy(ctx)
	require.ErrorIs(t, err, control.ErrInvalidPolicyMode)
	_, err = s.ControlAdmissionPolicy(ctx, "acme")
	require.ErrorIs(t, err, control.ErrInvalidPolicyMode)
	_, err = s.SetControlAdmissionPolicy(ctx, "acme", control.ModeInherit, 0, "operator", "test")
	require.ErrorIs(t, err, control.ErrInvalidPolicyMode)
	var count int64
	require.NoError(t, db.Model(&ControlAdmissionPolicyRevision{}).Where("tenant_id = ?", "acme").Count(&count).Error)
	require.Zero(t, count)
}
