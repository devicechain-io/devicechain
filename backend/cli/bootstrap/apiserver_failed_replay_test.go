// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package bootstrap

import (
	"strings"
	"testing"

	"helm.sh/helm/v3/pkg/action"
	appsv1 "k8s.io/api/apps/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// What the chart decides about failed-event replay by reading the cluster: these rules depend on
// `lookup`, which an offline render cannot exercise, so they are run against a real API server.

func failedReplayValues(instance string, on bool, tag string) map[string]interface{} {
	vals := map[string]interface{}{
		"instance": map[string]interface{}{
			"id": instance,
			"config": map[string]interface{}{
				"infrastructure": map[string]interface{}{
					"secrets":   map[string]interface{}{"rootKey": testRootKey},
					"messaging": map[string]interface{}{"failedEventReplay": on},
				},
			},
		},
		"functionalAreas": map[string]interface{}{
			"event-management":  map[string]interface{}{"replicas": 2},
			"device-management": map[string]interface{}{"replicas": 2},
		},
	}
	if tag != "" {
		vals["image"] = map[string]interface{}{"tag": tag}
	}
	return vals
}

// installReplay installs with the inline root key and no hooks, as the inline-key upgrade test
// does: these tests read only what the chart decides from the cluster.
func installReplay(t *testing.T, cfg *action.Configuration, vals map[string]interface{}) error {
	t.Helper()
	inst := action.NewInstall(cfg)
	inst.ReleaseName = helmReleaseNameFor(vals["instance"].(map[string]interface{})["id"].(string))
	inst.Namespace = helmReleaseNamespace
	inst.DisableHooks = true
	_, err := inst.RunWithContext(t.Context(), chartOfItsOwn(t), vals)
	return err
}

func liveStrategy(t *testing.T, c client.Client, instance, area string) appsv1.DeploymentStrategyType {
	t.Helper()
	var d appsv1.Deployment
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: InstanceNamespace(instance), Name: area}, &d); err != nil {
		t.Fatalf("reading %s: %v", area, err)
	}
	return d.Spec.Strategy.Type
}

// Recreate on ONE rollout of ONE area: the one that first switches replay on, for
// event-management. The rollout after it is a rolling update, and device-management never
// recreates, so device authentication is never down for a rollout.
func TestFailedReplayRecreatesEventManagementOnlyOnTheEnablingRollout(t *testing.T) {
	t.Parallel()
	c, kubeconfig := renderAPIServer(t)
	cfg := helmInto(t, kubeconfig)
	const instance = "replayroll"
	if err := installReplay(t, cfg, failedReplayValues(instance, false, "")); err != nil {
		t.Fatalf("installing with replay off: %v", err)
	}
	if got := liveStrategy(t, c, instance, "event-management"); got != appsv1.RollingUpdateDeploymentStrategyType {
		t.Fatalf("replay off: event-management must roll, got %s", got)
	}

	name := helmReleaseNameFor(instance)
	if _, err := upgradeRelease(t, nil, cfg, name, chartOfItsOwn(t), failedReplayValues(instance, true, "")); err != nil {
		t.Fatalf("switching replay on: %v", err)
	}
	if got := liveStrategy(t, c, instance, "event-management"); got != appsv1.RecreateDeploymentStrategyType {
		t.Fatalf("the enabling rollout must recreate event-management, got %s", got)
	}
	if got := liveStrategy(t, c, instance, "device-management"); got != appsv1.RollingUpdateDeploymentStrategyType {
		t.Fatalf("device-management must never recreate for replay, got %s", got)
	}

	if _, err := upgradeRelease(t, nil, cfg, name, chartOfItsOwn(t), failedReplayValues(instance, true, "")); err != nil {
		t.Fatalf("upgrading with replay already on: %v", err)
	}
	for _, area := range []string{"event-management", "device-management"} {
		if got := liveStrategy(t, c, instance, area); got != appsv1.RollingUpdateDeploymentStrategyType {
			t.Fatalf("once replay is on, %s must roll normally, got %s", area, got)
		}
	}
}

// Switching replay on in the same upgrade that moves the instance off a release older than the
// first with replay is refused before anything rolls; switching it on afterwards is not.
func TestFailedReplayIsNotSwitchedOnWhileOlderPodsRoll(t *testing.T) {
	t.Parallel()
	_, kubeconfig := renderAPIServer(t)
	cfg := helmInto(t, kubeconfig)
	const instance = "replayskew"
	if err := installReplay(t, cfg, failedReplayValues(instance, false, "v1.11.4")); err != nil {
		t.Fatalf("installing the older release: %v", err)
	}
	name := helmReleaseNameFor(instance)
	_, err := upgradeRelease(t, nil, cfg, name, chartOfItsOwn(t), failedReplayValues(instance, true, "v1.12.0"))
	if err == nil || !strings.Contains(err.Error(), "cannot be switched on in the upgrade that moves this instance from v1.11.4") {
		t.Fatalf("enabling replay across the release boundary must be refused, got %v", err)
	}
	if _, err := upgradeRelease(t, nil, cfg, name, chartOfItsOwn(t), failedReplayValues(instance, false, "v1.12.0")); err != nil {
		t.Fatalf("the release move itself, with replay off: %v", err)
	}
	if _, err := upgradeRelease(t, nil, cfg, name, chartOfItsOwn(t), failedReplayValues(instance, true, "v1.12.0")); err != nil {
		t.Fatalf("switching replay on after the roll: %v", err)
	}
}
