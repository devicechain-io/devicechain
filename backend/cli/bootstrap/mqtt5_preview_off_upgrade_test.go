// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage"
	"helm.sh/helm/v3/pkg/storage/driver"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-microservice/config"
)

// 🔴 THE PREVIEW-OFF UPGRADE CONTROL. Every `dcctl upgrade`, Preview off included, now reads the
// Preview's login Secrets, the broker's configuration and the kept Helm history before it changes
// anything. An instance that never enabled the Preview (every instance a previous release built) must
// upgrade exactly as before: nothing minted, no Preview value reaching the chart or the broker. And
// because those reads now stand in the upgrade's path, each must fail CLOSED: a read that errors is a
// refusal that has changed nothing, never "the Preview is off".

// neverActivatedUpgradeFixture is a cluster an install and a bootstrap of instance "prod" wrote on a
// release before the Preview: no Preview Secret, a broker configuration holding only the platform's
// own account, and a kept, deployed Helm revision whose values have no Preview switch. react, when
// set, is prepended to the client's reactors after the fixture is written and its actions cleared.
func neverActivatedUpgradeFixture(t *testing.T, react func(c *fake.Clientset)) (*fake.Clientset, *State, error) {
	t.Helper()
	provider, err := Get("local")
	require.NoError(t, err)
	creds, err := existingCredentials()
	require.NoError(t, err)
	deployed := &config.InstanceConfiguration{}
	deployed.Infrastructure.Nats.Tls.Enabled = true
	deployed.Infrastructure.Nats.Tls.Ca = "-----RUNNING CA-----"
	deployed.Infrastructure.Nats.Auth.CalloutIssuerSeed = creds.IssuerSeed
	deployed.Infrastructure.Nats.Auth.Password = creds.ServicePassword
	deployed.Infrastructure.Nats.Auth.SysPassword = creds.SysPassword
	deployed.Infrastructure.Secrets.RootKey = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="

	prevDecl, prevDeployed := readInstanceDeclaration, lookupDeployedInstance
	t.Cleanup(func() { readInstanceDeclaration, lookupDeployedInstance = prevDecl, prevDeployed })
	readInstanceDeclaration = func(context.Context, string, string) (*dcv1beta1.Instance, error) {
		return atVersion(t, "ghcr.io/devicechain-io", "v1.14.0"), nil
	}
	lookupDeployedInstance = func(context.Context, string, string) (*config.InstanceConfiguration, error) {
		return deployed, nil
	}
	written := aWritableState()
	written.Instance = "prod"
	c := uidAssigningClientset()
	require.NoError(t, c.Tracker().Add(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: "kube-system", UID: types.UID(testClusterUID)}}))
	require.NoError(t, c.Tracker().Add(&corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: InstanceNamespace("prod"), Name: natsStatefulSetName + "-config"},
		Data: map[string]string{"nats.conf": `{"accounts": {"APP": {"users": [{"user": "dc-svc", ` +
			`"password": "` + creds.ServicePasswordBcrypt + `"}]}, "SYS": {"users": []}}}`},
	}))
	writeInstallThenBootstrapSecrets(t, c, written)
	require.NoError(t, ensureRootKeySecret(t.Context(), c, written.Instance, deployed.Infrastructure.Secrets.RootKey))
	settleStringDataLikeAnAPIServer(t, c)
	require.NoError(t, writeInstalled(context.Background(), c, aCompleteInstall(), installClock))
	store := storage.Init(driver.NewSecrets(c.CoreV1().Secrets(helmReleaseNamespace)))
	require.NoError(t, store.Create(&release.Release{
		Name: helmReleaseNameFor("prod"), Version: 1,
		Info: &release.Info{Status: release.StatusDeployed},
		// The previous release's brokerAdmin values: no Preview switch exists in them.
		Config: map[string]interface{}{"brokerAdmin": map[string]interface{}{"allowCeilingShrink": false}},
	}))
	stubOperatorCheck(t, nil)
	c.ClearActions()
	if react != nil {
		react(c)
	}
	st, err := hydrateUpgradeState(context.Background(), c, provider,
		ClusterBinding{KubeContext: "gke_p_z_c", Cluster: "devicechain"}, UpgradeOptions{Instance: "prod"})
	return c, st, err
}

func TestAPreviewOffUpgradeOfAPreviousReleaseRendersNoPreview(t *testing.T) {
	c, st, err := neverActivatedUpgradeFixture(t, nil)
	require.NoError(t, err)
	require.NotNil(t, st)
	for k, v := range st.Values {
		require.NotContains(t, strings.ToLower(k), "mqtt5", "the upgrade recorded a Preview value %s=%q", k, v)
	}
	require.Zero(t, mqtt5PreviewReservation(st), "an inactive Preview reserved broker storage")
	vals := helmValues(st)
	require.NotContains(t, vals, "brokerAdmin", "an inactive Preview reached the chart values")
	users, err := brokerPermissions(st.Instance, false, nil, false, false)
	require.NoError(t, err)
	preview, err := mqtt5PreviewBroker(st, users)
	require.NoError(t, err)
	require.Nil(t, preview, "an inactive Preview reached the broker apply")
	require.NoError(t, refuseLostMQTT5PreviewActivation(st,
		map[string]interface{}{"brokerAdmin": map[string]interface{}{"allowCeilingShrink": false}}))

	dir := t.TempDir()
	require.NoError(t, writeBrokerPermissionsVarFile(dir, st))
	vars, err := os.ReadFile(filepath.Join(dir, brokerPermissionsVarFile))
	require.NoError(t, err)
	require.NotContains(t, string(vars), "nats_mqtt5_preview", "an inactive Preview reached the broker variables")
	require.NotContains(t, strings.ToLower(string(vars)), "mqtt5", "an inactive Preview reached the broker permissions")

	for _, action := range c.Actions() {
		switch action.GetVerb() {
		case "get", "list":
		default:
			t.Fatalf("hydrating a Preview-off upgrade wrote to the cluster: %s %s", action.GetVerb(), action.GetResource().Resource)
		}
	}
}

// requireOffUpgradeRefusal requires a refusal that names cause and changed nothing.
func requireOffUpgradeRefusal(t *testing.T, react func(c *fake.Clientset), cause string) {
	t.Helper()
	c, st, err := neverActivatedUpgradeFixture(t, react)
	require.Error(t, err, "an unreadable Preview read was taken for 'the Preview is off'")
	require.Nil(t, st)
	require.ErrorContains(t, err, cause)
	require.ErrorContains(t, err, "Nothing has been changed")
	for _, action := range c.Actions() {
		switch action.GetVerb() {
		case "get", "list":
		default:
			t.Fatalf("the refusal attempted a Kubernetes write: %s %s", action.GetVerb(), action.GetResource().Resource)
		}
	}
}

func forbid(verb, resource, namespace, name string) func(c *fake.Clientset) {
	return func(c *fake.Clientset) {
		c.PrependReactor(verb, resource, func(a clienttesting.Action) (bool, runtime.Object, error) {
			if a.GetNamespace() != namespace {
				return false, nil, nil
			}
			if g, ok := a.(clienttesting.GetAction); ok && name != "" && g.GetName() != name {
				return false, nil, nil
			}
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: resource}, name, nil)
		})
	}
}

func TestAPreviewOffUpgradeRefusesAnUnreadableBrokerConfig(t *testing.T) {
	requireOffUpgradeRefusal(t, forbid("get", "configmaps", InstanceNamespace("prod"), natsStatefulSetName+"-config"),
		"reading the broker configuration")
}

func TestAPreviewOffUpgradeRefusesAnUnreadablePreviewSecret(t *testing.T) {
	requireOffUpgradeRefusal(t, forbid("get", "secrets", InstanceNamespace("prod"),
		natsLoginSecretName("prod", mqtt5PreviewLoginTable()[0].principal)), "MQTT 5 Preview login Secret")
}

func TestAPreviewOffUpgradeRefusesAnUnreadableHelmHistory(t *testing.T) {
	requireOffUpgradeRefusal(t, forbid("list", "secrets", helmReleaseNamespace, ""), "MQTT 5 Preview activation")
}

func TestAPreviewOffUpgradeRefusesUnreadableWorkloads(t *testing.T) {
	requireOffUpgradeRefusal(t, forbid("list", "deployments", InstanceNamespace("prod"), ""),
		"for MQTT 5 Preview workloads")
}

// An operator's own workload that merely SOUNDS like the Preview (named mqtt5-worker, labelled as an
// mqtt5-listener component) and references no Preview login Secret is not Preview evidence: the
// Preview-off upgrade proceeds.
func TestAPreviewOffUpgradeIgnoresAWorkloadThatOnlySharesAPreviewName(t *testing.T) {
	_, st, err := neverActivatedUpgradeFixture(t, func(c *fake.Clientset) {
		ns := InstanceNamespace("prod")
		for _, name := range []string{"mqtt5-worker", "prod-mqtt5-listener", "mqtt5-preview-worker"} {
			require.NoError(t, c.Tracker().Add(&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name,
				Labels: map[string]string{"app.kubernetes.io/component": "mqtt5-listener"}}}))
			require.NoError(t, c.Tracker().Add(&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name + "-0",
				Labels: map[string]string{"devicechain.io/component": "mqtt5-worker"}}}))
		}
	})
	require.NoError(t, err, "a workload named like the Preview, using none of its Secrets, blocked a Preview-off upgrade")
	require.NotNil(t, st)
}
