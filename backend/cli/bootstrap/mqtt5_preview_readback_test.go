// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage"
	"helm.sh/helm/v3/pkg/storage/driver"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"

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

	// Off stays off: no Preview Secret, nothing read, nothing recorded.
	off := aWritableState()
	minted, err = readMQTT5PreviewLogins(t.Context(), fake.NewSimpleClientset(), off)
	require.NoError(t, err)
	require.Empty(t, minted)
	require.Empty(t, off.Values)
}

// A login whose Secret is gone, beside the others of the generation, is re-minted ALONE and
// EXPLICITLY (the caller is told which): only the consumer that mounted that Secret held it, and it
// has already lost it. The others are never replaced.
func TestMQTT5PreviewReadBackReMintsOnlyALostSecretAndSaysSo(t *testing.T) {
	c, first := activatedPreviewCluster(t, "2")
	lost := mqtt5PreviewLoginTable()[1]
	require.NoError(t, c.CoreV1().Secrets(InstanceNamespace(testInstance)).Delete(t.Context(),
		natsLoginSecretName(testInstance, lost.principal), metav1.DeleteOptions{}))

	fresh := aWritableState()
	minted, err := readMQTT5PreviewLogins(t.Context(), c, fresh)
	require.NoError(t, err)
	require.Equal(t, []string{natsLoginSecretName(testInstance, lost.principal)}, minted)
	require.NoError(t, introduceMQTT5PreviewLogins(fresh))
	for _, l := range mqtt5PreviewLoginTable() {
		if l.user == lost.user {
			require.NotEqual(t, first.Values[l.passwordValue], fresh.Values[l.passwordValue])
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
	_, err = ensureAreaDatabaseSecrets(ctx, c, st, need.Areas)
	require.NoError(t, err)
	areas, err := areaMintAreas(st)
	require.NoError(t, err)
	for _, area := range append(areas, "user-management") {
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

// Snapshot the actual cluster objects at the start of the upgrade. A refusal during hydration
// must leave them untouched and stop the path before the infrastructure plan and applyRelease.
func requirePreviewUpgradeRefusal(t *testing.T, opts UpgradeOptions, damage func(*fake.Clientset, *State), messages ...string) {
	t.Helper()
	ctx := t.Context()
	var beforeSecrets *corev1.SecretList
	var beforeBroker *corev1.ConfigMap
	var readStart int
	c, written, st, err := previewUpgradeFixture(t, opts, func(c *fake.Clientset, written *State) {
		damage(c, written)
		ns := InstanceNamespace(written.Instance)
		var err error
		beforeSecrets, err = c.CoreV1().Secrets(ns).List(ctx, metav1.ListOptions{})
		require.NoError(t, err)
		beforeBroker, err = c.CoreV1().ConfigMaps(ns).Get(ctx, natsStatefulSetName+"-config", metav1.GetOptions{})
		require.NoError(t, err)
		readStart = len(c.Actions())
	})
	for _, message := range messages {
		require.ErrorContains(t, err, message)
	}
	require.ErrorContains(t, err, "Nothing has been changed")
	require.Nil(t, st)
	for _, action := range c.Actions()[readStart:] {
		require.Contains(t, []string{"get", "list"}, action.GetVerb())
	}
	ns := InstanceNamespace(written.Instance)
	afterSecrets, err := c.CoreV1().Secrets(ns).List(ctx, metav1.ListOptions{})
	require.NoError(t, err)
	require.Equal(t, beforeSecrets, afterSecrets)
	afterBroker, err := c.CoreV1().ConfigMaps(ns).Get(ctx, natsStatefulSetName+"-config", metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, beforeBroker, afterBroker)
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
	}, "activation generation is lost")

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
		_, _, _, err := previewUpgradeFixture(t, UpgradeOptions{Options: Options{ResetValues: reset}}, func(c *fake.Clientset, written *State) {
			for _, l := range mqtt5PreviewLoginTable() {
				deletePreviewSecrets(c, l.principal)
			}
			// A deleted ConfigMap can disappear before the running broker pods stop serving.
			require.NoError(t, c.CoreV1().ConfigMaps(InstanceNamespace(written.Instance)).Delete(t.Context(),
				natsStatefulSetName+"-config", metav1.DeleteOptions{}))
			store := storage.Init(driver.NewSecrets(c.CoreV1().Secrets(helmReleaseNamespace)))
			require.NoError(t, store.Create(&release.Release{
				Name: helmReleaseNameFor(written.Instance), Version: 1,
				Info:   &release.Info{Status: release.StatusDeployed},
				Config: map[string]interface{}{"brokerAdmin": map[string]interface{}{"mqtt5Preview": true}},
			}))
		})
		require.ErrorContains(t, err, "the installed release runs the MQTT 5 Preview")
		require.ErrorContains(t, err, "Nothing has been changed")
	}
}

// 🔴 --skip-infrastructure LEAVES THE BROKER'S HASHES AS THEY ARE, so it can carry no Preview login
// the broker does not already trust. A lost Secret would be re-minted into a password the broker
// rejects; that is refused, and the same upgrade without the flag re-mints it.
func TestAnUpgradeWithoutInfrastructureNeverMintsAPreviewLogin(t *testing.T) {
	lose := func(c *fake.Clientset, _ *State) { deletePreviewSecrets(c, mqtt5PreviewLoginTable()[2].principal) }
	requirePreviewUpgradeRefusal(t, UpgradeOptions{SkipInfrastructure: true}, lose, "without --skip-infrastructure")
	c, written, st, err := previewUpgradeFixture(t, UpgradeOptions{}, lose)
	require.NoError(t, err)
	ops := mqtt5PreviewLoginTable()[2]
	require.NotEmpty(t, st.Values[ops.passwordValue])
	require.NotEqual(t, written.Values[ops.passwordValue], st.Values[ops.passwordValue])
	// Model the successful infrastructure apply by installing the rendered broker config
	// before the release writer supplies the new ops Secret to the hook.
	ns := InstanceNamespace(st.Instance)
	configMaps := c.CoreV1().ConfigMaps(ns)
	applied, err := configMaps.Update(t.Context(), previewBrokerConfigMap(t, st.Instance, st), metav1.UpdateOptions{})
	require.NoError(t, err)
	applyPreviewUpgradeRelease(t, c, st)
	for _, l := range mqtt5PreviewLoginTable() {
		secret, err := c.CoreV1().Secrets(ns).Get(t.Context(), natsLoginSecretName(st.Instance, l.principal), metav1.GetOptions{})
		require.NoError(t, err)
		require.Equal(t, st.Values[l.passwordValue], string(secret.Data[natsLoginPasswordKey]))
	}
	broker, err := configMaps.Get(t.Context(), applied.Name, metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, applied, broker)

	// Nothing lost: --skip-infrastructure carries the logins the broker already trusts.
	_, _, st, err = previewUpgradeFixture(t, UpgradeOptions{SkipInfrastructure: true}, nil)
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
