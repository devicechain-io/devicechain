// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"helm.sh/helm/v3/pkg/action"
	"sigs.k8s.io/yaml"
)

// b64PSK returns a valid (≥16 byte) base64 PSK for tests.
func b64PSK(n int) string {
	if n < minLwm2mPSKBytes {
		n = minLwm2mPSKBytes
	}
	return base64.StdEncoding.EncodeToString(make([]byte, n))
}

func writeIdentitiesFile(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "identities.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatalf("writing identities file: %v", err)
	}
	return p
}

// ParseLwm2mIdentities is the fail-fast gate: every rejection here is a one-line CLI
// error instead of a ten-minute helm timeout on a crash-looping lwm2m-ingest.
func TestParseLwm2mIdentities(t *testing.T) {
	t.Run("empty path means the feature is off", func(t *testing.T) {
		got, err := ParseLwm2mIdentities("")
		if err != nil || got != nil {
			t.Fatalf("empty path: got (%v, %v), want (nil, nil)", got, err)
		}
	})

	t.Run("a well-formed file parses", func(t *testing.T) {
		p := writeIdentitiesFile(t, `[
		  {"identity":"h1","psk":"`+b64PSK(16)+`","tenant":"acme","externalId":"plant-a/s1","deviceTypeToken":"sensor","autoRegister":true},
		  {"identity":"h2","psk":"`+b64PSK(32)+`","tenant":"acme","externalId":"plant-a/s2"}
		]`)
		got, err := ParseLwm2mIdentities(p)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 2 || got[0].Identity != "h1" || got[1].ExternalID != "plant-a/s2" {
			t.Fatalf("parsed wrong: %+v", got)
		}
	})

	t.Run("a deviceTypeToken within the grammar parses", func(t *testing.T) {
		p := writeIdentitiesFile(t, `[{"identity":"h","psk":"`+b64PSK(16)+`","tenant":"acme","externalId":"e","deviceTypeToken":"sensor-v2","autoRegister":true}]`)
		got, err := ParseLwm2mIdentities(p)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 1 || got[0].DeviceTypeToken != "sensor-v2" || !got[0].AutoRegister {
			t.Fatalf("parsed wrong: %+v", got)
		}
	})

	t.Run("invalid device type error names deviceTypeToken", func(t *testing.T) {
		p := writeIdentitiesFile(t, `[{"identity":"h","psk":"`+b64PSK(16)+`","tenant":"acme","externalId":"e","autoRegister":true,"deviceTypeToken":"bad/type"}]`)
		_, err := ParseLwm2mIdentities(p)
		if err == nil || !strings.Contains(err.Error(), "deviceTypeToken") {
			t.Fatalf("expected an error containing deviceTypeToken, got %v", err)
		}
	})

	// Each rejection, one subtest, so a regression names the exact guard that broke.
	reject := map[string]string{
		"short psk":               `[{"identity":"h","psk":"` + base64.StdEncoding.EncodeToString(make([]byte, 8)) + `","tenant":"acme","externalId":"e"}]`,
		"psk not base64":          `[{"identity":"h","psk":"not!base64","tenant":"acme","externalId":"e"}]`,
		"missing tenant":          `[{"identity":"h","psk":"` + b64PSK(16) + `","externalId":"e"}]`,
		"missing externalId":      `[{"identity":"h","psk":"` + b64PSK(16) + `","tenant":"acme"}]`,
		"missing identity":        `[{"psk":"` + b64PSK(16) + `","tenant":"acme","externalId":"e"}]`,
		"autoRegister no type":    `[{"identity":"h","psk":"` + b64PSK(16) + `","tenant":"acme","externalId":"e","autoRegister":true}]`,
		"duplicate identity":      `[{"identity":"h","psk":"` + b64PSK(16) + `","tenant":"acme","externalId":"e1"},{"identity":"h","psk":"` + b64PSK(16) + `","tenant":"acme","externalId":"e2"}]`,
		"unknown field":           `[{"identity":"h","psk":"` + b64PSK(16) + `","tenant":"acme","externalId":"e","bogus":1}]`,
		"empty array":             `[]`,
		"not an array of objects": `{"identity":"h"}`,

		"deviceType outside the token grammar":                `[{"identity":"h","psk":"` + b64PSK(16) + `","tenant":"acme","externalId":"e","autoRegister":true,"deviceTypeToken":"bad/type"}]`,
		"deviceType outside the grammar without autoRegister": `[{"identity":"h","psk":"` + b64PSK(16) + `","tenant":"acme","externalId":"e","deviceTypeToken":"bad type"}]`,

		// Whitespace-only fields: non-empty to a naive == "" check, but the service
		// TrimSpace-validates, so these would sail past and crash-loop the pod.
		"whitespace identity":              `[{"identity":" ","psk":"` + b64PSK(16) + `","tenant":"acme","externalId":"e"}]`,
		"whitespace tenant":                `[{"identity":"h","psk":"` + b64PSK(16) + `","tenant":"  ","externalId":"e"}]`,
		"whitespace externalId":            `[{"identity":"h","psk":"` + b64PSK(16) + `","tenant":"acme","externalId":" "}]`,
		"whitespace deviceType autoReg":    `[{"identity":"h","psk":"` + b64PSK(16) + `","tenant":"acme","externalId":"e","autoRegister":true,"deviceTypeToken":" "}]`,
		"psk and certificate":              `[{"identity":"h","tenant":"acme","externalId":"e","certificateSha256":"` + strings.Repeat("a", 64) + `","psk":"` + b64PSK(16) + `"}]`,
		"certificate not hex":              `[{"identity":"h","tenant":"acme","externalId":"e","certificateSha256":"abc"}]`,
		"certificate with autoRegister":    `[{"identity":"h","tenant":"acme","externalId":"e","certificateSha256":"` + strings.Repeat("a", 64) + `","autoRegister":true,"deviceTypeToken":"sensor"}]`,
		"one certificate twice":            `[{"identity":"h","tenant":"acme","externalId":"e","certificateSha256":"` + strings.Repeat("a", 64) + `"},{"identity":"i","tenant":"acme","externalId":"f","certificateSha256":"` + strings.Repeat("a", 64) + `"}]`,
		"trailing content after the array": `[{"identity":"h","psk":"` + b64PSK(16) + `","tenant":"acme","externalId":"e"}] {"junk":1}`,
	}
	for name, body := range reject {
		t.Run("rejects "+name, func(t *testing.T) {
			if _, err := ParseLwm2mIdentities(writeIdentitiesFile(t, body)); err == nil {
				t.Fatalf("expected rejection for %q, got nil", name)
			}
		})
	}
}

func TestLwm2mRejectsInvalidPreviewTelemetryFormat(t *testing.T) {
	for _, credential := range []string{`"psk":"` + b64PSK(16) + `"`, `"certificateSha256":"` + strings.Repeat("a", 64) + `"`} {
		for _, value := range []string{`"text"`, `"TLV"`, `" tlv"`, `""`, "null", "true", "1", "{}", "[]"} {
			body := `[{"identity":"h","tenant":"acme","externalId":"e",` + credential + `,"previewTelemetryFormat":` + value + `}]`
			_, err := ParseLwm2mIdentities(writeIdentitiesFile(t, body))
			if err == nil || !strings.Contains(err.Error(), "previewTelemetryFormat") || !strings.Contains(err.Error(), "tlv") {
				t.Errorf("previewTelemetryFormat %s: want an error naming the field and tlv, got %v", value, err)
			}
		}
	}
}

// Like TestSparkplugSourceKeysAreTheServicesOwn, check the service's wire
// contract without adding a service dependency to the CLI module.
func TestLwm2mPreviewTelemetryFormatMatchesIngest(t *testing.T) {
	src, err := os.ReadFile("../../services/lwm2m-ingest/config/configuration.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"PreviewTelemetryFormat TelemetryFormat `json:\"previewTelemetryFormat,omitempty\"`",
		`FormatTLV TelemetryFormat = "tlv" FormatSenMLCBOR TelemetryFormat = "senml-cbor" FormatSenMLJSON TelemetryFormat = "senml-json" )`,
		`case "", FormatTLV, FormatSenMLCBOR, FormatSenMLJSON:`,
	} {
		if !strings.Contains(squash(string(src)), want) {
			t.Fatalf("check the CLI against lwm2m-ingest: missing %s", want)
		}
	}
}

func TestLwm2mPreviewTelemetryFormatRendersAndSurvivesUpgrade(t *testing.T) {
	ids, err := ParseLwm2mIdentities(writeIdentitiesFile(t, `[
		{"identity":"p","tenant":"acme","externalId":"a","psk":"`+b64PSK(16)+`","previewTelemetryFormat":"tlv"},
		{"identity":"c","tenant":"acme","externalId":"b","certificateSha256":"`+strings.Repeat("a", 64)+`","previewTelemetryFormat":"senml-cbor"},
		{"identity":"j","tenant":"acme","externalId":"c","psk":"`+b64PSK(16)+`","previewTelemetryFormat":"senml-json"},
		{"identity":"default","tenant":"acme","externalId":"d","psk":"`+b64PSK(16)+`"}
	]`))
	if err != nil {
		t.Fatal(err)
	}
	formats := []any{"tlv", "senml-cbor", "senml-json", nil}
	ch := chartForTest(t)
	check := func(t *testing.T, vals map[string]interface{}) {
		raw := renderAreaConfigDocuments(t, ch, vals)[lwm2mAreaName]
		var cfg struct {
			Security struct {
				Identities []map[string]any `json:"identities"`
			} `json:"security"`
		}
		if err := json.Unmarshal(raw, &cfg); err != nil {
			t.Fatal(err)
		}
		got := cfg.Security.Identities
		if len(got) != len(ids) {
			t.Fatalf("got %d identities, want %d", len(got), len(ids))
		}
		for i, id := range got {
			format, present := id["previewTelemetryFormat"]
			if id["identity"] != ids[i].Identity || format != formats[i] || present != (formats[i] != nil) {
				t.Errorf("unexpected telemetry setting for %s: %v", ids[i].Identity, id)
			}
		}
	}
	previous := helmValues(lwm2mState(ids))
	t.Run("provision", func(t *testing.T) { check(t, previous) })
	t.Run("upgrade without a file", func(t *testing.T) {
		st := lwm2mState(nil)
		st.Evolving = true
		fresh, _, err := releaseValues(t.Context(), ch, st, previous)
		if err != nil {
			t.Fatal(err)
		}
		check(t, fresh)
	})
}

// lwm2mProvisioning must produce the exact chart-values shapes the deployed path
// reads: a security.identities[] binding and an extraEnv secretKeyRef that ties it to
// the Secret dcctl writes by the SAME env var name. It carries no key.
func TestLwm2mProvisioningComposition(t *testing.T) {
	ids := []Lwm2mIdentity{
		{Identity: "h1", PSK: b64PSK(16), Tenant: "acme", ExternalID: "plant-a/s1", DeviceTypeToken: "sensor", AutoRegister: true},
	}
	area := lwm2mProvisioning("dctest", ids)

	key := lwm2mPSKEnv(ids[0])
	if data := lwm2mSecretData(ids); len(data) != 1 || data[key] != ids[0].PSK {
		t.Fatalf("the Secret data must carry the verbatim base64 PSK under the env key: %v", data)
	}
	if anywhere(area, ids[0].PSK) {
		t.Fatal("the area configuration carries the key")
	}

	idents := area["config"].(map[string]interface{})["security"].(map[string]interface{})["identities"].([]interface{})
	i0 := idents[0].(map[string]interface{})
	if i0["identity"] != "h1" || i0["tenant"] != "acme" || i0["externalId"] != "plant-a/s1" || i0["pskEnv"] != key {
		t.Fatalf("identity binding wrong: %v", i0)
	}
	if i0["deviceTypeToken"] != "sensor" || i0["autoRegister"] != true {
		t.Fatalf("deviceTypeToken/autoRegister not carried: %v", i0)
	}

	env := area["extraEnv"].([]interface{})[0].(map[string]interface{})
	ref := env["valueFrom"].(map[string]interface{})["secretKeyRef"].(map[string]interface{})
	// The projection must point back at the SAME secret + key the identity's pskEnv names.
	if env["name"] != key || ref["name"] != "dci-dctest-lwm2m-identities" || ref["key"] != key {
		t.Fatalf("extraEnv secretKeyRef does not tie to the secret: env=%v ref=%v", env, ref)
	}
}

// A certificate identity reaches the area's configuration by its fingerprint and needs no Secret:
// an instance with only such identities upgrades without one, and one that also holds a key does not.
func TestALwm2mCertificateIdentityNeedsNoSecret(t *testing.T) {
	fingerprint := strings.Repeat("a", 64)
	ids, err := ParseLwm2mIdentities(writeIdentitiesFile(t, `[{"identity":"h","tenant":"acme","externalId":"e","certificateSha256":"`+strings.Repeat("a", 64)+`"}]`))
	if err != nil {
		t.Fatal(err)
	}
	area := lwm2mProvisioning("dctest", ids)
	i0 := area["config"].(map[string]interface{})["security"].(map[string]interface{})["identities"].([]interface{})[0].(map[string]interface{})
	if _, key := i0["pskEnv"]; key || i0["certificateSha256"] != fingerprint || len(area["extraEnv"].([]interface{})) != 0 {
		t.Fatalf("certificate identity rendered wrong: %v %v", i0, area["extraEnv"])
	}
	if data := lwm2mSecretData(ids); len(data) != 0 {
		t.Fatalf("the Secret holds %v", data)
	}
	settle := func(ids []Lwm2mIdentity) error {
		st := lwm2mState(nil)
		st.Evolving = true
		previous := map[string]interface{}{"functionalAreas": map[string]interface{}{lwm2mAreaName: lwm2mProvisioning("dctest", ids)}}
		_, err := settleLwm2mIdentities(t.Context(), versionedCluster(), st, previous, nil, map[string]interface{}{})
		return err
	}
	if err := settle(ids); err != nil {
		t.Errorf("an instance with only certificates was refused: %v", err)
	}
	if err := settle(append(ids, lwm2mIDs(b64PSK(16))...)); err == nil {
		t.Error("a missing Secret under a held pre-shared key was not refused")
	}
}

// The area's own certificate is the operator's to name, and reaches lwm2m-ingest alone. The
// environment variable's name is lwm2m-ingest's ServerCertificateDirEnv.
func TestLwm2mServerCertificateIsOffUntilItsSecretIsNamed(t *testing.T) {
	t.Parallel()
	const env = "LWM2M_INGEST_SERVER_CERTIFICATE_DIR"
	overlay, err := LoadValuesOverlay([]string{writeOverlayFile(t, "lwm2m.yaml",
		"functionalAreas:\n  lwm2m-ingest:\n    serverCertificateSecret: lwm2m-tls\n")})
	if err != nil {
		t.Fatalf("serverCertificateSecret was refused: %v", err)
	}
	areas := []interface{}{"user-management", "device-management", "device-state", "command-delivery", "event-sources", "lwm2m-ingest"}
	overlay["enabledFunctionalAreas"] = areas
	on, err := renderChart(t, overlay)
	if err != nil {
		t.Fatal(err)
	}
	off, err := renderChart(t, map[string]interface{}{"enabledFunctionalAreas": areas})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(off, env) || strings.Contains(off, "dc-server-certificate") {
		t.Error("the server certificate rendered without being asked for")
	}
	for _, want := range []string{"secretName: lwm2m-tls", "mountPath: /etc/dc-server-certificate"} {
		if strings.Count(on, want) != 1 {
			t.Errorf("want %q once, got %d", want, strings.Count(on, want))
		}
	}
	for area, p := range podsOf(t, on) {
		if _, ok := p.env[env]; ok != (area == "lwm2m-ingest") {
			t.Errorf("%s: carries %s = %v", area, env, ok)
		}
	}
}

// renderDocs renders the embedded chart through helmValues and returns every manifest
// as a decoded map, so a test can pick out the Secret/ConfigMap/Deployment the
// provisioning produced.
func renderDocs(t *testing.T, vals map[string]interface{}) []map[string]interface{} {
	t.Helper()
	ch, err := loadEmbeddedChart()
	if err != nil {
		t.Fatalf("loading embedded chart: %v", err)
	}
	inst := action.NewInstall(&action.Configuration{})
	inst.ReleaseName = "dc-lwm2m"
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

// The end-to-end proof: a State with --lwm2m-identities, rendered through the SAME
// helmValues → embedded chart a real bootstrap uses, produces the projection chain —
// the identity binding in lwm2m-ingest's mounted config and a Deployment env var that
// names the Secret dcctl writes — and renders NO Secret of its own.
func TestLwm2mIdentitiesRenderEndToEnd(t *testing.T) {
	t.Parallel()
	enabled, err := ResolveEnabledAreas("default", []string{"lwm2m-ingest"})
	if err != nil {
		t.Fatalf("resolving areas: %v", err)
	}
	psk := base64.StdEncoding.EncodeToString([]byte("distinct-device-key-0123456789"))
	st := &State{
		Instance:      "dctest",
		Profile:       "default",
		ImageRegistry: DefaultImageRegistry,
		ImageVersion:  "v0.0.0-test",
		EnabledAreas:  enabled,
		Lwm2mIdentities: []Lwm2mIdentity{
			{Identity: "opaque-1", PSK: psk, Tenant: "acme", ExternalID: "plant-a/s1", DeviceTypeToken: "sensor", AutoRegister: true},
		},
		Values: map[string]string{
			"ingressHost":    "localhost",
			"secretsRootKey": base64.StdEncoding.EncodeToString(make([]byte, 32)),
		},
	}
	docs := renderDocs(t, helmValues(st))

	// 1. The chart renders no Secret for the keys: dcctl writes it, outside the release.
	var lwm2mConfigJSON string
	var lwm2mEnv []interface{}
	for _, d := range docs {
		kind, _ := d["kind"].(string)
		meta, _ := d["metadata"].(map[string]interface{})
		name, _ := meta["name"].(string)
		switch {
		case kind == "Secret" && (name == "dci-dctest-lwm2m-psk" || name == "dci-dctest-lwm2m-identities"):
			t.Fatalf("the chart rendered the LwM2M key Secret %q: it belongs to dcctl, not the release", name)
		case kind == "ConfigMap" && name == "dct-dctest-config":
			if data, ok := d["data"].(map[string]interface{}); ok {
				lwm2mConfigJSON, _ = data["lwm2m-ingest"].(string)
			}
		case kind == "Deployment" && name == "lwm2m-ingest":
			// containers[0].env
			spec := d["spec"].(map[string]interface{})["template"].(map[string]interface{})["spec"].(map[string]interface{})
			c0 := spec["containers"].([]interface{})[0].(map[string]interface{})
			lwm2mEnv, _ = c0["env"].([]interface{})
		}
	}

	for _, d := range docs {
		if anywhere(d, psk) {
			t.Fatal("the pre-shared key is in the rendered manifest")
		}
	}

	// 2. The identity binding reached lwm2m-ingest's mounted per-area config.
	if lwm2mConfigJSON == "" {
		t.Fatal("lwm2m-ingest area config key missing from the microservice ConfigMap")
	}
	var areaCfg struct {
		Security struct {
			Identities []struct {
				Identity   string `json:"identity"`
				PskEnv     string `json:"pskEnv"`
				Tenant     string `json:"tenant"`
				ExternalID string `json:"externalId"`
			} `json:"identities"`
		} `json:"security"`
	}
	if err := json.Unmarshal([]byte(lwm2mConfigJSON), &areaCfg); err != nil {
		t.Fatalf("decoding lwm2m-ingest config: %v (%q)", err, lwm2mConfigJSON)
	}
	if len(areaCfg.Security.Identities) != 1 {
		t.Fatalf("expected 1 identity in the mounted config, got %d", len(areaCfg.Security.Identities))
	}
	id0 := areaCfg.Security.Identities[0]
	if id0.Identity != "opaque-1" || id0.Tenant != "acme" || id0.ExternalID != "plant-a/s1" || id0.PskEnv != lwm2mPSKEnv(st.Lwm2mIdentities[0]) {
		t.Fatalf("identity binding wrong in mounted config: %+v", id0)
	}

	// 3. The Deployment env ties the env var to the Secret (the projection the DTLS
	//    server's ResolveCredentials reads at startup).
	found := false
	for _, e := range lwm2mEnv {
		ev := e.(map[string]interface{})
		if ev["name"] != id0.PskEnv {
			continue
		}
		ref := ev["valueFrom"].(map[string]interface{})["secretKeyRef"].(map[string]interface{})
		if ref["name"] != "dci-dctest-lwm2m-identities" || ref["key"] != id0.PskEnv {
			t.Fatalf("env projection points at the wrong secret/key: %v", ref)
		}
		found = true
	}
	if !found {
		t.Fatalf("lwm2m-ingest Deployment has no %s env projecting the PSK Secret", id0.PskEnv)
	}
}
