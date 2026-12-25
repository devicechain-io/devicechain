// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package charttest

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
)

const (
	inlineRoot     = "instance:\n  config:\n    infrastructure:\n      secrets: {rootKey: " + rootKeyFixture + "}\n"
	scopeRulePath  = "functionalAreas.user-management.unscopedClientCredentials"
	scopeRuleValue = "name: DC_UNSCOPED_CLIENT_CREDENTIALS\n              value: "
)

func noError(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// refusedNaming fails unless err is a refusal that contains every one of want.
func refusedNaming(t *testing.T, err error, want ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("the chart rendered")
	}
	for _, w := range want {
		if !strings.Contains(err.Error(), w) {
			t.Fatalf("the refusal does not say %q: %v", w, err)
		}
	}
}

// renderValues renders the chart as `helm template -f` does, with the values schema checked or
// skipped (--skip-schema-validation).
func renderValues(t *testing.T, input string, skipSchema bool) (string, error) {
	t.Helper()
	ch, err := loader.LoadDir("../helm/devicechain")
	noError(t, err)
	vals, err := chartutil.ReadValues([]byte(input))
	noError(t, err)
	data, err := chartutil.ToRenderValuesWithSchemaValidation(ch, vals, chartutil.ReleaseOptions{Name: "test"}, nil, skipSchema)
	if err != nil {
		return "", err
	}
	files, err := engine.Render(ch, data)
	return files["devicechain/templates/deployment.yaml"], err
}

// The setting left anywhere but its one place would leave the rule off without a word. The
// chart has to say so itself: dcctl's overlay check is not in the path of a direct Helm install.
func TestTheScopeRuleIsRefusedWhereItWouldDoNothing(t *testing.T) {
	area := func(name, setting string) string {
		return inlineRoot + "functionalAreas:\n  " + name + ": {" + setting + "}\n"
	}
	for name, tc := range map[string]struct{ values, want string }{
		"another area":               {area("device-management", "unscopedClientCredentials: enforce"), "functionalAreas.device-management.unscopedClientCredentials"},
		"a misspelled area":          {area("user-managment", "unscopedClientCredentials: enforce"), "functionalAreas.user-managment.unscopedClientCredentials"},
		"an area in another case":    {area("User-Management", "unscopedClientCredentials: enforce"), "functionalAreas.User-Management.unscopedClientCredentials"},
		"observe on another area":    {area("device-management", "unscopedClientCredentials: observe"), "functionalAreas.device-management.unscopedClientCredentials"},
		"null on another area":       {area("device-state", "unscopedClientCredentials: null"), "functionalAreas.device-state.unscopedClientCredentials"},
		"a key in another case":      {area("user-management", "UnscopedClientCredentials: enforce"), "functionalAreas.user-management.UnscopedClientCredentials"},
		"null":                       {area("user-management", "unscopedClientCredentials: null"), scopeRulePath},
		"empty":                      {area("user-management", "unscopedClientCredentials: ''"), scopeRulePath},
		"an unknown mode":            {area("user-management", "unscopedClientCredentials: refuse"), scopeRulePath},
		"a misspelled area's config": {area("user-managment", "config: {unscopedClientCredentials: enforce}"), "functionalAreas.user-managment.config.unscopedClientCredentials"},
		"the area's config":          {area("user-management", "config: {unscopedClientCredentials: enforce}"), "functionalAreas.user-management.config.unscopedClientCredentials"},
		"config in another case":     {area("device-state", "Config: {UnscopedClientCredentials: observe}"), "functionalAreas.device-state.Config.UnscopedClientCredentials"},
		"a mode in another case":     {area("user-management", "unscopedClientCredentials: Enforce"), scopeRulePath},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := renderValues(t, tc.values, false)
			refusedNaming(t, err)
			_, err = renderValues(t, tc.values, true)
			refusedNaming(t, err, tc.want, scopeRulePath) // the key that works, too
		})
	}
	// Absent is the default: a values file reused from an earlier release has no such key.
	for setting, want := range map[string]string{
		"": "observe", "unscopedClientCredentials: observe": "observe", "unscopedClientCredentials: enforce": "enforce",
	} {
		out, err := renderValues(t, area("user-management", setting), false)
		noError(t, err)
		if strings.Count(out, scopeRuleValue) != 1 || !strings.Contains(out, scopeRuleValue+`"`+want+`"`) {
			t.Fatalf("%q did not render %s once", setting, want)
		}
	}
}

// Every pod mounts the instance document, and a v1.17 pod does not start on enforce in it. The
// services' decoder folds case, so each spelling is the same key to them.
func TestTheScopeRuleIsRefusedInTheSharedDocument(t *testing.T) {
	config := func(infra, ta, key, value string) string {
		return "instance:\n  config:\n    infrastructure:\n      secrets: {rootKey: " + rootKeyFixture + "}\n" +
			map[bool]string{true: "", false: "    " + infra + ":\n"}[infra == "infrastructure"] +
			"      " + ta + ": {" + key + ": " + value + "}\n"
	}
	for name, values := range map[string]string{
		"Infrastructure": config("Infrastructure", "tokenAudience", "unscopedClientCredentials", "enforce"),
		"TokenAudience":  config("infrastructure", "TokenAudience", "unscopedClientCredentials", "enforce"),
		"the key":        config("infrastructure", "tokenAudience", "UnscopedClientCredentials", "enforce"),
		"all three":      config("INFRASTRUCTURE", "TOKENAUDIENCE", "UNSCOPEDCLIENTCREDENTIALS", "enforce"),
		// encoding/json folds U+017F to s and U+212A to k.
		"a folded letter":  config("infra\u017ftructure", "to\u212aenAudience", "un\u017fcopedClientCredentials", "enforce"),
		"the exact path":   config("infrastructure", "tokenAudience", "unscopedClientCredentials", "enforce"),
		"an unknown value": config("infrastructure", "TokenAudience", "unscopedClientCredentials", "Enforce"),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := renderValues(t, values, false)
			refusedNaming(t, err)
			_, err = renderValues(t, values, true)
			refusedNaming(t, err, "instance.config sets ", scopeRulePath)
		})
	}
	for _, value := range []string{"observe", `""`} {
		_, err := renderValues(t, config("infrastructure", "tokenAudience", "unscopedClientCredentials", value), false)
		noError(t, err) // v1.17 took both
	}
}

// With instance.existingSecret the chart renders no document from instance.config, so a rule set
// there would be dropped. It is refused like any other misplaced one.
func TestTheScopeRuleIsRefusedInTheInlineConfigBesideAnExternalSecret(t *testing.T) {
	values := func(ta, mode string) string {
		return "instance:\n  existingRootKeySecret: " + rootKeySecret + "\n  existingSecret: " + configSecret +
			"\n  areaMigrateConfigChecksums: {device-management: cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc}\n  existingSecretChecksum: " + strings.Repeat("a", 64) +
			"\n  config: {infrastructure: {" + ta + ": {unscopedClientCredentials: " + mode + "}}}\n" +
			"metrics: {natsBrokerHost: dc-nats}\n"
	}
	_, err := renderValues(t, values("tokenAudience", "observe"), true)
	noError(t, err)
	for _, ta := range []string{"tokenAudience", "TokenAudience"} {
		_, err := renderValues(t, values(ta, "enforce"), true)
		refusedNaming(t, err, "instance.config sets infrastructure."+ta+".unscopedClientCredentials", scopeRulePath)
	}
}

// An extraSecrets entry is written after the live Secret was read, so one that names a document an
// area mounts could put there what the check just refused. The name is refused whether or not the
// Secret exists, in both modes of supplying the instance document.
func TestExtraSecretsCannotWriteAnAreasConfiguration(t *testing.T) {
	sum := strings.Repeat("a", 64)
	external := "instance:\n  existingRootKeySecret: " + rootKeySecret + "\n  existingSecret: " + configSecret +
		"\n  existingSecretChecksum: " + sum + "\n  areaConfigChecksums: {automation: " + sum +
		"}\n  areaMigrateConfigChecksums: {automation: " + sum + ", device-management: " + sum + "}\n  areaDatabaseSecrets: {automation: dci-devicechain-db-automation}\n"
	const area = "dci-devicechain-config-automation"
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	clean := `{"instance":"` + b64(`{"infrastructure":{}}`) + `"}`
	// The Secrets the external source needs: the root key and the instance documents.
	live := func(extra ...string) map[string]string {
		out := map[string]string{
			rootKeySecret: `{"rootKey":"` + b64(rootKeyFixture) + `"}`,
			configSecret: `{"instance":"` + b64(`{"infrastructure":{"secrets":{"rootKey":"`+rootKeyFixture+`"}}}`) +
				`","instance-runtime":"` + b64(`{"infrastructure":{}}`) + `"}`,
		}
		for _, name := range extra {
			out[name] = clean
		}
		return out
	}
	for source, instance := range map[string]string{"external": external, "inline": inlineRoot + "      nats: {auth: {user: broker-user}}\n  areaDatabaseSecrets: {automation: dci-devicechain-db-automation}\n"} {
		values := func(areas, name string) string {
			return "enabledFunctionalAreas: [" + areas + "]\n" + instance + "metrics: {natsBrokerHost: dc-nats}\n" +
				"extraSecrets:\n  - {name: " + name + ", stringData: {instance: '{}'}}\n"
		}
		const with, without = "user-management, device-management, automation", "user-management, device-management"
		for _, name := range []string{area, area + "-migrate"} {
			t.Run(source+" "+name, func(t *testing.T) {
				for state, secrets := range map[string]map[string]string{"absent": live(), "already there": live(name)} {
					_, err := renderWithRootKeyLookup(t, values(with, name), secrets)
					if err == nil {
						t.Fatalf("%s: the chart rendered", state)
					}
					refusedNaming(t, err, "extraSecrets cannot write the reserved Secret "+name)
				}
			})
		}
		// device-management's preflight document is reserved in every profile, automation or not.
		const preflightDoc = "dci-devicechain-config-device-management-migrate"
		for _, areas := range []string{with, without} {
			if source == "external" && areas == without {
				continue
			}
			t.Run(source+" "+preflightDoc+" "+areas, func(t *testing.T) {
				_, err := renderWithRootKeyLookup(t, values(areas, preflightDoc), live())
				if err == nil {
					t.Fatal("the chart rendered")
				}
				refusedNaming(t, err, "extraSecrets cannot write the reserved Secret "+preflightDoc)
			})
		}
		// Only those names, and only while the area runs.
		for areas, name := range map[string]string{with: area + "-extra", without: area} {
			if source == "external" && areas == without {
				continue // the area's checksums are refused without the area
			}
			_, err := renderWithRootKeyLookup(t, values(areas, name), live())
			noError(t, err)
		}
	}
}

// Under instance.existingSecret the chart does not write the documents, but it can read them.
func TestTheScopeRuleIsRefusedInAnExternalDocument(t *testing.T) {
	const (
		mount   = "dci-devicechain-config-mount-0123456789abcdef"
		area    = "dci-devicechain-config-automation"
		migrate = area + "-migrate"
	)
	document := func(rootKey, ta string) []byte {
		secrets := ""
		if rootKey != "" {
			secrets = `"secrets":{"rootKey":"` + rootKey + `"},`
		}
		return []byte(`{"infrastructure":{` + secrets + `"` + ta + `}}`)
	}
	const (
		clean   = `tokenAudience":{"unscopedClientCredentials":"observe"`
		planted = `TokenAudience":{"unscopedClientCredentials":"enforce"`
	)
	render := func(t *testing.T, secret, entry string) error {
		t.Helper()
		live := map[string]string{rootKeySecret: `{"rootKey":"` + base64.StdEncoding.EncodeToString([]byte(rootKeyFixture)) + `"}`}
		for name, entries := range map[string][]string{
			configSecret: {"instance", "instance-runtime"}, mount: {"instance", "instance-runtime"}, area: {"instance"}, migrate: {"instance"},
		} {
			data := map[string][]byte{}
			for _, e := range entries {
				key, ta := "", clean
				if e == "instance" && (name == configSecret || name == mount) {
					key = rootKeyFixture
				}
				if name == secret && e == entry {
					ta = planted
				}
				data[e] = document(key, ta+"}")
			}
			raw, err := json.Marshal(data)
			noError(t, err)
			live[name] = string(raw)
		}
		sum := strings.Repeat("a", 64)
		_, err := renderWithRootKeyLookup(t, "enabledFunctionalAreas: [user-management, device-management, automation]\n"+
			"instance:\n  existingRootKeySecret: "+rootKeySecret+"\n  existingSecret: "+configSecret+
			"\n  existingSecretChecksum: "+sum+"\n  configMountSecret: "+mount+
			"\n  areaConfigChecksums: {automation: "+sum+"}\n  areaMigrateConfigChecksums: {automation: "+sum+", device-management: "+sum+"}\n  areaDatabaseSecrets: {automation: dci-devicechain-db-automation}\n"+
			"metrics: {natsBrokerHost: dc-nats}\n", live)
		return err
	}
	noError(t, render(t, "", ""))
	for _, tc := range [][2]string{
		{configSecret, "instance"}, {configSecret, "instance-runtime"}, {mount, "instance"}, {mount, "instance-runtime"},
		{area, "instance"}, {migrate, "instance"},
	} {
		t.Run(tc[0]+" "+tc[1], func(t *testing.T) {
			refusedNaming(t, render(t, tc[0], tc[1]),
				tc[0]+" entry "+tc[1]+" sets infrastructure.TokenAudience.unscopedClientCredentials", scopeRulePath)
		})
	}
}
