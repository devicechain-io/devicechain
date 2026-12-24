// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dcctl/releasemanifest"
	"helm.sh/helm/v3/pkg/action"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

// ApprovedBridgeRelease is release-build input, of the form v1.18.P:<canonical
// release manifest stamp>. Cluster declarations and command flags cannot set it.
var ApprovedBridgeRelease string

const (
	chartReleaseManifest = "devicechain.io/release-manifest"
	deviceWriterArea     = "device-management"
)

func isBridgeRelease(version string) bool {
	v, ok := releaseCore(version)
	return ok && v[0] == 1 && v[1] == 18 && version == fmt.Sprintf("v1.18.%d", v[2])
}

func isV2Release(versions ...string) bool {
	for _, version := range versions {
		if v, ok := releaseCore(version); ok && v[0] == 2 {
			return true
		}
	}
	return false
}

// isV2Build reports whether this dcctl is a v2 build: its own embedded release or its
// version says so. A user-supplied --version is deliberately not consulted: a v1 dcctl
// given a private tag that merely looks like 2.x (2.0.0-drill.1) keeps its v1 behaviour,
// since only a v2 build carries the v2 chart, and a v2 build refuses any target but its own.
func isV2Build(dcctlVersion string) bool {
	return isV2Release(DefaultImageVersion, dcctlVersion)
}

func approvedBridgeManifest() (releasemanifest.Manifest, error) {
	version, stamp, _ := strings.Cut(ApprovedBridgeRelease, ":")
	if !isBridgeRelease(version) {
		return releasemanifest.Manifest{}, fmt.Errorf("this dcctl has no approved v1.18 bridge release manifest")
	}
	return releasemanifest.Decode(stamp, version)
}

func precheckV2Upgrade(ctx context.Context, dyn dynamic.Interface, typed kubernetes.Interface, ns string,
	st *State,
) (*corev1.ConfigMap, error) {
	crd, storage, err := readLiveInstanceCRD(ctx, dyn, false)
	if err != nil {
		return nil, err
	}
	inst, err := readInstanceCR(ctx, dyn, st.Instance)
	if err != nil {
		return nil, err
	}
	if inst == nil || inst.DeletionTimestamp != nil || string(inst.UID) != st.InstanceUID {
		return nil, fmt.Errorf("the live Instance %q changed while checking v2 entry", st.Instance)
	}
	if st.AreaChange == nil && (inst.Spec.Profile != st.Profile || !slices.Equal(inst.Spec.ExtraFunctionalAreas, st.EnableAreas)) {
		return nil, fmt.Errorf("the area declaration for Instance %q changed while checking v2 entry", st.Instance)
	}
	areas, err := functionalarea.ResolveProfileAreas(inst.Spec.Profile, inst.Spec.ExtraFunctionalAreas)
	if err != nil {
		return nil, fmt.Errorf("resolving Instance %q areas for v2 entry: %w", st.Instance, err)
	}
	cfg, err := helmActionConfigFor(st.KubeContext)
	if err != nil {
		return nil, err
	}
	return checkV2Entry(ctx, typed, ns, cfg, crd, storage, st, areas, false)
}

// checkV2Entry reads the deployed release for its revision and its v2 identity.
// A declaration is used only for the expected area set and Instance UID.
func checkV2Entry(ctx context.Context, typed kubernetes.Interface, ns string, cfg *action.Configuration,
	crd *apiextensionsv1.CustomResourceDefinition, storage string, st *State, areas []string, installing bool,
) (*corev1.ConfigMap, error) {
	// Storage proof is a cluster-level prerequisite, before anything this Instance's Helm
	// release claims about itself: a v2 chart stamp is no evidence of how the CRD's objects
	// are stored.
	cp, err := checkInstanceStorageProof(ctx, typed, ns, crd, storage)
	if err != nil {
		return nil, err
	}
	rel, err := cfg.Releases.Deployed(helmReleaseNameFor(st.Instance))
	if err != nil {
		return nil, bridgeEntryRefusal(st.Instance, fmt.Errorf("reading the deployed Helm revision: %w", err))
	}
	id, _, err := instanceIDFromValues(rel.Config, rel.Name)
	if err != nil || id != st.Instance || rel.Version <= 0 || rel.Chart == nil ||
		rel.Chart.Metadata == nil || rel.Chart.Metadata.Name != helmChartName {
		return nil, bridgeEntryRefusal(st.Instance, fmt.Errorf("the deployed Helm revision cannot be attributed to this Instance"))
	}
	publishedV2 := isV2Release(rel.Chart.Metadata.AppVersion) && isV2Release(rel.Chart.Metadata.Version)
	st.checkPauseWriterIsolation = false
	st.majorPause = false
	if st.ImageVersion != DefaultImageVersion {
		return nil, fmt.Errorf("v2 entry requires the release images for this dcctl build (%s)", DefaultImageVersion)
	}
	target, err := StampedReleaseManifest()
	if err != nil {
		return nil, err
	}
	sameRegistry := target.Registry == st.ImageRegistry
	if target.Schema == releasemanifest.IndexSchema {
		sameRegistry = normalizeRegistry(target.Registry) == normalizeRegistry(st.ImageRegistry)
	}
	if !isV2Release(target.Release) || !sameRegistry {
		return nil, fmt.Errorf("v2 entry requires the published target release manifest and registry")
	}
	targetImages := releaseInventory(target)
	if publishedV2 {
		if st.pause != nil {
			return nil, fmt.Errorf("unexpected v2 release during pause preparation")
		}
		// A fresh v2 installation has no beta storage to rewrite. The deployed
		// chart and live v2 inventory establish that this is already a v2 instance.
		source, err := releasemanifest.Decode(rel.Chart.Metadata.Annotations[chartReleaseManifest], rel.Chart.Metadata.AppVersion)
		if err != nil {
			return nil, fmt.Errorf("reading the manifest on the deployed v2 Helm release for Instance %q: %w", st.Instance, err)
		}
		images := []v2ReleaseImages{releaseInventory(source)}
		// Only the operator's move (installing) needs a converged v2 Instance; an upgrade
		// between v2 releases may be the one repairing a rollout that stalled.
		if !installing {
			images = append(images, targetImages)
		}
		return nil, checkV2Pods(ctx, typed, st.Instance, areas, installing, images)
	}

	bridge, err := approvedBridgeManifest()
	if err != nil {
		return nil, bridgeEntryRefusal(st.Instance, err)
	}
	if err := checkSkippedMinor(bridge.Release, target.Release, false); err != nil {
		return nil, fmt.Errorf("Instance %q must cross from v1.18 to v2.0 before a later v2 minor", st.Instance)
	}
	bridgeDigest, err := releasemanifest.Digest(bridge)
	if err != nil {
		return nil, err
	}
	targetDigest, err := releasemanifest.Digest(target)
	if err != nil {
		return nil, err
	}
	attempt := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: v2EntryName(st.InstanceUID)},
		Data: map[string]string{
			"schema": "1", "instanceUID": st.InstanceUID, "clusterUID": cp.Data["clusterUID"],
			"crdUID": string(crd.UID), "rewriteID": cp.Data["rewriteID"],
			"bridgeRelease": bridge.Release, "helmRevision": strconv.Itoa(rel.Version),
			"targetVersion": st.ImageVersion, "targetRegistry": st.ImageRegistry,
			"bridgeManifest": bridgeDigest, "targetManifest": targetDigest,
		},
	}
	recorded, err := typed.CoreV1().ConfigMaps(ns).Get(ctx, attempt.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		recorded = nil
	} else if err != nil {
		return nil, fmt.Errorf("reading the v2 entry attempt for Instance %q: %w", st.Instance, err)
	}
	if st.pause != nil {
		// Preparing still has the complete bridge. Repeat its normal checks
		// (including the check under the claim) against the accepted plan.
		if recorded == nil || recorded.UID != st.pause.entry.UID || recorded.ResourceVersion != st.pause.entry.ResourceVersion {
			return nil, fmt.Errorf("v2 pause entry changed during preparation")
		}
		delete(recorded.Data, v2PauseKey)
		if !maps.Equal(recorded.Data, attempt.Data) {
			return nil, fmt.Errorf("v2 pause source or target changed during preparation")
		}
	}
	if recorded != nil && recorded.Data[v2PauseKey] != "" {
		return nil, fmt.Errorf("Instance %q has an unfinished v2 pause", st.Instance)
	}
	if st.AreaChange != nil {
		return nil, fmt.Errorf("Instance %q must complete its v2 upgrade before changing areas", st.Instance)
	}
	if err := checkV2Pods(ctx, typed, st.Instance, areas, true, []v2ReleaseImages{releaseInventory(bridge)}); err != nil {
		return nil, err
	}
	if installing {
		return nil, nil
	}
	st.checkPauseWriterIsolation = slices.Contains(areas, deviceWriterArea)
	st.majorPause = true
	if recorded != nil {
		// An attempt for other evidence or another target (a later v2.0 patch, say), and every
		// Pod has just been shown to run only the approved bridge: nothing moved under the old
		// attempt, so it is replaced, conditionally on the version read here. A Pod already on
		// the old target is not the bridge, and was refused above.
		attempt.ResourceVersion = recorded.ResourceVersion
	}
	return attempt, nil
}

func v2EntryName(instanceUID string) string {
	return fmt.Sprintf("dc-v2-entry-%x", sha256.Sum256([]byte(instanceUID)))
}

func writeV2EntryAttempt(ctx context.Context, typed kubernetes.Interface, entry *corev1.ConfigMap) error {
	entries := typed.CoreV1().ConfigMaps(entry.Namespace)
	if entry.ResourceVersion == "" {
		_, err := entries.Create(ctx, entry, metav1.CreateOptions{})
		return err
	}
	_, err := entries.Update(ctx, entry, metav1.UpdateOptions{})
	return err
}

func bridgeEntryRefusal(instance string, err error) error {
	return fmt.Errorf("Instance %q has not completed v1.18. Finish that rollout before v2.0: %w", instance, err)
}

// checkV2Pods checks the approved release images for the area Deployments and Pods. With converged
// it also requires every area's Deployment to have rolled out its current template, with no
// Pod of an older ReplicaSet left, and every expected replica ready: that is the admission of
// a first move. An upgrade within v2 checks identity only, so a
// rollout that failed can be repaired by the upgrade that would repair it, which then waits
// on readiness itself.
func checkV2Pods(ctx context.Context, typed kubernetes.Interface, instance string, areas []string,
	converged bool, approved []v2ReleaseImages,
) error {
	ns := InstanceNamespace(instance)
	deployments, err := typed.AppsV1().Deployments(ns).List(ctx, metav1.ListOptions{LabelSelector: areaLabel})
	if err != nil {
		return bridgeEntryRefusal(instance, fmt.Errorf("listing area Deployments: %w", err))
	}
	expected := make(map[string]int32, len(areas))
	for _, area := range areas {
		expected[area] = 1
	}
	hasIndex := slices.ContainsFunc(approved, func(r v2ReleaseImages) bool {
		return r.schema == releasemanifest.IndexSchema
	})
	for _, deploy := range deployments.Items {
		area := deploy.Labels[areaLabel]
		if hasIndex {
			image := areaContainer(deploy.Spec.Template.Spec.Containers, area).Image
			if !slices.ContainsFunc(approved, func(r v2ReleaseImages) bool { return r.matchesSpec(area, image) }) {
				return bridgeEntryRefusal(instance, fmt.Errorf("Deployment %s in area %q must pin an approved multi-platform index digest; image is %q", deploy.Name, area, image))
			}
		}
		// A paused Deployment makes no new ReplicaSet, so the pause would scale it back up from zero
		// into the bridge's own ReplicaSet while the stores have moved to v2. Helm does not render
		// spec.paused, so the field survives the crossing and is refused before anything stops.
		if converged && deploy.Spec.Paused {
			return fmt.Errorf("the %s Deployment is paused, so a new template could not roll out after the pause. Resume it with: kubectl -n %s rollout resume deployment/%s",
				area, deploy.Namespace, deploy.Name)
		}
		replicas := int32(1)
		if deploy.Spec.Replicas != nil && (area == deviceWriterArea || *deploy.Spec.Replicas > replicas) {
			replicas = *deploy.Spec.Replicas
		}
		if area == deviceWriterArea && replicas == 0 {
			expected[area] = 0
		} else {
			expected[area] = max(expected[area], replicas)
		}
		// Ready Pods alone are not convergence: a template changed a moment ago (reverted to
		// an older release, say) still has every old Pod ready until the controller acts.
		// The controller must have observed the current template and brought every replica
		// up to it.
		// An updated Pod that is not ready beside a ready one of the previous ReplicaSet passes a
		// count of updated replicas; the Deployment's total must be its updated ones too.
		if converged && (deploy.Status.ObservedGeneration < deploy.Generation || deploy.Status.UpdatedReplicas < replicas ||
			deploy.Status.Replicas > deploy.Status.UpdatedReplicas) {
			return bridgeEntryRefusal(instance, fmt.Errorf("Deployment %s in area %q has not finished rolling out its current template", deploy.Name, area))
		}
	}

	pods, err := typed.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: areaLabel})
	if err != nil {
		return bridgeEntryRefusal(instance, fmt.Errorf("listing area Pods: %w", err))
	}
	ready := make(map[string]int32, len(expected))
	platforms := make(map[string]string)
	for i := range pods.Items {
		pod := &pods.Items[i]
		if fenceTerminalPod(pod) {
			continue
		}
		area := pod.Labels[areaLabel]
		if count, known := expected[area]; converged && area == deviceWriterArea && known && count == 0 {
			return bridgeEntryRefusal(instance, fmt.Errorf("scaled-down device-management still has live pod %s", pod.Name))
		}
		observed := observeFencePod(pod, area, "", area)
		// A retry can meet a replacement that has not started: no node yet, or an image that
		// has not been pulled. It has run nothing, so only the image it asks for is judged.
		unstarted := !converged && pod.Status.Phase == corev1.PodPending && observed.ImageDigest == ""
		if err := checkV2PodImage(ctx, typed, pod, area, observed.ImageDigest, unstarted, approved, platforms); err != nil {
			return bridgeEntryRefusal(instance, fmt.Errorf("Pod %s in area %q %w", pod.Name, area, err))
		}
		if observed.runningReady() {
			ready[area]++
		}
	}
	for area, replicas := range expected {
		if converged && ready[area] < replicas {
			return bridgeEntryRefusal(instance, fmt.Errorf("area %q has %d of %d required ready Pods", area, ready[area], replicas))
		}
	}
	return nil
}

func areaContainer(containers []corev1.Container, area string) corev1.Container {
	for i := range containers {
		if containers[i].Name == area {
			return containers[i]
		}
	}
	return corev1.Container{}
}

type v2ReleaseImages struct {
	schema            int
	registry, version string
	images            map[string]releasemanifest.Artifact
}

func releaseInventory(m releasemanifest.Manifest) v2ReleaseImages {
	return v2ReleaseImages{schema: m.Schema, registry: m.Registry, version: m.Release, images: releaseImageArtifacts(m)}
}

func (r v2ReleaseImages) matchesSpec(area, image string) bool {
	artifact := r.images[area]
	if artifact.Digest == "" {
		return false
	}
	if r.schema == releasemanifest.IndexSchema {
		return matchesIndexRef(image, r.registry, artifact.Repository+"@"+artifact.Digest) ||
			matchesIndexRef(image, r.registry, artifact.Repository+":"+r.version+"@"+artifact.Digest)
	}
	repo := r.registry + "/" + artifact.Repository
	if r.schema == releasemanifest.Schema && image == repo+":"+r.version {
		return true
	}
	return image == repo+"@"+artifact.Digest || image == repo+":"+r.version+"@"+artifact.Digest
}

func checkV2PodImage(ctx context.Context, typed kubernetes.Interface, pod *corev1.Pod, area, digest string,
	unstarted bool, approved []v2ReleaseImages, platforms map[string]string,
) error {
	container := areaContainer(pod.Spec.Containers, area)
	image := container.Image
	specRefusal := fmt.Errorf("has an unknown or unapproved running image")
	for _, r := range approved {
		if !r.matchesSpec(area, image) {
			if r.schema == releasemanifest.IndexSchema {
				specRefusal = fmt.Errorf("must pin an approved multi-platform index digest; image is %q", image)
			}
			continue
		}
		artifact := r.images[area]
		if unstarted {
			// Nothing is running to compare with the manifest.
		} else if r.schema == releasemanifest.Schema {
			if digest != artifact.Digest {
				continue
			}
		} else if err := checkRunningIndex(ctx, typed, pod.Spec.NodeName, platforms, artifact, digest); err != nil {
			return err
		}
		// v2.0 always refuses the grant. A surviving v1.18 pod must already enforce
		// the same rule before the pause can begin.
		if area == "user-management" && isBridgeRelease(r.version) && !bridgeScopeEnforced(container.Env) {
			return fmt.Errorf("must enforce the OAuth scope rule. Set functionalAreas.user-management.unscopedClientCredentials to enforce with v1.18 dcctl and wait for every user-management replica to roll out before upgrading to v2.0")
		}
		return nil
	}
	return specRefusal
}

func bridgeScopeEnforced(env []corev1.EnvVar) bool {
	for _, entry := range slices.Backward(env) {
		if entry.Name == "DC_UNSCOPED_CLIENT_CREDENTIALS" {
			return entry.Value == "enforce" && entry.ValueFrom == nil
		}
	}
	return false
}

// Runtimes may report the pulled index or the selected manifest. Even an
// exact index match must have a child for the node running this Pod.
func checkRunningIndex(ctx context.Context, typed kubernetes.Interface, nodeName string, platforms map[string]string,
	artifact releasemanifest.Artifact, digest string,
) error {
	if nodeName == "" {
		return fmt.Errorf("has no node to verify the running image's platform")
	}
	platform, err := runningNodePlatform(ctx, typed, nodeName, platforms)
	if err != nil {
		return fmt.Errorf("cannot read node %q to verify the running image's platform: %w", nodeName, err)
	}
	child, err := artifact.IndexChild(platform)
	if err != nil {
		return fmt.Errorf("cannot verify the running image: %w", err)
	}
	if digest != child && digest != artifact.Digest {
		return fmt.Errorf("has running image digest %q; expected index %s or child %s for node platform %s", digest, artifact.Digest, child, platform)
	}
	return nil
}

func runningNodePlatform(ctx context.Context, typed kubernetes.Interface, name string, platforms map[string]string) (string, error) {
	if platform, known := platforms[name]; known {
		return platform, nil
	}
	node, err := typed.CoreV1().Nodes().Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return "", err
	}
	info := node.Status.NodeInfo
	platform := ""
	if info.OperatingSystem != "" && info.Architecture != "" {
		platform = info.OperatingSystem + "/" + info.Architecture
	}
	platforms[name] = platform
	return platform, nil
}

func precheckCutoverBeforeInstallClaim(ctx context.Context, kubeContext string) error {
	dyn, typed, err := installClients(kubeContext)
	if err != nil {
		return fmt.Errorf("connecting to check the Gateway cutover: %w", err)
	}
	cfg, err := helmActionConfigFor(kubeContext)
	if err != nil {
		return err
	}
	instances, err := deviceChainReleases(cfg)
	if err != nil {
		return err
	}
	for _, instance := range instances {
		if err := checkInstallCutover(ctx, dyn, typed, cfg, kubeContext, instance); err != nil {
			return err
		}
	}
	return nil
}

// precheckV2Install refuses to move the cluster's operator to v2 unless the Instance storage
// move is proven and every Instance stands on the approved bridge (or is already v2). It
// returns the CRD it judged, nil on a first install that found none, so the install can hold
// its later recheck to the same object.
func precheckV2Install(ctx context.Context, dyn dynamic.Interface, typed kubernetes.Interface, st *State, newInstall bool) (*apiextensionsv1.CustomResourceDefinition, error) {
	crd, storage, err := readLiveInstanceCRD(ctx, dyn, newInstall)
	if err != nil {
		return nil, err
	}
	cfg, err := helmActionConfigFor(st.KubeContext)
	if err != nil {
		return nil, err
	}
	releases, err := deviceChainReleases(cfg)
	if err != nil {
		return nil, err
	}
	if crd == nil {
		if len(releases) != 0 {
			return nil, fmt.Errorf("cannot move the operator to v2: DeviceChain releases exist but the Instance CRD is missing")
		}
		return nil, nil
	}
	// An existing CRD needs its storage proven whether or not any Instance is left on it, with
	// one exception: a first install (no install ever completed here) that finds a CRD storing
	// and reporting only v1 is the CRD an earlier attempt of this install created and did not
	// live to record. This install records it after its apply, exactly as for a CRD it creates.
	// Any Instance on such a CRD is still judged below, and that does need the proof.
	if _, err := checkInstanceStorageProof(ctx, typed, st.OperatorNamespace, crd, storage); err != nil {
		if !newInstall || storage != "v1" || !slices.Equal(crd.Status.StoredVersions, []string{"v1"}) {
			return nil, err
		}
	}

	checked := make(map[string]bool)
	err = eachStorageInstance(ctx, dyn.Resource(instanceV1Resource), func(obj *unstructured.Unstructured) error {
		inst, err := readInstanceCR(ctx, dyn, obj.GetName())
		if err != nil {
			return err
		}
		if inst == nil || inst.UID == "" || inst.UID != obj.GetUID() || inst.DeletionTimestamp != nil {
			return fmt.Errorf("Instance %q changed while checking v2 operator entry", obj.GetName())
		}
		areas, err := functionalarea.ResolveProfileAreas(inst.Spec.Profile, inst.Spec.ExtraFunctionalAreas)
		if err != nil {
			return err
		}
		source := &State{Instance: inst.Name, InstanceUID: string(inst.UID), ImageRegistry: st.ImageRegistry, ImageVersion: st.ImageVersion}
		if _, err := checkV2Entry(ctx, typed, st.OperatorNamespace, cfg, crd, storage, source, areas, true); err != nil {
			return err
		}
		if err := checkInstallCutover(ctx, dyn, typed, cfg, st.KubeContext, inst.Name); err != nil {
			return err
		}
		checked[inst.Name] = true
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, id := range releases {
		if !checked[id] {
			return nil, fmt.Errorf("cannot move the operator to v2: Helm release for Instance %q has no live declaration", id)
		}
	}
	return crd, nil
}
