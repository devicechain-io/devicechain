// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

const (
	deviceWriterArea   = "device-management"
	restartedAt        = "kubectl.kubernetes.io/restartedAt"
	writerDrainTimeout = 15 * time.Minute
)

type bridgeWriterCheck struct {
	dyn   dynamic.Interface
	typed kubernetes.Interface
}

// Device-management migrates at startup as the instance login. Use the
// credentials already read by hydrateUpgradeState, without provisioning.
var bridgePrimary = withInstancePrimary

var checkBridgeIsolation = func(ctx context.Context, dyn dynamic.Interface, st *State) error {
	if st.Install == nil || st.Credentials == nil || st.Credentials.RDBInstancePassword == "" {
		return errors.New("missing instance database credentials for device-management isolation check")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return bridgePrimary(ctx, st.KubeContext, dyn, st.Install.Outputs.Rdb, st.Instance, st.Instance,
		st.Credentials.RDBInstancePassword, func(db *sql.DB) error {
			return controljournal.CheckWriterIsolation(func(query string) *sql.Row { return db.QueryRowContext(ctx, query) })
		})
}

// check refuses, before this run writes anything, what would make the restart
// unsafe or impossible. drain asks again: either can change in between.
func (b *bridgeWriterCheck) check(ctx context.Context, st *State) error {
	_, err := b.admit(ctx, st)
	return err
}

func (b *bridgeWriterCheck) admit(ctx context.Context, st *State) (*appsv1.Deployment, error) {
	if err := checkBridgeIsolation(ctx, b.dyn, st); err != nil {
		return nil, err
	}
	d, err := b.typed.AppsV1().Deployments(InstanceNamespace(st.Instance)).Get(ctx, deviceWriterArea, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("reading the device-management Deployment: %w", err)
	}
	return d, safeWriterRollout(d)
}

// safeWriterRollout refuses a Deployment whose restart could not proceed, or
// would leave no replica writing. It resolves the two limits as the Deployment
// controller does: surge rounds up, unavailable rounds down, and when both
// reach zero one replica becomes unavailable.
func safeWriterRollout(d *appsv1.Deployment) error {
	if d.Spec.Paused {
		return fmt.Errorf("the device-management Deployment is paused, so it cannot restart. Resume it with: kubectl -n %s rollout resume deployment/%s", d.Namespace, d.Name)
	}
	desired := 1
	if d.Spec.Replicas != nil {
		desired = int(*d.Spec.Replicas)
	}
	if desired == 0 {
		return nil
	}
	if d.Spec.Strategy.Type == appsv1.RecreateDeploymentStrategyType {
		return errors.New("device-management strategy.type=Recreate would stop all replicas; use RollingUpdate")
	}
	maxSurge, maxUnavailable := intstr.FromString("25%"), intstr.FromString("25%") // the API server's defaults
	if rolling := d.Spec.Strategy.RollingUpdate; rolling != nil {
		maxSurge = *cmp.Or(rolling.MaxSurge, &maxSurge)
		maxUnavailable = *cmp.Or(rolling.MaxUnavailable, &maxUnavailable)
	}
	surge, err := intstr.GetScaledValueFromIntOrPercent(&maxSurge, desired, true)
	if err != nil {
		return fmt.Errorf("device-management strategy.rollingUpdate.maxSurge: %w", err)
	}
	unavailable, err := intstr.GetScaledValueFromIntOrPercent(&maxUnavailable, desired, false)
	if err != nil {
		return fmt.Errorf("device-management strategy.rollingUpdate.maxUnavailable: %w", err)
	}
	if surge == 0 && unavailable == 0 {
		unavailable = 1
	}
	if unavailable >= desired {
		return fmt.Errorf("device-management strategy.rollingUpdate with maxUnavailable=%s and maxSurge=%s can stop all %d replicas at once; set maxUnavailable to 0 and maxSurge to 1",
			maxUnavailable.String(), maxSurge.String(), desired)
	}
	return nil
}

// drain restarts device-management and waits until no pod from before the
// restart is left. Every run restarts: a pod an earlier run restarted may have
// opened its pool while the isolation default was raised, and a fresh session
// cannot show that.
func (b *bridgeWriterCheck) drain(ctx context.Context, st *State) error {
	d, err := b.admit(ctx, st)
	if err != nil {
		return err
	}
	ns := InstanceNamespace(st.Instance)
	deployments := b.typed.AppsV1().Deployments(ns)
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	if d.Spec.Replicas == nil || *d.Spec.Replicas != 0 {
		if err := stillHoldsTheCluster(ctx, st, "restarting device-management before migration"); err != nil {
			return err
		}
		// Fence changes to the replica count or strategy since the GET.
		patch := fmt.Sprintf(`{"metadata":{"resourceVersion":%q},"spec":{"template":{"metadata":{"annotations":{%q:%q}}}}}`, d.ResourceVersion, restartedAt, stamp)
		if _, err := deployments.Patch(ctx, deviceWriterArea, types.StrategicMergePatchType, []byte(patch), metav1.PatchOptions{}); err != nil {
			return fmt.Errorf("restarting device-management before migration: %w", err)
		}
	}
	// The requests share the wait's deadline, so a stalled one cannot outlast it.
	bounded, cancel := context.WithTimeout(ctx, writerDrainTimeout)
	defer cancel()
	var last time.Time
	var reason string
	_, err = pollUntil(ctx, writerDrainTimeout, areaReadyPollInterval, 1, func() (bool, string, error) {
		ready, why, err := b.drained(bounded, ns, stamp)
		if ready {
			return true, "", nil
		}
		if err != nil && (bounded.Err() == nil || reason == "") {
			reason = err.Error()
		} else if err == nil {
			reason = why
		}
		if time.Since(last) >= 30*time.Second {
			out(ctx).printf("\n  device-management: %s ", reason)
			last = time.Now()
		}
		return false, reason, nil
	})
	if err != nil {
		return fmt.Errorf("draining old device-management connections before migration: %w", err)
	}
	return checkBridgeIsolation(ctx, b.dyn, st)
}

// drained reports whether the restart marked stamp has replaced every pod, or,
// for a Deployment scaled to zero, whether none is left.
func (b *bridgeWriterCheck) drained(ctx context.Context, ns, stamp string) (bool, string, error) {
	d, err := b.typed.AppsV1().Deployments(ns).Get(ctx, deviceWriterArea, metav1.GetOptions{})
	if err != nil {
		return false, "", err
	}
	zero := d.Spec.Replicas != nil && *d.Spec.Replicas == 0
	if !deploymentRolledOut(d) || (!zero && d.Spec.Template.Annotations[restartedAt] != stamp) {
		return false, fmt.Sprintf("waiting for replacement replicas (%d updated, %d available)", d.Status.UpdatedReplicas, d.Status.AvailableReplicas), nil
	}
	// Deployment status may already exclude terminating pods.
	pods, err := b.typed.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: areaLabel + "=" + deviceWriterArea})
	if err != nil {
		return false, "", err
	}
	found := false
	for i := range pods.Items {
		pod := &pods.Items[i]
		if fenceTerminalPod(pod) {
			continue
		}
		found = true
		if zero || pod.Annotations[restartedAt] != stamp {
			return false, "waiting for old pod " + pod.Name + " (" + podController(pod) + ") to exit", nil
		}
	}
	return zero || found, "waiting for a replacement pod", nil
}

// podController names what keeps a pod running, so an operator can tell one of
// device-management's own ReplicaSets from a copy someone else made with its label.
func podController(pod *corev1.Pod) string {
	if ref := metav1.GetControllerOf(pod); ref != nil {
		return "owned by " + ref.Kind + " " + ref.Name
	}
	return "no controller"
}
