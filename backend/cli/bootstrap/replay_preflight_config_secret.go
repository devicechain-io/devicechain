// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
)

// ReplayConfigSecretInvalid: the instance config Secret, judged with both entries against
// the digest the running workloads were rolled with, would stop pods or leave them on stale
// configuration (checkInstanceConfigSecret).
const ReplayConfigSecretInvalid ReplayPreflightReason = "INSTANCE_CONFIG_SECRET_INVALID"

// instanceSecretChecksumAnnotation is the pod-template annotation the chart stamps with
// instance.existingSecretChecksum.
const instanceSecretChecksumAnnotation = "checksum/instance-secret"

// ReplayConfigMount is the versioned mount activation would stage first: the instance
// config Secret passed, but still carries a key a restarting pod of an older release
// refuses. The preflight stages nothing; it names the copy.
type ReplayConfigMount struct {
	// Secret is the versioned copy, the value for instance.configMountSecret.
	Secret string `json:"secret"`
	Detail string `json:"detail"`
}

// replayConfigSecret judges the instance config Secret for the preflight, read-only. The digest
// it is judged against is the one the required workloads were rolled with, read off their pod
// templates; they must all state the same one. A refusal is a blocker; an API failure is an
// error.
func replayConfigSecret(ctx context.Context, kube kubernetes.Interface, instance string, required []string) (*ReplayConfigMount, *ReplayPreflightBlocker, error) {
	ns := InstanceNamespace(instance)
	declared := ""
	mounts := map[string]string{}   // area -> the instance config Secret its pods mount
	unjudged := map[string]string{} // area -> why its pods' instance document is not a projection judged here
	var present []string            // the required areas whose Deployment exists
	for _, area := range required {
		d, err := kube.AppsV1().Deployments(ns).Get(ctx, area, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			continue // already a WORKLOAD_MISSING blocker
		}
		if err != nil {
			return nil, nil, fmt.Errorf("reading Deployment %s/%s: %w", ns, area, err)
		}
		present = append(present, area)
		if name, problem := instanceConfigProjection(area, instanceConfigSecretName(instance), d.Spec.Template.Spec); problem != "" {
			unjudged[area] = problem
		} else {
			mounts[area] = name
		}
		// The template is what the pods were made from, not what they run: an admission webhook
		// can change a Pod's volumes as it is created. Every live Pod of the Deployment must read
		// the same projection as its template.
		if _, ok := mounts[area]; ok {
			problem, err := livePodsProjection(ctx, kube, d, instanceConfigSecretName(instance), mounts[area])
			if err != nil {
				return nil, nil, err
			}
			if problem != "" {
				delete(mounts, area)
				unjudged[area] = problem
			}
		}
		sum := d.Spec.Template.Annotations[instanceSecretChecksumAnnotation]
		switch {
		case sum == "":
			return nil, &ReplayPreflightBlocker{Area: area, Reason: ReplayConfigSecretInvalid,
				Detail: fmt.Sprintf("Deployment %s/%s states no %s annotation, so the instance config Secret cannot be judged against the digest its pods were rolled with", ns, area, instanceSecretChecksumAnnotation)}, nil
		case declared == "":
			declared = sum
		case sum != declared:
			return nil, &ReplayPreflightBlocker{Area: area, Reason: ReplayConfigSecretInvalid,
				Detail: fmt.Sprintf("Deployment %s/%s was rolled with instance config digest %s and another required area with %s: the instance is between two configurations", ns, area, sum, declared)}, nil
		}
	}
	if declared == "" {
		return nil, nil, nil // no required workload exists; each is already a blocker
	}
	check, err := readInstanceConfigSecret(ctx, kube, instance, declared)
	var refusal *instanceSecretRefusal
	switch {
	case apierrors.IsNotFound(err), errors.As(err, &refusal):
		return nil, &ReplayPreflightBlocker{Reason: ReplayConfigSecretInvalid, Detail: err.Error()}, nil
	case err != nil:
		// A transport or API failure says nothing about the Secret: it is an error, never a
		// verdict.
		return nil, nil, err
	}
	// The digest above is the canonical Secret's; a workload that mounts a versioned copy
	// reads the copy. The copy must be the one for the canonical content as it is now,
	// immutable and holding exactly that content, or the pods run other configuration than
	// the one just judged. Only the two projections the chart renders are judged: a workload
	// that mounts no instance config Secret, or some other Secret, runs a configuration
	// nothing here has read, so it is a blocker and never a pass on the canonical Secret.
	canonical := instanceConfigSecretName(instance)
	for _, area := range present {
		name, ok := mounts[area]
		if !ok {
			return nil, &ReplayPreflightBlocker{Area: area, Reason: ReplayConfigSecretInvalid,
				Detail: fmt.Sprintf("Deployment %s/%s %s, so the configuration its pods run cannot be judged", ns, area, unjudged[area])}, nil
		}
		if name == canonical {
			continue
		}
		if blocker, err := replayConfigMountCopy(ctx, kube, ns, area, name, check); blocker != nil || err != nil {
			return nil, blocker, err
		}
	}
	if !check.Sanitise {
		return nil, nil, nil
	}
	return &ReplayConfigMount{Secret: check.MountSecret,
		Detail: fmt.Sprintf("Secret %s/%s still carries infrastructure.messaging.failedEventReplay, which a restarting pod of an older release refuses. Activation stages %s, the same documents without that key, and points the pods at it with instance.configMountSecret; the canonical Secret is not changed", ns, instanceConfigSecretName(instance), check.MountSecret)}, nil, nil
}

// areasUsingRootKey lists the areas the chart always gives the root key.
// TestAreasUsingRootKeyMatchesTheChart holds the two lists together.
var areasUsingRootKey = []string{"user-management", "notification-management", "outbound-connectors", "ai-inference",
	"update-management", "device-management", "event-sources", "dashboard-management"}

// usesRootKey mirrors $mountRootKey in deployment.yaml. Judge each live Pod's own
// export setting because admission can change it after the template was checked.
func usesRootKey(area string, spec corev1.PodSpec) bool {
	if slices.Contains(areasUsingRootKey, area) {
		return true
	}
	if area != "event-management" {
		return false
	}
	for _, entry := range slices.Backward(areaContainer(spec.Containers, area).Env) {
		if entry.Name == "DC_PARQUET_EXPORT" {
			return entry.Value == "true" && entry.ValueFrom == nil
		}
	}
	return false
}

// livePodsProjection judges every Pod of the Deployment that may still run as its template is
// judged, and returns why one does not read want's projection ("" when all do). A Pod is the
// Deployment's when its selector matches it or when one of the Deployment's ReplicaSets controls
// it: a Pod that lost a selector label keeps running, owned, until the ReplicaSet releases it. A
// Pod that has finished (Succeeded or Failed) runs nothing and is not judged. Every judged Pod's
// projection must be one the chart renders; only a Pod of the current ReplicaSet (or of none)
// must also mount want, since an older ReplicaSet's Pods mid-rollout mount what its template did.
func livePodsProjection(ctx context.Context, kube kubernetes.Interface, d *appsv1.Deployment, canonical, want string) (string, error) {
	selector, err := metav1.LabelSelectorAsSelector(d.Spec.Selector)
	if err != nil {
		return fmt.Sprintf("has a selector that cannot be read (%v), so its Pods cannot be judged", err), nil
	}
	sets, err := kube.AppsV1().ReplicaSets(d.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return "", fmt.Errorf("listing the ReplicaSets of Deployment %s/%s: %w", d.Namespace, d.Name, err)
	}
	// owned maps each ReplicaSet the Deployment controls to whether it is the current one, the
	// one made from the Deployment's template as it is now.
	owned := map[types.UID]bool{}
	for _, rs := range sets.Items {
		if c := metav1.GetControllerOf(&rs); c != nil && c.UID == d.UID {
			owned[rs.UID] = templatesEqualIgnoringHash(&rs.Spec.Template, &d.Spec.Template)
		}
	}
	pods, err := kube.CoreV1().Pods(d.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return "", fmt.Errorf("listing the Pods of Deployment %s/%s: %w", d.Namespace, d.Name, err)
	}
	for _, pod := range pods.Items {
		c := metav1.GetControllerOf(&pod)
		current, isOwned := false, false
		if c != nil {
			current, isOwned = owned[c.UID]
		}
		if !selector.Matches(labels.Set(pod.Labels)) && !isOwned {
			continue
		}
		if pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
			continue
		}
		name, problem := instanceConfigProjection(d.Name, canonical, pod.Spec)
		// A Pod of an older ReplicaSet was made from an older template and may mount another
		// Secret: the rollout check reports it. Its projection is still judged above.
		if problem == "" && name != want && (current || !isOwned) {
			problem = fmt.Sprintf("mounts Secret %s, not the %s its template mounts", name, want)
		}
		if problem != "" {
			return fmt.Sprintf("has Pod %s, which %s", pod.Name, problem), nil
		}
	}
	return "", nil
}

// rootKeyExposure names the first way spec lets a container read the root key: the instance
// entry of the instance config Secret, canonical, or of one of its mount copies
// (canonical-mount-<16 hex>), or the rootKey entry of the instance's dedicated root-key Secret
// (rootKeySecretName). It looks for a Secret volume or projected source that maps the entry at
// any path or mounts every entry, or an env or envFrom that reads it, in any app, init or
// ephemeral container. "" when nothing does. An area the chart gives only instance-runtime must
// have none of these, whatever volume or container carries it and whatever Secret its own
// volume mounts. canonical is instanceConfigSecretName of the instance.
func rootKeyExposure(spec corev1.PodSpec, canonical string) string {
	dedicated := rootKeySecretName(strings.TrimSuffix(strings.TrimPrefix(canonical, "dci-"), "-config"))
	// keyEntry is the entry of Secret name that holds the root key, "" for a Secret that holds none.
	keyEntry := func(name string) string {
		if name == dedicated {
			return rootKeySecretKey
		}
		digest, isCopy := strings.CutPrefix(name, canonical+"-mount-")
		if name == canonical || isCopy && isLowerHex(digest, 16) {
			return "instance"
		}
		return ""
	}
	items := func(name, via string, items []corev1.KeyToPath) string {
		entry := keyEntry(name)
		if entry == "" {
			return ""
		}
		if len(items) == 0 {
			return fmt.Sprintf("mounts every entry of Secret %s through %s, its %s entry and the root key in it among them", name, via, entry)
		}
		for _, item := range items {
			if item.Key == entry {
				return fmt.Sprintf("projects entry %s of Secret %s, which holds the root key, at path %s through %s", entry, name, item.Path, via)
			}
		}
		return ""
	}
	for _, v := range spec.Volumes {
		via := "volume " + v.Name
		if v.Secret != nil {
			if found := items(v.Secret.SecretName, via, v.Secret.Items); found != "" {
				return found
			}
		}
		if v.Projected != nil {
			for _, src := range v.Projected.Sources {
				if src.Secret != nil {
					if found := items(src.Secret.Name, via, src.Secret.Items); found != "" {
						return found
					}
				}
			}
		}
	}
	env := func(container string, envFrom []corev1.EnvFromSource, env []corev1.EnvVar) string {
		for _, from := range envFrom {
			if from.SecretRef == nil {
				continue
			}
			if entry := keyEntry(from.SecretRef.Name); entry != "" {
				return fmt.Sprintf("passes every entry of Secret %s, its %s entry and the root key in it among them, to container %s", from.SecretRef.Name, entry, container)
			}
		}
		for _, e := range env {
			if ref := e.ValueFrom; ref != nil && ref.SecretKeyRef != nil {
				if entry := keyEntry(ref.SecretKeyRef.Name); entry != "" && ref.SecretKeyRef.Key == entry {
					return fmt.Sprintf("passes entry %s of Secret %s, which holds the root key, to container %s as %s", entry, ref.SecretKeyRef.Name, container, e.Name)
				}
			}
		}
		return ""
	}
	for _, c := range append(append([]corev1.Container{}, spec.InitContainers...), spec.Containers...) {
		if found := env(c.Name, c.EnvFrom, c.Env); found != "" {
			return found
		}
	}
	for _, c := range spec.EphemeralContainers {
		if found := env(c.Name, c.EnvFrom, c.Env); found != "" {
			return found
		}
	}
	return ""
}

// isLowerHex reports whether s is exactly n lowercase hexadecimal characters.
func isLowerHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for _, r := range s {
		if !('0' <= r && r <= '9' || 'a' <= r && r <= 'f') {
			return false
		}
	}
	return true
}

// instanceConfigDir is the directory the services read the instance document from, as
// <dir>/instance.
const instanceConfigDir = "/etc/dci-config"

// instanceConfigProjection is the Secret the area's container reads the instance document from,
// when the pod template projects it the way the chart does: the instance-config Secret volume,
// projecting at path `instance` either the `instance` or the `instance-runtime` entry (or every
// entry, under its own name), and, in the container named for the area and in every other
// container that sees <instanceConfigDir>/instance at all, that file reached through the volume
// mounted whole at instanceConfigDir. The mount that decides what a container reads there is the
// deepest one whose path is the file or a directory above it (/etc/dci-config, /etc, /...); a
// mount beside the file, such as a blob store at /etc/dci-config/blobs, does not. Otherwise it
// returns the reason, worded to follow "Deployment <ns>/<name>": the pods would read a document
// the preflight did not judge, such as a third entry of the judged Secret mapped to `instance`,
// or another volume mounted over the path.
func instanceConfigProjection(area, canonical string, spec corev1.PodSpec) (string, string) {
	var vol *corev1.SecretVolumeSource
	for _, v := range spec.Volumes {
		if v.Name == "instance-config" && v.Secret != nil {
			vol = v.Secret
		}
	}
	if vol == nil {
		return "", "mounts no instance config Secret as its instance-config volume"
	}
	if !usesRootKey(area, spec) {
		if exposure := rootKeyExposure(spec, canonical); exposure != "" {
			return "", fmt.Sprintf("%s, though %s does not use the root key and the chart projects only %s", exposure, area, instanceRuntimeConfigKey)
		}
	}
	if len(vol.Items) > 0 {
		key, projected := "", 0
		for _, item := range vol.Items {
			if path.Clean(item.Path) == "instance" {
				key, projected = item.Key, projected+1
			}
		}
		if projected > 1 {
			// Two items whose paths clean to the same file ("instance", "./instance"): which
			// one the kubelet writes last is not something to judge on.
			return "", fmt.Sprintf("projects %d entries of Secret %s at %s/instance", projected, vol.SecretName, instanceConfigDir)
		}
		if projected == 0 {
			return "", fmt.Sprintf("projects no entry of Secret %s at %s/instance", vol.SecretName, instanceConfigDir)
		}
		if key != "instance" && key != instanceRuntimeConfigKey {
			return "", fmt.Sprintf("projects entry %q of Secret %s at %s/instance, not its instance or %s entry", key, vol.SecretName, instanceConfigDir, instanceRuntimeConfigKey)
		}
	}
	document := instanceConfigDir + "/instance"
	app := false
	for _, c := range spec.Containers {
		var decides *corev1.VolumeMount
		tied := false
		for i, m := range c.VolumeMounts {
			p := path.Clean(m.MountPath)
			if p != document && p != "/" && !strings.HasPrefix(document, p+"/") {
				continue // beside the document, not over it
			}
			switch {
			case decides == nil || len(p) > len(path.Clean(decides.MountPath)):
				decides, tied = &c.VolumeMounts[i], false
			case len(p) == len(path.Clean(decides.MountPath)):
				tied = true
			}
		}
		if decides == nil {
			continue
		}
		if tied {
			// Two mounts at paths that clean to the same directory (/etc/dci-config and
			// /etc/dci-config/): the API accepts both, and which one the container sees is the
			// kubelet's mount order, not anything judged here.
			return "", fmt.Sprintf("container %s mounts two volumes at %s, so which one it reads %s through cannot be judged",
				c.Name, path.Clean(decides.MountPath), document)
		}
		if decides.Name != "instance-config" || path.Clean(decides.MountPath) != instanceConfigDir || decides.SubPath != "" || decides.SubPathExpr != "" {
			return "", fmt.Sprintf("container %s reads %s through volume %s mounted at %s (subPath %q), not through the instance-config volume mounted whole at %s",
				c.Name, document, decides.Name, decides.MountPath, decides.SubPath+decides.SubPathExpr, instanceConfigDir)
		}
		if c.Name == area {
			app = true
		}
	}
	if !app {
		return "", fmt.Sprintf("has no container %s that mounts the instance-config volume at %s", area, instanceConfigDir)
	}
	return vol.SecretName, ""
}

// replayConfigMountCopy judges the versioned copy a required area mounts against the check of
// the canonical Secret. A refusal is a blocker; an API failure is an error.
func replayConfigMountCopy(ctx context.Context, kube kubernetes.Interface, ns, area, name string, check instanceSecretCheck) (*ReplayPreflightBlocker, error) {
	block := func(format string, args ...any) *ReplayPreflightBlocker {
		return &ReplayPreflightBlocker{Area: area, Reason: ReplayConfigSecretInvalid, Detail: fmt.Sprintf(format, args...)}
	}
	if name != check.contentMount {
		return block("Deployment %s/%s mounts Secret %s, which is not the copy of the instance config Secret as it is now (that is %s). Its pods run the configuration the copy was made from, not the one judged here: set instance.configMountSecret to the current copy", ns, area, name, check.contentMount), nil
	}
	copied, err := kube.CoreV1().Secrets(ns).Get(ctx, name, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		return block("Deployment %s/%s mounts Secret %s/%s, which does not exist", ns, area, ns, name), nil
	case err != nil:
		return nil, fmt.Errorf("reading Secret %s/%s: %w", ns, name, err)
	}
	if copied.Immutable == nil || !*copied.Immutable {
		return block("Secret %s/%s, mounted by Deployment %s/%s, is not immutable, so its content is not bound to its name", ns, name, ns, area), nil
	}
	if len(copied.Data) != len(check.mountData) {
		return block("Secret %s/%s, mounted by Deployment %s/%s, does not hold the instance config Secret's current content", ns, name, ns, area), nil
	}
	for entry, want := range check.mountData {
		if !bytes.Equal(copied.Data[entry], want) {
			return block("Secret %s/%s, mounted by Deployment %s/%s, does not hold the instance config Secret's current content", ns, name, ns, area), nil
		}
	}
	return nil, nil
}
