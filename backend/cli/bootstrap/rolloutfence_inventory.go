// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/devicechain-io/dc-microservice/rolloutfence"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
)

type fencePod struct {
	rolloutfence.Process
	name, replicaSet, container string
}

type fenceInventory struct {
	kube      kubernetes.Interface
	checkHeld func(context.Context) error
	pods      []fencePod
}

func (i *fenceInventory) observe(ctx context.Context, instance string, areas []string) ([]rolloutfence.Process, error) {
	pods, err := listFencePods(ctx, i.kube, instance, areas)
	if err != nil {
		return nil, err
	}
	if i.checkHeld != nil {
		if err := i.checkHeld(ctx); err != nil {
			return nil, err
		}
	}
	i.pods = pods
	processes := make([]rolloutfence.Process, 0, len(pods))
	for _, pod := range pods {
		processes = append(processes, pod.Process)
	}
	return processes, nil
}

func listFencePods(ctx context.Context, kube kubernetes.Interface, instance string, areas []string) ([]fencePod, error) {
	ns := InstanceNamespace(instance)
	deployments, err := kube.AppsV1().Deployments(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("listing rollout fence Deployments in %s: %w", ns, err)
	}
	byUID := make(map[types.UID]*appsv1.Deployment)
	for idx := range deployments.Items {
		d := &deployments.Items[idx]
		if d.UID != "" && slices.Contains(areas, d.Name) {
			byUID[d.UID] = d
		}
	}
	replicaSets, err := kube.AppsV1().ReplicaSets(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("listing rollout fence ReplicaSets in %s: %w", ns, err)
	}
	type workload struct{ area, set string }
	byReplicaSet := make(map[types.UID]workload)
	setsByDeployment := rolloutReplicaSetsByDeployment(replicaSets.Items)
	for uid, d := range byUID {
		for _, rs := range setsByDeployment[uid] {
			if rs.UID != "" && fenceWorkloadController(rs, "Deployment") != nil {
				byReplicaSet[rs.UID] = workload{area: d.Name, set: rs.Name}
			}
		}
	}
	pods, err := kube.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("listing rollout fence Pods in %s: %w", ns, err)
	}
	var out []fencePod
	seen := make(map[fenceProcessKey]bool)
	add := func(p fencePod) {
		key := fenceProcessKey{p.Area, p.PodUID, p.Incarnation}
		if !seen[key] {
			out = append(out, p)
			seen[key] = true
		}
	}
	credentials := make(map[string]string, 2*len(areas))
	for _, area := range areas {
		credentials[areaDatabaseSecretName(instance, area)] = area
		credentials[natsLoginSecretName(instance, area)] = area
	}
	for idx := range pods.Items {
		pod := &pods.Items[idx]
		var set string
		if owner := fenceWorkloadController(pod, "ReplicaSet"); owner != nil {
			if w, owned := byReplicaSet[owner.UID]; owned {
				set = w.set
				add(observeFencePod(pod, w.area, set, w.area))
			}
		}
		// The chart's migration Jobs can hold the area's database credentials.
		if pod.Labels["devicechain.io/component"] == "area-migrate" {
			area := pod.Labels["devicechain.io/area"]
			if slices.Contains(areas, area) {
				add(observeFencePod(pod, area, set, "migrate"))
			}
		}
		observeFenceCredentialUsers(pod, set, credentials, add)
	}
	return out, nil
}

// A separate worker using a named area login also belongs in the inventory.
func observeFenceCredentialUsers(pod *corev1.Pod, set string, credentials map[string]string, add func(fencePod)) {
	volumes := make(map[string][]string)
	for _, v := range pod.Spec.Volumes {
		if v.Secret != nil {
			volumes[v.Name] = append(volumes[v.Name], v.Secret.SecretName)
		}
		if v.Projected != nil {
			for _, source := range v.Projected.Sources {
				if source.Secret != nil {
					volumes[v.Name] = append(volumes[v.Name], source.Secret.Name)
				}
			}
		}
	}
	observe := func(name string, mounts []corev1.VolumeMount, env []corev1.EnvVar, envFrom []corev1.EnvFromSource) {
		addSecret := func(secret string) {
			if area, used := credentials[secret]; used {
				add(observeFencePod(pod, area, set, name))
			}
		}
		for _, mount := range mounts {
			for _, secret := range volumes[mount.Name] {
				addSecret(secret)
			}
		}
		for _, v := range env {
			if v.ValueFrom != nil && v.ValueFrom.SecretKeyRef != nil {
				addSecret(v.ValueFrom.SecretKeyRef.Name)
			}
		}
		for _, source := range envFrom {
			if source.SecretRef != nil {
				addSecret(source.SecretRef.Name)
			}
		}
	}
	for _, containers := range [][]corev1.Container{pod.Spec.Containers, pod.Spec.InitContainers} {
		for _, c := range containers {
			observe(c.Name, c.VolumeMounts, c.Env, c.EnvFrom)
		}
	}
	for _, c := range pod.Spec.EphemeralContainers {
		observe(c.Name, c.VolumeMounts, c.Env, c.EnvFrom)
	}
}

// rolloutReplicaSetsByDeployment groups by controller UID for both image-pull
// diagnosis and fence inventory. The caller selects any revisions it needs.
func rolloutReplicaSetsByDeployment(sets []appsv1.ReplicaSet) map[types.UID][]*appsv1.ReplicaSet {
	grouped := make(map[types.UID][]*appsv1.ReplicaSet)
	for i := range sets {
		if owner := metav1.GetControllerOf(&sets[i]); owner != nil {
			grouped[owner.UID] = append(grouped[owner.UID], &sets[i])
		}
	}
	return grouped
}

func fenceWorkloadController(obj metav1.Object, kind string) *metav1.OwnerReference {
	owner := metav1.GetControllerOf(obj)
	if owner == nil || owner.Kind != kind || owner.APIVersion != appsv1.SchemeGroupVersion.String() {
		return nil
	}
	return owner
}

func observeFencePod(pod *corev1.Pod, area, set, container string) fencePod {
	p := fencePod{
		Process: rolloutfence.Process{Area: area, PodUID: string(pod.UID), State: rolloutfence.Pending},
		name:    pod.Name, replicaSet: set, container: container,
	}
	for _, status := range slices.Concat(pod.Status.ContainerStatuses, pod.Status.InitContainerStatuses, pod.Status.EphemeralContainerStatuses) {
		if status.Name == container {
			p.Incarnation = status.ContainerID
			p.ImageDigest = fenceRunningDigest(status.ImageID)
			if pod.Status.Phase == corev1.PodRunning && status.State.Running != nil {
				p.State = rolloutfence.Running
			}
			break
		}
	}
	if pod.DeletionTimestamp != nil {
		p.State = rolloutfence.Terminating
	}
	// Kubernetes lifecycle state never proves that sessions and work drained.
	return p
}

var fenceDigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func fenceRunningDigest(imageID string) string {
	if _, digest, found := strings.Cut(imageID, "@"); found {
		imageID = digest
	} else if _, digest, found := strings.Cut(imageID, "://"); found {
		imageID = digest
	}
	if fenceDigest.MatchString(imageID) {
		return imageID
	}
	return ""
}
