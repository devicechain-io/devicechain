// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package provider

import (
	"net/http"
	"testing"
	"time"

	"github.com/devicechain-io/dc-fleet/internal/pgtest"
	"github.com/devicechain-io/dc-fleet/schema"
	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-k8s/executor"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func TestFleetPGProviderScopesInventoryAndRejectsStaleEnrollment(t *testing.T) {
	db := pgtest.OpenArea(t, "fleet").Gorm
	require.NoError(t, gormigrate.New(db, gormigrate.DefaultOptions, schema.Migrations).Migrate())
	require.NoError(t, db.Exec(`INSERT INTO provider_projects (id) VALUES ('project-a'), ('project-b')`).Error)
	require.NoError(t, db.Exec(`INSERT INTO provider_project_grants (project_id, issuer, subject, incarnation, permission)
		VALUES ('project-a', 'issuer', 'actor', 'inc1.test', ?), ('project-a', 'issuer', 'actor', 'inc1.test', ?)`,
		PermissionPlan, PermissionRead).Error)
	require.ErrorContains(t, db.Exec(`INSERT INTO provider_project_grants (project_id, issuer, subject, permission)
		VALUES ('project-a', 'issuer', 'actor', ?)`, PermissionRead).Error, "incarnation",
		"a grant must name the incarnation it binds")
	require.NoError(t, db.Exec(`INSERT INTO provider_clusters (id, project_id, registered_enrollment_uid)
		VALUES ('cluster-a', 'project-a', 'enrollment-a'), ('cluster-b', 'project-b', 'enrollment-b')`).Error)
	require.ErrorContains(t, db.Exec(`INSERT INTO provider_instances (id, project_id, cluster_id, enrollment_uid, instance_name)
		VALUES ('foreign', 'project-a', 'cluster-b', 'enrollment-b', 'test')`).Error,
		"provider_instances_project_id_cluster_id_fkey")

	store := NewPostgresStore(db)
	ctx := t.Context()
	actor := Actor{Issuer: "issuer", Subject: "actor", Incarnation: "inc1.test"}
	allowed, err := store.Authorized(ctx, "project-a", actor, PermissionPlan)
	require.NoError(t, err)
	require.True(t, allowed)
	allowed, err = store.Authorized(ctx, "project-b", actor, PermissionPlan)
	require.NoError(t, err)
	require.False(t, allowed)
	// The same sign-in name under another incarnation (the identity deleted and
	// re-created, or its epoch rotated) holds none of the grants.
	recreated := Actor{Issuer: "issuer", Subject: "actor", Incarnation: "inc1.recreated"}
	allowed, err = store.Authorized(ctx, "project-a", recreated, PermissionPlan)
	require.NoError(t, err)
	require.False(t, allowed)

	now := time.Now().UTC().Truncate(time.Microsecond)
	instances := &dcv1beta1.InstanceList{Items: []dcv1beta1.Instance{{
		ObjectMeta: metav1.ObjectMeta{Name: "test", UID: "uid-1", Generation: 4},
		Spec: dcv1beta1.InstanceSpec{
			Provider: "local", Profile: "default", ImageVersion: "v1.14.0",
		},
		Status: dcv1beta1.InstanceStatus{ObservedGeneration: 4, Conditions: []metav1.Condition{{
			Type: dcv1beta1.ConditionReady, Status: metav1.ConditionTrue,
			Reason: dcv1beta1.ReasonReady, ObservedGeneration: 4,
		}}},
	}}}
	require.NoError(t, store.Observe(ctx, "project-a", "cluster-a", now, verifiedEnrollment("enrollment-a"), instances))
	require.NoError(t, store.Observe(ctx, "project-b", "cluster-b", now, verifiedEnrollment("enrollment-b"), instances))
	rows, err := store.List(ctx, "project-b", "", "", 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	foreign := rows[0]
	_, err = store.Get(ctx, "project-a", foreign.ID)
	require.ErrorIs(t, err, ErrNotFound)
	_, err = store.AdoptionTarget(ctx, "project-a", "cluster-b", "test")
	require.ErrorIs(t, err, ErrNotFound)

	h, err := NewHandler(store, previewActor, BuildCatalog("v1.14.0"), time.Minute)
	require.NoError(t, err)
	rows, err = store.List(ctx, "project-a", "", "", 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	current := rows[0]
	require.Equal(t, "cluster-a", current.Binding.ClusterID)
	require.Equal(t, "enrollment-a", current.Binding.EnrollmentUID)
	require.Equal(t, now, current.ObservedAt.UTC())
	plan := planRequest{Action: "adopt", Binding: current.Binding}
	previewRequest(t, h, http.MethodPost, "/instance-plans", plan, http.StatusOK)

	// A newer observation sees a replacement enrollment. A delayed poll from the
	// previous enrollment cannot restore its authority or write a new observation.
	require.NoError(t, store.Observe(ctx, "project-a", "cluster-a", now.Add(time.Second),
		verifiedEnrollment("replacement"), instances))
	require.NoError(t, store.Observe(ctx, "project-a", "cluster-a", now,
		verifiedEnrollment("enrollment-a"), instances))
	observed, err := store.Get(ctx, "project-a", current.ID)
	require.NoError(t, err)
	require.Equal(t, "replacement", observed.CurrentEnrollmentUID)
	require.False(t, observed.EnrollmentVerified)
	view, err := inventoryFor("project-a", observed, now.Add(time.Second), time.Minute)
	require.NoError(t, err)
	require.True(t, view.Stale)
	require.Equal(t, metav1.ConditionUnknown, view.Ready)
	// The Instance is still readable in inventory, so planning against its old binding
	// answers 409 StaleBinding, as the contract says, rather than 404.
	target, err := store.AdoptionTarget(ctx, "project-a", "cluster-a", "test")
	require.NoError(t, err)
	require.Equal(t, "enrollment-a", target.Binding.EnrollmentUID)
	previewRequest(t, h, http.MethodPost, "/instance-plans", plan, http.StatusConflict)
}

func verifiedEnrollment(uid types.UID) *dcv1beta1.ExecutorEnrollment {
	return &dcv1beta1.ExecutorEnrollment{
		ObjectMeta: metav1.ObjectMeta{Name: "cluster", UID: uid, Generation: 1},
		Spec: dcv1beta1.ExecutorEnrollmentSpec{
			ExecutorImage: "executor", ProtocolVersion: executor.CompiledProtocolVersion,
		},
		Status: dcv1beta1.ExecutorEnrollmentStatus{
			ObservedImage: "executor", ObservedImageID: "image-id", ObservedGeneration: 1,
			Capability: &dcv1beta1.ExecutorCapability{ProtocolVersion: executor.CompiledProtocolVersion},
			Conditions: []metav1.Condition{{
				Type: dcv1beta1.ExecutorConditionReady, Status: metav1.ConditionTrue,
				Reason: dcv1beta1.ExecutorReasonEnrolled, ObservedGeneration: 1,
			}},
		},
	}
}
