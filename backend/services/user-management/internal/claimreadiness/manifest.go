// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/devicechain-io/dc-microservice/releasecatalogue"
)

// loadCatalogue reads the candidate release's catalogue from the census volume. Any failure is
// a nil catalogue, which clears no pod by digest: the census then counts every credential
// holder as a possible writer, exactly as it does without one.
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
	return &c
}

var errNotInCatalogue = errors.New("image is not in the release catalogue")

// declaredImage names the catalogue image a container spec's image reference pins: exactly
// <registry>/<repository>[:tag]@<index digest>. A tag alone, another repository, another
// registry spelling or a platform child digest are not a pin dcctl renders, so they are not
// accepted here.
func declaredImage(c *releasecatalogue.Catalogue, ref string) (string, error) {
	name, digest, ok := strings.Cut(ref, "@")
	if !ok {
		return "", errNotInCatalogue
	}
	if slash, colon := strings.LastIndex(name, "/"), strings.LastIndex(name, ":"); colon > slash {
		name = name[:colon]
	}
	for _, image := range c.Images {
		if name == c.Registry+"/"+image.Repository && digest == image.Digest {
			return image.Name, nil
		}
	}
	return "", errNotInCatalogue
}

// runningImage names the catalogue image a container status's runtime image ID is: the
// repository's digest, either the index's own (what containerd records for a pull by index
// digest) or one of the platform children that index names. An ID without a repository (an
// image loaded into the node by its config digest) proves nothing about where it came from.
func runningImage(c *releasecatalogue.Catalogue, imageID string) (string, error) {
	name, digest, ok := strings.Cut(strings.TrimPrefix(imageID, "docker-pullable://"), "@")
	if !ok {
		return "", errNotInCatalogue
	}
	for _, image := range c.Images {
		if name != c.Registry+"/"+image.Repository {
			continue
		}
		if digest == image.Digest || slices.ContainsFunc(image.Children, func(child releasecatalogue.Child) bool {
			return child.Digest == digest
		}) {
			return image.Name, nil
		}
	}
	return "", errNotInCatalogue
}

// attestPod reports which catalogue images a pod's containers are declared with or run, and
// whether the pod is fully attested: running, not terminating, addressed, and every container
// of every kind declared with a catalogue image, reported by exactly one status, running that
// same image, and in a state that cannot hide another process. An attested pod runs only the
// candidate release's code. A pod that is not attested keeps whatever the census decided for it
// without a catalogue.
func attestPod(c *releasecatalogue.Catalogue, p pod) (images map[string]bool, attested bool) {
	images = make(map[string]bool)
	if c == nil {
		return images, false
	}
	attested = p.Status.Phase == "Running" && p.Metadata.DeletionTimestamp == nil && p.Status.PodIP != "" &&
		len(p.Spec.Containers) > 0
	for _, kind := range []struct {
		declared []container
		statuses []containerState
		live     func(containerState) bool
	}{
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
	} {
		for _, declared := range kind.declared {
			want, declaredErr := declaredImage(c, declared.Image)
			if declaredErr == nil {
				images[want] = true
			}
			var matches []containerState
			for _, status := range kind.statuses {
				if status.Name == declared.Name {
					matches = append(matches, status)
				}
			}
			if len(matches) != 1 {
				attested = false
				continue
			}
			got, runningErr := runningImage(c, matches[0].ImageID)
			if runningErr == nil {
				images[got] = true
			}
			if declaredErr != nil || runningErr != nil || got != want || !kind.live(matches[0]) {
				attested = false
			}
		}
		// A status for a container the spec does not declare is evidence the census cannot
		// account for.
		for _, status := range kind.statuses {
			if !slices.ContainsFunc(kind.declared, func(d container) bool { return d.Name == status.Name }) {
				attested = false
			}
		}
	}
	return images, attested
}
