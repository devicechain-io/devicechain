// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/devicechain-io/dc-k8s/functionalarea"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
)

// fenceReadyAnnotation marks an area Pod whose build accounts for the rollout fence in the
// instance database: a verify-only area (automation) approves the fence's SECURITY DEFINER
// routines by signature and owner, and the tenant purge classifies the fence's tables. A Pod of an
// earlier release does neither — the first would refuse to start beside the routines, the second
// would refuse every tenant purge — so dcctl creates the fence only once no live area Pod lacks
// the mark. The chart sets it on every area's pod template (deployment.yaml).
const (
	fenceReadyAnnotation = "devicechain.io/rollout-fence"
	fenceReadyValue      = "v1"
)

// ErrRolloutFenceEarlierPods refuses to create the fence beside a Pod that cannot account for it.
type ErrRolloutFenceEarlierPods struct {
	Instance string
	Pods     []string
}

func (e *ErrRolloutFenceEarlierPods) Error() string {
	return fmt.Sprintf("instance %q still runs Pods of an earlier release, which cannot run beside the "+
		"rollout fence's database objects: %s. Finish `dcctl upgrade` and wait for those Pods to be "+
		"replaced, then raise again", e.Instance, strings.Join(e.Pods, ", "))
}

// earlierReleaseFencePods lists the live area Pods that lack the fence-ready mark: Deployment Pods
// of a functional area by their ReplicaSet's Deployment, and any other Pod by its area label,
// except an area's migration Job (it signs in as the instance's login, classifies nothing and
// checks no definer routine). A terminal Pod runs nothing and is skipped.
func earlierReleaseFencePods(ctx context.Context, kube kubernetes.Interface, instance string) ([]string, error) {
	return unmarkedAreaPods(ctx, kube, InstanceNamespace(instance), func(area string) bool {
		return functionalarea.Known(functionalarea.FunctionalArea(area))
	}, fenceReadyAnnotation, fenceReadyValue)
}

func unmarkedAreaPods(ctx context.Context, kube kubernetes.Interface, ns string, includes func(string) bool, annotation, value string) ([]string, error) {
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
		if fenceTerminalPod(pod) || !matchesAreaPod(pod, deploymentOf, includes) {
			continue
		}
		if pod.Annotations[annotation] != value {
			out = append(out, pod.Name)
		}
	}
	slices.Sort(out)
	return out, nil
}

func matchesAreaPod(pod *corev1.Pod, deploymentOf map[types.UID]string, includes func(string) bool) bool {
	if rs := fenceWorkloadController(pod, "ReplicaSet"); rs != nil &&
		includes(deploymentOf[rs.UID]) {
		return true
	}
	return includes(pod.Labels["devicechain.io/area"]) &&
		pod.Labels["devicechain.io/component"] != "area-migrate"
}

// activateRolloutFence creates the fence in the instance database — its owner, schema, tables
// and SECURITY DEFINER routines — under the instance operation lease the raise holds, once no
// Pod that cannot account for it remains. It is idempotent: a later raise re-runs it, bringing the
// routines to this release's.
//
// 🔴 claim IS THE RAISE'S OWN LEASE. The provisioner sessions below ask it before every attempt
// and before using the session; a State without it answers "held" to all of them, and a raise that
// stalled in database setup while another operator took the lease would still install routines.
func activateRolloutFence(ctx context.Context, kube kubernetes.Interface, instance, kubeContext string, rdb ClusterRdb, claim *Claim) error {
	pods, err := earlierReleaseFencePods(ctx, kube, instance)
	if err != nil {
		return err
	}
	if len(pods) > 0 {
		return &ErrRolloutFenceEarlierPods{Instance: instance, Pods: pods}
	}
	return installRolloutFence(ctx, &State{Instance: instance, KubeContext: kubeContext, Claim: claim}, rdb)
}
