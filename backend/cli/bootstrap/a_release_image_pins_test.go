// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dcctl/operator"
	"github.com/devicechain-io/dcctl/releasemanifest"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage/driver"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func pinTestDigest(value string) string {
	return fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(value)))
}

func pinTestChild(version, name, arch string) string {
	return pinTestDigest(version + "/" + name + "/" + arch)
}

func pinTestManifest(version string, names ...string) releasemanifest.Manifest {
	m := releasemanifest.Manifest{
		Schema: releasemanifest.IndexSchema, Release: version, Registry: DefaultImageRegistry,
		Artifacts: []releasemanifest.Artifact{{
			Name: "chart", Kind: releasemanifest.KindChart, Repository: "charts/devicechain", Digest: pinTestDigest("chart"),
		}},
	}
	for _, name := range names {
		index := fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[
{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":%q,"platform":{"os":"linux","architecture":"amd64"}},
{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":%q,"platform":{"os":"linux","architecture":"arm64","variant":"v8"}}]}`,
			pinTestChild(version, name, "amd64"), pinTestChild(version, name, "arm64"))
		m.Artifacts = append(m.Artifacts, releasemanifest.Artifact{
			Name: name, Kind: releasemanifest.KindImage, Repository: name, Digest: pinTestDigest(index), Index: []byte(index),
		})
	}
	return m
}

func setPinTestStamp(t *testing.T, release, stamp string) {
	t.Helper()
	oldVersion, oldStamp := DefaultImageVersion, DefaultReleaseManifest
	t.Cleanup(func() { DefaultImageVersion, DefaultReleaseManifest = oldVersion, oldStamp })
	DefaultImageVersion, DefaultReleaseManifest = release, stamp
}

func stampPinTestManifest(t *testing.T, m releasemanifest.Manifest) {
	t.Helper()
	stamp, err := releasemanifest.Encode(m)
	require.NoError(t, err)
	setPinTestStamp(t, m.Release, stamp)
}

func TestApprovedReleaseFromUsesInstanceChart(t *testing.T) {
	m := pinTestManifest("v1.18.0", operator.ImageName)
	m.Artifacts = append(m.Artifacts, releasemanifest.Artifact{
		Name: "fleet-chart", Kind: releasemanifest.KindChart, Repository: "charts/devicechain-fleet", Digest: pinTestDigest("fleet-chart"),
	})
	stampPinTestManifest(t, m)
	stamped, err := StampedReleaseManifest()
	require.NoError(t, err)
	require.Equal(t, pinTestDigest("chart"), approvedReleaseFrom(stamped).ChartDigest)
}

func TestUpgradeRendersReleaseIndexPins(t *testing.T) {
	const version = "v1.18.1"
	const profile = "full"
	areas, err := functionalarea.ResolveProfileAreas(profile, nil)
	require.NoError(t, err)
	m := pinTestManifest(version, append([]string{operator.ImageName, brokerImageName, brokerAdminImageName, "frontend"}, areas...)...)
	// Exercise repositories from the record, with the version still in the workload reference.
	for i := range m.Artifacts {
		if m.Artifacts[i].Kind == releasemanifest.KindImage {
			m.Artifacts[i].Repository = "release/" + m.Artifacts[i].Name
		}
	}
	stampPinTestManifest(t, m)
	images := releaseImageArtifacts(m)

	st, _ := loginState(t)
	st.Instance = "acme"
	st.Values["secretsRootKey"] = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	inst := atVersion(t, DefaultImageRegistry, "v1.18.0")
	inst.Spec.Profile = profile
	require.NoError(t, applyUpgradeDeclaration(st, inst, UpgradeOptions{Options: Options{ImageVersion: version}}))

	wantRef := func(name string) string {
		artifact := images[name]
		return DefaultImageRegistry + "/" + artifact.Repository + ":" + version + "@" + artifact.Digest
	}
	seen := make(map[string]bool)
	migrationSeen, affinitySeen := false, false
	st.ValuesOverlay = deviceAffinityOverlay(map[string]interface{}{
		"projection": map[string]interface{}{"deviceAffinity": "on"},
	})
	for _, doc := range renderChartDocsAndHooks(t, shippedChart(t), authoringValues(st)) {
		if doc["kind"] != "Deployment" && doc["kind"] != "Job" {
			continue
		}
		name, _ := lookupPath(doc, splitPath("metadata.name"))
		raw, ok := lookupPath(doc, splitPath("spec.template.spec.containers"))
		if !ok {
			continue
		}
		for _, item := range raw.([]interface{}) {
			container := item.(map[string]interface{})
			imageName := container["name"].(string)
			if name == brokerAdminJobName(st.Instance) {
				imageName = brokerAdminImageName
			}
			component, _ := lookupPath(doc, []string{"metadata", "labels", "devicechain.io/component"})
			if doc["kind"] == "Job" && component == "device-state-affinity-bootstrap" && imageName == "bootstrap" {
				require.Equal(t, wantRef(deviceStateArea), container["image"], "%s", name)
				affinitySeen = true
			}
			if component == "area-migrate" && imageName == "migrate" {
				area, ok := lookupPath(doc, []string{"metadata", "labels", "devicechain.io/area"})
				require.True(t, ok, "migration Job has no area label")
				imageName = area.(string)
				migrationSeen = true
			}
			if _, ok := images[imageName]; ok {
				require.Equal(t, wantRef(imageName), container["image"], "%s", name)
				if doc["kind"] == "Deployment" && imageName != "frontend" {
					record, found := lookupPath(doc, []string{"spec", "template", "metadata", "annotations", "devicechain.io/image-index"})
					require.True(t, found, "missing image index on %s", name)
					require.Equal(t, base64.StdEncoding.EncodeToString(images[imageName].Index), record, "%s", name)
				}
				seen[imageName] = true
			}
		}
	}
	for _, name := range append([]string{"frontend", brokerAdminImageName}, areas...) {
		require.True(t, seen[name], "missing rendered workload for %s", name)
	}
	require.True(t, migrationSeen, "no area migration Job rendered")
	require.True(t, affinitySeen, "no device-state affinity bootstrap Job rendered")
	require.Contains(t, infraVars(st), "nats_server_image_repository="+DefaultImageRegistry+"/"+images[brokerImageName].Repository)
	require.Contains(t, infraVars(st), "nats_server_image_digest="+images[brokerImageName].Digest)

	pins, err := releaseIndexImages(DefaultImageRegistry, version, false)
	require.NoError(t, err)
	operatorRef := operatorImageRef(&State{
		ImageRegistry: DefaultImageRegistry, ImageVersion: version, releaseImagePins: pins,
	})
	require.Equal(t, wantRef(operator.ImageName), operatorRef)
	renderedOperator, err := operator.Render(operatorRef)
	require.NoError(t, err)
	require.Contains(t, string(renderedOperator), wantRef(operator.ImageName))
	for _, source := range []State{
		{ImageRegistry: "registry.example/mirror", ImageVersion: version},
		{ImageRegistry: DefaultImageRegistry, ImageVersion: "v1.18.0"},
		{ImageRegistry: DefaultImageRegistry, ImageVersion: version, BuildImages: true},
	} {
		pins, err := releaseIndexImages(source.ImageRegistry, source.ImageVersion, source.BuildImages)
		require.NoError(t, err)
		require.Nil(t, pins, "explicit source received the release pins")
	}
}

func TestSchemaOneImageResolutionFixture(t *testing.T) {
	const version = "v1.18.1"
	const digest = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
	const fixture = `{"schema":1,"release":"v1.18.1","registry":"ghcr.io/devicechain-io","artifacts":[{"name":"chart","kind":"chart","repository":"charts/devicechain","digest":"` + digest + `"},{"name":"operator","kind":"image","repository":"operator","digest":"` + digest + `"}]}`
	setPinTestStamp(t, version, base64.RawURLEncoding.EncodeToString([]byte(fixture)))
	oldBroker := DefaultBrokerImageDigest
	t.Cleanup(func() { DefaultBrokerImageDigest = oldBroker })
	DefaultBrokerImageDigest = digest

	st := &State{Instance: "acme", Profile: "default", ImageRegistry: DefaultImageRegistry, ImageVersion: version}
	pins, err := releaseIndexImages(st.ImageRegistry, st.ImageVersion, false)
	require.NoError(t, err)
	require.Nil(t, pins)
	require.NoError(t, st.ResolveInstanceImagePins())
	require.Equal(t, DefaultImageRegistry+"/operator:"+version, operatorImageRef(st))
	vals := helmValues(st)
	require.Equal(t, map[string]interface{}{"registry": DefaultImageRegistry, "tag": version}, vals["image"])
	require.NotContains(t, vals, "frontend")
	require.NotContains(t, vals, "brokerAdmin")
	require.Contains(t, brokerImageVars(st), "nats_server_image_digest="+digest)
}

func TestInstallRefusesUnusableReleaseIndexBeforeCluster(t *testing.T) {
	const version = "v1.18.1"
	opts := InstallOptions{Options: Options{ImageVersion: version, ImageRegistry: DefaultImageRegistry}}
	provider := &fakeProvider{ensureErr: errors.New("cluster was touched")}

	t.Run("empty stamp", func(t *testing.T) {
		setPinTestStamp(t, version, "")
		require.ErrorIs(t, Install(t.Context(), provider, opts), releasemanifest.ErrNotStamped)
		require.ErrorIs(t, (&State{ImageRegistry: DefaultImageRegistry, ImageVersion: version}).ResolveInstanceImagePins(), releasemanifest.ErrNotStamped)
		pins, err := releaseIndexImages(DefaultImageRegistry, version, true)
		require.NoError(t, err)
		require.Nil(t, pins)
	})
	t.Run("published registry with explicit port", func(t *testing.T) {
		const alias = "ghcr.io:443/devicechain-io"
		m := pinTestManifest(version, operator.ImageName)
		stampPinTestManifest(t, m)
		pins, err := releaseIndexImages(alias, version, false)
		require.NoError(t, err)
		st := &State{ImageRegistry: alias, ImageVersion: version, releaseImagePins: pins}
		require.Equal(t, alias+"/operator:"+version+"@"+m.Images()[0].Digest, operatorImageRef(st))
		input := opts
		input.ImageRegistry = alias
		input.ImageVersion += "@" + pinTestChild(version, operator.ImageName, "amd64")
		require.ErrorContains(t, Install(t.Context(), provider, input), "requires a multi-platform index digest")
	})
	t.Run("missing operator pin", func(t *testing.T) {
		stampPinTestManifest(t, pinTestManifest(version, "frontend"))
		require.ErrorContains(t, Install(t.Context(), provider, opts), `required multi-platform index digest for image "operator"`)
	})
	t.Run("manifest digest is the child", func(t *testing.T) {
		m := pinTestManifest(version, "operator")
		m.Artifacts[1].Digest = pinTestChild(version, "operator", "amd64")
		raw, err := json.Marshal(m)
		require.NoError(t, err)
		setPinTestStamp(t, version, base64.RawURLEncoding.EncodeToString(raw))
		err = Install(t.Context(), provider, opts)
		require.ErrorContains(t, err, `artifact "operator": the index read back is`)
		require.ErrorContains(t, err, m.Artifacts[1].Digest)
	})
	t.Run("version selects a child", func(t *testing.T) {
		stampPinTestManifest(t, pinTestManifest(version, "operator"))
		input := opts
		input.ImageVersion += "@" + pinTestChild(version, "operator", "amd64")
		require.ErrorContains(t, Install(t.Context(), provider, input), "requires a multi-platform index digest")
	})
}

// pinnedReleaseFixture is an instance pinned to release version by that release's own dcctl: the
// state it upgraded with and the Helm values it deployed.
func pinnedReleaseFixture(t *testing.T, version string) (*State, map[string]interface{}, []string) {
	t.Helper()
	inst := atVersion(t, DefaultImageRegistry, version)
	inst.Spec.Profile = "default"
	areas, err := functionalarea.ResolveProfileAreas(inst.Spec.Profile, nil)
	require.NoError(t, err)
	names := append([]string{brokerImageName, brokerAdminImageName, "frontend"}, areas...)
	stampPinTestManifest(t, pinTestManifest(version, names...))
	st, _ := loginState(t)
	st.Instance = "acme"
	st.Values["secretsRootKey"] = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	st.Evolving = true
	require.NoError(t, applyUpgradeDeclaration(st, inst, UpgradeOptions{}))
	require.NotEmpty(t, st.releaseImagePins)
	return st, helmValues(st), names
}

func pinTestRevision(st *State, version int, status release.Status, config map[string]interface{}) *release.Release {
	rel := deviceChainRelease(helmReleaseNameFor(st.Instance), st.Instance)
	rel.Version = version
	rel.Info = &release.Info{Status: status}
	rel.Config = config
	return rel
}

func useHelm(t *testing.T, rels ...*release.Release) {
	t.Helper()
	cfg, _ := inMemoryHelm(t, rels...)
	old := helmActionConfigFor
	t.Cleanup(func() { helmActionConfigFor = old })
	helmActionConfigFor = func(string) (*action.Configuration, error) { return cfg, nil }
}

// A newer dcctl repairing an instance still on an older pinned release (the shared operator
// moved on, so the older dcctl cannot run here and the newer one refuses --version of the
// older release) keeps the deployed pins instead of refusing or replacing them with tags.
func TestFlaglessUpgradeKeepsSameReleasePins(t *testing.T) {
	const version = "v1.18.1"
	old, deployed, names := pinnedReleaseFixture(t, version)
	oldPins := old.releaseImagePins
	useHelm(t, pinTestRevision(old, 1, release.StatusDeployed, deployed))

	stampPinTestManifest(t, pinTestManifest("v1.18.2", names...))
	st, _ := loginState(t)
	st.Instance = old.Instance
	st.Values["secretsRootKey"] = old.Values["secretsRootKey"]
	st.Evolving = true
	inst := atVersion(t, DefaultImageRegistry, version)
	inst.Spec.Profile = "default"
	require.NoError(t, applyUpgradeDeclaration(st, inst, UpgradeOptions{}))
	require.Equal(t, version, st.ImageVersion)
	require.Empty(t, st.releaseImagePins)
	require.NoError(t, precheckCarriedRelease(t.Context(), fake.NewClientset(), st))

	vals, _, err := releaseValues(t.Context(), shippedChart(t), st, deployed)
	require.NoError(t, err)
	for name, pin := range oldPins {
		want := pinnedImageRef(DefaultImageRegistry, version, pin)
		switch name {
		case brokerImageName:
		case brokerAdminImageName:
			require.Equal(t, want, valueAt2(vals, "brokerAdmin", "image"), name)
		case "frontend":
			require.Equal(t, version+"@"+pin.Digest, valueAt2(vals, "frontend", "image", "tag"), name)
		default:
			require.Equal(t, want, valueAt2(vals, "functionalAreas", name, "image"), name)
		}
	}

	// A release that pins ANOTHER release is still refused: tags would replace those pins.
	require.NoError(t, applyUpgradeDeclaration(st, atVersion(t, DefaultImageRegistry, "v1.18.0"), UpgradeOptions{}))
	require.Equal(t, "v1.18.0", st.ImageVersion)
	require.ErrorContains(t, precheckCarriedRelease(t.Context(), fake.NewClientset(), st), "replace pinned images with tags")
	// And this dcctl's own release, with pins of its own, goes ahead.
	require.NoError(t, applyUpgradeDeclaration(st, inst, UpgradeOptions{Options: Options{ImageVersion: "v1.18.2"}}))
	require.NoError(t, precheckCarriedRelease(t.Context(), fake.NewClientset(), st))
}

// Helm upgrades from the last DEPLOYED revision. A failed tag-only revision on top of it must
// not hide the pins that revision still runs.
func TestAFailedRevisionCannotHideDeployedPins(t *testing.T) {
	old, deployed, _ := pinnedReleaseFixture(t, "v1.18.1")
	failed := map[string]interface{}{"instance": map[string]interface{}{"id": old.Instance}}
	stampPinTestManifest(t, pinTestManifest("v1.18.3", brokerImageName))
	upgrade := func(t *testing.T) error {
		st, _ := loginState(t)
		st.Instance = old.Instance
		st.Evolving = true
		require.NoError(t, applyUpgradeDeclaration(st, atVersion(t, DefaultImageRegistry, "v1.18.2"), UpgradeOptions{}))
		require.Empty(t, st.releaseImagePins)
		return precheckCarriedRelease(t.Context(), fake.NewClientset(), st)
	}
	t.Run("deployed pins under a failed revision", func(t *testing.T) {
		useHelm(t, pinTestRevision(old, 1, release.StatusDeployed, deployed), pinTestRevision(old, 2, release.StatusFailed, failed))
		require.ErrorContains(t, upgrade(t), "replace pinned images with tags")
	})
	t.Run("control: nothing pinned", func(t *testing.T) {
		useHelm(t, pinTestRevision(old, 1, release.StatusDeployed, failed), pinTestRevision(old, 2, release.StatusFailed, failed))
		require.NoError(t, upgrade(t))
	})
}

// OpenTofu owns the broker's image, so the Helm values cannot speak for it when the instance's
// release is missing: a broker pinned by digest is not quietly moved to a tag.
func TestBrokerPinIsKeptOrRefusedNotDropped(t *testing.T) {
	const version = "v1.18.1"
	old, deployed, _ := pinnedReleaseFixture(t, version)
	live := old.releaseImagePins[brokerImageName].Digest
	broker := func(image string) *appsv1.StatefulSet {
		return &appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{Name: natsStatefulSetName, Namespace: InstanceNamespace(old.Instance)},
			Spec: appsv1.StatefulSetSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{
				{Name: "reloader", Image: "natsio/nats-server-config-reloader:0.16.1"},
				{Name: "nats", Image: image},
			}}}},
		}
	}
	pinned := broker(DefaultImageRegistry + "/" + brokerImageName + "@" + live)
	stampPinTestManifest(t, pinTestManifest("v1.18.2", brokerImageName))
	// brokerRecord is the broker's own Helm release, as OpenTofu leaves it in the instance
	// namespace, applied with the given tag and digest; "" records no release at all.
	repairWith := func(t *testing.T, sts *appsv1.StatefulSet, tag, digest string) (*State, error) {
		st, _ := loginState(t)
		st.Instance = old.Instance
		st.Evolving = true
		require.NoError(t, applyUpgradeDeclaration(st, atVersion(t, DefaultImageRegistry, version), UpgradeOptions{}))
		typed := fake.NewClientset(sts)
		if tag != "" {
			image := map[string]interface{}{"repository": DefaultImageRegistry + "/" + brokerImageName, "tag": tag}
			if digest != "" {
				image["digest"] = digest
			}
			rel := &release.Release{Name: natsReleaseName, Namespace: InstanceNamespace(st.Instance), Version: 1,
				Info:   &release.Info{Status: release.StatusDeployed},
				Config: map[string]interface{}{"container": map[string]interface{}{"image": image}}}
			require.NoError(t, driver.NewSecrets(typed.CoreV1().Secrets(InstanceNamespace(st.Instance))).
				Create("sh.helm.release.v1."+natsReleaseName+".v1", rel))
		}
		return st, precheckBrokerPin(t.Context(), typed, st)
	}
	repair := func(t *testing.T, sts *appsv1.StatefulSet) (*State, error) {
		return repairWith(t, sts, version, live)
	}

	t.Run("missing release refuses", func(t *testing.T) {
		useHelm(t)
		_, err := repair(t, pinned)
		require.ErrorContains(t, err, "replace the broker's pinned image")
	})
	t.Run("same-release repair keeps the digest", func(t *testing.T) {
		useHelm(t, pinTestRevision(old, 1, release.StatusDeployed, deployed))
		st, err := repair(t, pinned)
		require.NoError(t, err)
		require.Contains(t, brokerImageVars(st), "nats_server_image_digest="+live)
	})
	// An upgrade to this release with --skip-infrastructure moved the services and kept the
	// older release's broker: the Helm release pins this release, the broker does not.
	t.Run("broker kept by a skipped infrastructure refuses", func(t *testing.T) {
		useHelm(t, pinTestRevision(old, 1, release.StatusDeployed, deployed))
		_, err := repairWith(t, pinned, "v1.18.0", live)
		require.ErrorContains(t, err, "applied for v1.18.0")
	})
	t.Run("broker digest its record does not name refuses", func(t *testing.T) {
		useHelm(t, pinTestRevision(old, 1, release.StatusDeployed, deployed))
		_, err := repairWith(t, pinned, version, pinTestDigest("another broker"))
		require.ErrorContains(t, err, "keep the broker's pinned image")
	})
	t.Run("broker with no release record refuses", func(t *testing.T) {
		useHelm(t, pinTestRevision(old, 1, release.StatusDeployed, deployed))
		_, err := repairWith(t, pinned, "", "")
		require.ErrorContains(t, err, "an unrecorded release")
	})
	t.Run("control: a broker pulled by tag", func(t *testing.T) {
		useHelm(t)
		st, err := repair(t, broker(DefaultImageRegistry+"/"+brokerImageName+":"+version))
		require.NoError(t, err)
		for _, v := range brokerImageVars(st) {
			require.NotContains(t, v, "nats_server_image_digest=")
		}
	})
}

func TestUpgradeRefusesMissingReleaseIndex(t *testing.T) {
	const version = "v1.18.1"
	stampPinTestManifest(t, pinTestManifest(version, brokerImageName, brokerAdminImageName, "frontend"))
	st := upgradingTo("", "")
	inst := atVersion(t, DefaultImageRegistry, "v1.18.0")
	inst.Spec.Profile = "default"
	require.ErrorContains(t, applyUpgradeDeclaration(st, inst, UpgradeOptions{Options: Options{ImageVersion: version}}),
		"missing the required multi-platform index digest for image")
}

func TestBridgeEntryChecksIndexPinsAndNodeChildren(t *testing.T) {
	const version = "v1.18.1"
	for _, tc := range []struct {
		name, want string
		edit       func(deployment *appsv1.Deployment, pod *corev1.Pod, artifact releasemanifest.Artifact)
	}{
		{name: "approved mixed-platform rollout"},
		{name: "deployment pinned to child", want: "must pin an approved multi-platform index digest", edit: func(d *appsv1.Deployment, _ *corev1.Pod, a releasemanifest.Artifact) {
			d.Spec.Template.Spec.Containers[0].Image = DefaultImageRegistry + "/" + a.Repository + ":" + version + "@" + pinTestChild(version, a.Name, "amd64")
		}},
		{name: "pod pinned to child", want: "must pin an approved multi-platform index digest", edit: func(_ *appsv1.Deployment, p *corev1.Pod, a releasemanifest.Artifact) {
			p.Spec.Containers[0].Image = DefaultImageRegistry + "/" + a.Repository + ":" + version + "@" + pinTestChild(version, a.Name, "amd64")
		}},
		{name: "tag only", want: "must pin an approved multi-platform index digest", edit: func(_ *appsv1.Deployment, p *corev1.Pod, a releasemanifest.Artifact) {
			p.Spec.Containers[0].Image = DefaultImageRegistry + "/" + a.Repository + ":" + version
		}},
		{name: "unapproved mirror", want: "must pin an approved multi-platform index digest", edit: func(_ *appsv1.Deployment, p *corev1.Pod, _ releasemanifest.Artifact) {
			p.Spec.Containers[0].Image = strings.Replace(p.Spec.Containers[0].Image, DefaultImageRegistry, "registry.example/mirror", 1)
		}},
		{name: "child for other architecture", want: "for node platform linux/amd64", edit: func(_ *appsv1.Deployment, p *corev1.Pod, a releasemanifest.Artifact) {
			p.Status.ContainerStatuses[0].ImageID = a.Repository + "@" + pinTestChild(version, a.Name, "arm64")
		}},
		{name: "index at runtime", edit: func(_ *appsv1.Deployment, p *corev1.Pod, a releasemanifest.Artifact) {
			p.Status.ContainerStatuses[0].ImageID = a.Repository + "@" + a.Digest
		}},
		{name: "index on unsupported node", want: "has no child for node platform", edit: func(_ *appsv1.Deployment, p *corev1.Pod, a releasemanifest.Artifact) {
			p.Status.ContainerStatuses[0].ImageID = a.Digest
			p.Spec.NodeName = "other"
		}},
		{name: "published registry alias", edit: func(d *appsv1.Deployment, p *corev1.Pod, _ releasemanifest.Artifact) {
			image := strings.Replace(p.Spec.Containers[0].Image, "ghcr.io/", "ghcr.io:443/", 1)
			d.Spec.Template.Spec.Containers[0].Image = image
			p.Spec.Containers[0].Image = image
		}},
		{name: "unknown node platform", want: "has no child for node platform", edit: func(_ *appsv1.Deployment, p *corev1.Pod, _ releasemanifest.Artifact) {
			p.Spec.NodeName = "other"
		}},
		{name: "unreadable node", want: "cannot read node", edit: func(_ *appsv1.Deployment, p *corev1.Pod, _ releasemanifest.Artifact) {
			p.Spec.NodeName = "missing"
		}},
		{name: "unscheduled pod", want: "has no node", edit: func(_ *appsv1.Deployment, p *corev1.Pod, _ releasemanifest.Artifact) {
			p.Spec.NodeName = ""
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dyn, typed, st, ns, areas := bridgeEntryFixture(t, version, bridgeTestCRD())
			stampPinTestManifest(t, pinTestManifest(st.ImageVersion, areas...))
			st.ImageRegistry = "ghcr.io:443/devicechain-io"
			m := pinTestManifest(version, areas...)
			stamp, err := releasemanifest.Encode(m)
			require.NoError(t, err)
			ApprovedBridgeRelease = version + ":" + stamp
			for node, arch := range map[string]string{"amd": "amd64", "arm": "arm64", "other": "s390x"} {
				_, err := typed.CoreV1().Nodes().Create(t.Context(), &corev1.Node{
					ObjectMeta: metav1.ObjectMeta{Name: node},
					Status:     corev1.NodeStatus{NodeInfo: corev1.NodeSystemInfo{OperatingSystem: "linux", Architecture: arch}},
				}, metav1.CreateOptions{})
				require.NoError(t, err)
			}
			for i, artifact := range m.Images() {
				node, arch := "amd", "amd64"
				if i%2 == 1 {
					node, arch = "arm", "arm64"
				}
				pod := bridgeTestPod(artifact.Name, version, pinTestChild(version, artifact.Name, arch))
				pod.Spec.NodeName = node
				pod.Spec.Containers[0].Image = DefaultImageRegistry + "/" + artifact.Repository + ":" + version + "@" + artifact.Digest
				deployment := &appsv1.Deployment{
					ObjectMeta: metav1.ObjectMeta{Name: artifact.Name, Namespace: pod.Namespace, Labels: pod.Labels},
					Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
						Containers: []corev1.Container{{Name: artifact.Name, Image: pod.Spec.Containers[0].Image}},
					}}},
					Status: appsv1.DeploymentStatus{UpdatedReplicas: 1},
				}
				if i == 0 && tc.edit != nil {
					tc.edit(deployment, pod, artifact)
				}
				_, err := typed.CoreV1().Pods(pod.Namespace).Update(t.Context(), pod, metav1.UpdateOptions{})
				require.NoError(t, err)
				_, err = typed.AppsV1().Deployments(deployment.Namespace).Create(t.Context(), deployment, metav1.CreateOptions{})
				require.NoError(t, err)
			}
			typed.ClearActions()
			attempt, err := precheckV2Upgrade(t.Context(), dyn, typed, ns, st)
			if tc.want == "" {
				require.NoError(t, err)
				require.NotNil(t, attempt)
			} else {
				require.ErrorContains(t, err, tc.want)
				require.Nil(t, attempt)
			}
			assertV2EntryReadOnly(t, typed.Actions())
		})
	}
}

// A carried console pin replaces the console's image, not its block: the replicas and resources
// an overlay (or the HA preset) set beside it survive the repair.
func TestCarriedFrontendPinKeepsTheConsoleSettings(t *testing.T) {
	tag := "v1.18.1@" + pinTestDigest("console")
	vals := map[string]interface{}{"frontend": map[string]interface{}{
		"replicas":  3,
		"resources": map[string]interface{}{"requests": map[string]interface{}{"cpu": "250m"}},
		"image":     map[string]interface{}{"repository": DefaultImageRegistry + "/dc-console", "tag": "v1.18.1"},
	}}
	source := map[string]interface{}{"frontend": map[string]interface{}{
		"image": map[string]interface{}{"repository": DefaultImageRegistry + "/dc-console", "tag": tag},
	}}
	carryReleaseImagePins(vals, source)
	require.Equal(t, 3, valueAt2(vals, "frontend", "replicas"))
	require.Equal(t, "250m", valueAt2(asMap(valueAt2(vals, "frontend", "resources")), "requests", "cpu"))
	require.Equal(t, tag, valueAt2(vals, "frontend", "image", "tag"))
}
