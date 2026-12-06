// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
	"helm.sh/helm/v3/pkg/action"
	"sigs.k8s.io/yaml"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
)

func previewPasswords(st *State) map[string]string {
	out := map[string]string{}
	for _, l := range mqtt5PreviewLoginTable() {
		out[l.user] = st.Values[l.passwordValue] + "|" + st.Values[l.bcryptValue]
	}
	return out
}

// Off is no Preview at all: nothing minted, no Secret, no chart switch, no reservation.
func TestMQTT5PreviewOffWritesAndRendersNothing(t *testing.T) {
	st, _ := loginState(t)
	before := map[string]string{}
	for k, v := range st.Values {
		before[k] = v
	}
	require.NoError(t, introduceMQTT5PreviewLogins(st))
	require.Equal(t, before, st.Values, "an inactive Preview changed the state")
	secrets, err := mqtt5PreviewSecrets(st)
	require.NoError(t, err)
	require.Empty(t, secrets)
	require.Zero(t, mqtt5PreviewReservation(st))
	require.NotContains(t, helmValues(st), "brokerAdmin", "an inactive Preview reached the chart values")
	st.Instance, st.Profile = "acme", "default"
	st.ImageRegistry, st.ImageVersion = DefaultImageRegistry, "v0.0.0-test"
	st.Values["ingressHost"] = "localhost"
	st.Values["secretsRootKey"] = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	jobs := 0
	for _, d := range renderDocsAndHooks(t, helmValues(st)) {
		b, _ := json.Marshal(d)
		require.NotContains(t, string(b), "MQTT5", "an inactive Preview rendered into the chart")
		require.NotContains(t, string(b), "mqtt5", "an inactive Preview rendered into the chart")
		if name, _ := d["metadata"].(map[string]interface{})["name"].(string); name == "acme-broker-admin" {
			jobs++
		}
	}
	require.Equal(t, 1, jobs, "premise: the hook Job was rendered and looked at")

	st.Values["natsMQTT5PreviewOpsPassword"] = "left-behind"
	require.Error(t, introduceMQTT5PreviewLogins(st), "a recorded login without a generation is a broken record, not off")
}

// 🔑 INTRODUCED, NOT EVOLVED: the first activation mints all three logins; every later run keeps
// each recorded password AND its hash (a fresh bcrypt salt would roll every broker server); a lost
// one is minted alone.
func TestMQTT5PreviewLoginsAreMintedOnceAndNeverReplaced(t *testing.T) {
	st, _ := loginState(t)
	st.Values[mqtt5PreviewGenerationValue] = "2"
	require.NoError(t, introduceMQTT5PreviewLogins(st))
	first := previewPasswords(st)
	seen := map[string]bool{}
	for _, l := range mqtt5PreviewLoginTable() {
		pw, hash := st.Values[l.passwordValue], st.Values[l.bcryptValue]
		require.NotEmpty(t, pw, l.user)
		require.NoError(t, bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)), l.user)
		require.False(t, seen[pw], "two Preview logins share a password")
		seen[pw] = true
	}

	require.NoError(t, introduceMQTT5PreviewLogins(st))
	require.Equal(t, first, previewPasswords(st), "a re-run replaced a Preview login or re-hashed it")

	delete(st.Values, "natsMQTT5PreviewWorkerPassword")
	delete(st.Values, "natsMQTT5PreviewWorkerPasswordBcrypt")
	require.NoError(t, introduceMQTT5PreviewLogins(st))
	again := previewPasswords(st)
	require.NotEqual(t, first[natsauth.MQTT5PreviewWorkerUser], again[natsauth.MQTT5PreviewWorkerUser], "the lost login is minted")
	require.Equal(t, first[natsauth.MQTT5PreviewListenerUser], again[natsauth.MQTT5PreviewListenerUser])
	require.Equal(t, first[natsauth.MQTT5OpsUser], again[natsauth.MQTT5OpsUser])

	st.Values[mqtt5PreviewGenerationValue] = "02"
	require.Error(t, introduceMQTT5PreviewLogins(st), "a non-canonical generation")
}

// The activated state renders end to end: the broker gets the two Preview accounts with the three
// minted hashes, each login lands in a Secret of its own carrying the generation, the hook Job (and
// nothing else) mounts the hook's, and no plaintext reaches the Helm values or a manifest.
func TestMQTT5PreviewActivationRendersLoginsSecretsAndTheHookSwitch(t *testing.T) {
	enabled, err := ResolveEnabledAreas("full", nil)
	require.NoError(t, err)
	st, _ := loginState(t)
	st.Instance, st.Profile, st.EnabledAreas = "acme", "full", enabled
	st.ImageRegistry, st.ImageVersion = DefaultImageRegistry, "v0.0.0-test"
	st.Values["ingressHost"] = "localhost"
	st.Values["secretsRootKey"] = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	st.Values[mqtt5PreviewGenerationValue] = "1"
	require.NoError(t, introduceMQTT5PreviewLogins(st))

	users, err := brokerPermissions(st.Instance, false, nil, false, false)
	require.NoError(t, err)
	vars, err := mqtt5PreviewBroker(st, users)
	require.NoError(t, err)
	require.NotNil(t, vars)
	require.Len(t, vars.Passwords, 3)
	require.Contains(t, users, natsauth.MQTT5PreviewAccount)
	require.Contains(t, users, natsauth.MQTT5OpsAccount)

	secrets, err := mqtt5PreviewSecrets(st)
	require.NoError(t, err)
	require.Len(t, secrets, 3)
	byName := map[string]map[string]string{}
	for _, s := range secrets {
		require.Equal(t, "1", s.Data[mqtt5PreviewSecretGenerationKey], s.Name)
		byName[s.Name] = s.Data
	}
	require.Equal(t, natsauth.MQTT5OpsUser, byName["dci-acme-nats-mqtt5-ops"][natsLoginUserKey])
	require.Equal(t, natsauth.MQTT5PreviewListenerUser, byName["dci-acme-nats-"+messaging.MQTT5ListenerPrincipal][natsLoginUserKey])
	require.Equal(t, natsauth.MQTT5PreviewWorkerUser, byName["dci-acme-nats-"+messaging.MQTT5WorkerPrincipal][natsLoginUserKey])

	vals := helmValues(st)
	raw, err := json.Marshal(vals)
	require.NoError(t, err)
	plaintexts := []string{}
	for _, l := range mqtt5PreviewLoginTable() {
		plaintexts = append(plaintexts, st.Values[l.passwordValue])
		require.NotContains(t, string(raw), st.Values[l.passwordValue], "a Preview login reached the Helm values")
	}
	hookMounts := 0
	for _, d := range renderDocsAndHooks(t, vals) {
		b, _ := json.Marshal(d)
		kind, _ := d["kind"].(string)
		name, _ := d["metadata"].(map[string]interface{})["name"].(string)
		for _, pw := range plaintexts {
			require.NotContains(t, string(b), pw, "a Preview login was rendered into %s %s", kind, name)
		}
		if strings.Contains(string(b), `"dci-acme-nats-mqtt5-ops"`) {
			require.Equal(t, "Job", kind, "%s %s mounts the hook's Preview login", kind, name)
			require.Equal(t, "acme-broker-admin", name)
			for _, env := range []string{"DC_MQTT5_PREVIEW_GENERATION", "DC_MQTT5_OPS_USER", "DC_MQTT5_OPS_PASSWORD"} {
				require.Contains(t, string(b), `"`+env+`"`)
			}
			hookMounts++
		}
	}
	require.Equal(t, 1, hookMounts, "the broker-admin Job mounts the hook's Preview login")
	for _, p := range config.NatsLoginPrincipals() {
		require.NotContains(t, []string{messaging.MQTT5ListenerPrincipal, messaging.MQTT5WorkerPrincipal, messaging.MQTT5OpsPrincipal}, p,
			"a Preview login is an area login, which every area's Deployment logic would treat as its own")
	}
}

// The Preview's four lanes and heartbeats are reserved on the broker's store beside the platform's:
// a broker that holds the platform but not the Preview is refused before anything is written.
func TestMQTT5PreviewReservesFourLanesAndTheHeartbeatBucket(t *testing.T) {
	st := aWritableState()
	st.Values[mqtt5PreviewGenerationValue] = "1"
	want := 4*messaging.MQTT5DefaultQueueMaxBytes + messaging.MQTT5WorkerBucketMaxBytes
	require.Equal(t, want, mqtt5PreviewReservation(st))

	n := &config.NatsConfiguration{}
	platform := jetStreamReservation(n)
	require.NoError(t, checkJetStreamReservationWithPreview(n, 0, platform, "test", true))
	err := checkJetStreamReservationWithPreview(n, want, platform+want-1, "test", true)
	require.ErrorContains(t, err, "MQTT 5 Preview reserves")
	require.NoError(t, checkJetStreamReservationWithPreview(n, want, platform+want, "test", true))
}

// renderDocsAndHooks is renderDocs with the chart's hooks, where the broker-admin Job lives.
func renderDocsAndHooks(t *testing.T, vals map[string]interface{}) []map[string]interface{} {
	t.Helper()
	ch, err := loadEmbeddedChart()
	require.NoError(t, err)
	inst := action.NewInstall(&action.Configuration{})
	inst.ReleaseName, inst.Namespace = "dc-mqtt5", "default"
	inst.DryRun, inst.ClientOnly = true, true
	inst.APIVersions = []string{"monitoring.coreos.com/v1"}
	rel, err := inst.RunWithContext(t.Context(), ch, vals)
	require.NoError(t, err)
	var manifests []string
	for _, doc := range splitManifests(rel.Manifest) {
		manifests = append(manifests, doc)
	}
	for _, h := range rel.Hooks {
		manifests = append(manifests, h.Manifest)
	}
	var out []map[string]interface{}
	for _, doc := range manifests {
		m := map[string]interface{}{}
		if err := yaml.Unmarshal([]byte(doc), &m); err != nil || len(m) == 0 {
			continue
		}
		out = append(out, m)
	}
	return out
}
