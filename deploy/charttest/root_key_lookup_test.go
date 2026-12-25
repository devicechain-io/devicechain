// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package charttest

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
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
		// The runtime decoder folds U+017F (long s) to s and U+212A (Kelvin sign) to k.
		{name: "root key in external runtime under folded spellings", external: true, externalConfig: true, dedicated: rootKeyFixture, legacy: rootKeyFixture,
			runtime: "{\"Infra\u017ftructure\":{\"\u017fecrets\":{\"root\u212aey\":\"planted\"}}}", refusal: "entry instance-runtime must omit"},
		{name: "same inline", inline: rootKeyFixture, dedicated: rootKeyFixture, legacy: rootKeyFixture},
		{name: "same external with legacy retained", external: true, inline: rootKeyFixture, dedicated: rootKeyFixture, legacy: rootKeyFixture},
		{name: "same external with external config", external: true, externalConfig: true, dedicated: rootKeyFixture, legacy: rootKeyFixture},
		{name: "external config missing the legacy entry", external: true, externalConfig: true, dedicated: rootKeyFixture, refusal: "entry instance (infrastructure.secrets.rootKey)"},
		{name: "external config missing the legacy key", external: true, externalConfig: true, dedicated: rootKeyFixture, legacy: "missing-key", refusal: "entry instance (infrastructure.secrets.rootKey)"},
		{name: "root key in external runtime", external: true, externalConfig: true, dedicated: rootKeyFixture, legacy: rootKeyFixture, runtime: `{"Infrastructure":{"Secrets":{"RootKey":"planted"}}}`, refusal: "entry instance-runtime must omit"},
		{name: "fresh inline", inline: rootKeyFixture},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := "instance:\n  config:\n    infrastructure:\n      secrets:\n        rootKey: " + fmt.Sprintf("%q", tc.inline) + "\n"
			if tc.external {
				input = strings.Replace(input, "instance:\n", "instance:\n  existingRootKeySecret: dci-devicechain-root-key\n", 1)
			}
			if tc.externalConfig {
				input = strings.Replace(input, "instance:\n", "instance:\n  existingSecret: dci-devicechain-config\n  areaMigrateConfigChecksums: {device-management: cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc}\n  existingSecretChecksum: "+strings.Repeat("a", 64)+"\n", 1)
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

// stagedCopy is a mount copy dcctl staged, as the cluster holds it: labelled as one.
const stagedCopy = "dci-devicechain-config-mount-0123456789abcdef"

func TestRootKeySecretsAreReserved(t *testing.T) {
	// Every staged mount copy holds the instance document with the root key in it, the earlier
	// ones too: none may be written by a second writer. A copy is known by dcctl's label on the
	// live Secret, so this render reads the cluster.
	for _, secret := range []string{rootKeySecret, configSecret, stagedCopy} {
		t.Run(secret, func(t *testing.T) {
			_, err := renderWithLiveSecrets(t, `
instance:
  config:
    infrastructure:
      secrets: {rootKey: `+rootKeyFixture+`}
extraSecrets:
  - name: `+secret+`
    stringData: {planted: replacement}
`, map[string]string{}, map[string]bool{stagedCopy: true})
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
		{"earlier mount copy", stagedCopy, "instance", true},
		{"mount copy runtime entry", stagedCopy, "instance-runtime", false},
		// A render that cannot read the cluster (helm template, Argo CD) cannot tell a staged
		// copy from an operator's Secret of the same shape, so the instance entry of every name
		// of that shape is refused, in every render, whatever the cluster holds. A name that
		// merely starts the same way is not of the shape.
		{"operator secret of the staged shape", "dci-devicechain-config-mount-fedcba9876543210", "instance", true},
		{"no such Secret", "dci-devicechain-config-mount-00000000ffffffff", "instance", true},
		{"operator secret with the prefix", "dci-devicechain-config-mount-monitoring", "instance", false},
		{"sixteen characters, not hex", "dci-devicechain-config-mount-ghijklmnopqrstuv", "instance", false},
		{"sixteen hex characters, upper case", "dci-devicechain-config-mount-FEDCBA9876543210", "instance", false},
		{"ordinary credential", "operator-credential", "password", false},
	} {
		for _, live := range []bool{true, false} {
			name := tc.name + map[bool]string{true: ", live", false: ", offline"}[live]
			t.Run(name, func(t *testing.T) {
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
				secrets := map[string]string{}
				if !live {
					secrets = nil
				}
				files, err := renderWithLiveSecrets(t, input, secrets,
					map[string]bool{stagedCopy: true, "dci-devicechain-config-mount-fedcba9876543210": false})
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
}

func renderWithRootKeyLookup(t *testing.T, input string, secrets map[string]string) (map[string]string, error) {
	t.Helper()
	return renderWithLiveSecrets(t, input, secrets, nil)
}

// renderWithLiveSecrets renders against a cluster holding secrets (name -> data JSON) and, for
// each name in copies, a Secret of that name, labelled as a staged mount copy when its value is
// true. A nil secrets map renders offline.
func renderWithLiveSecrets(t *testing.T, input string, secrets map[string]string, copies map[string]bool) (map[string]string, error) {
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
		Transport: secretLookupTransport{t: t, secrets: secrets, copies: copies},
	}
	return engine.RenderWithClient(ch, data, client)
}

type secretLookupTransport struct {
	t       *testing.T
	secrets map[string]string
	copies  map[string]bool
}

func (s secretLookupTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	const prefix = "/api/v1/namespaces/dci-devicechain/secrets"
	status, body := http.StatusOK, ""
	switch req.URL.Path {
	case "/api/v1":
		body = `{"kind":"APIResourceList","groupVersion":"v1","resources":[{"name":"secrets","kind":"Secret","namespaced":true}]}`
	case "/apis/networking.k8s.io/v1":
		// The chart looks for live Ingress objects before it renders; this cluster has none.
		body = `{"kind":"APIResourceList","groupVersion":"networking.k8s.io/v1","resources":[{"name":"ingresses","kind":"Ingress","namespaced":true}]}`
	case "/apis/networking.k8s.io/v1/namespaces/dci-devicechain/ingresses":
		body = `{"apiVersion":"networking.k8s.io/v1","kind":"IngressList","items":[]}`
	case prefix:
		body = `{"apiVersion":"v1","kind":"SecretList","items":[]}`
	case prefix + "/dci-devicechain-root-key", prefix + "/dci-devicechain-config",
		prefix + "/dci-devicechain-config-automation", prefix + "/dci-devicechain-config-automation-migrate",
		prefix + "/dc-devicechain-owner-tls":
		name := strings.TrimPrefix(req.URL.Path, prefix+"/")
		if data, ok := s.secrets[name]; ok {
			body = fmt.Sprintf(`{"apiVersion":"v1","kind":"Secret","metadata":{"name":%q,"namespace":"dci-devicechain"},"data":%s}`, name, data)
		} else {
			status = http.StatusNotFound
			body = `{"apiVersion":"v1","kind":"Status","status":"Failure","reason":"NotFound","code":404}`
		}
	default:
		name, isSecret := strings.CutPrefix(req.URL.Path, prefix+"/")
		if !isSecret || !strings.HasPrefix(name, "dci-devicechain-config-mount-") {
			s.t.Errorf("unexpected Kubernetes lookup %s", req.URL.Path)
			return nil, fmt.Errorf("unexpected Kubernetes lookup")
		}
		labelled, ok := s.copies[name]
		data, hasData := s.secrets[name]
		switch {
		case hasData:
			body = fmt.Sprintf(`{"apiVersion":"v1","kind":"Secret","metadata":{"name":%q,"namespace":"dci-devicechain"},"data":%s}`, name, data)
		case !ok:
			status = http.StatusNotFound
			body = `{"apiVersion":"v1","kind":"Status","status":"Failure","reason":"NotFound","code":404}`
		case labelled:
			body = fmt.Sprintf(`{"apiVersion":"v1","kind":"Secret","metadata":{"name":%q,"namespace":"dci-devicechain","labels":{"devicechain.io/instance-config-mount":"true"}},"immutable":true,"data":{}}`, name)
		default:
			body = fmt.Sprintf(`{"apiVersion":"v1","kind":"Secret","metadata":{"name":%q,"namespace":"dci-devicechain"},"data":{}}`, name)
		}
	}
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}, nil
}

// An operator's own Secret of the staged shape, which an earlier release rendered, stays
// writable through extraSecrets: on the upgrade the cluster holds it unlabelled (it is the
// release's own), and an offline render reads nothing. A labelled copy is the control.
func TestExtraSecretsMayUseTheStagedShapeForAnOperatorSecret(t *testing.T) {
	const name = "dci-devicechain-config-mount-fedcba9876543210"
	input := `
instance:
  config:
    infrastructure:
      secrets: {rootKey: ` + rootKeyFixture + `}
extraSecrets:
  - name: ` + name + `
    stringData: {instance: operator}
`
	for _, tc := range []struct {
		label   string
		secrets map[string]string
		copies  map[string]bool
		refuse  bool
	}{
		{"offline", nil, nil, false},
		{"live, the release's own", map[string]string{}, map[string]bool{name: false}, false},
		{"live, not yet created", map[string]string{}, map[string]bool{}, false},
		{"live, a staged copy", map[string]string{}, map[string]bool{name: true}, true},
	} {
		t.Run(tc.label, func(t *testing.T) {
			files, err := renderWithLiveSecrets(t, input, tc.secrets, tc.copies)
			if tc.refuse {
				if err == nil || !strings.Contains(err.Error(), "extraSecrets cannot write the reserved Secret "+name) {
					t.Fatalf("a staged copy was writable through extraSecrets: %v", err)
				}
			} else if err != nil || !strings.Contains(files["devicechain/templates/extra-secrets.yaml"], name) {
				t.Fatalf("the operator's Secret was refused: %v", err)
			}
		})
	}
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
	clean, err := renderWithRootKeyLookup(t, `
instance:
  config:
    infrastructure:
      secrets: {rootKey: `+rootKeyFixture+`}
`, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Judged per Deployment: across the whole file, one area's projection would cover for
	// another's missing one.
	projected := regexp.MustCompile(`name: DC_POD_UID\s+valueFrom:\s+fieldRef:\s+fieldPath: metadata.uid`)
	named := regexp.MustCompile(`(?m)^kind: Deployment\s+metadata:\s+name: (\S+)`)
	var areas []string
	for _, doc := range strings.Split(clean["devicechain/templates/deployment.yaml"], "\n---") {
		m := named.FindStringSubmatch(doc)
		if m == nil {
			continue
		}
		areas = append(areas, m[1])
		if !projected.MatchString(doc) {
			t.Errorf("Deployment %s does not project DC_POD_UID from metadata.uid", m[1])
		}
	}
	if !slices.Contains(areas, "event-sources") {
		t.Fatalf("the clean render has no event-sources Deployment to judge (rendered %v)", areas)
	}
	_, err = renderWithRootKeyLookup(t, `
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

// DC_REPLAY_WRITER_ROLLOUT tells event-management how its writers are rolled, from the
// Deployment's own strategy; an extraEnv entry of the same name would replace it. Another area
// may still use the name: only event-management reads it.
func TestExtraEnvCannotReplaceTheWriterRollout(t *testing.T) {
	render := func(area string) (map[string]string, error) {
		return renderWithRootKeyLookup(t, `
instance:
  config:
    infrastructure:
      secrets: {rootKey: `+rootKeyFixture+`}
functionalAreas:
  `+area+`:
    extraEnv:
      - {name: DC_REPLAY_WRITER_ROLLOUT, value: Recreate}
`, nil)
	}
	if _, err := render("event-management"); err == nil || !strings.Contains(err.Error(), "functionalAreas.event-management.extraEnv sets DC_REPLAY_WRITER_ROLLOUT") {
		t.Fatalf("an extraEnv DC_REPLAY_WRITER_ROLLOUT was accepted: %v", err)
	}
	if files, err := render("device-state"); err != nil || !strings.Contains(files["devicechain/templates/deployment.yaml"], "DC_REPLAY_WRITER_ROLLOUT") {
		t.Fatalf("another area's DC_REPLAY_WRITER_ROLLOUT was refused: %v", err)
	}
}

// A configMountSecret is what every pod that does not use the root key mounts instead of the
// canonical instance config Secret, so the copy gets the canonical Secret's checks: a key-free
// instance-runtime entry (in any spelling the runtime decoder accepts) and an instance entry
// holding the deployed key.
func TestRootKeyChecksTheConfigMountCopy(t *testing.T) {
	const mount = "dci-devicechain-config-mount-0123456789abcdef"
	entries := func(runtime, legacy string) string {
		e := map[string][]byte{}
		if runtime != "" {
			e["instance-runtime"] = []byte(runtime)
		}
		if legacy != "" {
			e["instance"] = []byte(legacy)
		}
		data, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	key := func(k string) string { return fmt.Sprintf(`{"infrastructure":{"secrets":{"rootKey":%q}}}`, k) }
	for _, tc := range []struct {
		name, copy, refusal string
	}{
		{name: "a copy of the canonical entries", copy: entries("{}", key(rootKeyFixture))},
		{name: "root key in the copy's runtime entry", copy: entries(key(rootKeyFixture), key(rootKeyFixture)), refusal: mount + " entry instance-runtime must omit"},
		{name: "case-folded root key in the copy's runtime entry", copy: entries(`{"Infrastructure":{"Secrets":{"ROOTKEY":"planted"}}}`, key(rootKeyFixture)), refusal: mount + " entry instance-runtime must omit"},
		{name: "unreadable runtime entry in the copy", copy: entries("not json", key(rootKeyFixture)), refusal: mount + " must supply a key-free instance-runtime"},
		{name: "no runtime entry in the copy", copy: entries("", key(rootKeyFixture)), refusal: mount + " must supply a key-free instance-runtime"},
		{name: "a different key in the copy's instance entry", copy: entries("{}", key(differentRootKey)), refusal: mount},
		{name: "no key in the copy's instance entry", copy: entries("{}", `{"infrastructure":{"secrets":{}}}`), refusal: mount},
		{name: "no instance entry in the copy", copy: entries("{}", ""), refusal: mount},
		{name: "the copy is missing from a live cluster", copy: "", refusal: mount + ", named by instance.configMountSecret, does not exist"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := "instance:\n  existingSecret: dci-devicechain-config\n  areaMigrateConfigChecksums: {device-management: cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc}\n  existingSecretChecksum: " + strings.Repeat("a", 64) +
				"\n  configMountSecret: " + mount + "\n  existingRootKeySecret: dci-devicechain-root-key\nmetrics:\n  natsBrokerHost: dc-nats\n"
			secrets := map[string]string{
				configSecret:  entries("{}", key(rootKeyFixture)),
				rootKeySecret: fmt.Sprintf(`{"rootKey":%q}`, base64.StdEncoding.EncodeToString([]byte(rootKeyFixture))),
				mount:         tc.copy,
			}
			if tc.copy == "" {
				delete(secrets, mount)
			}
			_, err := renderWithRootKeyLookup(t, input, secrets)
			if tc.refusal == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.refusal) ||
				!strings.Contains(err.Error(), "keep the deployed key") || strings.Contains(err.Error(), "ADR-") {
				t.Fatalf("expected a refusal naming %q and telling the operator to keep the deployed key, got %v", tc.refusal, err)
			}
		})
	}
}

// Offline there is nothing to read, so a configMountSecret renders without the copy.
func TestRootKeyConfigMountCopyRendersOffline(t *testing.T) {
	input := "instance:\n  existingSecret: dci-devicechain-config\n  areaMigrateConfigChecksums: {device-management: cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc}\n  existingSecretChecksum: " + strings.Repeat("a", 64) +
		"\n  configMountSecret: dci-devicechain-config-mount-0123456789abcdef\n  existingRootKeySecret: dci-devicechain-root-key\nmetrics:\n  natsBrokerHost: dc-nats\n"
	if _, err := renderWithRootKeyLookup(t, input, nil); err != nil {
		t.Fatal(err)
	}
}
