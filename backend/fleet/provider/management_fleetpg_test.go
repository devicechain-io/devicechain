// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package provider

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	api "github.com/devicechain-io/dc-k8s/api/v1beta1"
)

// The owner's entry on the cluster reaches the provider through observation alone, is spent once,
// and its withdrawal removes the provider's authorization with it.
func TestFleetPGManagementFollowsTheOwner(t *testing.T) {
	f := newAdoptionFixture(t)
	ctx := t.Context()
	digest := f.plan(t)
	require.NoError(t, f.AcceptPlan(ctx, "project-a", f.actor, digest, BuildCatalog("v1.14.0"), time.Minute))
	require.NoError(t, f.db.Exec("INSERT INTO provider_project_grants VALUES ('project-a','issuer','actor','inc1.test','management:authorize')").Error)
	path := "/instances/" + f.record.ID + "/management"
	state := func() string {
		m, err := f.Management(ctx, "project-a", f.record.ID)
		require.NoError(t, err)
		require.Equal(t, digest, m.PlanDigest)
		return m.State
	}
	observe := func(entries ...api.ManagedInstance) {
		e := verifiedEnrollment("enrollment-1")
		e.Spec.ManagedInstances = entries
		require.NoError(t, f.Observe(ctx, "project-a", "cluster-1", time.Now(), e, f.list))
	}
	confirm := func(status int) {
		previewRequest(t, f.h, http.MethodPost, path, map[string]string{"digest": digest}, status)
	}
	entry := api.ManagedInstance{Name: "test", InstanceUID: "uid-1", PlanDigest: "sha256:" + digest,
		ApprovalID: "first", ApprovedAt: metav1.Now()}

	observe()
	require.Equal(t, ManagementNotApproved, state())
	confirm(http.StatusConflict)
	other := entry
	other.InstanceUID = "uid-2"
	observe(other)
	require.Equal(t, ManagementNotApproved, state(), "an instance this cluster did not list")
	observe(entry)
	observe(entry)
	require.Equal(t, ManagementApproved, state())
	confirm(http.StatusNoContent)
	require.Equal(t, ManagementActive, state())
	confirm(http.StatusConflict)

	observe()
	require.Equal(t, ManagementNotApproved, state())
	_, err := deliveryStore{f.PostgresStore}.Get(ctx, "project-a", f.record.ID)
	require.ErrorIs(t, err, ErrStaleBinding)
	observe(entry)
	require.Equal(t, ManagementNotApproved, state(), "a withdrawn approval cannot come back")
	entry.ApprovalID = "second"
	observe(entry)
	require.Equal(t, ManagementApproved, state())
	confirm(http.StatusNoContent)
	require.Equal(t, ManagementActive, state())

	_, err = f.Management(ctx, "project-b", f.record.ID)
	require.ErrorIs(t, err, ErrNotFound)
}
