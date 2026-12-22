// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"net"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/devicechain-io/dc-k8s/imageindex"
	apps "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	discovery "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

type providerEndpoint struct {
	name, ip, incarnation string
	uid, slice            types.UID
	issuer                bool
}
type providerInventory struct {
	deployment, service types.UID
	endpoints           map[types.UID]providerEndpoint
	template            string
}

func (r *providerRollout) stamped(name, digest string) map[string]bool {
	allowed := map[string]bool{digest: true}
	if r.qualifiedSource {
		for _, d := range r.sourceRunning[name] {
			allowed[d] = true
		}
		return allowed
	}
	m, err := StampedReleaseManifest()
	if err != nil {
		return nil
	}
	artifact := releaseImageArtifacts(m)[name]
	if artifact.Digest != digest {
		return nil
	}
	if children, err := imageindex.ValidateRelease(artifact.Index, digest); err == nil {
		for _, child := range children {
			allowed[child.Digest] = true
		}
	}
	return allowed
}

func (r *providerRollout) rollout(ctx context.Context, name string) (providerInventory, error) {
	var inventory providerInventory
	ns, k := r.p.Namespace, r.c.typed
	fail := fmt.Errorf("%s rollout incomplete", name)
	dep, err := k.AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil || !r.owned(dep) || dep.Spec.Replicas == nil || *dep.Spec.Replicas <= 0 || dep.Generation < 1 || dep.Status.ObservedGeneration != dep.Generation {
		return inventory, fail
	}
	n := *dep.Spec.Replicas
	if dep.Status.UpdatedReplicas != n || dep.Status.AvailableReplicas != n || dep.Status.ReadyReplicas != n || dep.Status.Replicas != n || dep.Status.UnavailableReplicas != 0 {
		return inventory, fail
	}
	svc, err := k.CoreV1().Services(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil || !r.owned(svc) || svc.Spec.Type != v1.ServiceTypeClusterIP || len(svc.Spec.Selector) != 1 || svc.Spec.Selector["app.kubernetes.io/name"] != name || len(svc.Spec.Ports) != 1 || svc.Spec.Ports[0].Port != 9443 || svc.Spec.Ports[0].TargetPort.String() != "https" || svc.Spec.Ports[0].Protocol != v1.ProtocolTCP {
		return inventory, fmt.Errorf("%s Service target is not private HTTPS on 9443", name)
	}
	inventory.deployment, inventory.service = dep.UID, svc.UID
	opts := metav1.ListOptions{LabelSelector: "app.kubernetes.io/name=" + name}
	sets, err := k.AppsV1().ReplicaSets(ns).List(ctx, opts)
	if err != nil || sets.Continue != "" {
		return inventory, fail
	}
	template, err := r.verifiedTemplate(dep)
	if err != nil {
		return inventory, err
	}
	owned := map[types.UID]string{}
	for i := range sets.Items {
		rs := &sets.Items[i]
		if parent := fenceWorkloadController(rs, "Deployment"); parent != nil && parent.UID == dep.UID && rs.DeletionTimestamp == nil && rs.UID != "" {
			hash := rs.Labels[apps.DefaultDeploymentUniqueLabelKey]
			if hash == "" || rs.Spec.Template.Labels[apps.DefaultDeploymentUniqueLabelKey] != hash {
				continue
			}
			candidate := rs.Spec.Template.DeepCopy()
			delete(candidate.Labels, apps.DefaultDeploymentUniqueLabelKey)
			if reflect.DeepEqual(candidate, template) {
				owned[rs.UID] = hash
			}
		}
	}
	pods, err := k.CoreV1().Pods(ns).List(ctx, opts)
	if err != nil || pods.Continue != "" || len(pods.Items) != int(n) {
		return inventory, fail
	}
	inventory.endpoints = map[types.UID]providerEndpoint{}
	repo, container, digest := "fleet-provider", "provider", r.img.provider
	if name == identityService {
		repo, container, digest = "user-management", "user-management", r.img.identity
	}
	running, front := r.stamped(repo, digest), r.stamped("frontend", r.img.ui)
	image := func(repo, digest string) string {
		return strings.TrimSuffix(r.img.operator.Registry, "/") + "/" + repo + ":" + r.img.operator.Tag + "@" + digest
	}
	for i := range pods.Items {
		pod := &pods.Items[i]
		refuse := fmt.Errorf("%s endpoint %s ownership, readiness or stamped image unverified", name, pod.Name)
		owner := fenceWorkloadController(pod, "ReplicaSet")
		obs := observeFencePod(pod, repo, "", container)
		if r.retiredPods[pod.UID] || owner == nil || owned[owner.UID] == "" || pod.UID == "" || pod.Status.PodIP == "" || !obs.runningReady() || !running[obs.ImageDigest] || obs.Incarnation == "" || pod.Spec.HostNetwork || len(pod.Spec.Containers) != 1 || len(pod.Status.ContainerStatuses) != 1 || !pod.Status.ContainerStatuses[0].Ready {
			return inventory, refuse
		}
		spec := pod.Spec.Containers[0]
		if spec.Name != container || spec.Image != image(repo, digest) || !slices.ContainsFunc(spec.Ports, func(p v1.ContainerPort) bool { return p.Name == "https" && p.ContainerPort == 9443 && p.HostPort == 0 }) {
			return inventory, refuse
		}
		for _, port := range spec.Ports {
			if port.HostPort != 0 {
				return inventory, refuse
			}
		}
		hash := owned[owner.UID]
		if pod.Labels[apps.DefaultDeploymentUniqueLabelKey] != hash || !matchesProviderMetadata(pod, template) || !matchesProviderPod(pod.Spec, template.Spec) {
			return inventory, fmt.Errorf("%s endpoint %s does not match the verified pod template", name, pod.Name)
		}
		fingerprint := providerHash([]any{hash, template})
		if inventory.template != "" && inventory.template != fingerprint {
			return inventory, fail
		}
		inventory.template = fingerprint
		ep := providerEndpoint{name: pod.Name, uid: pod.UID, ip: pod.Status.PodIP, incarnation: obs.Incarnation, issuer: name == identityService}
		if name == providerService {
			if len(pod.Spec.InitContainers) != 1 || pod.Spec.InitContainers[0].Image != image("frontend", r.img.ui) || len(pod.Status.InitContainerStatuses) != 1 {
				return inventory, refuse
			}
			init := pod.Status.InitContainerStatuses[0]
			if init.Name != "fleet-console" || init.State.Terminated == nil || init.State.Terminated.ExitCode != 0 || !front[fenceRunningDigest(init.ImageID)] || init.ContainerID == "" {
				return inventory, refuse
			}
		}
		inventory.endpoints[pod.UID] = ep
	}
	if len(inventory.endpoints) != int(n) {
		return inventory, fail
	}
	err = r.endpointSlices(ctx, name, &inventory)
	return inventory, err
}

func (r *providerRollout) endpointSlices(ctx context.Context, name string, inventory *providerInventory) error {
	fail := fmt.Errorf("%s EndpointSlice membership incomplete or stale", name)
	list, err := r.c.typed.DiscoveryV1().EndpointSlices(r.p.Namespace).List(ctx, metav1.ListOptions{LabelSelector: discovery.LabelServiceName + "=" + name})
	if err != nil || list.Continue != "" || len(list.Items) == 0 {
		return fail
	}
	seen := map[types.UID]bool{}
	for i := range list.Items {
		s := &list.Items[i]
		owner := metav1.GetControllerOf(s)
		if s.UID == "" || s.DeletionTimestamp != nil || owner == nil || owner.Kind != "Service" || owner.UID != inventory.service || len(s.Ports) != 1 || len(s.Endpoints) == 0 {
			return fail
		}
		port := s.Ports[0]
		if port.Port == nil || *port.Port != 9443 || port.Name == nil || *port.Name != "https" || port.Protocol == nil || *port.Protocol != v1.ProtocolTCP {
			return fail
		}
		for _, e := range s.Endpoints {
			ref := e.TargetRef
			if ref == nil || ref.Kind != "Pod" || ref.Namespace != r.p.Namespace || ref.UID == "" || seen[ref.UID] || e.Conditions.Ready == nil || !*e.Conditions.Ready || e.Conditions.Serving != nil && !*e.Conditions.Serving || e.Conditions.Terminating != nil && *e.Conditions.Terminating {
				return fail
			}
			ep, ok := inventory.endpoints[ref.UID]
			if !ok || ep.name != ref.Name || len(e.Addresses) != 1 || e.Addresses[0] != ep.ip {
				return fail
			}
			ep.slice = s.UID
			inventory.endpoints[ref.UID] = ep
			seen[ref.UID] = true
		}
	}
	if len(seen) != len(inventory.endpoints) {
		return fail
	}
	return nil
}

func (r *providerRollout) brokerReady(ctx context.Context) error {
	broker, err := r.c.typed.AppsV1().StatefulSets(r.p.Namespace).Get(ctx, brokerService, metav1.GetOptions{})
	if err != nil || !r.owned(broker) || broker.Status.ObservedGeneration != broker.Generation || broker.Status.ReadyReplicas != 1 || broker.Status.UpdatedReplicas != 1 || broker.Status.CurrentRevision == "" || broker.Status.CurrentRevision != broker.Status.UpdateRevision {
		return errors.New("identity broker rollout incomplete")
	}
	return nil
}
func (r *providerRollout) ready(ctx context.Context, console bool) error {
	if err := r.brokerReady(ctx); err != nil {
		return err
	}
	if _, err := r.rollout(ctx, identityService); err != nil {
		return err
	}
	if console {
		_, err := r.rollout(ctx, providerService)
		return err
	}
	return nil
}

func (r *providerRollout) probeEndpoint(ctx context.Context, ep providerEndpoint) error {
	fail := fmt.Errorf("provider endpoint %s failed private HTTPS verification", ep.name)
	pod, err := r.c.typed.CoreV1().Pods(r.p.Namespace).Get(ctx, ep.name, metav1.GetOptions{})
	if err != nil || pod.UID != ep.uid || pod.DeletionTimestamp != nil {
		return fail
	}
	port, stop, err := forwardPortCtx(ctx, r.c.config, r.p.Namespace, ep.name, 9443)
	if err != nil {
		return fail
	}
	defer stop()
	return r.probePort(ctx, ep, port)
}

func (r *providerRollout) probePort(ctx context.Context, ep providerEndpoint, port int) error {
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	if err := r.privateHTTPS(ctx, ep, addr); err != nil {
		return err
	}
	if ep.issuer && (r.source != nil || r.afterUpgrade()) {
		return r.upgradeStanding(ctx, port)
	}
	return nil
}

func (r *providerRollout) privateHTTPS(ctx context.Context, ep providerEndpoint, addr string) error {
	fail := fmt.Errorf("provider endpoint %s failed private HTTPS verification", ep.name)
	if ep.issuer {
		if err := r.issuerHTTPS(ctx, addr, false); err != nil {
			return errors.Join(fail, err)
		}
		return nil
	}
	if err := r.request(ctx, 1, addr, "/auth/session", 204, false); err != nil {
		return fail
	}
	return nil
}
