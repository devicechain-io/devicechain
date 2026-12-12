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
	"github.com/devicechain-io/dc-microservice/rolloutfence"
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

const chartReleaseManifest = "devicechain.io/release-manifest"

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
	if st.ImageVersion != DefaultImageVersion {
		return nil, fmt.Errorf("v2 entry requires the release images for this dcctl build (%s)", DefaultImageVersion)
	}
	target, err := StampedReleaseManifest()
	if err != nil {
		return nil, err
	}
	if !isV2Release(target.Release) || target.Registry != st.ImageRegistry {
		return nil, fmt.Errorf("v2 entry requires the published target release manifest and registry")
	}
	targetImages := manifestAreaImages(target)
	if publishedV2 {
		// A fresh v2 installation has no beta storage to rewrite. The deployed
		// chart and live v2 inventory establish that this is already a v2 instance.
		source, err := releasemanifest.Decode(rel.Chart.Metadata.Annotations[chartReleaseManifest], rel.Chart.Metadata.AppVersion)
		if err != nil {
			return nil, fmt.Errorf("reading the manifest on the deployed v2 Helm release for Instance %q: %w", st.Instance, err)
		}
		sourceImages := manifestAreaImages(source)
		return nil, checkV2Pods(ctx, typed, st.Instance, areas, func(area, image, digest string) bool {
			return matchesReleaseImage(source, sourceImages[area], image, digest) ||
				(!installing && matchesReleaseImage(target, targetImages[area], image, digest))
		})
	}

	bridge, err := approvedBridgeManifest()
	if err != nil {
		return nil, bridgeEntryRefusal(st.Instance, err)
	}
	bridgeImages := manifestAreaImages(bridge)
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
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: fmt.Sprintf("dc-v2-entry-%x", sha256.Sum256([]byte(st.InstanceUID)))},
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
	resume := recorded != nil && recorded.DeletionTimestamp == nil && maps.Equal(recorded.Data, attempt.Data)
	if st.AreaChange != nil {
		return nil, fmt.Errorf("Instance %q must complete its v2 upgrade before changing areas", st.Instance)
	}
	if err := checkV2Pods(ctx, typed, st.Instance, areas, func(area, image, digest string) bool {
		return matchesReleaseImage(bridge, bridgeImages[area], image, digest) ||
			(resume && matchesReleaseImage(target, targetImages[area], image, digest))
	}); err != nil {
		return nil, err
	}
	if resume || installing {
		return nil, nil
	}
	if recorded != nil {
		return nil, fmt.Errorf("Instance %q has a v2 entry attempt for different evidence or a different target. Review the existing attempt before retrying", st.Instance)
	}
	return attempt, nil
}

func bridgeEntryRefusal(instance string, err error) error {
	return fmt.Errorf("Instance %q has not completed v1.18. Finish that rollout before v2.0: %w", instance, err)
}

func checkV2Pods(ctx context.Context, typed kubernetes.Interface, instance string, areas []string,
	approved func(area, image, digest string) bool,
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
	for _, deploy := range deployments.Items {
		area := deploy.Labels[areaLabel]
		replicas := int32(1)
		if deploy.Spec.Replicas != nil && *deploy.Spec.Replicas > replicas {
			replicas = *deploy.Spec.Replicas
		}
		expected[area] = max(expected[area], replicas)
		// Ready Pods alone are not convergence: a template changed a moment ago (reverted to
		// an older release, say) still has every old Pod ready until the controller acts.
		// The controller must have observed the current template and brought every replica
		// up to it.
		if deploy.Status.ObservedGeneration < deploy.Generation || deploy.Status.UpdatedReplicas < replicas {
			return bridgeEntryRefusal(instance, fmt.Errorf("Deployment %s in area %q has not finished rolling out its current template", deploy.Name, area))
		}
	}

	pods, err := typed.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: areaLabel})
	if err != nil {
		return bridgeEntryRefusal(instance, fmt.Errorf("listing area Pods: %w", err))
	}
	ready := make(map[string]int32, len(expected))
	for i := range pods.Items {
		pod := &pods.Items[i]
		if fenceTerminalPod(pod) {
			continue
		}
		area := pod.Labels[areaLabel]
		var image string
		for _, container := range pod.Spec.Containers {
			if container.Name == area {
				image = container.Image
				break
			}
		}
		observed := observeFencePod(pod, area, "", area)
		if image == "" || !approved(area, image, observed.ImageDigest) {
			return bridgeEntryRefusal(instance, fmt.Errorf("Pod %s in area %q has an unknown or unapproved running image", pod.Name, area))
		}
		if observed.State == rolloutfence.Running && observed.ready {
			ready[area]++
		}
	}
	for area, replicas := range expected {
		if ready[area] < replicas {
			return bridgeEntryRefusal(instance, fmt.Errorf("area %q has %d of %d required ready Pods", area, ready[area], replicas))
		}
	}
	return nil
}

func manifestAreaImages(m releasemanifest.Manifest) map[string]releasemanifest.Artifact {
	images := make(map[string]releasemanifest.Artifact)
	for _, artifact := range m.Images() {
		images[artifact.Name] = artifact
	}
	return images
}

func matchesReleaseImage(m releasemanifest.Manifest, artifact releasemanifest.Artifact, image, digest string) bool {
	return matchesReleaseArtifact(m.Registry, m.Release, artifact, image, digest)
}

func matchesReleaseArtifact(registry, version string, artifact releasemanifest.Artifact, image, digest string) bool {
	if artifact.Digest == "" || digest != artifact.Digest {
		return false
	}
	repo := registry + "/" + artifact.Repository
	return image == repo+":"+version || image == repo+"@"+digest || image == repo+":"+version+"@"+digest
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
	// An existing CRD needs its storage proven whether or not any Instance is left on it.
	if _, err := checkInstanceStorageProof(ctx, typed, st.OperatorNamespace, crd, storage); err != nil {
		return nil, err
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
