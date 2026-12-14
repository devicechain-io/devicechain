// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dcctl/releasemanifest"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes"
)

// dcctl doctor, runtime-load: whether every serving pod of the automation area reads its
// configuration through the area's reduced-document loader.
//
// The loader is chosen inside the process, at startup, from the binary and from one environment
// variable, and it reads one fixed path once. Nothing in the cluster records what it read. What the
// cluster does show, per pod, is everything that decides it:
//
//   - WHICH BINARY: the image the container actually runs (its resolved digest in the pod's
//     status, never the tag in the spec, which can be pushed again) is the automation image the
//     release that built this dcctl pushed. That release is built from the tree this check is in,
//     which is the one tree dcctl can vouch for: its serving loader selects the reduced loader for
//     an area-bound area and has no second attempt through the ordinary one.
//   - STARTED AS THE AREA: the container runs the image's own entrypoint, with the area named
//     literally in DC_MS_FUNCTIONAL_AREA and no volume mounted over the directory that entrypoint
//     is run from. The loader is selected by that variable.
//   - WHAT IT IS GIVEN: the container's own mount at the configuration path is the area's runtime
//     document Secret, whole, with nothing mounted over it.
//   - WHICH DOCUMENT: that document is one the area's allow-list accepts, its digest is the one the
//     POD (not the pod template) was stamped with, and it has not been written since the container
//     started.
//
// 🔴 IT PASSES ONLY WHEN EVERY POD SHOWS ALL OF IT, and is otherwise UNKNOWN, never a failure and
// never a pass. A pod of another release, an image override, a locally built image, a mirror, a
// pod that has not started: each may well be loading correctly, and none of them shows it. The
// checks that judge concrete unsafe wiring (config-wiring, config-document) are the ones that
// fail. Every pod is read, a terminating one included, since it serves until it is gone: during a
// rollout the pod template and the new pods are already right while an old pod is still running.
//
// What a pass does not show is stated in its own detail: it is the loader and the document wired
// to it, not a record of the bytes a process read.

// DefaultAutomationImageDigest is the digest of the automation image the release that built this
// dcctl pushed (sha256:<64 hex>), stamped by goreleaser from that push's own record (release.yml,
// the cli job, from the images job's ref-automation artifact). Empty in every other build, and
// runtime-load is then unknown: a tag names whatever was last pushed under it, so without a
// digest dcctl has nothing to recognise a build by.
var DefaultAutomationImageDigest = ""

// instanceConfigMountPath is where the chart mounts the configuration Secret; the loader reads the
// "instance" file under it (core.InstanceConfigPath).
const (
	instanceConfigMountPath = "/etc/dci-config"
	instanceConfigKey       = "instance"
	envFunctionalArea       = "DC_MS_FUNCTIONAL_AREA"
	podConfigChecksumKey    = "checksum/instance-secret"
)

// imageEntrypointDir is where every service image keeps the one binary it runs: the images are
// built by ko, whose entrypoint is /ko-app/<name>, on a static base that holds no other executable.
const imageEntrypointDir = "/ko-app"

// mountCovers reports whether a volume mounted at the (cleaned) path at can change what is found
// under dir: it is dir itself, a path inside it, or a directory above it.
func mountCovers(at, dir string) bool {
	return at == dir || at == "/" || strings.HasPrefix(at, dir+"/") || strings.HasPrefix(dir, at+"/")
}

var sha256DigestRE = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// loaderImage is the one build of the area dcctl can vouch for.
type loaderImage struct {
	ref        string // the reference the chart renders, including any index pin
	digest     string // the digest recorded by the push
	checkChild func(node, digest string) error
}

// knownLoaderImage is this dcctl's own release's automation image, or ok=false when this build
// carries no usable digest for it.
func knownLoaderImage(ctx context.Context, typed kubernetes.Interface) (loaderImage, bool) {
	if !sha256DigestRE.MatchString(DefaultAutomationImageDigest) || IsUnpublishedImageVersion(DefaultImageVersion) {
		return loaderImage{}, false
	}
	if DefaultReleaseManifest != "" {
		m, err := StampedReleaseManifest()
		if err != nil {
			return loaderImage{}, false
		}
		if m.Schema == releasemanifest.IndexSchema {
			a := releaseImageArtifacts(m)[doctorArea]
			if !isPublishedRegistry(m.Registry) || a.Digest != DefaultAutomationImageDigest {
				return loaderImage{}, false
			}
			platforms := make(map[string]string)
			return loaderImage{
				ref:    pinnedImageRef(DefaultImageRegistry, m.Release, a),
				digest: a.Digest,
				checkChild: func(node, digest string) error {
					return checkRunningIndex(ctx, typed, node, platforms, a, digest)
				},
			}, true
		}
	}
	return loaderImage{
		ref:    DefaultImageRegistry + "/" + doctorArea + ":" + DefaultImageVersion,
		digest: DefaultAutomationImageDigest,
	}, true
}

// imageIDDigest is the digest of a container status's imageID ("repo@sha256:…", with or without a
// runtime's scheme prefix), or "" when it carries none.
func imageIDDigest(imageID string) string {
	i := strings.LastIndex(imageID, "@")
	if i < 0 {
		return ""
	}
	if d := imageID[i+1:]; sha256DigestRE.MatchString(d) {
		return d
	}
	return ""
}

// runtimeDocument is what the runtime document Secret shows: the digest of its bytes, and when it
// was last written.
type runtimeDocument struct {
	sum string
	// written is the latest write the Secret records (Unix seconds), and writtenKnown whether it
	// records any.
	written      int64
	writtenKnown bool
}

// readRuntimeDocument judges the runtime document Secret as the loader would and returns what the
// pods are compared with. The second result says why it shows nothing, and is "" when it does.
func readRuntimeDocument(s *corev1.Secret) (runtimeDocument, string) {
	raw, ok := s.Data[instanceConfigKey]
	if !ok {
		return runtimeDocument{}, fmt.Sprintf("Secret %s has no %q key", s.Name, instanceConfigKey)
	}
	refused, err := config.CheckAreaDocument(raw, doctorArea, config.PurposeRuntime)
	if err != nil {
		return runtimeDocument{}, fmt.Sprintf("the document in Secret %s is refused: %v", s.Name, err)
	}
	if len(refused) > 0 {
		return runtimeDocument{}, fmt.Sprintf("the document in Secret %s carries keys the area does not accept: %s", s.Name, strings.Join(refused, ", "))
	}
	if _, err := config.AreaBoundInstanceConfiguration(raw, doctorArea, config.PurposeRuntime); err != nil {
		return runtimeDocument{}, fmt.Sprintf("the document in Secret %s would not load: %v", s.Name, err)
	}
	sum := sha256.Sum256(raw)
	doc := runtimeDocument{sum: hex.EncodeToString(sum[:])}
	for _, f := range s.ManagedFields {
		if f.Time == nil {
			continue
		}
		if t := f.Time.Unix(); !doc.writtenKnown || t > doc.written {
			doc.written, doc.writtenKnown = t, true
		}
	}
	return doc, ""
}

// podLoadGaps is what one pod does NOT show about its loader, each as a short clause; empty when
// the pod shows all of it.
func podLoadGaps(p corev1.Pod, known loaderImage, runtimeName string, doc runtimeDocument) []string {
	var gaps []string
	gap := func(format string, a ...any) { gaps = append(gaps, fmt.Sprintf(format, a...)) }

	// The application container, by the name the chart gives it.
	var app *corev1.Container
	n := 0
	for i := range p.Spec.Containers {
		if p.Spec.Containers[i].Name == doctorArea {
			app = &p.Spec.Containers[i]
			n++
		}
	}
	if n != 1 {
		return []string{fmt.Sprintf("it has %d containers named %q, so the application container is not identified", n, doctorArea)}
	}

	// Which binary.
	if app.Image != known.ref && (known.checkChild == nil ||
		!matchesIndexRef(app.Image, DefaultImageRegistry, strings.TrimPrefix(known.ref, DefaultImageRegistry+"/"))) {
		gap("its image is %q, not this release's %s (another release, another registry or an image override)", app.Image, known.ref)
	}
	var st *corev1.ContainerStatus
	for i := range p.Status.ContainerStatuses {
		if p.Status.ContainerStatuses[i].Name == doctorArea {
			st = &p.Status.ContainerStatuses[i]
		}
	}
	switch {
	case st == nil || st.State.Running == nil:
		gap("its application container is not running, so it has loaded nothing")
	case known.checkChild != nil:
		digest := fenceRunningDigest(st.ImageID)
		if digest != known.digest {
			if err := known.checkChild(p.Spec.NodeName, digest); err != nil {
				gap("%v", err)
			}
		}
	case imageIDDigest(st.ImageID) == "":
		gap("its running image is reported without a digest (%q)", st.ImageID)
	case imageIDDigest(st.ImageID) != known.digest:
		gap("it runs image digest %s, not the %s this release pushed", imageIDDigest(st.ImageID), known.digest)
	}

	// Started as the area, by the image's own entrypoint.
	if len(app.Command) > 0 || len(app.Args) > 0 {
		gap("its container overrides the image's command or arguments")
	}
	areas := 0
	for _, e := range app.Env {
		if e.Name != envFunctionalArea {
			continue
		}
		areas++
		if e.ValueFrom != nil || e.Value != doctorArea {
			gap("%s does not name %q literally", envFunctionalArea, doctorArea)
		}
	}
	if areas != 1 {
		gap("%s is set %d times on its container, not once", envFunctionalArea, areas)
	}

	// What it is given: its own mount at the configuration path, and nothing over it.
	var mount *corev1.VolumeMount
	mounts := 0
	for i := range app.VolumeMounts {
		m := &app.VolumeMounts[i]
		at := path.Clean(m.MountPath)
		switch {
		case at == instanceConfigMountPath:
			mount = m
			mounts++
		case strings.HasPrefix(at, instanceConfigMountPath+"/"):
			gap("volume %q is mounted at %s, over the configuration document", m.Name, m.MountPath)
		}
		// The image digest says what binary the image HOLDS; a volume over the directory it is run
		// from (or over any directory above it, the root included) can put another one there, so
		// the digest no longer says what the container executes.
		if mountCovers(at, imageEntrypointDir) {
			gap("volume %q is mounted at %s, over the directory the image's binary is run from (%s), so the image digest does not show what the container executes", m.Name, m.MountPath, imageEntrypointDir)
		}
	}
	switch {
	case mounts != 1:
		gap("its container has %d mounts at %s, not one", mounts, instanceConfigMountPath)
	case mount.SubPath != "" || mount.SubPathExpr != "":
		gap("its mount at %s takes a sub-path of the volume", instanceConfigMountPath)
	default:
		var src *corev1.SecretVolumeSource
		for _, v := range p.Spec.Volumes {
			if v.Name == mount.Name {
				src = v.Secret
			}
		}
		switch {
		case src == nil:
			gap("its mount at %s (volume %q) is not a Secret volume", instanceConfigMountPath, mount.Name)
		case src.SecretName != runtimeName:
			gap("its mount at %s is Secret %q, not %s", instanceConfigMountPath, src.SecretName, runtimeName)
		case len(src.Items) > 1 || (len(src.Items) == 1 && (src.Items[0].Key != instanceConfigKey || path.Clean(src.Items[0].Path) != instanceConfigKey)):
			gap("its mount at %s re-maps the keys of Secret %s", instanceConfigMountPath, runtimeName)
		}
	}

	// Which document.
	if got := p.Annotations[podConfigChecksumKey]; got != doc.sum {
		gap("it is stamped %s %q, but the document in %s hashes to %s", podConfigChecksumKey, got, runtimeName, doc.sum)
	}
	if st != nil && st.State.Running != nil {
		switch started := st.State.Running.StartedAt.Unix(); {
		case !doc.writtenKnown:
			gap("Secret %s does not record when it was last written, so whether that was before this pod started is not shown", runtimeName)
		case doc.written > started:
			gap("Secret %s was written after its container started, so the document it read is not the one there now", runtimeName)
		}
	}
	return gaps
}

// runtimeLoadEvidence is everything runtime-load judges, already read.
type runtimeLoadEvidence struct {
	known      loaderImage
	knownOK    bool
	pods       []corev1.Pod
	podsGap    string // why the pods could not be read; "" when they were
	doc        runtimeDocument
	docGap     string // why the runtime document shows nothing; "" when it does
	secretName string
}

// judgeRuntimeLoad is pass only when every pod that can still be running shows the reduced loader,
// and unknown for everything else. It has no failing verdict: see the note at the top of this file.
func judgeRuntimeLoad(ev runtimeLoadEvidence) (DoctorStatus, string) {
	switch {
	case !ev.knownOK:
		return DoctorUnknown, "this dcctl carries no digest of a release's automation image (it is not a release build), so it cannot recognise what the pods run"
	case ev.podsGap != "":
		return DoctorUnknown, "the pods running now could not be inspected: " + ev.podsGap
	case ev.docGap != "":
		return DoctorUnknown, "the runtime document does not show what a pod was given: " + ev.docGap
	}
	var gaps []string
	live := 0
	for _, p := range ev.pods {
		// Only a pod whose containers have all stopped is out of it. A terminating pod serves until
		// it is gone, and a pending one is a pod that has shown nothing yet.
		if p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		live++
		for _, g := range podLoadGaps(p, ev.known, ev.secretName, ev.doc) {
			gaps = append(gaps, fmt.Sprintf("pod %s: %s", p.Name, g))
		}
	}
	if live == 0 {
		return DoctorUnknown, "no pod is running, so there is no loader to inspect"
	}
	if len(gaps) > 0 {
		return DoctorUnknown, "not shown for every pod running now: " + strings.Join(gaps, "; ")
	}
	return DoctorPass, fmt.Sprintf("all %d pod(s) running now run this release's automation image (%s), started as the area, and mount %s at %s with nothing over it and the digest each pod was stamped with; this shows the reduced loader and the document wired to it, not a record of the bytes a process read",
		live, ev.known.digest, ev.secretName, instanceConfigMountPath)
}
