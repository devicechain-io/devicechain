// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package charttest

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/strategicpatch"
	"k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/rest"
)

const (
	rootKeyFixture   = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8="
	differentRootKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	rootKeySecret    = "dci-devicechain-root-key"
	configSecret     = "dci-devicechain-config"
)

func TestRootKeySecretRender(t *testing.T) {
	input := "instance:\n  config:\n    infrastructure:\n      secrets:\n        rootKey: " + rootKeyFixture + "\n"
	var original corev1.Secret
	for _, tc := range []struct {
		name string
		live map[string]string
	}{
		{"offline", nil},
		{"connected", map[string]string{rootKeySecret: fmt.Sprintf(`{"rootKey":%q}`, base64.StdEncoding.EncodeToString([]byte(rootKeyFixture)))}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files, err := renderWithRootKeyLookup(t, input, tc.live)
			if err != nil {
				t.Fatal(err)
			}
			var secret corev1.Secret
			if err := yaml.Unmarshal([]byte(files["devicechain/templates/root-key.yaml"]), &secret); err != nil {
				t.Fatal(err)
			}
			if secret.Immutable == nil || !*secret.Immutable {
				t.Fatal("the dedicated root-key Secret must render immutable: true")
			}
			if string(secret.Data["rootKey"]) != rootKeyFixture || len(secret.Data) != 1 || len(secret.StringData) != 0 {
				t.Fatal("the dedicated Secret must render the original root key in data")
			}
			if tc.live == nil {
				original = secret
				return
			}

			// A chart revision can change metadata without changing the stored key.
			secret.Labels["example.com/revision"] = "next"
			secret.Annotations["example.com/note"] = "updated"
			patchSchema, err := strategicpatch.NewPatchMetaFromStruct(corev1.Secret{})
			if err != nil {
				t.Fatal(err)
			}
			before, err := json.Marshal(original)
			if err != nil {
				t.Fatal(err)
			}
			after, err := json.Marshal(secret)
			if err != nil {
				t.Fatal(err)
			}
			patch, err := strategicpatch.CreateThreeWayMergePatch(before, after, before, patchSchema, true)
			if err != nil {
				t.Fatal(err)
			}
			if string(patch) != `{"metadata":{"annotations":{"example.com/note":"updated"},"labels":{"example.com/revision":"next"}}}` {
				t.Fatal("a same-key upgrade must patch only the changed metadata")
			}
		})
	}
}

func TestRootKeyUpgradeLookup(t *testing.T) {
	for _, tc := range []struct {
		name, inline, dedicated, legacy, runtime, refusal string

		external       bool
		externalConfig bool
	}{
		{name: "changed inline against legacy", inline: differentRootKey, legacy: rootKeyFixture, refusal: "dci-devicechain-config"},
		{name: "changed inline against dedicated", inline: differentRootKey, dedicated: rootKeyFixture, refusal: "dci-devicechain-root-key"},
		{name: "changed external", external: true, externalConfig: true, dedicated: differentRootKey, legacy: rootKeyFixture, refusal: "dci-devicechain-config"},
		{name: "switch drops inline legacy key", external: true, dedicated: rootKeyFixture, legacy: rootKeyFixture, refusal: "dci-devicechain-config"},
		{name: "missing external entry", external: true, dedicated: "missing-entry", legacy: rootKeyFixture, refusal: "dci-devicechain-root-key"},
		{name: "missing external Secret", external: true, refusal: "dci-devicechain-root-key"},
		{name: "same inline", inline: rootKeyFixture, dedicated: rootKeyFixture, legacy: rootKeyFixture},
		{name: "same external with legacy retained", external: true, inline: rootKeyFixture, dedicated: rootKeyFixture, legacy: rootKeyFixture},
		{name: "same external with external config", external: true, externalConfig: true, dedicated: rootKeyFixture, legacy: rootKeyFixture},
		{name: "external config missing the legacy entry", external: true, externalConfig: true, dedicated: rootKeyFixture, refusal: "entry instance (infrastructure.secrets.rootKey)"},
		{name: "external config missing the legacy key", external: true, externalConfig: true, dedicated: rootKeyFixture, legacy: "missing-key", refusal: "entry instance (infrastructure.secrets.rootKey)"},
		{name: "root key in external runtime", external: true, externalConfig: true, dedicated: rootKeyFixture, legacy: rootKeyFixture, runtime: `{"Infrastructure":{"Secrets":{"RootKey":"planted"}}}`, refusal: "instance-runtime"},
		{name: "fresh inline", inline: rootKeyFixture},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := "instance:\n  config:\n    infrastructure:\n      secrets:\n        rootKey: " + fmt.Sprintf("%q", tc.inline) + "\n"
			if tc.external {
				input = strings.Replace(input, "instance:\n", "instance:\n  existingRootKeySecret: dci-devicechain-root-key\n", 1)
			}
			if tc.externalConfig {
				input = strings.Replace(input, "instance:\n", "instance:\n  existingSecret: dci-devicechain-config\n  existingSecretChecksum: "+strings.Repeat("a", 64)+"\n", 1)
				input += "metrics:\n  natsBrokerHost: dc-nats\n"
			}
			secrets := map[string]string{}
			if tc.externalConfig || tc.legacy != "" {
				runtime := tc.runtime
				if runtime == "" {
					runtime = "{}"
				}
				entries := map[string][]byte{"instance-runtime": []byte(runtime)}
				if tc.legacy != "" {
					legacy := fmt.Sprintf(`{"infrastructure":{"secrets":{"rootKey":%q}}}`, tc.legacy)
					if tc.legacy == "missing-key" {
						legacy = `{"infrastructure":{"secrets":{}}}`
					}
					entries["instance"] = []byte(legacy)
				}
				data, err := json.Marshal(entries)
				if err != nil {
					t.Fatal(err)
				}
				secrets[configSecret] = string(data)
			}
			if tc.dedicated != "" {
				secrets["dci-devicechain-root-key"] = "{}"
				if tc.dedicated != "missing-entry" {
					secrets["dci-devicechain-root-key"] = fmt.Sprintf(`{"rootKey":%q}`, base64.StdEncoding.EncodeToString([]byte(tc.dedicated)))
				}
			}
			files, err := renderWithRootKeyLookup(t, input, secrets)
			if tc.refusal != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refusal) ||
					!strings.Contains(err.Error(), "keep the deployed key") || strings.Contains(err.Error(), "ADR-") {
					t.Fatalf("expected a refusal naming %s and telling the operator to keep the deployed key, got %v", tc.refusal, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			rendered := files["devicechain/templates/instance-config.yaml"]
			if tc.externalConfig && strings.TrimSpace(rendered) != "" {
				t.Fatal("the chart rendered over the externally managed configuration")
			}
			if !tc.externalConfig && !strings.Contains(rendered, rootKeyFixture) {
				t.Fatal("legacy entry did not preserve the root key")
			}
		})
	}
}

func TestRootKeySecretsAreReserved(t *testing.T) {
	// Every staged mount copy (dci-<id>-config-mount-*) holds the instance document with the
	// root key in it, the earlier ones too: none may be written by a second writer.
	for _, secret := range []string{rootKeySecret, configSecret, "dci-devicechain-config-mount-0123456789abcdef"} {
		t.Run(secret, func(t *testing.T) {
			_, err := renderWithRootKeyLookup(t, `
instance:
  config:
    infrastructure:
      secrets: {rootKey: `+rootKeyFixture+`}
extraSecrets:
  - name: `+secret+`
    stringData: {planted: replacement}
`, nil)
			if err == nil || !strings.Contains(err.Error(), "extraSecrets cannot write the reserved Secret "+secret) {
				t.Fatalf("expected refusal of a second writer for %s, got %v", secret, err)
			}
		})
	}
}

func TestRootKeyExtraEnv(t *testing.T) {
	for _, tc := range []struct {
		name, secret, key string
		refuse            bool
	}{
		{"dedicated", "dci-devicechain-root-key", "rootKey", true},
		{"legacy", "dci-devicechain-config", "instance", true},
		{"earlier mount copy", "dci-devicechain-config-mount-0123456789abcdef", "instance", true},
		{"mount copy runtime entry", "dci-devicechain-config-mount-0123456789abcdef", "instance-runtime", false},
		// Only the staged shape is reserved: an operator's own Secret that merely starts the
		// same way was usable before the copies existed and still is.
		{"operator secret with the prefix", "dci-devicechain-config-mount-monitoring", "instance", false},
		{"ordinary credential", "operator-credential", "password", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := `
instance:
  config:
    infrastructure:
      secrets: {rootKey: ` + rootKeyFixture + `}
functionalAreas:
  device-state:
    extraEnv:
      - name: PLANTED
        valueFrom:
          secretKeyRef: {name: ` + tc.secret + `, key: ` + tc.key + `}
`
			files, err := renderWithRootKeyLookup(t, input, nil)
			if tc.refuse {
				if err == nil || !strings.Contains(err.Error(), "functionalAreas.device-state.extraEnv") {
					t.Fatalf("expected the extraEnv root-key refusal, got %v", err)
				}
			} else if err != nil || !strings.Contains(files["devicechain/templates/deployment.yaml"], "name: PLANTED") {
				t.Fatalf("expected an unrelated credential to render, got error %v", err)
			}
		})
	}
}

func renderWithRootKeyLookup(t *testing.T, input string, secrets map[string]string) (map[string]string, error) {
	t.Helper()
	ch, err := loader.LoadDir("../helm/devicechain")
	if err != nil {
		t.Fatal(err)
	}
	vals, err := chartutil.ReadValues([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	data, err := chartutil.ToRenderValues(ch, vals, chartutil.ReleaseOptions{Name: "test", IsUpgrade: true}, nil)
	if err != nil {
		return nil, err
	}
	if secrets == nil {
		return engine.Render(ch, data)
	}
	client := &rest.Config{
		Host:      "https://kubernetes.invalid",
		Transport: secretLookupTransport{t: t, secrets: secrets},
	}
	return engine.RenderWithClient(ch, data, client)
}

type secretLookupTransport struct {
	t       *testing.T
	secrets map[string]string
}

func (s secretLookupTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	const prefix = "/api/v1/namespaces/dci-devicechain/secrets"
	status, body := http.StatusOK, ""
	switch req.URL.Path {
	case "/api/v1":
		body = `{"kind":"APIResourceList","groupVersion":"v1","resources":[{"name":"secrets","kind":"Secret","namespaced":true}]}`
	case prefix:
		body = `{"apiVersion":"v1","kind":"SecretList","items":[]}`
	case prefix + "/dci-devicechain-root-key", prefix + "/dci-devicechain-config":
		name := strings.TrimPrefix(req.URL.Path, prefix+"/")
		if data, ok := s.secrets[name]; ok {
			body = fmt.Sprintf(`{"apiVersion":"v1","kind":"Secret","metadata":{"name":%q,"namespace":"dci-devicechain"},"data":%s}`, name, data)
		} else {
			status = http.StatusNotFound
			body = `{"apiVersion":"v1","kind":"Status","status":"Failure","reason":"NotFound","code":404}`
		}
	default:
		s.t.Errorf("unexpected Kubernetes lookup %s", req.URL.Path)
		return nil, fmt.Errorf("unexpected Kubernetes lookup")
	}
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}, nil
}

// An operator's own Secret that only starts like a mount copy stays writable through extraSecrets.
func TestExtraSecretsMayUseANameThatOnlyStartsLikeAMountCopy(t *testing.T) {
	files, err := renderWithRootKeyLookup(t, `
instance:
  config:
    infrastructure:
      secrets: {rootKey: `+rootKeyFixture+`}
extraSecrets:
  - name: dci-devicechain-config-mount-monitoring
    stringData: {token: x}
`, nil)
	if err != nil || !strings.Contains(files["devicechain/templates/extra-secrets.yaml"], "dci-devicechain-config-mount-monitoring") {
		t.Fatalf("an operator Secret named like a mount copy was refused: %v", err)
	}
}

// DC_POD_UID names the replica to the replay coverage ledger, from the pod's own UID; an extraEnv
// entry of the same name would come later in the list and replace it.
func TestExtraEnvCannotReplaceThePodUID(t *testing.T) {
	_, err := renderWithRootKeyLookup(t, `
instance:
  config:
    infrastructure:
      secrets: {rootKey: `+rootKeyFixture+`}
functionalAreas:
  event-sources:
    extraEnv:
      - {name: DC_POD_UID, value: planted}
`, nil)
	if err == nil || !strings.Contains(err.Error(), "functionalAreas.event-sources.extraEnv sets DC_POD_UID") {
		t.Fatalf("an extraEnv DC_POD_UID was accepted: %v", err)
	}
}
