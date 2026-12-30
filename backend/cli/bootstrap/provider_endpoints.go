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
	apierrors "k8s.io/apimachinery/pkg/api/errors"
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

type providerRunningImages struct {
	pin        string
	historical []string
	children   []imageindex.PlatformImage
}

func (r *providerRollout) stamped(name, digest string) providerRunningImages {
	if r.qualifiedSource {
		// Qualified historical pairs list digests without platform descriptors.
		return providerRunningImages{pin: digest, historical: r.sourceRunning[name]}
	}
	m, err := StampedReleaseManifest()
	if err != nil {
		return providerRunningImages{}
	}
	artifact := releaseImageArtifacts(m)[name]
	if artifact.Digest != digest {
		return providerRunningImages{}
	}
	children, _ := imageindex.ValidateRelease(artifact.Index, digest)
	return providerRunningImages{pin: digest, children: children}
}

// Keep the cause for callers without printing an API server response.
type providerNodeReadError struct {
	name  string
	cause error
}

func (e *providerNodeReadError) Error() string {
	if apierrors.IsForbidden(e.cause) {
		return fmt.Sprintf("cannot read node %q: get nodes is forbidden for the dcctl identity", e.name)
	}
	return fmt.Sprintf("cannot read node %q to verify the provider image platform", e.name)
}

func (e *providerNodeReadError) Unwrap() error { return e.cause }

func nodeReadFailed(err error) bool {
	var read *providerNodeReadError
	return errors.As(err, &read)
}

// verify returns whether every reported status is verified and whether
// any reported image contradicts the release. Only a known child needs the node platform.
func (images providerRunningImages) verify(statuses []v1.ContainerStatus, nodePlatform func() (string, error)) (verified, foreign bool, err error) {
	if images.pin == "" {
		return false, false, nil
	}
	verified = len(statuses) > 0
	for _, status := range statuses {
		if status.ImageID == "" {
			verified = false
			continue
		}
		digest := fenceRunningDigest(status.ImageID)
		if digest == images.pin || slices.Contains(images.historical, digest) {
			continue
		}
		if !imageindex.ContainsChild(images.children, digest) {
			return false, true, nil
		}
		if err != nil {
			continue // still check remaining digests for a contradiction
		}
		var platform string
		platform, err = nodePlatform()
		if err != nil || platform == "" {
			verified = false
			continue
		}
		if imageindex.NodeChildDigest(images.children, platform) != digest {
			return false, true, nil
		}
	}
	return verified, false, err
}

// rollout verifies one workload down to its endpoints. It reports a
// contradiction before anything that only means "not ready yet", so that an
// unready replica cannot hide a foreign one.
func (r *providerRollout) rollout(ctx context.Context, name string) (providerInventory, error) {
	var inventory providerInventory
	var waiting firstFailure
	ns, k := r.p.Namespace, r.c.typed
	fail := fmt.Errorf("%s rollout incomplete", name)
	dep, err := k.AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil || !r.owned(dep) {
		return inventory, refuse(err, fail)
	}
	replicas := 0
	if dep.Spec.Replicas != nil {
		replicas = int(*dep.Spec.Replicas)
	}
	n := int32(replicas)
	if n <= 0 || dep.Generation < 1 || dep.Status.ObservedGeneration != dep.Generation ||
		dep.Status.UpdatedReplicas != n || dep.Status.AvailableReplicas != n || dep.Status.ReadyReplicas != n || dep.Status.Replicas != n || dep.Status.UnavailableReplicas != 0 {
		waiting.note(fail)
	}
	svc, err := k.CoreV1().Services(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil || !r.owned(svc) || svc.Spec.Type != v1.ServiceTypeClusterIP || len(svc.Spec.Selector) != 1 || svc.Spec.Selector["app.kubernetes.io/name"] != name || len(svc.Spec.Ports) != 1 || svc.Spec.Ports[0].Port != 9443 || svc.Spec.Ports[0].TargetPort.String() != "https" || svc.Spec.Ports[0].Protocol != v1.ProtocolTCP {
		return inventory, refuse(err, fmt.Errorf("%s Service target is not private HTTPS on 9443", name))
	}
	inventory.deployment, inventory.service = dep.UID, svc.UID
	opts := metav1.ListOptions{LabelSelector: "app.kubernetes.io/name=" + name}
	sets, err := k.AppsV1().ReplicaSets(ns).List(ctx, opts)
	if err != nil || sets.Continue != "" {
		return inventory, fail
	}
	template, err := r.verifiedTemplate(dep)
	if err != nil {
		return inventory, contradicts(err)
	}
	want := providerPodCheck{service: name, repo: "fleet-provider", container: "provider", digest: r.img.provider, template: template, sets: map[types.UID]string{}}
	if name == identityService {
		want.repo, want.container, want.digest = "user-management", "user-management", r.img.identity
	}
	want.running, want.front = r.stamped(want.repo, want.digest), r.stamped("frontend", r.img.ui)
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
				want.sets[rs.UID] = hash
			}
		}
	}
	pods, err := k.CoreV1().Pods(ns).List(ctx, opts)
	if err != nil || pods.Continue != "" {
		return inventory, fail
	}
	platforms := map[string]string{}
	platformOf := func(name string) (string, error) {
		if name == "" {
			return "", nil
		}
		platform, err := runningNodePlatform(ctx, k, name, platforms)
		if err != nil {
			return "", &providerNodeReadError{name, err}
		}
		return platform, nil
	}
	inventory.endpoints = map[types.UID]providerEndpoint{}
	for i := range pods.Items {
		ep, fingerprint, err := r.checkPod(&pods.Items[i], want, platformOf)
		if contradicted(err) {
			return inventory, err
		}
		if err != nil {
			waiting.note(err)
			continue
		}
		if inventory.template != "" && inventory.template != fingerprint {
			waiting.note(fail)
		}
		inventory.template = fingerprint
		inventory.endpoints[ep.uid] = ep
	}
	if len(pods.Items) != replicas || len(inventory.endpoints) != replicas {
		waiting.note(fail)
	}
	err = r.endpointSlices(ctx, name, &inventory, func(pod *v1.Pod) error {
		_, _, err := r.checkPod(pod, want, platformOf)
		return err
	})
	if contradicted(err) || nodeReadFailed(err) || waiting.err == nil {
		return inventory, err
	}
	return inventory, waiting.err
}

// providerPodCheck is what a serving pod of one workload must be.
type providerPodCheck struct {
	service, repo, container, digest string
	template                         *v1.PodTemplateSpec
	sets                             map[types.UID]string
	running, front                   providerRunningImages
}

func (r *providerRollout) checkPod(pod *v1.Pod, want providerPodCheck, platformOf func(string) (string, error)) (providerEndpoint, string, error) {
	var ep providerEndpoint
	name := want.service
	fail := fmt.Errorf("%s endpoint %s ownership, readiness or stamped image unverified", name, pod.Name)
	image := func(repo, digest string) string {
		return strings.TrimSuffix(r.img.operator.Registry, "/") + "/" + repo + ":" + r.img.operator.Tag + "@" + digest
	}
	owner := fenceWorkloadController(pod, "ReplicaSet")
	if owner == nil || want.sets[owner.UID] == "" {
		// The controller may still be removing a pod of an earlier template.
		if owner != nil && pod.DeletionTimestamp != nil {
			return ep, "", fail
		}
		return ep, "", contradicts(fail)
	}
	hash := want.sets[owner.UID]
	expected := want.template.Spec.Containers
	if pod.Spec.HostNetwork || len(expected) == 0 || len(pod.Spec.Containers) != len(expected) {
		return ep, "", contradicts(fail)
	}
	unreported := map[string]bool{}
	for i, c := range pod.Spec.Containers {
		if c.Name != expected[i].Name || c.Image != image(want.repo, want.digest) {
			return ep, "", contradicts(fail)
		}
		unreported[c.Name] = true
	}
	ready := true
	for _, status := range pod.Status.ContainerStatuses {
		if !unreported[status.Name] {
			return ep, "", contradicts(fail)
		}
		delete(unreported, status.Name)
		ready = ready && status.Ready && status.State.Running != nil && status.ContainerID != ""
	}
	// A new pod reports no container until the kubelet has seen it.
	ready = ready && len(unreported) == 0
	spec := pod.Spec.Containers[0]
	if spec.Name != want.container || !slices.ContainsFunc(spec.Ports, func(p v1.ContainerPort) bool { return p.Name == "https" && p.ContainerPort == 9443 && p.HostPort == 0 }) {
		return ep, "", contradicts(fail)
	}
	for _, port := range spec.Ports {
		if port.HostPort != 0 {
			return ep, "", contradicts(fail)
		}
	}
	if name == providerService && (len(pod.Spec.InitContainers) != 1 || pod.Spec.InitContainers[0].Image != image("frontend", r.img.ui)) {
		return ep, "", contradicts(fail)
	}
	nodePlatform := func() (string, error) { return platformOf(pod.Spec.NodeName) }
	running, foreign, err := want.running.verify(pod.Status.ContainerStatuses, nodePlatform)
	if foreign {
		return ep, "", contradicts(fail)
	}
	front := false
	if name == providerService {
		var initErr error
		front, foreign, initErr = want.front.verify(pod.Status.InitContainerStatuses, nodePlatform)
		if err == nil {
			err = initErr
		}
		if foreign {
			return ep, "", contradicts(fail)
		}
	}
	if pod.Labels[apps.DefaultDeploymentUniqueLabelKey] != hash || !matchesProviderMetadata(pod, want.template) || !matchesProviderPod(pod.Spec, want.template.Spec) {
		return ep, "", contradicts(fmt.Errorf("%s endpoint %s does not match the verified pod template", name, pod.Name))
	}
	if err != nil {
		return ep, "", err
	}
	obs := observeFencePod(pod, want.repo, "", want.container)
	if r.retiredPods[pod.UID] || pod.UID == "" || pod.Status.PodIP == "" || !obs.runningReady() || !running || obs.Incarnation == "" {
		return ep, "", fail
	}
	if !ready {
		return ep, "", fail
	}
	if name == providerService {
		if !front || len(pod.Status.InitContainerStatuses) != 1 {
			return ep, "", fail
		}
		init := pod.Status.InitContainerStatuses[0]
		if init.Name != "fleet-console" || init.State.Terminated == nil || init.State.Terminated.ExitCode != 0 || init.ContainerID == "" {
			return ep, "", fail
		}
	}
	ep = providerEndpoint{name: pod.Name, uid: pod.UID, ip: pod.Status.PodIP, incarnation: obs.Incarnation, issuer: name == identityService}
	return ep, providerHash([]any{hash, want.template}), nil
}

// endpointSlices compares every published address with the verified pods.
// check judges a pod that a slice names and the inventory does not hold.
func (r *providerRollout) endpointSlices(ctx context.Context, name string, inventory *providerInventory, check func(*v1.Pod) error) error {
	fail := fmt.Errorf("%s EndpointSlice membership incomplete or stale", name)
	list, err := r.c.typed.DiscoveryV1().EndpointSlices(r.p.Namespace).List(ctx, metav1.ListOptions{LabelSelector: discovery.LabelServiceName + "=" + name})
	if err != nil || list.Continue != "" {
		return fail
	}
	var waiting firstFailure
	seen := map[types.UID]bool{}
	for i := range list.Items {
		s := &list.Items[i]
		owner := metav1.GetControllerOf(s)
		if owner == nil || owner.Kind != "Service" || owner.UID != inventory.service {
			return contradicts(fail)
		}
		if s.UID == "" || s.DeletionTimestamp != nil || len(s.Endpoints) == 0 {
			waiting.note(fail)
			continue
		}
		if len(s.Ports) != 1 {
			return contradicts(fail)
		}
		port := s.Ports[0]
		if port.Port == nil || *port.Port != 9443 || port.Name == nil || *port.Name != "https" || port.Protocol == nil || *port.Protocol != v1.ProtocolTCP {
			return contradicts(fail)
		}
		for _, e := range s.Endpoints {
			ref := e.TargetRef
			if ref == nil || ref.Kind != "Pod" || ref.Namespace != r.p.Namespace || ref.UID == "" {
				return contradicts(fail)
			}
			ep, ok := inventory.endpoints[ref.UID]
			if !ok {
				err := r.unknownTarget(ctx, ref, e.Addresses, fail, check)
				if contradicted(err) {
					return err
				}
				waiting.note(err)
				continue
			}
			if ep.name != ref.Name || len(e.Addresses) != 1 || e.Addresses[0] != ep.ip {
				return contradicts(fail)
			}
			if seen[ref.UID] || e.Conditions.Ready == nil || !*e.Conditions.Ready || e.Conditions.Serving != nil && !*e.Conditions.Serving || e.Conditions.Terminating != nil && *e.Conditions.Terminating {
				waiting.note(fail)
				continue
			}
			ep.slice = s.UID
			inventory.endpoints[ref.UID] = ep
			seen[ref.UID] = true
		}
	}
	if len(seen) != len(inventory.endpoints) || len(seen) == 0 {
		waiting.note(fail)
	}
	return waiting.err
}

// unknownTarget explains an endpoint whose pod was not verified, and never
// accepts it. A slice can trail a pod that is gone, or name a replacement
// that the pod list missed. Neither is foreign. A pod that is there and is
// not ours, or an address that is not that pod's, is.
func (r *providerRollout) unknownTarget(ctx context.Context, ref *v1.ObjectReference, addresses []string, fail error, check func(*v1.Pod) error) error {
	pod, err := r.c.typed.CoreV1().Pods(r.p.Namespace).Get(ctx, ref.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) || err == nil && pod.UID != ref.UID {
		return fail
	}
	if err != nil {
		return fail
	}
	if pod.Status.PodIP != "" && slices.ContainsFunc(addresses, func(a string) bool { return a != pod.Status.PodIP }) {
		return contradicts(fail)
	}
	if err = check(pod); nodeReadFailed(err) {
		return err
	}
	return refuseAs(err, fail)
}

func (r *providerRollout) brokerReady(ctx context.Context) error {
	fail := errors.New("identity broker rollout incomplete")
	broker, err := r.c.typed.AppsV1().StatefulSets(r.p.Namespace).Get(ctx, brokerService, metav1.GetOptions{})
	if err != nil || !r.owned(broker) {
		return refuse(err, fail)
	}
	if broker.Status.ObservedGeneration != broker.Generation || broker.Status.ReadyReplicas != 1 || broker.Status.UpdatedReplicas != 1 || broker.Status.CurrentRevision == "" || broker.Status.CurrentRevision != broker.Status.UpdateRevision {
		return fail
	}
	return nil
}

// ready looks at every workload before it reports one that is not ready, so
// that a restarting broker cannot hide a foreign console pod.
func (r *providerRollout) ready(ctx context.Context, console bool) error {
	var waiting firstFailure
	checks := []func() error{
		func() error { return r.brokerReady(ctx) },
		func() error { _, err := r.rollout(ctx, identityService); return err },
	}
	if console {
		checks = append(checks, func() error { _, err := r.rollout(ctx, providerService); return err })
	}
	for _, check := range checks {
		err := check()
		if contradicted(err) {
			return err
		}
		waiting.note(err)
	}
	return waiting.err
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
		return refuseAs(err, fail)
	}
	return nil
}
