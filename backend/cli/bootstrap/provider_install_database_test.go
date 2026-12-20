// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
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
	const name = "devicechain-fleet-provider"
	m := metav1.ObjectMeta{Name: name, Namespace: p.Namespace, Labels: map[string]string{"app.kubernetes.io/name": name}}
	for _, obj := range []runtime.Object{&apps.Deployment{ObjectMeta: m}, &apps.ReplicaSet{ObjectMeta: m}, &core.Pod{ObjectMeta: m}} {
		require.False(t, providerWritersOffline(ctx, fake.NewClientset(obj), p.Namespace))
	}
	for _, resource := range []string{"deployments", "replicasets", "pods"} {
		k := fake.NewClientset()
		k.PrependReactor("*", resource, func(kt.Action) (bool, runtime.Object, error) {
			return true, nil, errors.New("unknown rollout")
		})
		require.False(t, providerWritersOffline(ctx, k, p.Namespace))
	}
}
