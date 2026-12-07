// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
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

// 🔴 THE FUNCTION IS NOT ITS CALLER. The real hydration of an upgrade, over a cluster holding an
// activated Preview's Secrets, comes back with the generation and the same passwords; the real
// settle then hands the broker its OWN hashes (a fresh salt would restart every server for nothing).
func TestAnUpgradeCarriesTheMQTT5PreviewLoginsAndTheBrokersHashes(t *testing.T) {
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
	c := fake.NewSimpleClientset(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: "kube-system", UID: types.UID(testClusterUID)}})
	writeInstallThenBootstrapSecrets(t, c, written)
	require.NoError(t, writeMQTT5PreviewSecrets(t.Context(), c, written))
	settleStringDataLikeAnAPIServer(t, c)
	require.NoError(t, writeInstalled(context.Background(), c, aCompleteInstall(), installClock))
	stubOperatorCheck(t, nil)

	st, err := hydrateUpgradeState(context.Background(), c, provider,
		ClusterBinding{KubeContext: "gke_p_z_c", Cluster: "devicechain"},
		UpgradeOptions{Options: Options{Instance: "prod"}})
	require.NoError(t, err)
	require.Equal(t, "5", st.Values[mqtt5PreviewGenerationValue], "the upgrade lost the Preview's activation")
	for _, l := range mqtt5PreviewLoginTable() {
		require.Equal(t, written.Values[l.passwordValue], st.Values[l.passwordValue], "the upgrade re-minted %s", l.user)
	}

	deployedHashes := map[string]string{}
	for _, l := range mqtt5PreviewLoginTable() {
		deployedHashes[l.user] = written.Values[l.bcryptValue]
	}
	stubUpgradeReads(t, clusterArchiveState{Exists: true, Path: "dc-tsdb-prod"}, healthyInfra("12Gi", "8Gi"),
		natsauth.DeployedHashes{Service: creds.ServicePasswordBcrypt, Sys: creds.SysPasswordBcrypt, Logins: deployedHashes})
	require.NoError(t, settleUpgradeInfraInputs(context.Background(), st))
	for _, l := range mqtt5PreviewLoginTable() {
		require.Equal(t, written.Values[l.bcryptValue], st.Values[l.bcryptValue], "the broker's own hash for %s was not kept", l.user)
	}
}

// The broker's own Preview hashes are read out of its rendered configuration, where each user sits
// beside the permissions the Preview grants it; a login the scrape missed would be re-salted and
// roll every broker server on each upgrade.
func TestTheDeployedMQTT5PreviewHashesAreReadFromTheBrokerConfig(t *testing.T) {
	st, _ := loginState(t)
	st.Values[mqtt5PreviewGenerationValue] = "1"
	require.NoError(t, introduceMQTT5PreviewLogins(st))
	users := map[string]map[string]natsauth.Permissions{}
	_, err := natsauth.AddMQTT5PreviewPermissions("acme", "1", users)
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
	c := fake.NewSimpleClientset(&corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: InstanceNamespace("acme"), Name: natsStatefulSetName + "-config"},
		Data:       map[string]string{"nats.conf": string(rendered)},
	})
	got := deployedBrokerHashesIn(t.Context(), c, InstanceNamespace("acme"), natsStatefulSetName)
	for _, l := range mqtt5PreviewLoginTable() {
		require.Equal(t, st.Values[l.bcryptValue], got.Logins[l.user], "the broker's hash for %s was not read", l.user)
	}
}
