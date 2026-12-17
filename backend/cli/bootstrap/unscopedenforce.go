// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/devicechain-io/dc-microservice/config"
)

// Turning on tokenAudience.unscopedClientCredentials: enforce.
//
// 🔴 A SERVICE BEFORE v1.18 REFUSES THE VALUE AT STARTUP, and dcctl rewrites the configuration
// Secret before it submits the release. From that write on, ANY pod that starts on an older image
// crash-loops: the old replicas of a roll, a replica an old Deployment recreates, or the whole
// instance when the run leaves it on an older release. So the question is never "did the version
// change" but "can anything that may start from here on not read the value".

// firstUnscopedEnforceRelease is the first release whose services accept the value.
const firstUnscopedEnforceRelease = "v1.18.0"

// unscopedEnforceKey is the setting, spelled as an operator writes it in a --values file.
const unscopedEnforceKey = "instance.config.infrastructure.tokenAudience.unscopedClientCredentials"

// supportsUnscopedEnforce reports whether the release a tag names accepts the value. known is false
// for a tag that cannot be ordered as a release (a local build, an operator's own tag): it says
// nothing about the binary behind it.
func supportsUnscopedEnforce(registry, version string) (supported, known bool) {
	tag, _, _ := strings.Cut(version, "@")
	release, ok := parseRelease(tag)
	if !ok || IsUnpublishedImageVersion(tag) || !orderableOn(registry, tag) {
		return false, false
	}
	first, _ := releaseCore(firstUnscopedEnforceRelease)
	return compareCore(release.core, first) >= 0, true
}

// splitImage is an image reference's registry (everything before the repository) and its tag.
func splitImage(image string) (registry, tag string) {
	slash := strings.LastIndex(image, "/")
	if slash < 0 {
		return "", imageTagOf(image)
	}
	return image[:slash], imageTagOf(image)
}

// targetsUnscopedEnforce is whether the document this run writes will hold the value.
func targetsUnscopedEnforce(st *State) bool {
	target, _ := nestedString(effectiveOverlay(st), strings.Split(unscopedEnforceKey, ".")...)
	return target == string(config.TokenAudienceEnforce)
}

// refuseDroppingUnscopedEnforce refuses a run that would turn enforcement off without being asked
// to. dcctl recomposes the document from the recorded overlay, so a value put in the Secret some
// other way is not carried, and the instance would go back to serving the requests it refused.
func refuseDroppingUnscopedEnforce(st *State, deployed config.TokenAudienceConfiguration) error {
	if st.ValuesOverlayIntent || targetsUnscopedEnforce(st) ||
		deployed.EffectiveUnscopedClientCredentials() != config.TokenAudienceEnforce {
		return nil
	}
	return fmt.Errorf("instance %q runs with %s set to enforce, but its recorded settings do not include it, so this run "+
		"would turn it off. Run `dcctl upgrade` with a `--values` file that sets it to enforce (to keep it) or to observe "+
		"(to turn it off). The file replaces the recorded settings, so include the others you want to keep. "+
		"Nothing has been changed", st.Instance, unscopedEnforceKey)
}

// precheckUnscopedEnforce refuses a run that would write the value while a workload that cannot
// read it may still start. It writes nothing. An upgrade asks it before it plans and again under
// the cluster lock, and a bootstrap over existing workloads asks it before it writes the declaration.
//
//   - The release this run leaves the instance on must accept the value.
//   - So must every area Deployment and every area pod that has not finished.
//   - A run that TURNS IT ON (the deployed document does not say enforce yet) must also change no
//     image: every Deployment and pod is on the exact reference this run submits, rolled out.
//
// 🔑 AN INSTANCE WHOSE DOCUMENT ALREADY SAYS enforce MAY CHANGE IMAGES, even if the run that wrote
// it died before its rollout. The second rule holds for it too, so every image on either side of the
// move accepts the value; refusing would make an operator switch enforcement off to finish an
// interrupted upgrade.
func precheckUnscopedEnforce(ctx context.Context, typed kubernetes.Interface, st *State) error {
	if !targetsUnscopedEnforce(st) {
		return nil
	}
	targetOK, targetKnown := supportsUnscopedEnforce(st.ImageRegistry, st.ImageVersion)
	if targetKnown && !targetOK {
		return refuseUnscopedEnforce(st, fmt.Sprintf("this run leaves instance %q on %s", st.Instance, st.ImageVersion))
	}
	unread := func(what string, err error) error {
		return fmt.Errorf("checking whether instance %q can take %s set to enforce: %s: %w. Nothing has been changed",
			st.Instance, unscopedEnforceKey, what, err)
	}
	ns := InstanceNamespace(st.Instance)
	selector := metav1.ListOptions{LabelSelector: areaLabel}
	deployments, err := typed.AppsV1().Deployments(ns).List(ctx, selector)
	if err != nil {
		return unread("listing its area Deployments", err)
	}
	pods, err := typed.CoreV1().Pods(ns).List(ctx, selector)
	if err != nil {
		return unread("listing its area pods", err)
	}
	var workloads []areaWorkload
	for i := range deployments.Items {
		d := &deployments.Items[i]
		workloads = append(workloads, areaWorkload{
			name: "Deployment " + d.Name, area: d.Labels[areaLabel], containers: d.Spec.Template.Spec.Containers, deployment: d,
		})
	}
	for i := range pods.Items {
		if p := &pods.Items[i]; !fenceTerminalPod(p) {
			workloads = append(workloads, areaWorkload{name: "pod " + p.Name, area: p.Labels[areaLabel], containers: p.Spec.Containers})
		}
	}
	if len(workloads) == 0 {
		return nil // nothing here that could start on an older image
	}
	deployed, err := deployedInstanceConfigVia(ctx, typed, st.Instance)
	if err != nil {
		return unread("reading its configuration document", err)
	}
	active := deployed != nil &&
		deployed.Infrastructure.TokenAudience.EffectiveUnscopedClientCredentials() == config.TokenAudienceEnforce
	proven := ""
	if active {
		if proven, err = imageProvenToEnforce(ctx, typed, st.Instance, deployments.Items); err != nil {
			return unread("reading its configuration document", err)
		}
	}
	// A dcctl built from source runs images built from the same source, under tags that name no
	// release. A released one takes such a tag only on evidence.
	sourceBuild := DefaultImageVersion == "" || IsUnpublishedImageVersion(DefaultImageVersion)
	// 🔑 ONCE ENFORCEMENT IS PROVEN LIVE, A NEW UNORDERABLE TAG IS LET THROUGH: every running image
	// is checked below, so the worst it can do is fail to come up beside replicas that keep serving.
	if !targetKnown && !sourceBuild && proven == "" {
		return refuseUnscopedEnforce(st, fmt.Sprintf("the images tagged %q are not a release dcctl can identify, so it cannot tell "+
			"whether they accept the setting", st.ImageVersion))
	}
	var want func(area string) func(image string) bool
	if !active {
		if want, err = submittedAreaImages(st); err != nil {
			return unread("reading the images its release pins", err)
		}
	}
	for _, w := range workloads {
		if w.area == "frontend" {
			continue // the console carries the label and mounts no instance configuration
		}
		image := w.image()
		ok, known := supportsUnscopedEnforce(splitImage(image))
		if !known {
			ok = sourceBuild || (proven != "" && imageIdentity(image) == proven)
		}
		if !ok {
			return refuseUnscopedEnforce(st, fmt.Sprintf("%s runs %q", w.name, image))
		}
		if active {
			continue
		}
		if !want(w.area)(image) {
			return refuseUnscopedEnforce(st, fmt.Sprintf("%s runs %q, which this run would change", w.name, image))
		}
		if w.deployment != nil && !deploymentRolledOut(w.deployment) {
			return refuseUnscopedEnforce(st, w.name+" has not finished rolling out")
		}
	}
	return nil
}

// areaWorkload is an area's Deployment, or one of its pods.
type areaWorkload struct {
	name, area string
	containers []corev1.Container
	deployment *appsv1.Deployment
}

// image is the area's own image, or the one its migration hook runs: both read the document.
func (w areaWorkload) image() string {
	if image := areaImage(w.containers, w.area); image != "" {
		return image
	}
	return areaImage(w.containers, "migrate")
}

// imageIdentity is an image's registry and tag, which every area of one instance shares.
func imageIdentity(image string) string {
	registry, tag := splitImage(image)
	if tag == "" {
		return image // a digest alone identifies one area's image and no other
	}
	return normalizeRegistry(registry) + ":" + tag
}

// imageProvenToEnforce is the identity of the images the instance demonstrably runs with the value:
// user-management has finished rolling out on the very document that holds it. "" is no proof. A
// document alone is not one, because it is written before the pods that read it are replaced.
func imageProvenToEnforce(ctx context.Context, typed kubernetes.Interface, instance string, deployments []appsv1.Deployment) (string, error) {
	secret, err := typed.CoreV1().Secrets(InstanceNamespace(instance)).Get(ctx, instanceConfigSecretName(instance), metav1.GetOptions{})
	if err != nil {
		return "", err
	}
	runtimeDoc, ok := secret.Data[instanceRuntimeConfigKey]
	if !ok {
		return "", nil
	}
	const area = "user-management"
	for i := range deployments {
		d := &deployments[i]
		if d.Labels[areaLabel] == area && deploymentRolledOut(d) && d.Status.AvailableReplicas > 0 &&
			d.Spec.Template.Annotations[instanceSecretChecksumAnnotation] == instanceConfigChecksum(runtimeDoc) {
			return imageIdentity(areaImage(d.Spec.Template.Spec.Containers, area)), nil
		}
	}
	return "", nil
}

// submittedAreaImages matches an image against the one this run's release will name for an area: the
// release manifest's pin, the pin carried from the instance's Helm release (a newer dcctl repairing
// an older release has no manifest for it), or the plain tag.
func submittedAreaImages(st *State) (func(area string) func(image string) bool, error) {
	var carried map[string]interface{}
	if st.Evolving && len(st.releaseImagePins) == 0 {
		cfg, err := helmActionConfigFor(st.KubeContext)
		if err != nil {
			return nil, err
		}
		name := helmReleaseNameFor(st.Instance)
		latest, err := previousReleaseValues(cfg, name)
		if err != nil {
			return nil, err
		}
		deployed, err := deployedReleaseValues(cfg, name)
		if err != nil {
			return nil, err
		}
		if carried, err = carriedPinSource(st, latest, deployed); err != nil {
			return nil, err
		}
	}
	return func(area string) func(string) bool {
		if ref, _ := asMap(asMap(carried["functionalAreas"])[area])["image"].(string); strings.Contains(ref, "@sha256:") {
			return func(image string) bool { return image == ref }
		}
		want := area + ":" + st.ImageVersion
		if pin, ok := st.releaseImagePins[area]; ok {
			want = pin.Repository + ":" + st.ImageVersion + "@" + pin.Digest
		}
		return func(image string) bool { return matchesIndexRef(image, st.ImageRegistry, want) }
	}, nil
}

// refuseUnscopedEnforce is the refusal, with the two runs that get there.
//
// 🔴 EVERY COMMAND IT NAMES HAS TO BE ONE THIS dcctl ACCEPTS. A released dcctl takes --version only
// for its own release, so that is the one printed, and the second run names neither --version nor
// --registry: without them an upgrade stays on the images it finds.
func refuseUnscopedEnforce(st *State, why string) error {
	upgrade := fmt.Sprintf("`dcctl upgrade %s %s", st.Provider, st.Instance)
	move := ""
	if ok, known := supportsUnscopedEnforce(st.ImageRegistry, st.ImageVersion); !ok || !known {
		move = " --version <a release from " + firstUnscopedEnforceRelease + ">"
		if ok, _ := supportsUnscopedEnforce(DefaultImageRegistry, DefaultImageVersion); ok {
			move = " --version " + DefaultImageVersion
		}
	} else if st.ImageVersion != st.FromImageVersion && st.FromImageVersion != "" {
		move = " --version " + st.ImageVersion
	}
	first := fmt.Sprintf("run %s%s --values <file>` (with --registry too, if you are changing it)", upgrade, move)
	if !st.Evolving {
		first = "run this bootstrap again with `--values <file>`"
	}
	return fmt.Errorf("cannot set %s to enforce: %s. Services before %s cannot start with that value, so it is turned on in a run "+
		"of its own, after every service runs a release that accepts it. First %s with the setting at observe in the file, and wait "+
		"for it to succeed. Then run %s --values <file>` with the "+
		"setting at enforce and without --version or --registry. The file replaces the recorded settings, so include the others you "+
		"want to keep both times. Nothing has been changed",
		unscopedEnforceKey, why, firstUnscopedEnforceRelease, first, upgrade)
}
