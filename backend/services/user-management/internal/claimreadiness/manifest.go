// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/releasecatalogue"
)

// selfImage is user-management's own catalogue image: a catalogue that does not attest the
// pod reading it describes some other release, and clears nothing.
const selfImage = "user-management"

// loadCatalogue reads the candidate release's catalogue from the census volume. Any failure is
// a nil catalogue, which clears no pod by digest: the census then counts every credential
// holder as a possible writer, exactly as it does without one. A catalogue that does not name
// both owners and user-management cannot be the release's.
func loadCatalogue(dir string) *releasecatalogue.Catalogue {
	f, err := os.Open(filepath.Join(dir, releasecatalogue.FileName))
	if err != nil {
		return nil
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, releasecatalogue.MaxBytes+1))
	if err != nil {
		return nil
	}
	c, err := releasecatalogue.Decode(raw)
	if err != nil {
		return nil
	}
	for _, name := range []string{controljournal.DeviceManagement, controljournal.CommandDelivery, selfImage} {
		if !slices.ContainsFunc(c.Images, func(image releasecatalogue.Image) bool { return image.Name == name }) {
			return nil
		}
	}
	return &c
}

// splitRef reads an image reference or a runtime image ID as a normalized repository path
// (registry included) and a digest, which is empty when the reference carries none.
func splitRef(ref string) (repository, digest string) {
	name, digest, _ := strings.Cut(strings.TrimPrefix(ref, "docker-pullable://"), "@")
	if slash, colon := strings.LastIndex(name, "/"), strings.LastIndex(name, ":"); colon > slash {
		name = name[:colon]
	}
	return releasecatalogue.NormalizeRegistry(name), digest
}

// imageOfRepository names the catalogue image whose repository a reference is, whatever its
// tag or digest. This is identity of origin, not attestation: an older build of an owner's
// image is still that owner's.
func imageOfRepository(c *releasecatalogue.Catalogue, ref string) (releasecatalogue.Image, bool) {
	repository, _ := splitRef(ref)
	if repository == "" {
		return releasecatalogue.Image{}, false
	}
	for _, image := range c.Images {
		if repository == c.Registry+"/"+image.Repository {
			return image, true
		}
	}
	return releasecatalogue.Image{}, false
}

// declaredImage names the catalogue image a container spec's image reference pins: exactly
// that image's repository at its index digest. A tag alone, another repository or a platform
// child digest is not a pin dcctl renders.
func declaredImage(c *releasecatalogue.Catalogue, ref string) (string, bool) {
	image, ok := imageOfRepository(c, ref)
	_, digest := splitRef(ref)
	return image.Name, ok && digest == image.Digest
}

// runningImage names the catalogue image a container status's runtime image ID is: its
// repository at the index's own digest (what containerd records for a pull by index digest) or
// one of the platform children that index names. An ID without a repository (an image loaded
// into the node by its config digest) proves nothing about where it came from.
func runningImage(c *releasecatalogue.Catalogue, imageID string) (string, bool) {
	image, ok := imageOfRepository(c, imageID)
	_, digest := splitRef(imageID)
	return image.Name, ok && digest != "" && (digest == image.Digest ||
		slices.ContainsFunc(image.Children, func(child releasecatalogue.Child) bool { return child.Digest == digest }))
}

// attestPod reports the catalogue images whose repositories any of a pod's containers or
// statuses name, at any digest (origins), and whether the pod is fully attested. Attested means:
// running, ready (the kubelet reaches it), not terminating, addressed; and every container of
// every kind declared with a catalogue image pinned at its index digest, started with the
// image's own entrypoint, reported by exactly one status running that same image at the index
// or one of its children, and in a state that cannot hide another process; and no status the
// spec does not declare. The catalogue lists only the release's single-binary area images, so an
// attested pod runs only the candidate release's area code.
func attestPod(c *releasecatalogue.Catalogue, p pod) (origins map[string]bool, attested bool) {
	return attestContainers(c, p, true)
}

// The publisher challenge and signer bootstrap can attest a running pod before readiness.
func attestContainers(c *releasecatalogue.Catalogue, p pod, requireReady bool) (origins map[string]bool, attested bool) {
	origins, accounted, live := accountPod(c, p)
	ready := slices.ContainsFunc(p.Status.Conditions, func(condition podCondition) bool {
		return condition.Type == "Ready" && condition.Status == "True"
	})
	return origins, accounted && live && (!requireReady || ready) && p.Status.Phase == "Running" &&
		p.Metadata.DeletionTimestamp == nil && p.Status.PodIP != ""
}

// accountPod is what attestContainers says about a pod's images alone. Accounted means that
// every container can only be this release's: declared, pinned, and reported by one status that
// names that image, or that has started nothing yet. Live means that each of them is running or
// has finished as it should. An accounted pod that is not attested is starting, unready or leaving.
func accountPod(c *releasecatalogue.Catalogue, p pod) (origins map[string]bool, accounted, live bool) {
	origins = make(map[string]bool)
	if c == nil {
		return origins, false, false
	}
	accounted, live = len(p.Spec.Containers) > 0, true
	for _, kind := range containerKinds(p) {
		for _, status := range kind.statuses {
			if image, ok := imageOfRepository(c, status.ImageID); ok {
				origins[image.Name] = true
			}
			// A status for a container the spec does not declare is evidence the census
			// cannot account for.
			if !slices.ContainsFunc(kind.declared, func(d container) bool { return d.Name == status.Name }) {
				accounted = false
			}
		}
		for _, declared := range kind.declared {
			if image, ok := imageOfRepository(c, declared.Image); ok {
				origins[image.Name] = true
			}
			want, declaredOK := declaredImage(c, declared.Image)
			var matches []containerState
			for _, status := range kind.statuses {
				if status.Name == declared.Name {
					matches = append(matches, status)
				}
			}
			if len(matches) > 1 || !declaredOK || len(declared.Command) != 0 {
				accounted = false
				continue
			}
			// The kubelet reports no status before it admits the pod, and no image before it
			// has created the container.
			if len(matches) == 0 && p.Status.Phase == "Pending" ||
				len(matches) == 1 && matches[0].ImageID == "" && matches[0].ContainerID == "" && matches[0].State.Waiting != nil {
				live = false
				continue
			}
			if len(matches) == 0 {
				accounted = false
				continue
			}
			got, runningOK := runningImage(c, matches[0].ImageID)
			if !runningOK || got != want {
				accounted = false
			}
			live = live && kind.live(matches[0])
		}
	}
	return origins, accounted, live
}

type containerKind struct {
	declared []container
	statuses []containerState
	live     func(containerState) bool
}

func containerKinds(p pod) []containerKind {
	return []containerKind{
		// A regular container that is not running now (waiting, crash-looping) can start again
		// from whatever its node resolves next, so only running counts.
		{p.Spec.Containers, p.Status.ContainerStatuses, func(s containerState) bool { return s.State.Running != nil }},
		// An init container has finished cleanly, or is a running sidecar.
		{p.Spec.InitContainers, p.Status.InitContainerStatuses, func(s containerState) bool {
			return s.State.Running != nil || (s.State.Terminated != nil && s.State.Terminated.ExitCode == 0)
		}},
		// An ephemeral container is running or has stopped; either way its image is known.
		{p.Spec.EphemeralContainers, p.Status.EphemeralContainerStatuses, func(s containerState) bool {
			return s.State.Running != nil || s.State.Terminated != nil
		}},
	}
}
