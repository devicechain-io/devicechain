// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	"sigs.k8s.io/yaml"
)

func mintState(t *testing.T) *State {
	t.Helper()
	st := aWritableState()
	st.Profile = "full"
	// A broker that authenticates, as every dcctl-built instance's does: the chart refuses an
	// area-bound area (automation, which profile full ships) onto one that does not.
	st.Values["natsCalloutIssuerSeed"] = "SAissuerseed"
	st.Values["natsCalloutIssuerPublic"] = "AISSUERPUBLIC"
	return st
}

func readMintCredential(t *testing.T, c *fake.Clientset, st *State, area string) string {
	t.Helper()
	s, err := c.CoreV1().Secrets(InstanceNamespace(st.Instance)).Get(context.Background(), areaMintSecretName(st.Instance, area), metav1.GetOptions{})
	if err != nil {
		t.Fatalf("reading the mint Secret of %s: %v", area, err)
	}
	return string(s.Data[areaMintCredentialKey])
}

// Minted when absent, stamped as this instance's, never replaced by a re-run.
func TestAreaMintSecretIsMintedOnceAndNeverReplaced(t *testing.T) {
	ctx := context.Background()
	st := mintState(t)
	c := fake.NewSimpleClientset()

	if err := ensureAreaMintSecrets(ctx, c, st); err != nil {
		t.Fatal(err)
	}
	settleStringDataLikeAnAPIServer(t, c)
	first := readMintCredential(t, c, st, "automation")
	if len(first) < auth.MinAreaCredentialLen {
		t.Fatalf("minted credential is %d characters, want at least %d", len(first), auth.MinAreaCredentialLen)
	}
	s, _ := c.CoreV1().Secrets(InstanceNamespace(st.Instance)).Get(ctx, areaMintSecretName(st.Instance, "automation"), metav1.GetOptions{})
	if own := readOwnership(s); !own.managed || own.owner.UID != testUID {
		t.Errorf("the mint Secret is not stamped as this instance's: %+v", own)
	}

	// bootstrap, then enable-area, then upgrade: each passes through helmInstall again.
	for i := 0; i < 3; i++ {
		if err := ensureAreaMintSecrets(ctx, c, st); err != nil {
			t.Fatalf("re-run %d: %v", i, err)
		}
		settleStringDataLikeAnAPIServer(t, c)
		if got := readMintCredential(t, c, st, "automation"); got != first {
			t.Fatal("a re-run replaced the credential; the area and user-management would disagree until both rolled")
		}
	}

	// Only the installed mint subjects get a Secret.
	list, _ := c.CoreV1().Secrets("").List(ctx, metav1.ListOptions{})
	for _, s := range list.Items {
		if strings.Contains(s.Name, "-mint-") && s.Name != areaMintSecretName(st.Instance, "automation") &&
			s.Name != areaMintSecretName(st.Instance, auth.FleetOTACaller) &&
			s.Name != areaMintSecretName(st.Instance, auth.BoardReportCaller) &&
			s.Name != areaMintSecretName(st.Instance, auth.FleetCommandsCaller) {
			t.Errorf("a mint Secret was written for an unexpected caller: %s", s.Name)
		}
	}

	// Two instances' credentials are independent.
	other := mintState(t)
	other.Instance, other.InstanceUID = "beta", "22222222-2222-2222-2222-222222222222"
	if err := ensureAreaMintSecrets(ctx, c, other); err != nil {
		t.Fatal(err)
	}
	settleStringDataLikeAnAPIServer(t, c)
	if readMintCredential(t, c, other, "automation") == first {
		t.Fatal("two instances were given the same credential")
	}
}

// A present Secret with no usable credential is refused, never minted over; a read error is not
// taken for absence.
func TestAreaMintSecretFailsClosed(t *testing.T) {
	ctx := context.Background()
	st := mintState(t)
	ns := InstanceNamespace(st.Instance)
	for name, data := range map[string]map[string][]byte{
		"empty":       {},
		"too short":   {areaMintCredentialKey: []byte("short")},
		"another key": {"password": []byte(strings.Repeat("x", 64))},
	} {
		t.Run(name, func(t *testing.T) {
			c := fake.NewSimpleClientset(&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: areaMintSecretName(st.Instance, "automation"), Namespace: ns},
				Data:       data,
			})
			if err := ensureAreaMintSecrets(ctx, c, st); err == nil {
				t.Fatal("a Secret with no usable credential was accepted")
			}
			s, _ := c.CoreV1().Secrets(ns).Get(ctx, areaMintSecretName(st.Instance, "automation"), metav1.GetOptions{})
			if len(s.Data[areaMintCredentialKey]) != len(data[areaMintCredentialKey]) || len(s.StringData) != 0 {
				t.Fatal("the broken Secret was rewritten")
			}
		})
	}

	t.Run("a read error", func(t *testing.T) {
		c := fake.NewSimpleClientset()
		c.PrependReactor("get", "secrets", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewForbidden(corev1.Resource("secrets"), "x", errors.New("denied"))
		})
		if err := ensureAreaMintSecrets(ctx, c, st); err == nil {
			t.Fatal("an unreadable Secret was taken for an absent one")
		}
	})

	t.Run("a failed mint writes nothing", func(t *testing.T) {
		prev := newAreaMintCredential
		t.Cleanup(func() { newAreaMintCredential = prev })
		newAreaMintCredential = func() (string, error) { return "", errors.New("no entropy") }
		c := fake.NewSimpleClientset()
		if err := ensureAreaMintSecrets(ctx, c, st); err == nil {
			t.Fatal("a failed mint was not reported")
		}
		if list, _ := c.CoreV1().Secrets("").List(ctx, metav1.ListOptions{}); len(list.Items) != 0 {
			t.Fatal("something was written")
		}
	})
}

func TestMintSecretsFollowInstalledAreas(t *testing.T) {
	ctx := context.Background()
	for profile, want := range map[string][]string{
		"default":   {areaMintSecretName("acme", auth.BoardReportCaller), areaMintSecretName("acme", auth.FleetCommandsCaller), areaMintSecretName("acme", auth.FleetOTACaller)},
		"telemetry": nil, "ingest-only": nil,
		"full": {areaMintSecretName("acme", "automation"), areaMintSecretName("acme", auth.BoardReportCaller),
			areaMintSecretName("acme", auth.FleetCommandsCaller), areaMintSecretName("acme", auth.FleetOTACaller)},
	} {
		st := mintState(t)
		st.Profile = profile
		c := fake.NewSimpleClientset()
		if err := ensureAreaMintSecrets(ctx, c, st); err != nil {
			t.Fatal(err)
		}
		list, _ := c.CoreV1().Secrets("").List(ctx, metav1.ListOptions{})
		var got []string
		for _, s := range list.Items {
			got = append(got, s.Name)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("profile %s wrote %v, want %v", profile, got, want)
		}
	}

	st := mintState(t)
	st.Profile = "default"
	st.EnabledAreas = []string{"user-management", "device-management", "automation"}
	c := fake.NewSimpleClientset()
	if err := ensureAreaMintSecrets(ctx, c, st); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CoreV1().Secrets(InstanceNamespace(st.Instance)).Get(ctx, areaMintSecretName(st.Instance, "automation"), metav1.GetOptions{}); err != nil {
		t.Fatalf("enabling automation wrote no mint Secret: %v", err)
	}
}

func TestFleetPeerCredentialRendersOnlyForItsTwoRecipients(t *testing.T) {
	t.Run(auth.FleetOTACaller, func(t *testing.T) {
		checkFleetPeerRender(t, auth.FleetOTACaller, "DC_FLEET_OTA_PEER_URL", "http://update-management:8091/graphql")
	})
	t.Run(auth.FleetCommandsCaller, func(t *testing.T) {
		checkFleetPeerRender(t, auth.FleetCommandsCaller, "DC_FLEET_COMMANDS_PEER_URL", "http://command-delivery:8091/graphql")
	})
}

func checkFleetPeerRender(t *testing.T, subject, urlEnv, url string) {
	t.Helper()
	st := withComposeBasics(mintState(t))
	const stamp = "credential-revision"
	for _, profile := range []string{"default", "telemetry"} {
		t.Run(profile, func(t *testing.T) {
			st.Profile = profile
			vals := helmValues(st)
			vals["service"] = map[string]interface{}{"port": 8091}
			withAreaMintCredentialStamps(vals, map[string]string{subject: stamp})
			seen := map[string]bool{}
			for _, doc := range renderChartDocsAndHooks(t, shippedChart(t), vals) {
				raw, err := json.Marshal(doc)
				require.NoError(t, err)
				if doc["kind"] != "Deployment" {
					require.NotContains(t, string(raw), subject)
					continue
				}
				var d appsv1.Deployment
				require.NoError(t, json.Unmarshal(raw, &d))
				wantMount := profile == "default" && (d.Name == "device-management" || d.Name == "user-management")
				require.Equal(t, wantMount, strings.Contains(string(raw), subject), d.Name)
				if wantMount {
					seen[d.Name] = true
					require.Equal(t, stamp, d.Spec.Template.Annotations[areaMintStampAnnotationPrefix+subject])
					mounts, volumes := mintVolumes(doc)
					require.Len(t, mounts, 1)
					require.Len(t, volumes, 1)
					require.Equal(t, auth.AreaMintCredentialDir+"/"+subject, mounts[0]["mountPath"])
					require.Equal(t, true, mounts[0]["readOnly"])
					require.Equal(t, map[string]interface{}{
						"secretName": areaMintSecretName(st.Instance, subject), "optional": true,
						"items": []interface{}{map[string]interface{}{"key": areaMintCredentialKey, "path": areaMintCredentialKey}},
					}, volumes[0]["secret"])
				}
				var endpoints []string
				for _, c := range d.Spec.Template.Spec.Containers {
					for _, env := range c.Env {
						if env.Name == urlEnv {
							endpoints = append(endpoints, env.Value)
						}
					}
				}
				if profile == "default" && d.Name == "device-management" {
					require.Equal(t, []string{url}, endpoints)
				} else {
					require.Empty(t, endpoints, d.Name)
				}
			}
			require.Equal(t, profile == "default", seen["device-management"])
			require.Equal(t, profile == "default", seen["user-management"])
		})
	}
}

// shippedChart is the embedded chart, unchanged.
func shippedChart(t *testing.T) *chart.Chart {
	t.Helper()
	ch, err := loadEmbeddedChart()
	if err != nil {
		t.Fatal(err)
	}
	return ch
}

// The chart's list is the Go list.
func TestTheChartsAreaBoundListIsAuthsList(t *testing.T) {
	ch := shippedChart(t)
	var helpers string
	for _, f := range ch.Templates {
		if f.Name == "templates/_helpers.tpl" {
			helpers = string(f.Data)
		}
	}
	start := strings.Index(helpers, "{{- define \"devicechain.areaBoundAreas\" -}}")
	body := helpers[start:]
	body = body[strings.Index(body, "\n")+1 : strings.Index(body, "{{- end -}}")]
	got := strings.Split(strings.TrimSpace(body), ",")
	slices.Sort(got)
	if want := auth.AreaBoundCallerNames(); !slices.Equal(got, want) {
		t.Fatalf("devicechain.areaBoundAreas = %v, auth.AreaBoundCallers = %v", got, want)
	}
}

func mintVolumes(d map[string]interface{}) (mounts, volumes []map[string]interface{}) {
	spec := d["spec"].(map[string]interface{})["template"].(map[string]interface{})["spec"].(map[string]interface{})
	for _, v := range spec["volumes"].([]interface{}) {
		vm := v.(map[string]interface{})
		if strings.HasPrefix(vm["name"].(string), "mint-") {
			volumes = append(volumes, vm)
		}
	}
	for _, c := range spec["containers"].([]interface{}) {
		vms, _ := c.(map[string]interface{})["volumeMounts"].([]interface{})
		for _, m := range vms {
			mm := m.(map[string]interface{})
			if strings.HasPrefix(mm["name"].(string), "mint-") {
				mounts = append(mounts, mm)
			}
		}
	}
	return mounts, volumes
}

// renderChartDocs is renderDocs for a chart the test has changed.
func renderChartDocs(t *testing.T, ch *chart.Chart, vals map[string]interface{}) []map[string]interface{} {
	t.Helper()
	inst := action.NewInstall(&action.Configuration{})
	inst.ReleaseName = "dc-acme"
	inst.Namespace = "default"
	inst.DryRun = true
	inst.ClientOnly = true
	inst.APIVersions = []string{"monitoring.coreos.com/v1"}
	rel, err := inst.RunWithContext(t.Context(), ch, vals)
	if err != nil {
		t.Fatalf("rendering chart: %v", err)
	}
	var out []map[string]interface{}
	for _, doc := range splitManifests(rel.Manifest) {
		m := map[string]interface{}{}
		if err := yaml.Unmarshal([]byte(doc), &m); err != nil || len(m) == 0 {
			continue
		}
		out = append(out, m)
	}
	return out
}

// The credential is mounted into the area-bound area (automation) and user-management, at the path
// both sides read, from the Secret dcctl writes, and into nothing else; a profile that does not
// deploy automation mounts it nowhere.
func TestTheChartMountsAreaMintCredentials(t *testing.T) {
	st := mintState(t)
	st.Profile = "full"
	st.ImageRegistry, st.ImageVersion = DefaultImageRegistry, "v0.0.0-test"
	st.Values["ingressHost"] = "localhost"
	st.Values["secretsRootKey"] = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="

	check := func(t *testing.T, vals map[string]interface{}, wantSecret string) {
		seen := map[string]bool{}
		for _, d := range renderChartDocs(t, shippedChart(t), vals) {
			b, _ := json.Marshal(d)
			kind, _ := d["kind"].(string)
			name, _ := d["metadata"].(map[string]interface{})["name"].(string)
			refs := strings.Contains(string(b), `"`+wantSecret+`"`)
			if refs && (kind != "Deployment" || (name != "automation" && name != "user-management")) {
				t.Errorf("%s %s references the mint Secret; only automation and user-management may", kind, name)
			}
			if kind != "Deployment" {
				continue
			}
			mounts, volumes := mintVolumes(d)
			if name != "automation" && name != "user-management" {
				if len(mounts)+len(volumes) != 0 {
					t.Errorf("Deployment %s mounts a mint credential", name)
				}
				continue
			}
			seen[name] = true
			if len(mounts) != 1 || len(volumes) != 1 {
				t.Fatalf("Deployment %s: %d mounts, %d volumes, want 1 and 1", name, len(mounts), len(volumes))
			}
			if mounts[0]["mountPath"] != auth.AreaMintCredentialDir+"/automation" || mounts[0]["readOnly"] != true {
				t.Errorf("Deployment %s mounts it at %v (readOnly %v)", name, mounts[0]["mountPath"], mounts[0]["readOnly"])
			}
			sec := volumes[0]["secret"].(map[string]interface{})
			if sec["secretName"] != wantSecret {
				t.Errorf("Deployment %s reads %v, want %s", name, sec["secretName"], wantSecret)
			}
			items := sec["items"].([]interface{})
			item := items[0].(map[string]interface{})
			if len(items) != 1 || item["key"] != auth.AreaMintCredentialKey || item["path"] != auth.AreaMintCredentialKey {
				t.Errorf("Deployment %s projects %v", name, items)
			}
			// user-management starts whether or not the credential exists; the area does not.
			if want := name == "user-management"; sec["optional"] != want {
				t.Errorf("Deployment %s: optional = %v, want %v", name, sec["optional"], want)
			}
		}
		if !seen["automation"] || !seen["user-management"] {
			t.Fatalf("the control failed: deployed %v", seen)
		}
	}

	t.Run("the Secret dcctl writes", func(t *testing.T) {
		check(t, helmValues(st), areaMintSecretName("acme", "automation"))
	})
	t.Run("an override", func(t *testing.T) {
		vals := helmValues(st)
		inst := vals["instance"].(map[string]interface{})
		inst["areaMintSecrets"] = map[string]interface{}{"automation": "my-own-mint"}
		check(t, vals, "my-own-mint")
	})
	t.Run("a profile without automation mounts nothing", func(t *testing.T) {
		for _, profile := range []string{"default", "telemetry"} {
			st.Profile = profile
			for _, d := range renderChartDocs(t, shippedChart(t), helmValues(st)) {
				if d["kind"] == "PrometheusRule" {
					continue // the alert's runbook text names the Secret pattern
				}
				b, _ := json.Marshal(d)
				if strings.Contains(string(b), "-mint-") || strings.Contains(string(b), auth.AreaMintCredentialDir) {
					name, _ := d["metadata"].(map[string]interface{})["name"].(string)
					t.Errorf("profile %s: %s %s carries a mint credential", profile, d["kind"], name)
				}
			}
		}
	})
}

// A mint Secret left by a previous generation of this instance name is refused, never adopted; one
// dcctl did not write (the operator's own) is used as it is; this generation's is used.
func TestAreaMintSecretFromAPreviousGenerationIsRefused(t *testing.T) {
	ctx := context.Background()
	st := mintState(t)
	ns := InstanceNamespace(st.Instance)
	cred := strings.Repeat("k", 43)
	secret := func(owner *secretOwner) *corev1.Secret {
		s := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: areaMintSecretName(st.Instance, "automation"), Namespace: ns},
			Data:       map[string][]byte{areaMintCredentialKey: []byte(cred)},
		}
		if owner != nil {
			setAnnotations(s, *owner, "2026-01-01T00:00:00Z")
		}
		return s
	}
	previous := instanceOwner(st.Instance, "99999999-9999-9999-9999-999999999999")
	current := instanceOwner(st.Instance, st.InstanceUID)
	cluster := clusterOwner("c-uid")

	for name, tc := range map[string]struct {
		owner   *secretOwner
		refused bool
	}{
		"a previous generation's":  {&previous, true},
		"stamped as the cluster's": {&cluster, true},
		"this generation's":        {&current, false},
		"the operator's own":       {nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			c := fake.NewSimpleClientset(secret(tc.owner))
			err := ensureAreaMintSecrets(ctx, c, st)
			if tc.refused {
				if err == nil {
					t.Fatal("the Secret was adopted")
				}
				if !strings.Contains(err.Error(), areaMintSecretName(st.Instance, "automation")) {
					t.Errorf("the refusal does not name the Secret: %v", err)
				}
			} else if err != nil {
				t.Fatalf("a usable Secret was refused: %v", err)
			}
			s, _ := c.CoreV1().Secrets(ns).Get(ctx, areaMintSecretName(st.Instance, "automation"), metav1.GetOptions{})
			if string(s.Data[areaMintCredentialKey]) != cred || len(s.StringData) != 0 {
				t.Fatal("the Secret was rewritten")
			}
		})
	}
}

// Usability is measured after trimming, as both readers measure it: a credential that is only long
// enough with its surrounding whitespace is refused here rather than failing at every mint.
func TestAreaMintSecretUsabilityIsMeasuredTrimmed(t *testing.T) {
	ctx := context.Background()
	st := mintState(t)
	ns := InstanceNamespace(st.Instance)
	short := strings.Repeat("x", auth.MinAreaCredentialLen-1)
	for name, tc := range map[string]struct {
		value string
		ok    bool
	}{
		"one short plus a newline": {short + "\n", false},
		"all spaces":               {strings.Repeat(" ", auth.MinAreaCredentialLen), false},
		"padded on both sides":     {"  " + short + " \t", false},
		"exactly long enough":      {short + "x", true},
		"long enough plus newline": {short + "x\n", true},
	} {
		t.Run(name, func(t *testing.T) {
			c := fake.NewSimpleClientset(&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: areaMintSecretName(st.Instance, "automation"), Namespace: ns},
				Data:       map[string][]byte{areaMintCredentialKey: []byte(tc.value)},
			})
			err := ensureAreaMintSecrets(ctx, c, st)
			if tc.ok && err != nil {
				t.Fatalf("a usable credential was refused: %v", err)
			}
			if !tc.ok && err == nil {
				t.Fatal("a credential the readers would reject was accepted")
			}
		})
	}
}
