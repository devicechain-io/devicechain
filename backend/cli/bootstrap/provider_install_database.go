// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"

	"github.com/devicechain-io/dc-fleet/provider"
	"github.com/devicechain-io/dc-user-management/providerdb"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// installDatabases takes the validated plan and the plan-bound operator
// inputs returned by providerAuthorization. Keep all four checks independent
// even for invalid or repeated passwords.
func (p providerPlan) installDatabases(inputs map[string][]byte) provider.InstallDatabases {
	target := func(d providerDatabase, prefix, marker string) provider.InstallDatabase {
		return provider.InstallDatabase{Host: d.Host, Port: d.Port, Database: d.Database, Marker: marker,
			OwnerPassword: string(inputs[prefix+"-owner"]), RuntimePassword: string(inputs[prefix+"-runtime"])}
	}
	return provider.InstallDatabases{CA: inputs["db-ca.crt"],
		Identity: target(p.Identity, "identity", providerdb.Marker(p.Issuer)),
		Fleet:    target(p.Fleet, "fleet", "devicechain-provider-fleet:v1:"+p.binding())}
}

// checkProviderAdoption runs after RunProvider has closed its sessions.
// Keep the namespace under exclusive rollout control until this returns.
func (p providerPlan) checkProviderAdoption(ctx context.Context, k kubernetes.Interface, inputs map[string][]byte, verifyOnly bool, fence *providerInstallFence) provider.DatabaseReport {
	var keys map[string]string
	if json.Unmarshal(inputs["adoption-keys.json"], &keys) != nil || len(keys) != 1 {
		return provider.DatabaseReport{State: "activation not verified", Problems: []string{"invalid adoption key inventory"}}
	}
	d := p.installDatabases(inputs)
	offline := func(ctx context.Context) bool {
		return providerWritersOffline(ctx, k, p.Namespace) && fence != nil && fence.check(ctx) == nil
	}
	if verifyOnly {
		return d.VerifyAdoptionOffline(ctx, p.Project, keys[p.Project], offline)
	}
	return d.ActivateAdoption(ctx, p.Project, keys[p.Project], offline)
}

// Both services write provider state. Include orphaned ReplicaSets and
// terminating pods even after scale-down. Unknown or partial reads fail closed.
func providerWritersOffline(ctx context.Context, k kubernetes.Interface, ns string) bool {
	if k == nil || ns == "" {
		return false
	}
	for _, name := range []string{providerService, identityService} {
		dep, err := k.AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
		if !apierrors.IsNotFound(err) && (err != nil || dep.Spec.Replicas == nil || *dep.Spec.Replicas != 0 || dep.Status.Replicas != 0) {
			return false
		}
	}
	opts := metav1.ListOptions{LabelSelector: "app.kubernetes.io/name in (" + providerService + "," + identityService + ")"}
	sets, err := k.AppsV1().ReplicaSets(ns).List(ctx, opts)
	if err != nil || sets.Continue != "" {
		return false
	}
	for _, set := range sets.Items {
		if set.Spec.Replicas == nil || *set.Spec.Replicas != 0 || set.Status.Replicas != 0 {
			return false
		}
	}
	pods, err := k.CoreV1().Pods(ns).List(ctx, opts)
	return err == nil && pods.Continue == "" && len(pods.Items) == 0
}
