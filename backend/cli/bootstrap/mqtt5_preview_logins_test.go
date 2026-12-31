// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/strvals"
	"sigs.k8s.io/yaml"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
)

// 🔴 THE PREVIEW ADDS NOT ONE BYTE TO AN OFF RENDER. The whole chart (hooks included) rendered with
// the Preview off must equal, byte for byte, the same chart with the Preview's own lines taken out:
// the brokerAdmin.mqtt5Preview default and the broker-admin hook's activation block. Compared against
// the chart as it is rather than a pinned hash, so a chart change elsewhere on main does not need a
// re-pin taken on trust; what it pins is exactly the claim (off = the chart without the Preview).
func TestMQTT5PreviewOffMatchesPriorChartRender(t *testing.T) {
	render := func(ch *chart.Chart) string {
		t.Helper()
		vals := map[string]interface{}{}
		require.NoError(t, strvals.ParseInto("instance.config.infrastructure.secrets.rootKey=MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=", vals))
		inst := action.NewInstall(&action.Configuration{})
		inst.ReleaseName, inst.Namespace = "dc-mqtt5", "default"
		inst.DryRun, inst.ClientOnly = true, true
		rel, err := inst.RunWithContext(t.Context(), ch, vals)
		require.NoError(t, err)
		var manifest strings.Builder
		fmt.Fprintln(&manifest, strings.TrimSpace(rel.Manifest))
		for _, hook := range rel.Hooks {
			fmt.Fprintf(&manifest, "---\n# Source: %s\n%s\n", hook.Path, hook.Manifest)
		}
		return manifest.String()
	}
	shipped := shippedChart(t)
	withPreview := render(shipped)

	without := shippedChart(t)
	admin, ok := without.Values["brokerAdmin"].(map[string]interface{})
	require.True(t, ok, "premise: the chart has brokerAdmin values")
	_, ok = admin["mqtt5Preview"]
	require.True(t, ok, "premise: the chart declares brokerAdmin.mqtt5Preview")
	delete(admin, "mqtt5Preview")
	stripped := 0
	for _, f := range without.Templates {
		if f.Name != "templates/broker-admin-job.yaml" {
			continue
		}
		f.Data = []byte(withoutTemplateBlock(t, string(f.Data), "{{- if $admin.mqtt5Preview }}"))
		stripped++
	}
	require.Equal(t, 1, stripped, "premise: the broker-admin hook template was found and stripped")
	require.Equal(t, render(without), withPreview, "the Preview changed the chart's off render")
	require.NotContains(t, withPreview, "mqtt5", "an inactive Preview rendered into the chart")
	require.NotContains(t, withPreview, "MQTT5", "an inactive Preview rendered into the chart")
}

// withoutTemplateBlock removes the template block whose opening action is opener (on a line of its
// own) through its matching end, counting nested if/range/with/define blocks.
func withoutTemplateBlock(t *testing.T, src, opener string) string {
	t.Helper()
	lines := strings.SplitAfter(src, "\n")
	first := -1
	for i, l := range lines {
		if strings.TrimSpace(l) == opener {
			require.Equal(t, -1, first, "the block %q opens twice", opener)
			first = i
		}
	}
	require.NotEqual(t, -1, first, "no block %q in the template", opener)
	depth := 0
	for i := first; i < len(lines); i++ {
		l := strings.TrimSpace(lines[i])
		for _, open := range []string{"{{- if ", "{{ if ", "{{- range ", "{{ range ", "{{- with ", "{{ with ", "{{- define ", "{{ define "} {
			if strings.HasPrefix(l, open) {
				depth++
			}
		}
		if strings.HasPrefix(l, "{{- end") || strings.HasPrefix(l, "{{ end") {
			depth--
		}
		if depth == 0 {
			return strings.Join(lines[:first], "") + strings.Join(lines[i+1:], "")
		}
	}
	t.Fatalf("the block %q never ends", opener)
	return ""
}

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
			// The literal switch: the hook reads an enabled Preview with an empty Secret as broken,
			// not as off, only because this is not a Secret value.
			require.Contains(t, string(b), `{"name":"DC_MQTT5_PREVIEW","value":"enabled"}`)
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
	want := 4*messaging.MQTT5DefaultQueueMaxBytes + messaging.MQTT5WorkerBucketMaxBytes + messaging.MQTT5RetryMaxBytes
	require.Equal(t, want, mqtt5PreviewReservation(st))

	n := &config.NatsConfiguration{}
	platform := jetStreamReservation(n)
	require.NoError(t, checkJetStreamReservationWithPreview(n, nil, 0, platform, "test", true))
	err := checkJetStreamReservationWithPreview(n, nil, want, platform+want-1, "test", true)
	require.ErrorContains(t, err, "MQTT 5 Preview reserves")
	require.NoError(t, checkJetStreamReservationWithPreview(n, nil, want, platform+want, "test", true))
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

// A re-run keeps the broker's DEPLOYED hash when it verifies the password, else the RECORDED one when
// that does, else hashes the password afresh: the order is what keeps a running broker's configuration
// (and so its servers) unchanged, and a hash that does not verify is never kept.
func TestMQTT5PreviewLoginsPreferTheDeployedHashThenTheRecordedOne(t *testing.T) {
	hash := func(pw string) string {
		h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.MinCost)
		require.NoError(t, err)
		return string(h)
	}
	const pw = "the-recorded-password"
	deployedGood, recordedGood, stale := hash(pw), hash(pw), hash("another-password")
	for _, tc := range []struct {
		name, deployed, recorded string
		want                     string // "" is a fresh hash
	}{
		{"both verify: the deployed one", deployedGood, recordedGood, deployedGood},
		{"deployed only", deployedGood, "", deployedGood},
		{"deployed stale: the recorded one", stale, recordedGood, recordedGood},
		{"none deployed: the recorded one", "", recordedGood, recordedGood},
		{"recorded stale: the deployed one", deployedGood, stale, deployedGood},
		{"neither verifies: a fresh hash", stale, stale, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, _ := loginState(t)
			st.Values[mqtt5PreviewGenerationValue] = "1"
			deployed := map[string]string{}
			for _, l := range mqtt5PreviewLoginTable() {
				st.Values[l.passwordValue] = pw + "-" + l.user
			}
			// Only the worker's login carries the case; the other two have no hash anywhere.
			worker := mqtt5PreviewLoginTable()[1]
			require.Equal(t, natsauth.MQTT5PreviewWorkerUser, worker.user)
			st.Values[worker.passwordValue] = pw
			if tc.recorded != "" {
				st.Values[worker.bcryptValue] = tc.recorded
			}
			if tc.deployed != "" {
				deployed[worker.user] = tc.deployed
			}
			require.NoError(t, introduceMQTT5PreviewLoginsWith(st, deployed))
			require.Equal(t, pw, st.Values[worker.passwordValue], "a present password was replaced")
			got := st.Values[worker.bcryptValue]
			require.NoError(t, bcrypt.CompareHashAndPassword([]byte(got), []byte(pw)), "the kept hash does not verify")
			if tc.want != "" {
				require.Equal(t, tc.want, got)
			} else {
				require.NotEqual(t, stale, got)
			}
			for _, l := range mqtt5PreviewLoginTable() {
				require.NoError(t, bcrypt.CompareHashAndPassword([]byte(st.Values[l.bcryptValue]), []byte(st.Values[l.passwordValue])), l.user)
			}
		})
	}
}
