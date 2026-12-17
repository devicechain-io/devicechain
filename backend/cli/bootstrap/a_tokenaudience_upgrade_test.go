// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/release"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
)

const enforceOld, enforceNext = "v1.17.0", "v1.18.0"

func enforceOverlay(value string) map[string]interface{} {
	return map[string]interface{}{"instance": map[string]interface{}{"config": map[string]interface{}{
		"infrastructure": map[string]interface{}{"tokenAudience": map[string]interface{}{"unscopedClientCredentials": value}},
	}}}
}

// enforceCluster is the live half of a guard test: the document, the Deployments and the pods.
type enforceCluster struct {
	t        *testing.T
	client   *fake.Clientset
	instance string
	checksum string
}

func newEnforceCluster(t *testing.T, instance, mode string) *enforceCluster {
	t.Helper()
	cfg, _, _ := deployedInstance(t)
	cfg.Infrastructure.TokenAudience.UnscopedClientCredentials = mode
	doc, err := json.Marshal(cfg)
	require.NoError(t, err)
	runtimeDoc, err := instanceRuntimeDocument(doc)
	require.NoError(t, err)
	client := fake.NewClientset(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: instanceConfigSecretName(instance), Namespace: InstanceNamespace(instance)},
		Data:       map[string][]byte{"instance": doc, instanceRuntimeConfigKey: runtimeDoc},
	})
	return &enforceCluster{t: t, client: client, instance: instance, checksum: instanceConfigChecksum(runtimeDoc)}
}

// deploy adds a rolled-out Deployment and returns it for a case to break.
func (c *enforceCluster) deploy(area, image string) *appsv1.Deployment {
	c.t.Helper()
	d := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: area, Namespace: InstanceNamespace(c.instance), Labels: map[string]string{areaLabel: area}},
		Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{"checksum/instance-secret": c.checksum}},
			Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: area, Image: image}}},
		}},
		Status: appsv1.DeploymentStatus{Replicas: 1, UpdatedReplicas: 1, AvailableReplicas: 1},
	}
	require.NoError(c.t, c.client.Tracker().Add(d))
	return d
}

func (c *enforceCluster) update(d *appsv1.Deployment) {
	c.t.Helper()
	_, err := c.client.AppsV1().Deployments(d.Namespace).Update(c.t.Context(), d, metav1.UpdateOptions{})
	require.NoError(c.t, err)
}

func (c *enforceCluster) pod(name, area, image string) {
	c.t.Helper()
	p := skipAreaPod(name, area, image, corev1.PodRunning)
	p.Namespace = InstanceNamespace(c.instance)
	require.NoError(c.t, c.client.Tracker().Add(p))
}

func requireEnforceRefusal(t *testing.T, err error, why string) {
	t.Helper()
	for _, want := range []string{why, unscopedEnforceKey, "observe", "--values <file>", "without --version or --registry", "Nothing has been changed"} {
		require.ErrorContains(t, err, want)
	}
}

func areaRef(registry, area, tag string) string { return registry + "/" + area + ":" + tag }

// Every image here is a plain tag; pinned images have tests of their own below.
func TestUnscopedEnforceGuard(t *testing.T) {
	const um, em = "user-management", "event-management"
	const reg, mirror = "registry.example.org/acme", "mirror.example.org"
	both := func(tag string) func(*enforceCluster) {
		return func(c *enforceCluster) {
			for _, area := range []string{um, em} {
				c.deploy(area, areaRef(reg, area, tag))
				c.pod(area, area, areaRef(reg, area, tag))
			}
		}
	}
	for _, tc := range []struct {
		name, live, registry, version string
		target, dcctl                 string
		cluster                       func(*enforceCluster)
		refuse                        string
	}{
		{name: "setting only", cluster: both(enforceNext)},
		{name: "setting only, registry spelled another way", registry: "https://REGISTRY.example.org/acme/", cluster: both(enforceNext)},
		{name: "images only", target: "observe", cluster: both(enforceOld)},
		{name: "images and setting", cluster: both(enforceOld), refuse: `runs "registry.example.org/acme/`},
		{name: "images and setting, between accepting releases", version: "v1.18.1", cluster: both(enforceNext), refuse: "which this run would change"},
		{name: "registry and setting", registry: mirror, cluster: both(enforceNext), refuse: "which this run would change"},
		// Without --version an upgrade stays on the declared release, whose pods refuse the value.
		{name: "setting only on v1.17", version: enforceOld, cluster: both(enforceOld), refuse: "on v1.17.0"},
		{name: "already on, staying on v1.17", live: "enforce", version: enforceOld, cluster: both(enforceOld), refuse: "on v1.17.0"},
		{name: "already on, images move", live: "enforce", version: "v1.18.1", cluster: both(enforceNext)},
		// The document was written, the rollout was not finished, and the retry also moves images.
		{name: "written over v1.17 pods", live: "enforce", cluster: both(enforceOld), refuse: "Deployment event-management"},
		{name: "old Deployment with no pod", cluster: func(c *enforceCluster) {
			c.deploy(um, areaRef(reg, um, enforceNext))
			c.pod(um, um, areaRef(reg, um, enforceNext))
			c.deploy(em, areaRef(reg, em, enforceOld))
		}, refuse: "Deployment event-management"},
		{name: "old pod still terminating", cluster: func(c *enforceCluster) {
			both(enforceNext)(c)
			c.pod("old", um, areaRef(reg, um, enforceOld))
		}, refuse: "pod old"},
		{name: "Deployment mid-rollout", cluster: func(c *enforceCluster) {
			both(enforceNext)(c)
			d := c.deploy("device-state", areaRef(reg, "device-state", enforceNext))
			d.Status.UpdatedReplicas = 0
			c.update(d)
		}, refuse: "Deployment device-state has not finished rolling out"},
		{name: "old migration hook", cluster: func(c *enforceCluster) {
			both(enforceNext)(c)
			p := skipAreaPod("hook", "migrate", areaRef(reg, um, enforceOld), corev1.PodPending)
			p.Namespace, p.Labels = InstanceNamespace(c.instance), map[string]string{areaLabel: um}
			require.NoError(c.t, c.client.Tracker().Add(p))
		}, refuse: "pod hook"},
		{name: "console is not judged", cluster: func(c *enforceCluster) {
			both(enforceNext)(c)
			c.deploy("frontend", areaRef(reg, "frontend", enforceOld))
		}},
		{name: "no workloads", cluster: func(*enforceCluster) {}},
		{name: "no workloads, target too old", version: enforceOld, cluster: func(*enforceCluster) {}, refuse: "on v1.17.0"},
		// A tag that names no release is no evidence about the binary behind it.
		{name: "custom tag", version: "v1.17.0-drill.1", cluster: both("v1.17.0-drill.1"), refuse: "not a release dcctl can identify"},
		{name: "custom tag, source build", version: "v1.17.0-drill.1", dcctl: "dev", cluster: both("v1.17.0-drill.1")},
		{name: "custom tag, no workloads", version: "acme-7", cluster: func(*enforceCluster) {}},
		{name: "custom tag, document only", live: "enforce", version: "acme-7", cluster: func(c *enforceCluster) {
			c.checksum = "the digest of the document before"
			both("acme-7")(c)
		}, refuse: "not a release dcctl can identify"},
		{name: "custom tag, proven live", live: "enforce", version: "acme-8", cluster: both("acme-7")},
		{name: "custom tag, proven live beside another", live: "enforce", version: "acme-8", cluster: func(c *enforceCluster) {
			both("acme-7")(c)
			c.pod("odd", em, areaRef(reg, em, "acme-5"))
		}, refuse: "pod odd"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			or := func(v, d string) string {
				if v == "" {
					return d
				}
				return v
			}
			setPinTestStamp(t, or(tc.dcctl, "v1.18.2"), "")
			useHelm(t)
			c := newEnforceCluster(t, "prod", tc.live)
			tc.cluster(c)
			c.client.ClearActions()
			st := &State{Instance: "prod", Provider: "local", ImageRegistry: or(tc.registry, reg), ImageVersion: or(tc.version, enforceNext),
				ValuesOverlay: enforceOverlay(or(tc.target, "enforce")), Evolving: true}
			err := precheckUnscopedEnforce(t.Context(), c.client, st)
			if tc.refuse == "" {
				require.NoError(t, err)
			} else {
				requireEnforceRefusal(t, err, tc.refuse)
			}
			assertV2EntryReadOnly(t, c.client.Actions())
		})
	}
}

// A listing or a document that cannot be read is not evidence, and repeating an upgrade is not its remedy.
func TestUnscopedEnforceGuardFailsClosedOnAReadError(t *testing.T) {
	for _, resource := range []string{"deployments", "pods", "secrets"} {
		t.Run(resource, func(t *testing.T) {
			useHelm(t)
			c := newEnforceCluster(t, "prod", "")
			c.deploy("user-management", areaRef("r.example.org", "user-management", enforceNext))
			denied := errors.New("denied")
			c.client.PrependReactor("*", resource, func(k8stesting.Action) (bool, runtime.Object, error) { return true, nil, denied })
			err := precheckUnscopedEnforce(t.Context(), c.client, &State{Instance: "prod", ImageRegistry: "r.example.org",
				ImageVersion: enforceNext, ValuesOverlay: enforceOverlay("enforce"), Evolving: true})
			require.ErrorIs(t, err, denied)
			require.ErrorContains(t, err, "Nothing has been changed")
			require.NotContains(t, err.Error(), "dcctl upgrade")
		})
	}
}

// A newer dcctl repairing an older pinned release has no manifest for it: Helm restores the digests
// of the LATEST revision, which can differ from the ones running when that revision failed.
func TestUnscopedEnforceGuardComparesCarriedDigests(t *testing.T) {
	const version, area = "v1.18.1", "user-management"
	old, deployed, names := pinnedReleaseFixture(t, version)
	running := pinnedImageRef(DefaultImageRegistry, version, old.releaseImagePins[area])
	failed := deepCopyValues(deployed)
	mergeFunctionalArea(failed, area, map[string]interface{}{"image": areaRef(DefaultImageRegistry, area, version) + "@" + pinTestDigest("other")})
	stampPinTestManifest(t, pinTestManifest("v1.18.2", names...))
	for _, tc := range []struct {
		name   string
		rels   []*release.Release
		refuse bool
	}{
		{"same digest", []*release.Release{pinTestRevision(old, 1, release.StatusDeployed, deployed)}, false},
		{"another digest under the tag", []*release.Release{pinTestRevision(old, 1, release.StatusDeployed, deployed),
			pinTestRevision(old, 2, release.StatusFailed, failed)}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useHelm(t, tc.rels...)
			c := newEnforceCluster(t, old.Instance, "")
			c.deploy(area, running)
			err := precheckUnscopedEnforce(t.Context(), c.client, &State{Instance: old.Instance, Provider: "local",
				ImageRegistry: DefaultImageRegistry, ImageVersion: version, ValuesOverlay: enforceOverlay("enforce"), Evolving: true})
			if tc.refuse {
				requireEnforceRefusal(t, err, "which this run would change")
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestUnscopedEnforceGuardComparesManifestPins(t *testing.T) {
	const area = "user-management"
	st, _, _ := pinnedReleaseFixture(t, enforceNext)
	st.ValuesOverlay = enforceOverlay("enforce")
	for image, refuse := range map[string]bool{
		pinnedImageRef(DefaultImageRegistry, enforceNext, st.releaseImagePins[area]):    false,
		areaRef(DefaultImageRegistry, area, enforceNext) + "@" + pinTestDigest("other"): true,
		areaRef(DefaultImageRegistry, area, enforceNext):                                true,
	} {
		c := newEnforceCluster(t, st.Instance, "observe")
		c.deploy(area, image)
		err := precheckUnscopedEnforce(t.Context(), c.client, st)
		require.Equal(t, refuse, err != nil, "%s: %v", image, err)
	}
}

// The commands the refusal prints have to be ones this dcctl accepts: --version only for its own
// release, and none at all when the instance already runs the target.
func TestUnscopedEnforceRefusalNamesUsableCommands(t *testing.T) {
	setPinTestStamp(t, "v1.18.2", "")
	for _, tc := range []struct {
		name      string
		st        State
		want, not string
	}{
		{"stays on v1.17", State{FromImageVersion: enforceOld, ImageVersion: enforceOld, Evolving: true},
			"First run `dcctl upgrade local prod --version v1.18.2 --values <file>`", "v1.18.0 --values"},
		{"moves to its own release", State{FromImageVersion: enforceOld, ImageVersion: "v1.18.2", Evolving: true},
			"First run `dcctl upgrade local prod --version v1.18.2 --values <file>`", ""},
		{"finishes a rollout at the declared release", State{FromImageVersion: enforceNext, ImageVersion: enforceNext, Evolving: true},
			"First run `dcctl upgrade local prod --values <file>`", "--version v1"},
		{"bootstrap", State{ImageVersion: "v1.18.2"}, "First run this bootstrap again with `--values <file>`", "--version v1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.st.Instance, tc.st.Provider, tc.st.ImageRegistry = "prod", "local", DefaultImageRegistry
			err := refuseUnscopedEnforce(&tc.st, "why")
			requireEnforceRefusal(t, err, tc.want)
			require.ErrorContains(t, err, "Then run `dcctl upgrade local prod --values <file>` with the setting at enforce")
			if tc.not != "" {
				require.NotContains(t, err.Error(), tc.not)
			}
		})
	}
}

// The upgrade asks before it plans or writes, and asks again once it holds the lock: a Deployment
// that went back to an older image in between must still stop it.
func TestUpgradeAsksTheUnscopedEnforceGuardTwice(t *testing.T) {
	for _, under := range []bool{false, true} {
		t.Run(map[bool]string{false: "before the plan", true: "under the lock"}[under], func(t *testing.T) {
			ran := runReadinessUpgradeGuard(t, under)
			requireEnforceRefusal(t, ran, "Deployment user-management")
		})
	}
	want := []string{"precheckUnscopedEnforce", "planUpgradeInfra", "takeUpgradeClaim", "recordUpgradedVersion"}
	require.Equal(t, want, callsWithin(t, "Upgrade", "precheckUnscopedEnforce", "planUpgradeInfra", "takeUpgradeClaim", "recordUpgradedVersion"))
}

// runReadinessUpgradeGuard runs Upgrade over a v1.18 instance that turns enforcement on, and puts a
// Deployment back on v1.17 either from the start or when the lock is taken.
func runReadinessUpgradeGuard(t *testing.T, under bool) error {
	t.Helper()
	const area = "user-management"
	setPinTestStamp(t, "dev", "")
	useHelm(t)
	stubOperatorCheck(t, nil)
	before := atVersion(t, DefaultImageRegistry, enforceNext)
	before.Name, before.ResourceVersion = "i", "10"
	obj, err := instanceToUnstructured(before)
	require.NoError(t, err)
	crd := bridgeTestCRD()
	dyn := bridgeTestDynamic(t, crd, obj)
	c := newEnforceCluster(t, "i", "")
	typed := c.client
	image := areaRef(DefaultImageRegistry, area, enforceNext)
	if !under {
		image = areaRef(DefaultImageRegistry, area, enforceOld)
	}
	d := c.deploy(area, image)
	c.pod(area, area, areaRef(DefaultImageRegistry, area, enforceNext))
	st := compactState(true)
	st.Instance, st.Provider, st.SkipInfrastructure = "i", "local", true
	st.LiveVolumes.JetStream = "100Gi"
	require.NoError(t, applyUpgradeDeclaration(st, before, UpgradeOptions{Options: Options{Instance: "i"}}))
	st.ValuesOverlay, st.ValuesOverlayIntent = enforceOverlay("enforce"), true
	st.releaseImagePins = nil
	runBridgeUpgradeToEntry(t, dyn, typed, st)
	old := claimClientsFor
	t.Cleanup(func() { claimClientsFor = old })
	reached := false
	claimClientsFor = func(string) (string, kubernetes.Interface, error) {
		reached = true
		d.Spec.Template.Spec.Containers[0].Image = areaRef(DefaultImageRegistry, area, enforceOld)
		c.update(d)
		return testClaimNS, typed, nil
	}
	err = Upgrade(t.Context(), localProvider{}, UpgradeOptions{Options: Options{Instance: "i", KubeContext: testKubeContext},
		DcctlVersion: "dev", SkipInfrastructure: true})
	require.Equal(t, under, reached, "%v", err)
	assertV2EntryReadOnly(t, dyn.Actions())
	return err
}

// A restore retry and an unfinished bootstrap roll existing workloads through the same Helm writer.
func TestBootstrapRetryAsksTheUnscopedEnforceGuard(t *testing.T) {
	for _, fresh := range []bool{false, true} {
		t.Run(map[bool]string{false: "over old workloads", true: "over nothing"}[fresh], func(t *testing.T) {
			setPinTestStamp(t, "v1.18.2", "")
			c := newEnforceCluster(t, "prod", "")
			if !fresh {
				c.deploy("user-management", areaRef("r.example.org", "user-management", enforceOld))
			}
			oldRead, oldWrite, oldClients := readInstanceDeclaration, writeInstanceDeclaration, claimClientsFor
			t.Cleanup(func() {
				readInstanceDeclaration, writeInstanceDeclaration, claimClientsFor = oldRead, oldWrite, oldClients
			})
			claimClientsFor = func(string) (string, kubernetes.Interface, error) { return testClaimNS, c.client, nil }
			readInstanceDeclaration = func(context.Context, string, string) (*dcv1beta1.Instance, error) { return nil, nil }
			wrote := errors.New("reached the declaration write")
			writeInstanceDeclaration = func(context.Context, string, string, dcv1beta1.InstanceSpec, string, bool) error { return wrote }
			err := stepDeclareInstance(t.Context(), &State{Instance: "prod", Provider: "kind", Profile: "default",
				ImageRegistry: "r.example.org", ImageVersion: enforceNext, ValuesOverlay: enforceOverlay("enforce")})
			if fresh {
				require.ErrorIs(t, err, wrote)
				return
			}
			requireEnforceRefusal(t, err, "Deployment user-management")
		})
	}
}

// A value that reached the Secret outside dcctl is in no recorded overlay, so a flagless run would
// recompose the document without it and start serving the requests it had been refusing.
func TestUpgradeRefusesToDropUnscopedEnforceSilently(t *testing.T) {
	provider, err := Get("local")
	require.NoError(t, err)
	stubOperatorCheck(t, nil)
	deployed, creds, _ := deployedInstance(t)
	deployed.Infrastructure.Nats.Auth.SysPassword = creds.SysPassword
	stubDeployedInstance(t, deployed)
	areas, err := functionalarea.ResolveProfileAreas("default", nil)
	require.NoError(t, err)
	stampPinTestManifest(t, pinTestManifest(enforceNext, append([]string{brokerImageName, brokerAdminImageName, "frontend"}, areas...)...))
	recorded, err := encodeValuesOverlay(enforceOverlay("enforce"))
	require.NoError(t, err)
	for _, tc := range []struct {
		name, live string
		opts       Options
		recorded   bool
		refuse     bool
	}{
		{"flagless", "enforce", Options{}, false, true},
		{"recorded", "enforce", Options{}, true, false},
		{"given observe", "enforce", Options{ValuesOverlay: enforceOverlay("observe")}, false, false},
		{"reset", "enforce", Options{ResetValues: true}, false, false},
		{"was not on", "", Options{}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inst := atVersion(t, DefaultImageRegistry, enforceNext)
			if tc.recorded {
				inst.Annotations[AnnotationValuesOverlay] = recorded
			}
			stubDeclaration(t, inst)
			deployed.Infrastructure.TokenAudience.UnscopedClientCredentials = tc.live
			client := fake.NewSimpleClientset(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "kube-system", UID: testClusterUID}})
			written := aWritableState()
			written.Instance = inst.Name
			writeInstallThenBootstrapSecrets(t, client, written)
			settleStringDataLikeAnAPIServer(t, client)
			require.NoError(t, writeInstalled(t.Context(), client, aCompleteInstall(), installClock))
			tc.opts.Instance = inst.Name
			_, err := hydrateUpgradeState(t.Context(), client, provider, ClusterBinding{KubeContext: "kind-c", Cluster: "c"},
				UpgradeOptions{Options: tc.opts})
			if tc.refuse {
				require.ErrorContains(t, err, "would turn it off")
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestSupportsUnscopedEnforce(t *testing.T) {
	const mirror = "mirror.example.org"
	for _, tc := range []struct {
		registry, version string
		supported, known  bool
	}{
		{DefaultImageRegistry, "v1.17.9", false, true},
		{DefaultImageRegistry, "1.17.0", false, true},
		{DefaultImageRegistry, "v1.17.0@" + pinTestDigest("old"), false, true},
		{mirror, "v1.17.0-rc.1", false, true},
		{DefaultImageRegistry, "v1.18.0-rc.1", true, true},
		{DefaultImageRegistry, enforceNext, true, true},
		{mirror, "v2.0.0", true, true},
		{mirror, "0.24.0-drill.1", false, false},
		{DefaultImageRegistry, "1.18.0-dev.abc", false, false},
		{DefaultImageRegistry, "dev", false, false},
		{DefaultImageRegistry, "", false, false},
	} {
		supported, known := supportsUnscopedEnforce(tc.registry, tc.version)
		require.Equal(t, [2]bool{tc.supported, tc.known}, [2]bool{supported, known}, "%s:%s", tc.registry, tc.version)
	}
}
