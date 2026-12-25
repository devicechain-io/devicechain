// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/config"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/release"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
	"sigs.k8s.io/yaml"
)

func TestIntentEventCursorKeyLifecycle(t *testing.T) {
	ctx := t.Context()
	st := boundState(t)
	ns := InstanceNamespace(st.Instance)
	name := "dci-" + st.Instance + "-automation-intent-events"
	c := fake.NewSimpleClientset()
	api := c.CoreV1().Secrets(ns)

	write := func() {
		t.Helper()
		_, doc, err := releaseValues(ctx, shippedChart(t), st, nil)
		if err != nil {
			t.Fatal(err)
		}
		set, err := prepareInstanceConfigSecrets(st, doc)
		if err != nil {
			t.Fatal(err)
		}
		if err := writeInstanceConfigSecrets(ctx, c, st, set); err != nil {
			t.Fatal(err)
		}
		for _, spec := range set.Secrets {
			got, err := api.Get(ctx, spec.Name, metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Data[intentEventKeysEntry]) != 0 || got.StringData[intentEventKeysEntry] != "" {
				t.Errorf("cursor key leaked into configuration Secret %s", spec.Name)
			}
		}
	}
	read := func() string {
		t.Helper()
		got, err := api.Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		// The fake client does not convert StringData to Data as the API server does.
		if len(got.StringData) != 0 {
			got.Data = map[string][]byte{intentEventKeysEntry: []byte(got.StringData[intentEventKeysEntry])}
			got.StringData = nil
			if _, err := api.Update(ctx, got, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
		}
		key := string(got.Data[intentEventKeysEntry])
		if decoded, err := hex.DecodeString(key); err != nil || len(decoded) != 32 || len(got.Data) != 1 ||
			key == strings.Repeat("0", 64) {
			t.Fatal("expected a Secret containing one 32-byte hex cursor key")
		}
		return key
	}

	write()
	installed := read()
	write()
	if read() != installed {
		t.Fatal("upgrade changed the cursor key")
	}
	st.Restore.RdbFrom = "snapshot"
	write()
	restored := read()
	if restored == installed {
		t.Fatal("relational restore kept the pre-restore cursor key")
	}
	st.Restore = RestorePlan{}
	write()
	if read() != restored {
		t.Fatal("upgrade changed the post-restore cursor key")
	}
	if _, err := removeAreaSecrets(ctx, c, st, "automation"); err != nil {
		t.Fatal(err)
	}
	if _, err := api.Get(ctx, name, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("the cursor Secret survived disabling automation: %v", err)
	}

	legacy := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: areaConfigSecretName(st.Instance, "automation", config.PurposeRuntime), Namespace: ns},
		Data:       map[string][]byte{intentEventKeysEntry: []byte(installed)},
	}
	setAnnotations(legacy, instanceOwner(st.Instance, st.InstanceUID), "2026-01-01T00:00:00Z")
	if _, err := api.Create(ctx, legacy, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	write()
	if read() != installed {
		t.Fatal("the cursor key from the old runtime Secret was lost")
	}
}

// boundState is a full-profile state (automation deployed) whose broker authenticates, rendered
// inline through helmValues.
func boundState(t *testing.T) *State {
	t.Helper()
	st := mintState(t)
	st.ImageRegistry, st.ImageVersion = DefaultImageRegistry, "v0.0.0-test"
	st.Values["ingressHost"] = "localhost"
	st.Values["secretsRootKey"] = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	st.Values["serviceAuthSecret"] = "service-auth-secret-value"
	st.Values["natsCalloutIssuerSeed"] = "SAissuerseed"
	st.Values["natsCalloutIssuerPublic"] = "AISSUERPUBLIC"
	st.Values["natsServicePassword"] = "nats-service-password-value"
	return st
}

// withBrokerAuth gives raw chart values a broker that authenticates (area logins on), as every
// dcctl-built instance's does, unless they already state one: the chart refuses an area-bound
// area (automation, which profile full ships) onto a broker that does not.
func withBrokerAuth(vals map[string]interface{}) map[string]interface{} {
	inst, _ := vals["instance"].(map[string]interface{})
	if inst == nil {
		inst = map[string]interface{}{}
		vals["instance"] = inst
	}
	cfg, _ := inst["config"].(map[string]interface{})
	if cfg == nil {
		cfg = map[string]interface{}{}
		inst["config"] = cfg
	}
	infra, _ := cfg["infrastructure"].(map[string]interface{})
	if infra == nil {
		infra = map[string]interface{}{}
		cfg["infrastructure"] = infra
	}
	nats, _ := infra["nats"].(map[string]interface{})
	if nats == nil {
		nats = map[string]interface{}{}
		infra["nats"] = nats
	}
	if _, ok := nats["auth"]; !ok {
		nats["auth"] = map[string]interface{}{"areaLogins": true}
	}
	return vals
}

// renderChartDocsE is renderChartDocs that returns the render error rather than failing.
func renderChartDocsE(t *testing.T, ch *chart.Chart, vals map[string]interface{}) ([]map[string]interface{}, error) {
	t.Helper()
	inst := action.NewInstall(&action.Configuration{})
	inst.ReleaseName = "dc-acme"
	inst.Namespace = "default"
	inst.DryRun = true
	inst.ClientOnly = true
	inst.APIVersions = []string{"monitoring.coreos.com/v1"}
	rel, err := inst.RunWithContext(t.Context(), ch, vals)
	if err != nil {
		return nil, err
	}
	var out []map[string]interface{}
	for _, doc := range splitManifests(rel.Manifest) {
		m := map[string]interface{}{}
		if err := yaml.Unmarshal([]byte(doc), &m); err != nil || len(m) == 0 {
			continue
		}
		out = append(out, m)
	}
	return out, nil
}

// setValue sets a dotted path in a values table, creating tables on the way.
func setValue(vals map[string]interface{}, path string, v interface{}) {
	keys := strings.Split(path, ".")
	m := vals
	for _, k := range keys[:len(keys)-1] {
		next, ok := m[k].(map[string]interface{})
		if !ok {
			next = map[string]interface{}{}
			m[k] = next
		}
		m = next
	}
	m[keys[len(keys)-1]] = v
}

// parityChart is the shipped chart plus one template that renders, for automation, the instance
// document, both reductions, both Secret names and the checksum, so a test can hold them to Go.
func parityChart(t *testing.T) *chart.Chart {
	t.Helper()
	ch := shippedChart(t)
	ch.Templates = append(ch.Templates, &chart.File{Name: "templates/zz-area-parity.yaml", Data: []byte(`apiVersion: v1
kind: ConfigMap
metadata:
  name: zz-area-parity
data:
  instance: {{ include "devicechain.instanceConfig" . | quote }}
  runtime: {{ include "devicechain.areaDocument" (dict "root" . "area" "automation" "purpose" "runtime") | quote }}
  migrate: {{ include "devicechain.areaDocument" (dict "root" . "area" "automation" "purpose" "migrate") | quote }}
  runtimeName: {{ include "devicechain.areaConfigSecret" (dict "root" . "area" "automation" "purpose" "runtime") | quote }}
  migrateName: {{ include "devicechain.areaConfigSecret" (dict "root" . "area" "automation" "purpose" "migrate") | quote }}
  dmMigrate: {{ include "devicechain.areaDocument" (dict "root" . "area" "device-management" "purpose" "migrate") | quote }}
  dmMigrateName: {{ include "devicechain.areaConfigSecret" (dict "root" . "area" "device-management" "purpose" "migrate") | quote }}
  migrateOnly: {{ include "devicechain.migrateDocumentAreas" . | quote }}
  checksum: {{ include "devicechain.areaConfigChecksum" (dict "root" . "area" "automation") | quote }}
`)})
	return ch
}

func parityData(t *testing.T, docs []map[string]interface{}) map[string]string {
	t.Helper()
	for _, d := range docs {
		if d["kind"] == "ConfigMap" && d["metadata"].(map[string]interface{})["name"] == "zz-area-parity" {
			out := map[string]string{}
			for k, v := range d["data"].(map[string]interface{}) {
				out[k] = v.(string)
			}
			return out
		}
	}
	t.Fatal("the parity template did not render")
	return nil
}

// The chart's allow-lists are the Go reducer's emit lists, line for line.
func TestTheChartsAreaDocumentPathsAreTheReducers(t *testing.T) {
	var helpers string
	for _, f := range shippedChart(t).Templates {
		if f.Name == "templates/_helpers.tpl" {
			helpers = string(f.Data)
		}
	}
	start := strings.Index(helpers, `{{- define "devicechain.areaDocumentPaths" -}}`)
	if start < 0 {
		t.Fatal("devicechain.areaDocumentPaths is not defined")
	}
	body := helpers[start:]
	body = body[:strings.Index(body, "{{- else -}}")]
	section := func(purpose string) []string {
		marker := fmt.Sprintf(`eq . %q -}}`, purpose)
		i := strings.Index(body, marker)
		if i < 0 {
			t.Fatalf("no %s branch", purpose)
		}
		rest := body[i+len(marker):]
		if j := strings.Index(rest, "{{"); j >= 0 {
			rest = rest[:j]
		}
		return strings.Fields(rest)
	}
	for _, purpose := range []config.Purpose{config.PurposeRuntime, config.PurposeMigrate} {
		emit, _, err := config.AreaDocumentPaths(purpose)
		if err != nil {
			t.Fatal(err)
		}
		if got := section(string(purpose)); !slices.Equal(got, emit) {
			t.Errorf("%s: the chart lists\n%v\nthe reducer emits\n%v", purpose, got, emit)
		}
	}
}

// The chart's inline reduction is the Go reducer's output byte for byte, for both purposes, on the
// profiles that deploy automation and on a document that populates every allowed leaf (shards
// included), and the names and the checksum agree with dcctl's.
func TestTheChartsAreaDocumentIsTheReducersByteForByte(t *testing.T) {
	cases := map[string]func(st *State) map[string]interface{}{
		"profile full": func(st *State) map[string]interface{} { return helmValues(st) },
		"profile default plus automation": func(st *State) map[string]interface{} {
			st.Profile = "default"
			areas, err := ResolveEnabledAreas("default", []string{"automation"})
			if err != nil {
				t.Fatal(err)
			}
			st.EnabledAreas = areas
			return helmValues(st)
		},
		"compact full": func(st *State) map[string]interface{} {
			st.Compact = true
			return helmValues(st)
		},
		"every allowed leaf populated": func(st *State) map[string]interface{} {
			vals := helmValues(st)
			c := "instance.config."
			setValue(vals, c+"infrastructure.tracing", map[string]interface{}{
				"enabled": true, "endpoint": "otel-collector.monitoring:4317", "insecure": true,
				"protocol": "grpc", "samplingRatio": 0.25,
			})
			setValue(vals, c+"infrastructure.http.trustedProxies", []interface{}{"10.0.0.0/8", "192.168.1.1/32"})
			setValue(vals, c+"infrastructure.logging.level", "debug")
			setValue(vals, c+"infrastructure.nats.tls", map[string]interface{}{"enabled": true, "ca": "-----BEGIN CERTIFICATE-----\nMIIB<x>&\n-----END CERTIFICATE-----\n"})
			setValue(vals, c+"infrastructure.tokenAudience.enforcement", "enforce")
			setValue(vals, c+"persistence.rdb.configuration.sslMode", "require")
			setValue(vals, c+"persistence.rdb.configuration.shards", []interface{}{
				map[string]interface{}{"group": 1, "hostname": "pg-1", "port": 5433, "username": "u1", "password": "p1", "sslMode": "require"},
			})
			return vals
		},
	}
	for name, mk := range cases {
		t.Run(name, func(t *testing.T) {
			st := boundState(t)
			vals := mk(st)
			data := parityData(t, renderChartDocs(t, parityChart(t), vals))
			doc := []byte(data["instance"])
			for purpose, key := range map[config.Purpose]string{config.PurposeRuntime: "runtime", config.PurposeMigrate: "migrate"} {
				want, err := config.AreaDocument(doc, "automation", purpose)
				if err != nil {
					t.Fatalf("%s: %v", purpose, err)
				}
				if data[key] != string(want) {
					t.Errorf("%s: the chart wrote\n%s\nthe reducer\n%s", purpose, data[key], want)
				}
			}
			dm, err := config.AreaDocument(doc, "device-management", config.PurposeMigrate)
			if err != nil {
				t.Fatal(err)
			}
			if data["dmMigrate"] != string(dm) || data["dmMigrateName"] != areaConfigSecretName("acme", "device-management", config.PurposeMigrate) {
				t.Errorf("device-management migrate: the chart wrote %s as %s, the reducer %s", data["dmMigrate"], data["dmMigrateName"], dm)
			}
			if got := strings.Join(config.MigrateDocumentAreas(), ","); data["migrateOnly"] != got {
				t.Errorf("the chart's migrate-only areas are %q, config.MigrateDocumentAreas %q", data["migrateOnly"], got)
			}
			if data["runtimeName"] != areaConfigSecretName("acme", "automation", config.PurposeRuntime) ||
				data["migrateName"] != areaConfigSecretName("acme", "automation", config.PurposeMigrate) {
				t.Errorf("names: chart %s / %s", data["runtimeName"], data["migrateName"])
			}
			if want := fmt.Sprintf("%x", sha256.Sum256([]byte(data["runtime"]))); data["checksum"] != want {
				t.Errorf("checksum %s, want the runtime document's %s", data["checksum"], want)
			}
		})
	}
}

// Both reducers refuse, rather than drop, a key that matches an allowed one only when case is
// ignored, and an object where a leaf is expected.
func TestBothReducersRefuseWhatTheOtherRefuses(t *testing.T) {
	for name, mutate := range map[string]func(vals map[string]interface{}){
		"a case variant of an allowed key": func(vals map[string]interface{}) {
			setValue(vals, "instance.config.infrastructure.Logging", map[string]interface{}{"level": "debug"})
		},
		"an object at a leaf": func(vals map[string]interface{}) {
			setValue(vals, "instance.config.infrastructure.logging.level", map[string]interface{}{"nested": "x"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			vals := helmValues(boundState(t))
			mutate(vals)
			if _, err := renderChartDocsE(t, shippedChart(t), vals); err == nil {
				t.Error("the chart rendered a reduction")
			}
			// The control: the same document, composed without the chart's reducer, is refused by Go.
			ch := shippedChart(t)
			ch.Templates = append(ch.Templates, &chart.File{Name: "templates/zz-doc.yaml", Data: []byte(`apiVersion: v1
kind: ConfigMap
metadata:
  name: zz-doc
data:
  instance: {{ include "devicechain.instanceConfig" . | quote }}
`)})
			// Render only the instance document: switch automation off so the chart's reducer does not run.
			off := copyValues(vals)
			off["profile"] = "default"
			for _, d := range renderChartDocs(t, ch, off) {
				if d["kind"] == "ConfigMap" && d["metadata"].(map[string]interface{})["name"] == "zz-doc" {
					doc := d["data"].(map[string]interface{})["instance"].(string)
					if _, err := config.AreaDocument([]byte(doc), "automation", config.PurposeRuntime); err == nil {
						t.Error("the Go reducer accepted it")
					}
					return
				}
			}
			t.Fatal("the instance document did not render")
		})
	}
}

// The prepared set is the instance document and automation's two reductions, in that order, each
// equal to the reducer's output, with the runtime checksum of the runtime bytes. A profile without
// automation prepares the instance document alone.
func TestPrepareInstanceConfigSecretsDerivesBothDocuments(t *testing.T) {
	st := boundState(t)
	_, doc, err := releaseValues(t.Context(), shippedChart(t), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	set, err := prepareInstanceConfigSecrets(st, doc)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range set.Secrets {
		names = append(names, s.Name)
		if s.Annotations["helm.sh/resource-policy"] != "keep" {
			t.Errorf("%s has no keep policy", s.Name)
		}
	}
	want := []string{"dci-acme-config", "dci-acme-config-automation", "dci-acme-config-automation-migrate",
		"dci-acme-config-device-management-migrate"}
	if !slices.Equal(names, want) {
		t.Fatalf("names %v, want %v", names, want)
	}
	runtime, _ := config.AreaDocument(doc, "automation", config.PurposeRuntime)
	migrate, _ := config.AreaDocument(doc, "automation", config.PurposeMigrate)
	if set.Secrets[0].Data["instance"] != string(doc) || set.Secrets[1].Data["instance"] != string(runtime) ||
		set.Secrets[2].Data["instance"] != string(migrate) {
		t.Error("a Secret does not carry its document")
	}
	sharedRuntime := set.Secrets[0].Data["instance-runtime"]
	if sharedRuntime == "" || strings.Contains(sharedRuntime, st.Values["secretsRootKey"]) || !strings.Contains(sharedRuntime, "rdb-instance-pw") {
		t.Error("the shared runtime document must keep the DB credentials and omit the root key")
	}
	if set.RuntimeChecksums["automation"] != fmt.Sprintf("%x", sha256.Sum256(runtime)) {
		t.Error("the checksum is not the runtime document's")
	}
	// The runtime document carries none of the instance's shared credentials; the instance one does.
	for _, secret := range []string{"service-auth-secret-value", st.Values["secretsRootKey"], "rdb-instance-pw", "nats-service-password-value"} {
		if !strings.Contains(string(doc), secret) {
			t.Fatalf("the control failed: the instance document lacks %q", secret)
		}
		if strings.Contains(string(runtime), secret) {
			t.Errorf("the runtime document carries %q", secret)
		}
	}
	if !strings.Contains(string(migrate), "rdb-instance-pw") {
		t.Error("the migrate document lost the database credential")
	}
	// device-management's replacement preflight gets the same database-only document, and its
	// digest, though its serving pods mount the instance runtime document.
	if set.Secrets[3].Data["instance"] != string(migrate) ||
		set.MigrateChecksums["device-management"] != fmt.Sprintf("%x", sha256.Sum256(migrate)) {
		t.Error("device-management's migrate document is not the database configuration alone, with its digest")
	}
	if _, ok := set.RuntimeChecksums["device-management"]; ok {
		t.Error("device-management was given a runtime document")
	}

	st.Profile = "default"
	_, doc, err = releaseValues(t.Context(), shippedChart(t), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	if set, err = prepareInstanceConfigSecrets(st, doc); err != nil || len(set.Secrets) != 2 || len(set.RuntimeChecksums) != 0 ||
		set.Secrets[1].Name != "dci-acme-config-device-management-migrate" {
		t.Fatalf("profile default: %d Secrets, %v, %v", len(set.Secrets), set.RuntimeChecksums, err)
	}
}

// Each way a derived document can be unacceptable refuses the preparation, which is before any
// write: a reduction the reducer refuses, a runtime document that would not load, and a checker
// answering refused paths with a nil error.
func TestPrepareInstanceConfigSecretsRefuses(t *testing.T) {
	st := boundState(t)
	_, doc, err := releaseValues(t.Context(), shippedChart(t), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]interface{}
	if err := json.Unmarshal(doc, &m); err != nil {
		t.Fatal(err)
	}
	infra := m["infrastructure"].(map[string]interface{})

	t.Run("a case variant", func(t *testing.T) {
		bad := maps.Clone(m)
		bad["Persistence"] = bad["persistence"]
		b, _ := json.Marshal(bad)
		if _, err := prepareInstanceConfigSecrets(st, b); err == nil {
			t.Fatal("prepared")
		}
	})
	t.Run("a runtime document that would not load", func(t *testing.T) {
		bad := maps.Clone(m)
		in := maps.Clone(infra)
		delete(in, "nats")
		bad["infrastructure"] = in
		b, _ := json.Marshal(bad)
		if _, err := prepareInstanceConfigSecrets(st, b); err == nil || !strings.Contains(err.Error(), "would not load") {
			t.Fatalf("prepared: %v", err)
		}
	})
	// The migrate document is load-checked the way the migration Job loads it: one that names no
	// relational store would leave the Job nothing to migrate with, so nothing is written.
	t.Run("a migrate document that would not load", func(t *testing.T) {
		bad := maps.Clone(m)
		p := maps.Clone(bad["persistence"].(map[string]interface{}))
		rdb := maps.Clone(p["rdb"].(map[string]interface{}))
		delete(rdb, "configuration")
		p["rdb"] = rdb
		bad["persistence"] = p
		b, _ := json.Marshal(bad)
		if _, err := prepareInstanceConfigSecrets(st, b); err == nil || !strings.Contains(err.Error(), "migrate configuration document for area automation would not load") {
			t.Fatalf("prepared: %v", err)
		}
	})
	t.Run("refused paths with a nil error", func(t *testing.T) {
		orig := checkAreaDocument
		t.Cleanup(func() { checkAreaDocument = orig })
		checkAreaDocument = func([]byte, string, config.Purpose) ([]string, error) {
			return []string{"infrastructure.serviceAuth.secret"}, nil
		}
		if _, err := prepareInstanceConfigSecrets(st, doc); err == nil || !strings.Contains(err.Error(), "infrastructure.serviceAuth.secret") {
			t.Fatalf("prepared: %v", err)
		}
	})
	t.Run("the control", func(t *testing.T) {
		if _, err := prepareInstanceConfigSecrets(st, doc); err != nil {
			t.Fatal(err)
		}
	})
}

// The runtime checksum moves with what the runtime document carries and only with that: a broker
// CA change rolls automation, while the database owner's password, the shared service secret and
// the root key, which only the instance document carries, roll every other area and not it.
func TestTheAreaChecksumFollowsTheRuntimeBytesOnly(t *testing.T) {
	sums := func(t *testing.T, mutate func(st *State)) (instance, area string) {
		t.Helper()
		st := boundState(t)
		st.Values["natsTlsEnabled"] = "true"
		st.Values["natsCA"] = "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n"
		mutate(st)
		vals, _, err := releaseValues(t.Context(), shippedChart(t), st, nil)
		if err != nil {
			t.Fatal(err)
		}
		inst := vals["instance"].(map[string]interface{})
		return inst["existingSecretChecksum"].(string), inst["areaConfigChecksums"].(map[string]interface{})["automation"].(string)
	}
	baseInstance, baseArea := sums(t, func(*State) {})
	for name, tc := range map[string]struct {
		mutate     func(st *State)
		rollsArea  bool
		rollsOther bool
	}{
		"broker CA": {func(st *State) {
			st.Values["natsCA"] = "-----BEGIN CERTIFICATE-----\nBBBB\n-----END CERTIFICATE-----\n"
		}, true, true},
		"database owner password": {func(st *State) { st.Credentials.RDBInstancePassword = "rotated" }, false, true},
		"shared service secret":   {func(st *State) { st.Values["serviceAuthSecret"] = "rotated-service-secret" }, false, true},
		"root key":                {func(st *State) { st.Values["secretsRootKey"] = "ZmVkY2JhOTg3NjU0MzIxMGZlZGNiYTk4NzY1NDMyMTA=" }, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			instance, area := sums(t, tc.mutate)
			if (instance != baseInstance) != tc.rollsOther {
				t.Errorf("the instance checksum moved: %v, want %v", instance != baseInstance, tc.rollsOther)
			}
			if (area != baseArea) != tc.rollsArea {
				t.Errorf("automation's checksum moved: %v, want %v", area != baseArea, tc.rollsArea)
			}
		})
	}
}

// A Secret under an area document's name that dcctl did not write for this instance (no stamp, or
// a previous generation's) is refused before anything is written; the chart's own for this release
// and dcctl's own are not.
func TestAForeignAreaConfigSecretIsRefusedBeforeAnyWrite(t *testing.T) {
	ctx := context.Background()
	st := boundState(t)
	_, doc, err := releaseValues(t.Context(), shippedChart(t), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	set, err := prepareInstanceConfigSecrets(st, doc)
	if err != nil {
		t.Fatal(err)
	}
	ns := InstanceNamespace(st.Instance)
	previous := instanceOwner(st.Instance, "99999999-9999-9999-9999-999999999999")
	current := instanceOwner(st.Instance, st.InstanceUID)
	for name, tc := range map[string]struct {
		secret  func(s *corev1.Secret)
		refused bool
	}{
		"somebody else's":         {func(*corev1.Secret) {}, true},
		"a previous generation's": {func(s *corev1.Secret) { setAnnotations(s, previous, "2026-01-01T00:00:00Z") }, true},
		"this instance's":         {func(s *corev1.Secret) { setAnnotations(s, current, "2026-01-01T00:00:00Z") }, false},
		"the chart's, for this release": {func(s *corev1.Secret) {
			s.Labels = map[string]string{helmManagedByLabel: helmManagedByValue}
			s.Annotations = map[string]string{helmReleaseNameAnno: "dc-acme", helmReleaseNamespaceAnno: ns}
		}, false},
	} {
		for _, purpose := range []config.Purpose{config.PurposeRuntime, config.PurposeMigrate} {
			t.Run(name+"/"+string(purpose), func(t *testing.T) {
				existing := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
					Name: areaConfigSecretName(st.Instance, "automation", purpose), Namespace: ns,
				}, Data: map[string][]byte{"instance": []byte("{}")}}
				tc.secret(existing)
				c := fake.NewSimpleClientset(existing)
				err := refuseForeignAreaConfigSecrets(ctx, c, st, set, "dc-acme", ns)
				if tc.refused != (err != nil) {
					t.Fatalf("refused = %v (%v), want %v", err != nil, err, tc.refused)
				}
				if tc.refused {
					// Nothing was written: the instance Secret was never created.
					if _, err := c.CoreV1().Secrets(ns).Get(ctx, instanceConfigSecretName(st.Instance), metav1.GetOptions{}); err == nil {
						t.Error("the instance Secret was written")
					}
					return
				}
				for _, s := range set.Secrets {
					if err := adoptChartWrittenSecret(ctx, c, s.Name, st.Instance, st.InstanceUID, "dc-acme", ns); err != nil {
						t.Fatal(err)
					}
				}
				if err := writeInstanceConfigSecrets(ctx, c, st, set); err != nil {
					t.Fatalf("writing after the check passed: %v", err)
				}
				for _, s := range set.Secrets {
					got, err := c.CoreV1().Secrets(ns).Get(ctx, s.Name, metav1.GetOptions{})
					if err != nil {
						t.Fatal(err)
					}
					if got.StringData["instance"] != s.Data["instance"] && string(got.Data["instance"]) != s.Data["instance"] {
						t.Errorf("%s does not hold its document", s.Name)
					}
				}
			})
		}
	}
}

// An area-bound area is refused onto a broker without authentication, by dcctl and in the tofu
// variable that arms the instance root's precondition; a profile without one is not.
func TestAreaBoundIsRefusedWithoutBrokerAuth(t *testing.T) {
	st := boundState(t)
	if err := refuseAreaBoundWithoutBrokerAuth(st); err != nil {
		t.Fatalf("refused with broker auth: %v", err)
	}
	if got := tofuAreaBoundVar(st); got != `area_bound_areas_enabled=["automation"]` {
		t.Errorf("tofu var %q", got)
	}
	st.Values["natsCalloutIssuerPublic"] = ""
	if err := refuseAreaBoundWithoutBrokerAuth(st); err == nil || !strings.Contains(err.Error(), "automation") {
		t.Fatalf("not refused: %v", err)
	}
	st.Profile = "default"
	if err := refuseAreaBoundWithoutBrokerAuth(st); err != nil {
		t.Errorf("profile default refused: %v", err)
	}
	if got := tofuAreaBoundVar(st); got != "" {
		t.Errorf("profile default tofu var %q", got)
	}
	st.Profile = "no-such-profile"
	if got := tofuAreaBoundVar(st); got != `area_bound_areas_enabled=["automation"]` {
		t.Errorf("an unresolvable area set must still arm the precondition: %q", got)
	}
}

// What the chart demands before an area-bound area renders, on both config paths.
func TestTheChartGuardsTheAreaBoundSource(t *testing.T) {
	ok := func(t *testing.T, vals map[string]interface{}) {
		t.Helper()
		if _, err := renderChartDocsE(t, shippedChart(t), vals); err != nil {
			t.Fatalf("refused: %v", err)
		}
	}
	refused := func(t *testing.T, vals map[string]interface{}, want string) {
		t.Helper()
		_, err := renderChartDocsE(t, shippedChart(t), vals)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("got %v, want a refusal naming %q", err, want)
		}
		if strings.Contains(err.Error(), "ADR") {
			t.Errorf("the message cites a decision record: %v", err)
		}
	}
	existing := func(t *testing.T) map[string]interface{} {
		vals, _, err := releaseValues(t.Context(), shippedChart(t), boundState(t), nil)
		if err != nil {
			t.Fatal(err)
		}
		return vals
	}
	t.Run("existingSecret, with dcctl's checksum", func(t *testing.T) { ok(t, existing(t)) })
	t.Run("existingSecret without a checksum", func(t *testing.T) {
		vals := existing(t)
		delete(vals["instance"].(map[string]interface{}), "areaConfigChecksums")
		refused(t, vals, "instance.areaConfigChecksums.automation must be set too")
	})
	t.Run("existingSecret with a malformed checksum", func(t *testing.T) {
		vals := existing(t)
		vals["instance"].(map[string]interface{})["areaConfigChecksums"] = map[string]interface{}{"automation": "abc\nevil: 1"}
		// The schema refuses it first; the chart's own check is the layer a skipped schema leaves.
		refused(t, vals, "automation")
	})
	t.Run("inline, broker auth off", func(t *testing.T) {
		st := boundState(t)
		delete(st.Values, "natsCalloutIssuerSeed")
		refused(t, helmValues(st), "configures no broker authentication")
	})
	t.Run("inline, area logins only", func(t *testing.T) {
		st := boundState(t)
		delete(st.Values, "natsCalloutIssuerSeed")
		vals := helmValues(st)
		setValue(vals, "instance.config.infrastructure.nats.auth", map[string]interface{}{"areaLogins": true})
		ok(t, vals)
	})
	t.Run("inline, callout only", func(t *testing.T) { ok(t, helmValues(boundState(t))) })
	t.Run("inline, broker auth off, automation not deployed", func(t *testing.T) {
		st := boundState(t)
		delete(st.Values, "natsCalloutIssuerSeed")
		st.Profile = "default"
		ok(t, helmValues(st))
	})
	t.Run("extraEnv with a secretKeyRef", func(t *testing.T) {
		vals := helmValues(boundState(t))
		setValue(vals, "functionalAreas.automation.extraEnv", []interface{}{map[string]interface{}{
			"name": "STOLEN", "valueFrom": map[string]interface{}{"secretKeyRef": map[string]interface{}{"name": "dci-acme-config", "key": "instance"}},
		}})
		refused(t, vals, "functionalAreas.automation.extraEnv")
	})
	t.Run("extraEnv with a literal", func(t *testing.T) {
		vals := helmValues(boundState(t))
		setValue(vals, "functionalAreas.automation.extraEnv", []interface{}{map[string]interface{}{"name": "PLAIN", "value": "x"}})
		ok(t, vals)
	})
	t.Run("the object store mounted into automation", func(t *testing.T) {
		vals := helmValues(boundState(t))
		setValue(vals, "blobStorage.mountAreas", []interface{}{"user-management", "automation"})
		refused(t, vals, "mountAreas")
	})
}

// 🔴 NO extraEnv ENTRY MAY SET A DC_RDB_ VARIABLE, in any area, whether a literal or a valueFrom.
// Those variables are the chart's contract with the service: an area with a database login of its
// own reads its login from them, projected from its own Secret, and a duplicate name later in the
// list wins in Kubernetes, so an extraEnv entry would replace the login the chart projects (with the
// instance's, say). The positive controls: a name that only contains the prefix, and a plain literal,
// still render.
func TestNoExtraEnvSetsADatabaseLoginVariable(t *testing.T) {
	render := func(t *testing.T, area, name string) error {
		t.Helper()
		vals := helmValues(boundState(t))
		setValue(vals, "functionalAreas."+area+".extraEnv", []interface{}{map[string]interface{}{"name": name, "value": "acme"}})
		_, err := renderChartDocsE(t, shippedChart(t), vals)
		return err
	}
	for _, c := range []struct{ area, name string }{
		{"automation", "DC_RDB_USER"},
		{"automation", "DC_RDB_PASSWORD"},
		{"automation", "DC_RDB_SOMETHING_LATER"},
		{"device-state", "DC_RDB_PASSWORD"},
	} {
		t.Run(c.area+" "+c.name, func(t *testing.T) {
			err := render(t, c.area, c.name)
			want := "functionalAreas." + c.area + ".extraEnv"
			if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), c.name) {
				t.Fatalf("got %v, want a refusal naming %s and %s", err, want, c.name)
			}
			if strings.Contains(err.Error(), "ADR") {
				t.Errorf("the message cites a decision record: %v", err)
			}
		})
	}
	for _, name := range []string{"MY_DC_RDB_USER", "DC_RDBX", "PLAIN"} {
		t.Run("control "+name, func(t *testing.T) {
			if err := render(t, "automation", name); err != nil {
				t.Fatalf("refused: %v", err)
			}
		})
	}
}

// A values file from v1.18 may give command-delivery an extraEnv entry under a name the chart now
// sets. The upgrade must render, once, with the chart's value, and keep the other entries. In
// another area the same names mean nothing to the chart and pass through.
func TestCommandDeliveryBootIdentityWinsOverExtraEnv(t *testing.T) {
	const planted = "legacy"
	owned := []string{"DC_POD_NAME", "DC_NODE_NAME", "DC_COMMAND_RELEASE"}
	entries := func() []interface{} {
		out := []interface{}{map[string]interface{}{"name": "PLAIN", "value": planted}}
		for _, name := range owned {
			out = append(out, map[string]interface{}{"name": name, "value": planted})
		}
		return out
	}
	vals := helmValues(boundState(t))
	setValue(vals, "functionalAreas.command-delivery.extraEnv", entries())
	setValue(vals, "functionalAreas.device-state.extraEnv", entries())
	docs, err := renderChartDocsE(t, shippedChart(t), vals)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]map[string][]interface{}{}
	for _, d := range docs {
		if d["kind"] != "Deployment" || !mountsInstanceConfig(d) {
			continue
		}
		spec := d["spec"].(map[string]interface{})["template"].(map[string]interface{})["spec"].(map[string]interface{})
		c := spec["containers"].([]interface{})[0].(map[string]interface{})
		env := map[string][]interface{}{}
		for _, e := range c["env"].([]interface{}) {
			entry := e.(map[string]interface{})
			name := entry["name"].(string)
			env[name] = append(env[name], entry["value"])
		}
		got[c["name"].(string)] = env
	}
	cd, other := got["command-delivery"], got["device-state"]
	if len(cd) == 0 || len(other) == 0 {
		t.Fatal("an area did not render, so this test read nothing")
	}
	for _, name := range owned {
		if len(cd[name]) != 1 || cd[name][0] == planted {
			t.Errorf("command-delivery %s = %v, want the chart's value alone", name, cd[name])
		}
		if len(other[name]) != 1 || other[name][0] != planted {
			t.Errorf("device-state %s = %v, want the operator's value", name, other[name])
		}
	}
	if len(cd["PLAIN"]) != 1 || cd["PLAIN"][0] != planted {
		t.Errorf("command-delivery PLAIN = %v, want it passed through", cd["PLAIN"])
	}
}

// mountsInstanceConfig reports whether a Deployment is an area's: it mounts the instance-config
// volume (the frontend does not).
func mountsInstanceConfig(d map[string]interface{}) bool {
	spec := d["spec"].(map[string]interface{})["template"].(map[string]interface{})["spec"].(map[string]interface{})
	vols, _ := spec["volumes"].([]interface{})
	for _, v := range vols {
		if v.(map[string]interface{})["name"] == "instance-config" {
			return true
		}
	}
	return false
}

// secretRefs is every Secret and ConfigMap a pod template names: volumes, env, envFrom.
func secretRefs(t *testing.T, d map[string]interface{}) (secrets, configMaps []string) {
	t.Helper()
	spec := d["spec"].(map[string]interface{})["template"].(map[string]interface{})["spec"].(map[string]interface{})
	for _, v := range spec["volumes"].([]interface{}) {
		vm := v.(map[string]interface{})
		if s, ok := vm["secret"].(map[string]interface{}); ok {
			secrets = append(secrets, s["secretName"].(string))
		}
		if c, ok := vm["configMap"].(map[string]interface{}); ok {
			configMaps = append(configMaps, c["name"].(string))
		}
		if p, ok := vm["projected"]; ok {
			t.Fatalf("a projected volume %v: extend this test", p)
		}
		for _, kind := range []string{"persistentVolumeClaim", "csi", "hostPath", "nfs"} {
			if _, ok := vm[kind]; ok {
				secrets = append(secrets, kind+":"+vm["name"].(string))
			}
		}
	}
	for _, key := range []string{"containers", "initContainers"} {
		cs, _ := spec[key].([]interface{})
		for _, c := range cs {
			cm := c.(map[string]interface{})
			if ef, ok := cm["envFrom"]; ok {
				t.Fatalf("envFrom %v: extend this test", ef)
			}
			env, _ := cm["env"].([]interface{})
			for _, e := range env {
				vf, _ := e.(map[string]interface{})["valueFrom"].(map[string]interface{})
				if r, ok := vf["secretKeyRef"].(map[string]interface{}); ok {
					secrets = append(secrets, r["name"].(string))
				}
				if r, ok := vf["configMapKeyRef"].(map[string]interface{}); ok {
					configMaps = append(configMaps, r["name"].(string))
				}
			}
		}
	}
	slices.Sort(secrets)
	slices.Sort(configMaps)
	return slices.Compact(secrets), slices.Compact(configMaps)
}

// On both config paths automation references its runtime document, mint credential, database
// login, cursor Secret and microservice ConfigMap. Every other area mounts the instance document.
func TestTheAreaBoundPodsMountClosure(t *testing.T) {
	for name, vals := range map[string]func(t *testing.T) map[string]interface{}{
		"inline": func(t *testing.T) map[string]interface{} { return helmValues(boundState(t)) },
		"existingSecret (dcctl)": func(t *testing.T) map[string]interface{} {
			vals, _, err := releaseValues(t.Context(), shippedChart(t), boundState(t), nil)
			if err != nil {
				t.Fatal(err)
			}
			return vals
		},
	} {
		t.Run(name, func(t *testing.T) {
			v := vals(t)
			docs := renderChartDocs(t, shippedChart(t), v)
			migrate := areaConfigSecretName("acme", "automation", config.PurposeMigrate)
			cursor := intentEventKeysSecretName("acme")
			seen := false
			// Inline, the chart renders the Secret the pod mounts, holding the reduction of the instance
			// Secret's document; under existingSecret it renders neither (dcctl writes both).
			rendered := map[string]string{}
			for _, d := range docs {
				if d["kind"] == "Secret" {
					name := d["metadata"].(map[string]interface{})["name"].(string)
					sd, _ := d["stringData"].(map[string]interface{})
					if _, containsKey := sd[intentEventKeysEntry]; containsKey || name == cursor {
						t.Errorf("the chart rendered a cursor key Secret or entry in %s", name)
					}
					doc, _ := sd["instance"].(string)
					rendered[name] = doc
				}
			}
			if external, _ := v["instance"].(map[string]interface{})["existingSecret"].(string); external != "" {
				if _, ok := rendered["dci-acme-config-automation"]; ok {
					t.Error("the chart rendered the area's Secret under existingSecret")
				}
			} else {
				want, err := config.AreaDocument([]byte(rendered["dci-acme-config"]), "automation", config.PurposeRuntime)
				if err != nil {
					t.Fatal(err)
				}
				if rendered["dci-acme-config-automation"] != string(want) {
					t.Errorf("the rendered area Secret holds %q, want the reduction of the instance document", rendered["dci-acme-config-automation"])
				}
			}
			for _, d := range docs {
				b, _ := json.Marshal(d)
				if strings.Contains(string(b), `"`+migrate+`"`) {
					t.Errorf("%s %v names the migrate document", d["kind"], d["metadata"].(map[string]interface{})["name"])
				}
				if d["kind"] != "Deployment" || !mountsInstanceConfig(d) {
					continue
				}
				area := d["metadata"].(map[string]interface{})["name"].(string)
				secrets, cms := secretRefs(t, d)
				if area != "automation" {
					if !slices.Contains(secrets, "dci-acme-config") {
						t.Errorf("%s does not mount the instance document", area)
					}
					if slices.Contains(secrets, cursor) {
						t.Errorf("%s mounts automation's cursor Secret", area)
					}
					continue
				}
				seen = true
				want := []string{"dci-acme-config-automation", "dci-acme-mint-automation", areaDatabaseSecretName("acme", "automation"), cursor}
				slices.Sort(want)
				if !slices.Equal(secrets, want) {
					t.Errorf("automation references Secrets %v, want exactly %v", secrets, want)
				}
				if !slices.Equal(cms, []string{"dct-acme-config"}) {
					t.Errorf("automation references ConfigMaps %v", cms)
				}
				var deploy appsv1.Deployment
				if err := json.Unmarshal(b, &deploy); err != nil {
					t.Fatal(err)
				}
				pod := deploy.Spec.Template.Spec
				if !slices.ContainsFunc(pod.Volumes, func(v corev1.Volume) bool {
					return v.Name == "intent-event-keys" && v.Secret != nil && v.Secret.SecretName == cursor &&
						v.Secret.Optional != nil && *v.Secret.Optional && len(v.Secret.Items) == 1 &&
						v.Secret.Items[0].Key == intentEventKeysEntry && v.Secret.Items[0].Path == intentEventKeysEntry
				}) {
					t.Error("automation needs an optional volume scoped to the cursor key")
				}
				if !slices.ContainsFunc(pod.Containers[0].VolumeMounts, func(m corev1.VolumeMount) bool {
					return m.Name == "intent-event-keys" && m.MountPath == "/etc/dci-intent-events" && m.ReadOnly
				}) {
					t.Error("automation needs a separate read-only mount for cursor keys")
				}
			}
			if !seen {
				t.Fatal("the control failed: automation did not render")
			}
		})
	}
}

// With no area-bound area deployed nothing new renders: no area document Secret, no area egress
// policy, and every Deployment mounts the instance document and rolls on its checksum.
func TestNoAreaBoundAreaRendersAsBefore(t *testing.T) {
	for _, profile := range []string{"default", "telemetry", "ingest-only"} {
		t.Run(profile, func(t *testing.T) {
			st := boundState(t)
			st.Profile = profile
			vals, doc, err := releaseValues(t.Context(), shippedChart(t), st, nil)
			if err != nil {
				t.Fatal(err)
			}
			runtime, err := instanceRuntimeDocument(doc)
			if err != nil {
				t.Fatal(err)
			}
			if _, set := vals["instance"].(map[string]interface{})["areaConfigChecksums"]; set {
				t.Error("areaConfigChecksums is set")
			}
			// Only device-management's, for its replacement preflight, which every profile runs.
			if sums, _ := vals["instance"].(map[string]interface{})["areaMigrateConfigChecksums"].(map[string]interface{}); len(sums) != 1 ||
				sums["device-management"] == nil {
				t.Errorf("areaMigrateConfigChecksums is %v; want device-management's alone", sums)
			}
			for _, d := range renderChartDocs(t, shippedChart(t), vals) {
				name := d["metadata"].(map[string]interface{})["name"].(string)
				if strings.Contains(name, "config-automation") || strings.Contains(name, "automation-egress") {
					t.Errorf("%s %s rendered", d["kind"], name)
				}
				if d["kind"] != "Deployment" || !mountsInstanceConfig(d) {
					continue
				}
				secrets, _ := secretRefs(t, d)
				if !slices.Contains(secrets, "dci-acme-config") {
					t.Errorf("%s does not mount the instance document", name)
				}
				ann := d["spec"].(map[string]interface{})["template"].(map[string]interface{})["metadata"].(map[string]interface{})["annotations"].(map[string]interface{})
				if ann["checksum/instance-secret"] != instanceConfigChecksum(runtime) {
					t.Errorf("%s rolls on %v", name, ann["checksum/instance-secret"])
				}
			}
		})
	}
}

// policyPeers flattens a NetworkPolicy's egress into "peer|proto/port" strings.
func policyPeers(np map[string]interface{}) []string {
	var out []string
	egress, _ := np["spec"].(map[string]interface{})["egress"].([]interface{})
	for _, r := range egress {
		rule := r.(map[string]interface{})
		to, _ := json.Marshal(rule["to"])
		ports, _ := rule["ports"].([]interface{})
		if len(ports) == 0 {
			out = append(out, string(to)+"|any")
		}
		for _, p := range ports {
			pm := p.(map[string]interface{})
			out = append(out, fmt.Sprintf("%s|%v/%v", to, pm["protocol"], pm["port"]))
		}
	}
	slices.Sort(out)
	return out
}

func selects(np map[string]interface{}, labels map[string]interface{}) bool {
	sel, _ := np["spec"].(map[string]interface{})["podSelector"].(map[string]interface{})["matchLabels"].(map[string]interface{})
	for k, v := range sel {
		if labels[k] != v {
			return false
		}
	}
	return true
}

// Policies union, so the automation pods' egress is every rule of every policy selecting them. That
// union is exactly DNS, the relational store's port, user-management's public and internal ports and
// device-management's public port: no broker, no internet. Non-default ports follow the values, and
// the area is egress-policed whether or not outbound-connectors is deployed.
func TestTheAreaBoundEgressIsExactlyItsPeers(t *testing.T) {
	type tc struct {
		vals                         func(t *testing.T) map[string]interface{}
		svc, internal, rdb, otherNPs int
	}
	enable := func(vals map[string]interface{}) map[string]interface{} {
		setValue(vals, "networkPolicy.enabled", true)
		return vals
	}
	cases := map[string]tc{
		"inline, defaults": {vals: func(t *testing.T) map[string]interface{} { return enable(helmValues(boundState(t))) },
			svc: 8080, internal: 8082, rdb: 5432},
		"existingSecret, non-default ports": {vals: func(t *testing.T) map[string]interface{} {
			vals, _, err := releaseValues(t.Context(), shippedChart(t), boundState(t), nil)
			if err != nil {
				t.Fatal(err)
			}
			setValue(vals, "service.port", 9090)
			setValue(vals, "networkPolicy.externalConfigPorts", map[string]interface{}{"nats": 4333, "rdb": 6543})
			return enable(vals)
		}, svc: 9090, internal: 8082, rdb: 6543},
		"without outbound-connectors": {vals: func(t *testing.T) map[string]interface{} {
			st := boundState(t)
			st.Profile = "default"
			areas, err := ResolveEnabledAreas("default", []string{"automation"})
			if err != nil {
				t.Fatal(err)
			}
			st.EnabledAreas = areas
			return enable(helmValues(st))
		}, svc: 8080, internal: 8082, rdb: 5432},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			docs := renderChartDocs(t, shippedChart(t), c.vals(t))
			var podLabels map[string]interface{}
			for _, d := range docs {
				if d["kind"] == "Deployment" && d["metadata"].(map[string]interface{})["name"] == "automation" {
					podLabels = d["spec"].(map[string]interface{})["template"].(map[string]interface{})["metadata"].(map[string]interface{})["labels"].(map[string]interface{})
				}
			}
			if podLabels == nil {
				t.Fatal("automation did not render")
			}
			var got []string
			var selecting []string
			var umLabels, dmLabels string
			for _, d := range docs {
				if d["kind"] != "NetworkPolicy" {
					continue
				}
				if !selects(d, podLabels) {
					continue
				}
				selecting = append(selecting, d["metadata"].(map[string]interface{})["name"].(string))
				types, _ := json.Marshal(d["spec"].(map[string]interface{})["policyTypes"])
				if strings.Contains(string(types), "Egress") {
					got = append(got, policyPeers(d)...)
				}
			}
			if !slices.Equal(selecting, []string{"acme-automation-egress"}) {
				t.Errorf("policies selecting automation: %v", selecting)
			}
			for _, d := range docs {
				if d["kind"] == "Deployment" {
					lbl, _ := json.Marshal(map[string]interface{}{"podSelector": map[string]interface{}{"matchLabels": d["spec"].(map[string]interface{})["selector"].(map[string]interface{})["matchLabels"]}})
					switch d["metadata"].(map[string]interface{})["name"] {
					case "user-management":
						umLabels = "[" + string(lbl) + "]"
					case "device-management":
						dmLabels = "[" + string(lbl) + "]"
					}
				}
			}
			dns := `[{"namespaceSelector":{"matchLabels":{"kubernetes.io/metadata.name":"kube-system"}}}]`
			infra := `[{"namespaceSelector":{"matchLabels":{"devicechain.io/component":"infrastructure"}}}]`
			want := []string{
				dns + "|TCP/53", dns + "|UDP/53",
				infra + fmt.Sprintf("|TCP/%d", c.rdb),
				umLabels + fmt.Sprintf("|TCP/%d", c.svc), umLabels + fmt.Sprintf("|TCP/%d", c.internal),
				dmLabels + fmt.Sprintf("|TCP/%d", c.svc),
			}
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("automation may reach\n%s\nwant exactly\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
			for _, p := range got {
				if strings.Contains(p, "nats") || strings.Contains(p, "ipBlock") {
					t.Errorf("a broker or address peer: %s", p)
				}
			}
		})
	}
}

// migrateJobEgressError is nil when the migration Job's pod can reach the relational store under the
// release's NetworkPolicies: either no Egress policy selects the pod (it is not egress-policed), or
// the union of those that do admits the store's port in the infrastructure namespace.
func migrateJobEgressError(t *testing.T, rel *release.Release, instance string, rdbPort int) error {
	t.Helper()
	job, _ := migrateHookJob(t, rel, areaMigrateJobName(instance, "automation"))
	if job == nil {
		t.Fatal("no migration Job")
	}
	labels := map[string]interface{}{}
	for k, v := range job.Spec.Template.Labels {
		labels[k] = v
	}
	var selecting, peers []string
	for _, doc := range splitManifests(rel.Manifest) {
		d := map[string]interface{}{}
		if err := yaml.Unmarshal([]byte(doc), &d); err != nil || d["kind"] != "NetworkPolicy" || !selects(d, labels) {
			continue
		}
		types, _ := json.Marshal(d["spec"].(map[string]interface{})["policyTypes"])
		if !strings.Contains(string(types), "Egress") {
			continue
		}
		selecting = append(selecting, d["metadata"].(map[string]interface{})["name"].(string))
		peers = append(peers, policyPeers(d)...)
	}
	if len(selecting) == 0 {
		return nil
	}
	infra := `[{"namespaceSelector":{"matchLabels":{"devicechain.io/component":"infrastructure"}}}]`
	if slices.Contains(peers, infra+fmt.Sprintf("|TCP/%d", rdbPort)) {
		return nil
	}
	return fmt.Errorf("the migration Job's pod is selected by %v, which admit only\n%s\nand not the relational store on %d",
		selecting, strings.Join(peers, "\n"), rdbPort)
}

// 🔴 THE MIGRATION JOB REACHES THE DATABASE IT MIGRATES, with the egress policies on. The Job's pod
// carries none of the area's labels, so the area's egress policy (and every other) leaves it
// unselected, and a policy-enforcing CNI does not stop it reaching the store. Whatever the policies
// become, the store must stay reachable from it. The negative control adds a policy that selects
// the Job's pod and admits DNS alone, and the check must then fail.
func TestTheMigrationJobReachesItsDatabaseUnderTheEgressPolicies(t *testing.T) {
	vals := helmValues(boundState(t))
	setValue(vals, "networkPolicy.enabled", true)
	if err := migrateJobEgressError(t, renderReleaseOf(t, shippedChart(t), vals), "acme", 5432); err != nil {
		t.Error(err)
	}

	ch := shippedChart(t)
	ch.Templates = append(ch.Templates, &chart.File{Name: "templates/zz-job-dns-only.yaml", Data: []byte(`apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: zz-job-dns-only
spec:
  podSelector:
    matchLabels:
      devicechain.io/component: area-migrate
  policyTypes:
    - Egress
  egress:
    - ports:
        - protocol: UDP
          port: 53
`)})
	if err := migrateJobEgressError(t, renderReleaseOf(t, ch, vals), "acme", 5432); err == nil {
		t.Error("negative control: a policy selecting the Job's pod without the store passed the check")
	}
}
