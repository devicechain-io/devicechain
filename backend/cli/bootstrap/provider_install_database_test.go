// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	apps "k8s.io/api/apps/v1"
	core "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	kt "k8s.io/client-go/testing"
)

func TestProviderWritersOffline(t *testing.T) {
	p := validProviderPlan()
	inputs := providerTestInputs()
	d := p.installDatabases(inputs)
	um, f, err := p.connections(inputs)
	require.NoError(t, err)
	require.Equal(t, um.marker, d.Identity.Marker)
	require.Equal(t, f.marker, d.Fleet.Marker)
	require.Equal(t, um.runtimePass, d.Identity.RuntimePassword)
	require.Equal(t, f.ownerPass, d.Fleet.OwnerPassword)
	ctx := t.Context()
	k := fake.NewClientset()
	require.True(t, providerWritersOffline(ctx, k, p.Namespace))
	for _, name := range []string{providerService, identityService} {
		m := metav1.ObjectMeta{Name: name, Namespace: p.Namespace, Labels: map[string]string{"app.kubernetes.io/name": name}}
		zero, one := int32(0), int32(1)
		stopped := &apps.Deployment{ObjectMeta: m, Spec: apps.DeploymentSpec{Replicas: &zero}}
		require.True(t, providerWritersOffline(ctx, fake.NewClientset(stopped), p.Namespace))
		for _, obj := range []runtime.Object{
			&apps.Deployment{ObjectMeta: m, Spec: apps.DeploymentSpec{Replicas: &one}},
			&apps.Deployment{ObjectMeta: m, Spec: apps.DeploymentSpec{Replicas: &zero}, Status: apps.DeploymentStatus{Replicas: 1}},
			&apps.ReplicaSet{ObjectMeta: m, Spec: apps.ReplicaSetSpec{Replicas: &one}},
			&core.Pod{ObjectMeta: m},
		} {
			require.False(t, providerWritersOffline(ctx, fake.NewClientset(obj), p.Namespace), "%s %T", name, obj)
		}
	}
	for _, resource := range []string{"deployments", "replicasets", "pods"} {
		k := fake.NewClientset()
		k.PrependReactor("*", resource, func(kt.Action) (bool, runtime.Object, error) {
			return true, nil, errors.New("unknown rollout")
		})
		require.False(t, providerWritersOffline(ctx, k, p.Namespace))
	}
}

// Exercise the production constructors used by seed, including the actual
// commit checks. The PostgreSQL tests separately check transaction rollback.
func TestProviderDatabaseCommitWiring(t *testing.T) {
	h := newInstallHarness(t)
	ctx := t.Context()
	f := &providerInstallFence{k: h.k, uid: h.p.ClusterUID}
	require.NoError(t, f.inspect(ctx, h.p, h.o.Request, "restore", "v2.0.0"))
	require.NoError(t, f.acquire(ctx, h.o.Context))
	releaseOnCleanup(t, f.claim)
	um, fleet, err := h.p.connections(providerTestInputs())
	require.NoError(t, err)
	r := providerRun{p: h.p, um: um, fleet: fleet, s: providerSecrets{offline: f}}
	for _, op := range []string{"bootstrap", "resume", "restore"} {
		r.o.Operation = op
		accounts, grants := r.operators(nil, "")
		checks := []func(context.Context) error{accounts.BeforeCommit}
		if op == "restore" {
			checks = append(checks, grants.BeforeCommit)
		} else {
			checks = append(checks, grants.BeforePrepareCommit)
			for _, db := range []*providerConnection{um, fleet} {
				manager := db.migrationManager(r.s)
				require.NotEmpty(t, manager.RuntimeGrants)
				require.NotEmpty(t, manager.Migrations)
				checks = append(checks, manager.BeforeMigrationCommit)
			}
		}
		for _, check := range checks {
			require.NotNil(t, check, op)
			require.NoError(t, check(ctx))
			for _, service := range []string{identityService, providerService} {
				pods := h.k.CoreV1().Pods(h.p.Namespace)
				_, err := pods.Create(ctx, &core.Pod{ObjectMeta: metav1.ObjectMeta{Name: "returned", Labels: map[string]string{"app.kubernetes.io/name": service}}}, metav1.CreateOptions{})
				require.NoError(t, err)
				require.ErrorIs(t, check(ctx), errTarget, "%s returned before %s commit", service, op)
				require.NoError(t, pods.Delete(ctx, "returned", metav1.DeleteOptions{}))
			}
		}
	}
}

func TestProviderRestoreAfterQuarantine(t *testing.T) {
	h := newInstallHarness(t)
	ctx := t.Context()
	f := &providerInstallFence{k: h.k, uid: h.p.ClusterUID}
	require.NoError(t, f.inspect(ctx, h.p, h.o.Request, "restore", "v2.0.0"))
	require.NoError(t, f.acquire(ctx, h.o.Context))
	releaseOnCleanup(t, f.claim)
	r := providerRun{o: h.o.ProviderOptions, p: h.p, s: providerSecrets{offline: f}}
	for _, service := range []string{"", identityService, providerService} {
		quarantined, rotated := false, false
		err := r.restore(ctx, []byte("adoption"), func(_ context.Context, request string, quarantine func() error) error {
			require.Equal(t, h.o.Request, request)
			if err := quarantine(); err != nil {
				return err
			}
			rotated = true
			return nil
		}, func(ctx context.Context, request, cluster string, adoption []byte) error {
			require.Equal(t, h.o.Request, request)
			require.Equal(t, h.p.ClusterUID, cluster)
			require.Equal(t, []byte("adoption"), adoption)
			quarantined = true
			if service != "" {
				_, err := h.k.CoreV1().Pods(h.p.Namespace).Create(ctx, &core.Pod{ObjectMeta: metav1.ObjectMeta{Name: "returned", Labels: map[string]string{"app.kubernetes.io/name": service}}}, metav1.CreateOptions{})
				require.NoError(t, err)
			}
			return nil
		})
		require.True(t, quarantined)
		if service == "" {
			require.NoError(t, err)
			require.True(t, rotated)
		} else {
			require.False(t, rotated, "identity rotation started after %s returned", service)
			require.ErrorIs(t, err, errTarget)
			require.NoError(t, h.k.CoreV1().Pods(h.p.Namespace).Delete(ctx, "returned", metav1.DeleteOptions{}))
		}
	}
}
