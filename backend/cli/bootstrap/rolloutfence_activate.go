// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/devicechain-io/dc-microservice/config"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
)

// fenceDefinerApprovalAnnotation marks a verify-only area's Pod whose build approves the rollout
// fence's SECURITY DEFINER routines. The chart sets it on every such area's pod template
// (deployment.yaml); a Pod of an earlier release has none, and its startup check would refuse the
// routines, so dcctl installs them only when no live Pod of such an area lacks the mark.
const (
	fenceDefinerApprovalAnnotation = "devicechain.io/approved-definer-routines"
	fenceDefinerApprovalValue      = "rollout-fence"
)

// ErrFenceRoutinesUnapproved refuses to install the fence's routines beside a Pod that would
// refuse them.
type ErrFenceRoutinesUnapproved struct {
	Instance string
	Pods     []string
}

func (e *ErrFenceRoutinesUnapproved) Error() string {
	return fmt.Sprintf("instance %q still runs Pods that predate the rollout fence's database routines "+
		"and would refuse to start beside them: %s. Finish `dcctl upgrade` and wait for those Pods to be "+
		"replaced, then raise again", e.Instance, strings.Join(e.Pods, ", "))
}

// unapprovingFencePods lists the live Pods of the instance's verify-only areas that lack the
// approval mark: Deployment Pods by their ReplicaSet's Deployment, and any other Pod by its area
// label, except the area's migration Job (it signs in as the instance's login and runs no such
// check). A terminal Pod runs nothing and is skipped.
func unapprovingFencePods(ctx context.Context, kube kubernetes.Interface, instance string) ([]string, error) {
	areas := config.AreaDatabaseLoginAreas()
	ns := InstanceNamespace(instance)
	sets, err := kube.AppsV1().ReplicaSets(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("listing ReplicaSets in %s: %w", ns, err)
	}
	deploymentOf := make(map[types.UID]string, len(sets.Items))
	for i := range sets.Items {
		rs := &sets.Items[i]
		if d := fenceWorkloadController(rs, "Deployment"); d != nil {
			deploymentOf[rs.UID] = d.Name
		}
	}
	pods, err := kube.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("listing Pods in %s: %w", ns, err)
	}
	var out []string
	for i := range pods.Items {
		pod := &pods.Items[i]
		if !verifyOnlyAreaPod(pod, deploymentOf, areas) || fenceTerminalPod(pod) {
			continue
		}
		if pod.Annotations[fenceDefinerApprovalAnnotation] != fenceDefinerApprovalValue {
			out = append(out, pod.Name)
		}
	}
	slices.Sort(out)
	return out, nil
}

func verifyOnlyAreaPod(pod *corev1.Pod, deploymentOf map[types.UID]string, areas []string) bool {
	if rs := fenceWorkloadController(pod, "ReplicaSet"); rs != nil && slices.Contains(areas, deploymentOf[rs.UID]) {
		return true
	}
	return slices.Contains(areas, pod.Labels["devicechain.io/area"]) &&
		pod.Labels["devicechain.io/component"] != "area-migrate"
}

// activateRolloutFence installs the fence's SECURITY DEFINER routines under the instance
// operation lease the raise holds, once no Pod that would refuse them remains. It is idempotent:
// a later raise re-runs it, refreshing the routines to this release's.
func activateRolloutFence(ctx context.Context, kube kubernetes.Interface, instance, kubeContext string, rdb ClusterRdb) error {
	pods, err := unapprovingFencePods(ctx, kube, instance)
	if err != nil {
		return err
	}
	if len(pods) > 0 {
		return &ErrFenceRoutinesUnapproved{Instance: instance, Pods: pods}
	}
	return installRolloutFence(ctx, &State{Instance: instance, KubeContext: kubeContext}, rdb, true)
}
