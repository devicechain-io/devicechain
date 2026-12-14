// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"helm.sh/helm/v3/pkg/storage"
	"helm.sh/helm/v3/pkg/storage/driver"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

const (
	// brokerModuleDir is where DeviceChain's broker build lives, relative to the repository
	// root, and brokerImageName what the infrastructure's nats module pulls it as
	// ({registry}/dc-nats-server:{tag}). It is upstream nats-server's own main on the
	// unmodified library, plus the MQTT listener requesting (not requiring) a client
	// certificate; see backend/broker/dc-nats-server.
	brokerModuleDir = "backend/broker/dc-nats-server"
	brokerImageName = "dc-nats-server"
)

// brokerBuildEnv is how the broker image is built everywhere it is built: from the module's own
// go.mod (GOWORK=off: in workspace mode it would link the versions the whole workspace selects,
// so a bump in an unrelated module would change it) and with no VCS stamp (-buildvcs=false: the
// revision would make every commit a new binary). The same source then gives the same image, so a
// release that did not change the broker does not roll it. The release, CI and
// deploy/local/build-images.sh set the same two; backend/broker/dc-nats-server/build_paths_test.go
// checks them all.
var brokerBuildEnv = []string{"GOWORK=off", "GOFLAGS=-buildvcs=false"}

// DefaultBrokerImageDigest is the digest of the broker image the release that built this dcctl
// pushed (sha256:<64 hex>), stamped by goreleaser from that push's own record (release.yml, the
// cli job, from the images job's ref-dc-nats-server artifact). Empty in every other build.
//
// 🔑 IT IS WHAT KEEPS AN UNCHANGED BROKER FROM ROLLING. The broker image is reproducible (see
// brokerBuildEnv), so a release that changed nothing under the broker publishes the SAME digest
// under a new tag. The chart pulls repository@digest when a digest is given, so the pod template
// does not move and the servers are not restarted; by tag alone, every release would restart
// them.
var DefaultBrokerImageDigest = ""

// brokerImageVars are the instance root's broker image variables: the same registry and
// release tag every service image is pulled at, so a bootstrap, an upgrade and a
// --build run all put the broker on the build of the release they deploy.
//
// 🔴 NOTHING IS EMITTED FOR AN UNRESOLVED IMAGE SOURCE, rather than a half-made one.
// Every path that applies the instance root resolves it first (ResolveImageSource), so
// an empty registry or version here is a defect upstream of this function; passing
// "nats_server_image_repository=/dc-nats-server" would be refused by the root's
// validation with a message about the repository's spelling, and an empty tag would be
// refused by the module as missing. Emitting nothing leaves the module's own refusal —
// "nats server_image_tag ... is required" — which names what is actually absent.
//
// The tag is the DeviceChain release. On its own it would restart every broker server on every
// release; the digest (brokerImageDigest) is what lets a release that did not change the broker
// leave it running.
func brokerImageVars(st *State) []string {
	if st.ImageRegistry == "" || st.ImageVersion == "" {
		return nil
	}
	repository, digest := brokerImageName, ""
	if pin, ok := st.releaseImagePins[brokerImageName]; ok {
		repository, digest = pin.Repository, pin.Digest
	} else if st.carriedBrokerDigest != "" {
		digest = st.carriedBrokerDigest
	} else {
		digest = brokerImageDigest(st)
	}
	vars := []string{
		"nats_server_image_repository=" + st.ImageRegistry + "/" + repository,
		"nats_server_image_tag=" + st.ImageVersion,
	}
	if digest != "" {
		vars = append(vars, "nats_server_image_digest="+digest)
	}
	return vars
}

// brokerImageDigest is the digest to pin the broker by, or "" to pull it by tag.
//
// Only the image this dcctl's own release pushed has a digest dcctl knows: the published registry
// at the release's own tag. Any other source — another registry, another --version, a --build —
// is pulled by tag, because the stamped digest would name a different image. A malformed stamp is
// passed through rather than dropped, so the instance root's validation refuses it by name: it is
// a defect in the release tooling, and pulling by tag instead would hide it behind a working
// install.
//
// 🔴 A dcctl whose release differs from the instance's version pulls by tag, so running dcctl
// releases alternately against one instance (an upgrade with one, a re-run with another) moves the
// pod template between repository@digest and repository:tag each time and rolls the broker on
// every flip, although the image is the same.
func brokerImageDigest(st *State) string {
	if DefaultBrokerImageDigest == "" || st.BuildImages ||
		!isPublishedRegistry(st.ImageRegistry) || st.ImageVersion != DefaultImageVersion {
		return ""
	}
	return DefaultBrokerImageDigest
}

var brokerDigestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// liveBrokerDigest is the digest the instance's broker StatefulSet runs its server by, or ""
// when it runs it by tag or there is no broker to read.
func liveBrokerDigest(ctx context.Context, typed kubernetes.Interface, st *State) (string, error) {
	sts, err := typed.AppsV1().StatefulSets(InstanceNamespace(st.Instance)).Get(ctx, natsStatefulSetName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("reading the broker StatefulSet's image: %w", err)
	}
	for _, c := range sts.Spec.Template.Spec.Containers {
		ref, digest, pinned := strings.Cut(c.Image, "@")
		if name := ref[strings.LastIndex(ref, "/")+1:]; pinned && brokerDigestPattern.MatchString(digest) &&
			(name == brokerImageName || strings.HasPrefix(name, brokerImageName+":")) {
			return digest, nil
		}
	}
	return "", nil
}

// precheckBrokerPin keeps an upgrade from silently turning a digest-pinned broker into a tag.
// OpenTofu owns the broker's image, so the Helm-values refusal (carriedPinSource) never sees it,
// and a run with no digest of its own for the release it applies would pull the broker by tag.
// Run before the infrastructure is planned, since the plan renders the broker image.
//
//   - The Helm release pins exactly this release (a same-release repair): the broker keeps the
//     digest it runs. The declaration is written before the infrastructure is applied, which is
//     applied before the release, so a deployed release pinned at the declared version means the
//     broker was last applied at that version too.
//   - The Helm release pins another release: refused, as the release values would be.
//   - There is no Helm release at all, so nothing says which release the running digest belongs
//     to: refused, naming the dcctl or --version that has the pins.
//   - A Helm release with no pins (one written before index pins) keeps the existing behaviour.
func precheckBrokerPin(ctx context.Context, typed kubernetes.Interface, st *State) error {
	if !st.Evolving || st.BuildImages || !isPublishedRegistry(st.ImageRegistry) ||
		len(st.releaseImagePins) != 0 || brokerImageDigest(st) != "" {
		return nil
	}
	live, err := liveBrokerDigest(ctx, typed, st)
	if err != nil || live == "" {
		return err
	}
	cfg, err := helmActionConfigFor(st.KubeContext)
	if err != nil {
		return err
	}
	name := helmReleaseNameFor(st.Instance)
	latest, err := previousReleaseValues(cfg, name)
	if err != nil {
		return err
	}
	deployed, err := deployedReleaseValues(cfg, name)
	if err != nil {
		return err
	}
	source, err := carriedPinSource(st, latest, deployed)
	if err != nil {
		return err
	}
	switch {
	case source != nil:
		// The Helm release says which release the SERVICES run, not the broker: an upgrade
		// with --skip-infrastructure moves the one and keeps the other. Only the broker's own
		// release record says which release its digest was applied for.
		tag, digest, err := brokerReleaseImage(typed, st)
		if err != nil {
			return err
		}
		if tag != st.ImageVersion || digest != live {
			applied := tag
			if applied == "" {
				applied = "an unrecorded release"
			}
			return fmt.Errorf("refusing to keep the broker's pinned image (%s) for %s: its release record says it was "+
				"applied for %s (an upgrade with --skip-infrastructure moves the services and keeps the broker). "+
				"Use the dcctl for %s, which carries that release's broker digest, to apply the infrastructure",
				live, st.ImageVersion, applied, st.ImageVersion)
		}
		st.carriedBrokerDigest = live
	case latest == nil && deployed == nil:
		return fmt.Errorf("refusing to replace the broker's pinned image (%s) with a tag for %s: the instance's release, "+
			"which records the release those digests belong to, is missing. Use the dcctl for that release or specify "+
			"--version with the intended target release", live, st.ImageVersion)
	}
	return nil
}

// brokerReleaseImage is the broker image tag and digest the broker's last deployed Helm release
// (OpenTofu's, recorded in the instance namespace) was applied with: "" for each when there is
// no such release or it recorded none.
func brokerReleaseImage(typed kubernetes.Interface, st *State) (tag, digest string, err error) {
	store := storage.Init(driver.NewSecrets(typed.CoreV1().Secrets(InstanceNamespace(st.Instance))))
	rel, err := store.Deployed(natsReleaseName)
	if errors.Is(err, driver.ErrReleaseNotFound) || errors.Is(err, driver.ErrNoDeployedReleases) {
		return "", "", nil
	}
	if err != nil {
		return "", "", fmt.Errorf("reading the broker's release record: %w", err)
	}
	image := asMap(valueAt2(rel.Config, "container", "image"))
	tag, _ = image["tag"].(string)
	digest, _ = image["digest"].(string)
	return tag, digest, nil
}
