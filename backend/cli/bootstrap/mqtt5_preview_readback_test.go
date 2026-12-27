// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage"
	"helm.sh/helm/v3/pkg/storage/driver"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/natsauth"
)

// activatedPreviewCluster is a cluster holding the three Preview login Secrets an activated run of
// generation gen wrote, and the state that wrote them.
func activatedPreviewCluster(t *testing.T, gen string) (*fake.Clientset, *State) {
	t.Helper()
	st, _ := loginState(t)
	st.Values[mqtt5PreviewGenerationValue] = gen
	require.NoError(t, introduceMQTT5PreviewLogins(st))
	c := fake.NewSimpleClientset()
	require.NoError(t, writeMQTT5PreviewSecrets(t.Context(), c, st))
	settleStringDataLikeAnAPIServer(t, c)
	return c, st
}

func previewSecretPassword(t *testing.T, c *fake.Clientset, principal string) string {
	t.Helper()
	s, err := c.CoreV1().Secrets(InstanceNamespace(testInstance)).Get(t.Context(),
		natsLoginSecretName(testInstance, principal), metav1.GetOptions{})
	require.NoError(t, err)
	return string(s.Data[natsLoginPasswordKey])
}

// 🔴 A FRESH dcctl RUN STARTS WITH AN EMPTY STATE, so reuse that holds only within one state object
// is no reuse at all. The logins and the generation come back from the cluster's Secrets: a second
// run, with nothing but the cluster, holds the same passwords and writes the Secrets unchanged.
func TestMQTT5PreviewLoginsAreReadBackByAFreshRun(t *testing.T) {
	c, first := activatedPreviewCluster(t, "4")

	fresh := aWritableState()
	minted, err := readMQTT5PreviewLogins(t.Context(), c, fresh)
	require.NoError(t, err)
	require.Empty(t, minted)
	require.Equal(t, "4", fresh.Values[mqtt5PreviewGenerationValue])
	require.NoError(t, introduceMQTT5PreviewLogins(fresh))
	for _, l := range mqtt5PreviewLoginTable() {
		require.Equal(t, first.Values[l.passwordValue], fresh.Values[l.passwordValue], "%s was re-minted by a fresh run", l.user)
		require.NoError(t, bcrypt.CompareHashAndPassword([]byte(fresh.Values[l.bcryptValue]), []byte(fresh.Values[l.passwordValue])))
	}
	require.NoError(t, writeMQTT5PreviewSecrets(t.Context(), c, fresh))
	settleStringDataLikeAnAPIServer(t, c)
	for _, l := range mqtt5PreviewLoginTable() {
		require.Equal(t, first.Values[l.passwordValue], previewSecretPassword(t, c, l.principal), "%s's Secret was replaced", l.principal)
	}

	// The absence of all Preview Secrets records no generation. The caller still
	// needs their names if another source shows the Preview was active.
	off := aWritableState()
	minted, err = readMQTT5PreviewLogins(t.Context(), fake.NewSimpleClientset(), off)
	require.NoError(t, err)
	require.Len(t, minted, len(mqtt5PreviewLoginTable()))
	require.Empty(t, off.Values)
}

// Readback reports missing names to the upgrade preflight and keeps the surviving passwords.
func TestMQTT5PreviewReadBackReportsMissingSecrets(t *testing.T) {
	c, first := activatedPreviewCluster(t, "2")
	lost := mqtt5PreviewLoginTable()[1]
	require.NoError(t, c.CoreV1().Secrets(InstanceNamespace(testInstance)).Delete(t.Context(),
		natsLoginSecretName(testInstance, lost.principal), metav1.DeleteOptions{}))

	fresh := aWritableState()
	minted, err := readMQTT5PreviewLogins(t.Context(), c, fresh)
	require.NoError(t, err)
	require.Equal(t, []string{natsLoginSecretName(testInstance, lost.principal)}, minted)
	for _, l := range mqtt5PreviewLoginTable() {
		if l.user == lost.user {
			require.Empty(t, fresh.Values[l.passwordValue])
			continue
		}
		require.Equal(t, first.Values[l.passwordValue], fresh.Values[l.passwordValue], "%s was replaced", l.user)
	}
}

// What the Secrets cannot settle is refused, never guessed: generations that disagree, a Secret
// for another login, one with no password or no canonical generation, and a run whose own state
// names another generation than the cluster's.
func TestMQTT5PreviewReadBackRefusesWhatItCannotSettle(t *testing.T) {
	cases := map[string]func(t *testing.T, c *fake.Clientset, st *State){
		"generations disagree": func(t *testing.T, c *fake.Clientset, _ *State) {
			patchPreviewSecret(t, c, mqtt5PreviewLoginTable()[0].principal, mqtt5PreviewSecretGenerationKey, "3")
		},
		"another login's user": func(t *testing.T, c *fake.Clientset, _ *State) {
			patchPreviewSecret(t, c, mqtt5PreviewLoginTable()[2].principal, natsLoginUserKey, natsauth.MQTT5PreviewWorkerUser)
		},
		"no password": func(t *testing.T, c *fake.Clientset, _ *State) {
			patchPreviewSecret(t, c, mqtt5PreviewLoginTable()[1].principal, natsLoginPasswordKey, "")
		},
		"non-canonical generation": func(t *testing.T, c *fake.Clientset, _ *State) {
			for _, l := range mqtt5PreviewLoginTable() {
				patchPreviewSecret(t, c, l.principal, mqtt5PreviewSecretGenerationKey, "02")
			}
		},
		"the run names another generation": func(t *testing.T, _ *fake.Clientset, st *State) {
			st.Values[mqtt5PreviewGenerationValue] = "3"
		},
	}
	for name, damage := range cases {
		t.Run(name, func(t *testing.T) {
			c, _ := activatedPreviewCluster(t, "2")
			fresh := aWritableState()
			damage(t, c, fresh)
			_, err := readMQTT5PreviewLogins(t.Context(), c, fresh)
			require.Error(t, err)
		})
	}
}

func patchPreviewSecret(t *testing.T, c *fake.Clientset, principal, key, value string) {
	t.Helper()
	api := c.CoreV1().Secrets(InstanceNamespace(testInstance))
	s, err := api.Get(t.Context(), natsLoginSecretName(testInstance, principal), metav1.GetOptions{})
	require.NoError(t, err)
	s.Data[key] = []byte(value)
	_, err = api.Update(t.Context(), s, metav1.UpdateOptions{})
	require.NoError(t, err)
}

// 🔴 A RELEASE THAT RUNS THE PREVIEW IS NEVER RENDERED OFF BECAUSE ITS SECRETS WERE LOST. With
// every Preview Secret gone, the cluster still says the Preview is on (the installed release's
// brokerAdmin.mqtt5Preview), and the run refuses rather than dropping its broker accounts.
func TestMQTT5PreviewLostActivationIsRefusedNotRenderedOff(t *testing.T) {
	on := map[string]interface{}{"brokerAdmin": map[string]interface{}{"mqtt5Preview": true}}
	st := aWritableState()
	require.ErrorContains(t, refuseLostMQTT5PreviewActivation(st, on), "MQTT 5 Preview")
	st.Values[mqtt5PreviewGenerationValue] = "1"
	require.NoError(t, refuseLostMQTT5PreviewActivation(st, on))
	require.NoError(t, refuseLostMQTT5PreviewActivation(aWritableState(), nil))
	require.NoError(t, refuseLostMQTT5PreviewActivation(aWritableState(),
		map[string]interface{}{"brokerAdmin": map[string]interface{}{"backoffLimit": 1}}))
}

// previewBrokerConfigMap is the broker's rendered configuration as it holds the Preview's two
// accounts: each Preview user beside the permissions the Preview grants it, with st's hashes.
func previewBrokerConfigMap(t *testing.T, instance string, st *State) *corev1.ConfigMap {
	t.Helper()
	users := map[string]map[string]natsauth.Permissions{}
	_, err := natsauth.AddMQTT5PreviewPermissions(instance, st.Values[mqtt5PreviewGenerationValue], users)
	require.NoError(t, err)
	accounts := map[string]any{}
	for account, byUser := range users {
		var list []map[string]any
		for user, perms := range byUser {
			hash := ""
			for _, l := range mqtt5PreviewLoginTable() {
				if l.user == user {
					hash = st.Values[l.bcryptValue]
				}
			}
			list = append(list, map[string]any{"password": hash, "permissions": perms, "user": user})
		}
		accounts[account] = map[string]any{"users": list}
	}
	rendered, err := json.MarshalIndent(map[string]any{"accounts": accounts}, "", "  ")
	require.NoError(t, err)
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: InstanceNamespace(instance), Name: natsStatefulSetName + "-config"},
		Data:       map[string]string{"nats.conf": string(rendered)},
	}
}

// previewUpgradeFixture is a cluster an install and a bootstrap of instance "prod" wrote, with an
// activated Preview (generation 5): its three login Secrets and a broker whose configuration holds
// the Preview's accounts with the same hashes. damage changes the cluster before the upgrade reads
// it. It returns what an upgrade's hydration made of it.
func previewUpgradeFixture(t *testing.T, opts UpgradeOptions, damage func(c *fake.Clientset, written *State)) (*fake.Clientset, *State, *State, error) {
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
		return atVersion(t, "ghcr.io/devicechain-io", "v0.17.0"), nil
	}
	lookupDeployedInstance = func(context.Context, string, string) (*config.InstanceConfiguration, error) {
		return deployed, nil
	}
	written := aWritableState()
	written.Instance = "prod"
	written.Values[mqtt5PreviewGenerationValue] = "5"
	require.NoError(t, introduceMQTT5PreviewLogins(written))
	c := uidAssigningClientset()
	require.NoError(t, c.Tracker().Add(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: "kube-system", UID: types.UID(testClusterUID)}}))
	require.NoError(t, c.Tracker().Add(previewBrokerConfigMap(t, "prod", written)))
	writeInstallThenBootstrapSecrets(t, c, written)
	require.NoError(t, ensureRootKeySecret(t.Context(), c, written.Instance, deployed.Infrastructure.Secrets.RootKey))
	require.NoError(t, writeMQTT5PreviewSecrets(t.Context(), c, written))
	settleStringDataLikeAnAPIServer(t, c)
	require.NoError(t, writeInstalled(context.Background(), c, aCompleteInstall(), installClock))
	stubOperatorCheck(t, nil)
	if damage != nil {
		damage(c, written)
	}
	opts.Instance = "prod"
	st, err := hydrateUpgradeState(context.Background(), c, provider,
		ClusterBinding{KubeContext: "gke_p_z_c", Cluster: "devicechain"}, opts)
	return c, written, st, err
}

func deletePreviewSecrets(c *fake.Clientset, principals ...string) {
	for _, p := range principals {
		_ = c.CoreV1().Secrets(InstanceNamespace("prod")).Delete(context.Background(), natsLoginSecretName("prod", p), metav1.DeleteOptions{})
	}
}

func deletePreviewBrokerConfig(t *testing.T, c *fake.Clientset, instance string) {
	t.Helper()
	require.NoError(t, c.CoreV1().ConfigMaps(InstanceNamespace(instance)).Delete(t.Context(),
		natsStatefulSetName+"-config", metav1.DeleteOptions{}))
}

func storePreviewRevision(t *testing.T, c *fake.Clientset, instance string, version int, status release.Status, on bool) {
	t.Helper()
	store := storage.Init(driver.NewSecrets(c.CoreV1().Secrets(helmReleaseNamespace)))
	require.NoError(t, store.Create(&release.Release{
		Name: helmReleaseNameFor(instance), Version: version,
		Info:   &release.Info{Status: status},
		Config: map[string]interface{}{"brokerAdmin": map[string]interface{}{"mqtt5Preview": on}},
	}))
}

func TestAnUpgradeNeverRemintsALivePreviewLoginAfterBrokerConfigLoss(t *testing.T) {
	lost := mqtt5PreviewLoginTable()[1]
	requirePreviewUpgradeRefusal(t, UpgradeOptions{}, func(c *fake.Clientset, written *State) {
		deletePreviewSecrets(c, lost.principal)
		deletePreviewBrokerConfig(t, c, written.Instance)
		storePreviewRevision(t, c, written.Instance, 1, release.StatusSuperseded, true)
		storePreviewRevision(t, c, written.Instance, 2, release.StatusDeployed, false)
	}, natsLoginSecretName("prod", lost.principal), "from backup")
}

func TestAnUpgradeTreatsEveryHelmRevisionStatusAsPreviewEvidence(t *testing.T) {
	for _, status := range []release.Status{
		release.StatusDeployed, release.StatusSuperseded, release.StatusFailed, release.StatusPendingInstall,
		release.StatusPendingUpgrade, release.StatusPendingRollback, release.StatusUninstalling,
		release.StatusUninstalled, release.StatusUnknown,
	} {
		t.Run(string(status), func(t *testing.T) {
			lost := mqtt5PreviewLoginTable()[0]
			requirePreviewUpgradeRefusal(t, UpgradeOptions{}, func(c *fake.Clientset, written *State) {
				deletePreviewSecrets(c, lost.principal)
				deletePreviewBrokerConfig(t, c, written.Instance)
				storePreviewRevision(t, c, written.Instance, 1, status, true)
			}, natsLoginSecretName("prod", lost.principal), "from backup")
		})
	}
}

func TestAnUpgradeRefusesToRehashLivePreviewLoginsAfterBrokerConfigLoss(t *testing.T) {
	requirePreviewUpgradeRefusal(t, UpgradeOptions{}, func(c *fake.Clientset, written *State) {
		deletePreviewBrokerConfig(t, c, written.Instance)
		storePreviewRevision(t, c, written.Instance, 1, release.StatusDeployed, true)
	}, "original MQTT 5 Preview login hashes", "from backup")
}

// 🔴 Helm's history read skips a release record it cannot decode. An unreadable kept revision is
// not "Preview off": the upgrade refuses rather than mint over a login that revision may have used.
func TestAnUpgradeRefusesWhenAKeptHelmRevisionCannotBeRead(t *testing.T) {
	lost := mqtt5PreviewLoginTable()[1]
	damage := func(c *fake.Clientset, written *State) {
		deletePreviewSecrets(c, lost.principal)
		deletePreviewBrokerConfig(t, c, written.Instance)
		storePreviewRevision(t, c, written.Instance, 2, release.StatusDeployed, false)
	}
	requirePreviewUpgradeRefusal(t, UpgradeOptions{}, func(c *fake.Clientset, written *State) {
		damage(c, written)
		require.NoError(t, c.Tracker().Add(&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: helmReleaseNamespace, Name: "sh.helm.release.v1." + helmReleaseNameFor(written.Instance) + ".v1",
				Labels: map[string]string{"name": helmReleaseNameFor(written.Instance), "owner": "helm", "version": "1"},
			},
			Data: map[string][]byte{"release": []byte("not a release")},
		}))
	}, "could be read", helmReleaseNameFor("prod"))

	// Control: the same damage with every kept revision readable (and none Preview) is the
	// never-live recovery, which mints.
	_, _, st, err := previewUpgradeFixture(t, UpgradeOptions{}, damage)
	require.NoError(t, err)
	require.NotEmpty(t, st.Values[lost.passwordValue])
}

func previewHookPodSpec(instance string) corev1.PodSpec {
	ops := mqtt5PreviewLoginTable()[2]
	generation := corev1.EnvVar{
		Name: "DC_MQTT5_PREVIEW_GENERATION",
		ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: natsLoginSecretName(instance, ops.principal)},
			Key:                  mqtt5PreviewSecretGenerationKey,
		}},
	}
	return corev1.PodSpec{Containers: []corev1.Container{{Env: []corev1.EnvVar{generation}}}}
}

func TestAnUpgradeRefusesToRemintWhenPreviewWorkloadsOutliveHelmHistory(t *testing.T) {
	for _, workload := range []string{"hook", "hook pod", "listener", "worker"} {
		t.Run(workload, func(t *testing.T) {
			lost := mqtt5PreviewLoginTable()[1]
			requirePreviewUpgradeRefusal(t, UpgradeOptions{}, func(c *fake.Clientset, written *State) {
				deletePreviewSecrets(c, lost.principal)
				deletePreviewBrokerConfig(t, c, written.Instance)
				ns := InstanceNamespace(written.Instance)
				switch workload {
				case "hook":
					require.NoError(t, c.Tracker().Add(&batchv1.Job{
						ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: brokerAdminJobName(written.Instance)},
						Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{
							Spec: previewHookPodSpec(written.Instance),
						}},
					}))
				case "hook pod":
					require.NoError(t, c.Tracker().Add(&corev1.Pod{
						ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: brokerAdminJobName(written.Instance) + "-pod"},
						Spec:       previewHookPodSpec(written.Instance),
					}))
				default:
					// A runtime workload that mounts its own Preview login, under any name.
					principal := mqtt5PreviewLoginTable()[0].principal
					if workload == "worker" {
						principal = mqtt5PreviewLoginTable()[1].principal
					}
					require.NoError(t, c.Tracker().Add(&appsv1.Deployment{
						ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "any-name-" + workload},
						Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
							Containers: []corev1.Container{{Name: workload, Env: []corev1.EnvVar{{
								Name: "PASSWORD", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: natsLoginSecretName(written.Instance, principal)},
									Key:                  natsLoginPasswordKey,
								}},
							}}}},
						}}},
					}))
				}
			}, natsLoginSecretName("prod", lost.principal), "from backup")
		})
	}
}

// 🔴 THE FUNCTION IS NOT ITS CALLER. The real hydration of an upgrade, over a cluster holding an
// activated Preview's Secrets, comes back with the generation and the same passwords; the real
// settle then hands the broker its OWN hashes (a fresh salt would restart every server for nothing),
// read out of the broker's configuration by the real scrape.
func TestAnUpgradeCarriesTheMQTT5PreviewLoginsAndTheBrokersHashes(t *testing.T) {
	c, written, st, err := previewUpgradeFixture(t, UpgradeOptions{}, nil)
	require.NoError(t, err)
	require.Equal(t, "5", st.Values[mqtt5PreviewGenerationValue], "the upgrade lost the Preview's activation")
	for _, l := range mqtt5PreviewLoginTable() {
		require.Equal(t, written.Values[l.passwordValue], st.Values[l.passwordValue], "the upgrade re-minted %s", l.user)
		require.Equal(t, written.Values[l.bcryptValue], st.Values[l.bcryptValue], "the upgrade re-hashed %s", l.user)
	}
	creds, err := existingCredentials()
	require.NoError(t, err)
	stubUpgradeReads(t, clusterArchiveState{Exists: true, Path: "dc-tsdb-prod"}, healthyInfra("12Gi", "8Gi"), natsauth.DeployedHashes{})
	lookupDeployedBrokerHashes = func(ctx context.Context, _, namespace, release string) natsauth.DeployedHashes {
		h := deployedBrokerHashesIn(ctx, c, namespace, release)
		h.Service, h.Sys = creds.ServicePasswordBcrypt, creds.SysPasswordBcrypt
		return h
	}
	require.NoError(t, settleUpgradeInfraInputs(context.Background(), st))
	for _, l := range mqtt5PreviewLoginTable() {
		require.Equal(t, written.Values[l.bcryptValue], st.Values[l.bcryptValue], "the broker's own hash for %s was not kept", l.user)
	}
	// What the broker apply is rendered from: the same two accounts, the same hashes.
	users, err := brokerPermissions(st.Instance, false, nil, false, false)
	require.NoError(t, err)
	vars, err := mqtt5PreviewBroker(st, users)
	require.NoError(t, err)
	require.NotNil(t, vars, "the upgrade renders the broker without the Preview")
	for _, l := range mqtt5PreviewLoginTable() {
		require.Equal(t, written.Values[l.bcryptValue], vars.Passwords[l.user])
	}
	applyPreviewUpgradeRelease(t, c, st)
	for _, l := range mqtt5PreviewLoginTable() {
		s, err := c.CoreV1().Secrets(InstanceNamespace("prod")).Get(t.Context(), natsLoginSecretName("prod", l.principal), metav1.GetOptions{})
		require.NoError(t, err)
		require.Equal(t, written.Values[l.passwordValue], string(s.Data[natsLoginPasswordKey]))
	}
}

func applyPreviewUpgradeRelease(t *testing.T, c *fake.Clientset, st *State) {
	t.Helper()
	// Drive the release writer through submission. The hook's mounted Secret must already hold
	// a password accepted by the deployed broker when Helm is called.
	ctx := t.Context()
	ns := InstanceNamespace(st.Instance)
	need, err := instanceConnectionNeed(st)
	require.NoError(t, err)
	mintPurgeSecret(t, c, st)
	_, err = ensureAreaDatabaseSecrets(ctx, c, st, need.Areas)
	require.NoError(t, err)
	for _, area := range []string{"user-management", "device-management", "notification-management"} {
		_, err := c.AppsV1().Deployments(ns).Create(ctx, rolledDeployment(ns, area, 2, rolloutDone), metav1.CreateOptions{})
		require.NoError(t, err)
	}
	previous := map[string]interface{}{"brokerAdmin": map[string]interface{}{"mqtt5Preview": true}}
	vals := helmValues(st)
	submitted := false
	require.NoError(t, applyRelease(ctx, c, st, previous, nil, instanceConfigSecretSet{}, vals,
		func(ctx context.Context, vals map[string]interface{}) error {
			submitted = true
			settleStringDataLikeAnAPIServer(t, c)
			require.Equal(t, true, vals["brokerAdmin"].(map[string]interface{})["mqtt5Preview"])
			ops := mqtt5PreviewLoginTable()[2]
			secret, err := c.CoreV1().Secrets(ns).Get(ctx, natsLoginSecretName(st.Instance, ops.principal), metav1.GetOptions{})
			require.NoError(t, err)
			broker, err := readDeployedMQTT5Preview(ctx, c, st.Instance)
			require.NoError(t, err)
			require.Equal(t, "5", string(secret.Data[mqtt5PreviewSecretGenerationKey]))
			return bcrypt.CompareHashAndPassword([]byte(broker.Hashes[ops.user]), secret.Data[natsLoginPasswordKey])
		}))
	require.True(t, submitted)
}

// Count attempted writes after fixture setup, including no-op writes and writes to Helm storage.
func requirePreviewUpgradeRefusal(t *testing.T, opts UpgradeOptions, damage func(*fake.Clientset, *State), messages ...string) {
	t.Helper()
	c, _, st, err := previewUpgradeFixture(t, opts, func(c *fake.Clientset, written *State) {
		damage(c, written)
		c.ClearActions()
	})
	var writes []clienttesting.Action
	for _, action := range c.Actions() {
		switch action.GetVerb() {
		case "get", "list":
		default:
			writes = append(writes, action)
		}
	}
	require.Empty(t, writes, "the refusal attempted a Kubernetes write")
	for _, message := range messages {
		require.ErrorContains(t, err, message)
	}
	require.ErrorContains(t, err, "Nothing has been changed")
	require.Nil(t, st)
}

// 🔴 A BROKER THAT RUNS THE PREVIEW IS NEVER READ AS "OFF" BECAUSE ITS SECRETS ARE GONE. Every
// Preview Secret lost, the broker's configuration still holds both Preview accounts: hydration
// refuses, before anything is rendered or applied, instead of rendering a broker without them.
func TestAnUpgradeRefusesALivePreviewWhoseSecretsAreAllGone(t *testing.T) {
	requirePreviewUpgradeRefusal(t, UpgradeOptions{}, func(c *fake.Clientset, _ *State) {
		var all []string
		for _, l := range mqtt5PreviewLoginTable() {
			all = append(all, l.principal)
		}
		deletePreviewSecrets(c, all...)
	}, "from backup")

	// Control: the same loss on a broker that never ran the Preview is simply off.
	_, _, st, err := previewUpgradeFixture(t, UpgradeOptions{}, func(c *fake.Clientset, _ *State) {
		var all []string
		for _, l := range mqtt5PreviewLoginTable() {
			all = append(all, l.principal)
		}
		deletePreviewSecrets(c, all...)
		require.NoError(t, c.CoreV1().ConfigMaps(InstanceNamespace("prod")).Delete(context.Background(),
			natsStatefulSetName+"-config", metav1.DeleteOptions{}))
	})
	require.NoError(t, err)
	require.Empty(t, st.Values[mqtt5PreviewGenerationValue])
}

func TestAnUpgradeRefusesLostPreviewActivationRecordedByTheRelease(t *testing.T) {
	for _, reset := range []bool{false, true} {
		logins := mqtt5PreviewLoginTable()
		requirePreviewUpgradeRefusal(t, UpgradeOptions{Options: Options{ResetValues: reset}}, func(c *fake.Clientset, written *State) {
			deletePreviewSecrets(c, logins[0].principal, logins[1].principal, logins[2].principal)
			deletePreviewBrokerConfig(t, c, written.Instance)
			storePreviewRevision(t, c, written.Instance, 1, release.StatusDeployed, true)
		}, natsLoginSecretName("prod", logins[0].principal), natsLoginSecretName("prod", logins[1].principal),
			natsLoginSecretName("prod", logins[2].principal), "from backup")
	}
}

// Recover an interrupted preparation when there is no evidence the missing login was used.
func TestAnUpgradeMintsOnlyTheMissingNeverLivePreviewLogin(t *testing.T) {
	ops := mqtt5PreviewLoginTable()[2]
	lose := func(c *fake.Clientset, written *State) {
		deletePreviewSecrets(c, ops.principal)
		deletePreviewBrokerConfig(t, c, written.Instance)
		storePreviewRevision(t, c, written.Instance, 1, release.StatusDeployed, false)
		storePreviewRevision(t, c, "other", 1, release.StatusDeployed, true)
		require.NoError(t, c.Tracker().Add(&batchv1.Job{ObjectMeta: metav1.ObjectMeta{
			Namespace: InstanceNamespace(written.Instance), Name: brokerAdminJobName(written.Instance),
		}}))
	}
	requirePreviewUpgradeRefusal(t, UpgradeOptions{SkipInfrastructure: true}, lose, "without --skip-infrastructure")
	c, written, st, err := previewUpgradeFixture(t, UpgradeOptions{}, lose)
	require.NoError(t, err)
	require.Equal(t, written.Values[mqtt5PreviewGenerationValue], st.Values[mqtt5PreviewGenerationValue])
	require.NotEmpty(t, st.Values[ops.passwordValue])
	require.NotEqual(t, written.Values[ops.passwordValue], st.Values[ops.passwordValue])
	for _, login := range mqtt5PreviewLoginTable()[:2] {
		require.Equal(t, written.Values[login.passwordValue], st.Values[login.passwordValue])
	}
	// Model the infrastructure apply before submitting Helm. The broker must accept the
	// replacement login and the release writer must persist it in the missing Secret.
	cm := previewBrokerConfigMap(t, st.Instance, st)
	_, err = c.CoreV1().ConfigMaps(cm.Namespace).Create(t.Context(), cm, metav1.CreateOptions{})
	require.NoError(t, err)
	applyPreviewUpgradeRelease(t, c, st)
}

func TestAnUpgradeRefusesToRemintASecretTheBrokerHasAHashFor(t *testing.T) {
	ops := mqtt5PreviewLoginTable()[2]
	for _, skip := range []bool{false, true} {
		requirePreviewUpgradeRefusal(t, UpgradeOptions{SkipInfrastructure: skip}, func(c *fake.Clientset, _ *State) {
			deletePreviewSecrets(c, ops.principal)
		}, natsLoginSecretName("prod", ops.principal), "from backup")
	}
}

func TestAnUpgradeWithoutInfrastructureKeepsTrustedPreviewLogins(t *testing.T) {
	_, _, st, err := previewUpgradeFixture(t, UpgradeOptions{SkipInfrastructure: true}, nil)
	require.NoError(t, err)
	require.Equal(t, "5", st.Values[mqtt5PreviewGenerationValue])
}

// A Secret whose password the broker's own hash for that login does not verify is refused: it is
// stale on one side, and hashing it would roll the broker onto it under pods still holding the other.
func TestAnUpgradeRefusesAPreviewSecretTheBrokerDoesNotTrust(t *testing.T) {
	requirePreviewUpgradeRefusal(t, UpgradeOptions{}, func(c *fake.Clientset, _ *State) {
		patchSecretIn(t, c, "prod", mqtt5PreviewLoginTable()[0].principal, natsLoginPasswordKey, "stale-password")
	}, "does not verify")
}

// An active broker must supply every deployed hash before an upgrade can settle its Preview logins.
func TestAnUpgradeRefusesMissingDeployedMQTT5PreviewHashes(t *testing.T) {
	logins := mqtt5PreviewLoginTable()
	for _, tc := range []struct {
		name         string
		brokenLogins []mqtt5PreviewLogin
		password     string
		loseSecret   bool
		wantLogins   string
	}{
		{
			name:         "missing hash with a present Secret",
			brokenLogins: logins[1:2],
			wantLogins:   natsauth.MQTT5PreviewWorkerUser,
		},
		{
			name:         "unparseable hash with a lost Secret",
			brokenLogins: logins[2:],
			password:     "unparseable-hash",
			loseSecret:   true,
			wantLogins:   natsauth.MQTT5OpsUser,
		},
		{
			name:         "accounts present with no scraped hashes",
			brokenLogins: logins,
			wantLogins:   natsauth.MQTT5PreviewListenerUser + ", " + natsauth.MQTT5PreviewWorkerUser + ", " + natsauth.MQTT5OpsUser,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requirePreviewUpgradeRefusal(t, UpgradeOptions{}, func(c *fake.Clientset, written *State) {
				for _, login := range tc.brokenLogins {
					written.Values[login.bcryptValue] = tc.password
					if tc.loseSecret {
						deletePreviewSecrets(c, login.principal)
					}
				}
				cm := previewBrokerConfigMap(t, written.Instance, written)
				_, err := c.CoreV1().ConfigMaps(cm.Namespace).Update(t.Context(), cm, metav1.UpdateOptions{})
				require.NoError(t, err)
			}, "could not read the deployed bcrypt hash for MQTT 5 Preview login(s) "+tc.wantLogins,
				"Restore the broker configuration with the original Preview login hashes before retrying")
		})
	}
}

func patchSecretIn(t *testing.T, c *fake.Clientset, instance, principal, key, value string) {
	t.Helper()
	api := c.CoreV1().Secrets(InstanceNamespace(instance))
	s, err := api.Get(t.Context(), natsLoginSecretName(instance, principal), metav1.GetOptions{})
	require.NoError(t, err)
	s.Data[key] = []byte(value)
	_, err = api.Update(t.Context(), s, metav1.UpdateOptions{})
	require.NoError(t, err)
}

// The broker's own Preview hashes are read out of its rendered configuration, where each user sits
// beside the permissions the Preview grants it; a login the scrape missed would be re-salted and
// roll every broker server on each upgrade.
func TestTheDeployedMQTT5PreviewHashesAreReadFromTheBrokerConfig(t *testing.T) {
	st, _ := loginState(t)
	st.Values[mqtt5PreviewGenerationValue] = "1"
	require.NoError(t, introduceMQTT5PreviewLogins(st))
	c := fake.NewSimpleClientset(previewBrokerConfigMap(t, "acme", st))
	got := deployedBrokerHashesIn(t.Context(), c, InstanceNamespace("acme"), natsStatefulSetName)
	for _, l := range mqtt5PreviewLoginTable() {
		require.Equal(t, st.Values[l.bcryptValue], got.Logins[l.user], "the broker's hash for %s was not read", l.user)
	}
}

// An interrupted first activation leaves the broker holding Preview hashes and no Secrets ever
// written, so "restore the Secrets from backup" has nothing to restore. The refusal names the other
// way back: the broker configuration from before that upgrade.
func TestALostPreviewSecretRefusalNamesBothRestorePaths(t *testing.T) {
	requirePreviewUpgradeRefusal(t, UpgradeOptions{}, func(c *fake.Clientset, _ *State) {
		deletePreviewSecrets(c, mqtt5PreviewLoginTable()[0].principal, mqtt5PreviewLoginTable()[1].principal,
			mqtt5PreviewLoginTable()[2].principal)
	}, "The broker already holds a hash for", "restore them from backup",
		"interrupted before writing them, restore the broker configuration from the backup taken before that upgrade")
}

// 🔴 THE PASSWORDS VERIFYING IS NOT THE GENERATION AGREEING. The Preview logins are the same across
// generations, so Secrets of generation 5 verify against a broker that grants generation 6. Read
// as agreeing, the upgrade would render the broker's grants onto generation 5 under a listener and
// workers still serving 6.
func TestAnUpgradeRefusesPreviewSecretsOfAnotherGenerationThanTheBroker(t *testing.T) {
	requirePreviewUpgradeRefusal(t, UpgradeOptions{}, func(c *fake.Clientset, written *State) {
		other := aWritableState()
		other.Instance = written.Instance
		for k, v := range written.Values {
			other.Values[k] = v
		}
		other.Values[mqtt5PreviewGenerationValue] = "6"
		require.NoError(t, c.Tracker().Update(corev1.SchemeGroupVersion.WithResource("configmaps"),
			previewBrokerConfigMap(t, written.Instance, other), InstanceNamespace(written.Instance)))
	}, "Secrets are generation 5, but the broker serves generation 6")
}

// The generation is read from this instance's own heartbeat grant: another instance's bucket whose
// name ends in this one's is not it, and several generations are all reported.
func TestTheDeployedMQTT5GenerationIsReadFromThisInstancesGrants(t *testing.T) {
	conf := `"$KV.prod_mqtt5-workers-g7.workers.*", "$KV.xprod_mqtt5-workers-g9.workers.*", ` +
		`"$MQTT5.API.STREAM.INFO.KV_prod_mqtt5-workers-g7", "$KV.prod_mqtt5-workers-g12.workers.*"`
	require.Equal(t, []string{"12", "7"}, deployedMQTT5Generations("prod", conf))
	require.Empty(t, deployedMQTT5Generations("prod", `"$KV.xprod_mqtt5-workers-g9.workers.*"`))
}

// 🔴 A PARTIAL RESTORE CAN MIX GENERATIONS ACROSS GRANTS. The heartbeat grant alone would read a
// configuration holding generation 5's heartbeat grant beside generation 6's queue grants as
// generation 5. Every Preview resource a grant names is read, so the mix is reported, and refused.
func TestTheDeployedMQTT5GenerationIsReadFromEveryPreviewGrant(t *testing.T) {
	st := aWritableState()
	st.Instance = "prod"
	st.Values[mqtt5PreviewGenerationValue] = "6"
	six := previewBrokerConfigMap(t, "prod", st).Data["nats.conf"]
	require.Equal(t, []string{"6"}, deployedMQTT5Generations("prod", six), "a whole generation reads as itself")

	mixed := strings.ReplaceAll(six, "$KV.prod_mqtt5-workers-g6.", "$KV.prod_mqtt5-workers-g5.")
	require.NotEqual(t, six, mixed, "the premise: the heartbeat grant was rewritten")
	require.Equal(t, []string{"5", "6"}, deployedMQTT5Generations("prod", mixed))
}

// The upgrade over a partly restored broker configuration: generation 5's Secrets and passwords,
// generation 5's heartbeat grant, generation 6's queue grants. Nothing reads it as generation 5.
func TestAnUpgradeRefusesABrokerConfigurationOfMixedPreviewGenerations(t *testing.T) {
	requirePreviewUpgradeRefusal(t, UpgradeOptions{}, func(c *fake.Clientset, written *State) {
		six := aWritableState()
		six.Instance = written.Instance
		for k, v := range written.Values {
			six.Values[k] = v
		}
		six.Values[mqtt5PreviewGenerationValue] = "6"
		cm := previewBrokerConfigMap(t, written.Instance, six)
		cm.Data["nats.conf"] = strings.ReplaceAll(cm.Data["nats.conf"], "$KV.prod_mqtt5-workers-g6.", "$KV.prod_mqtt5-workers-g5.")
		require.NoError(t, c.Tracker().Update(corev1.SchemeGroupVersion.WithResource("configmaps"), cm,
			InstanceNamespace(written.Instance)))
	}, "grants several MQTT 5 Preview generations (5, 6)")
}
