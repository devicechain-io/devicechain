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
		"another area":            {area("device-management", "unscopedClientCredentials: enforce"), "functionalAreas.device-management.unscopedClientCredentials"},
		"a misspelled area":       {area("user-managment", "unscopedClientCredentials: enforce"), "functionalAreas.user-managment.unscopedClientCredentials"},
		"an area in another case": {area("User-Management", "unscopedClientCredentials: enforce"), "functionalAreas.User-Management.unscopedClientCredentials"},
		"observe on another area": {area("device-management", "unscopedClientCredentials: observe"), "functionalAreas.device-management.unscopedClientCredentials"},
		"null on another area":    {area("device-state", "unscopedClientCredentials: null"), "functionalAreas.device-state.unscopedClientCredentials"},
		"a key in another case":   {area("user-management", "UnscopedClientCredentials: enforce"), "functionalAreas.user-management.UnscopedClientCredentials"},
		"null":                    {area("user-management", "unscopedClientCredentials: null"), scopeRulePath},
		"empty":                   {area("user-management", "unscopedClientCredentials: ''"), scopeRulePath},
		"an unknown mode":         {area("user-management", "unscopedClientCredentials: refuse"), scopeRulePath},
		"a mode in another case":  {area("user-management", "unscopedClientCredentials: Enforce"), scopeRulePath},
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
			"\n  areaConfigChecksums: {automation: "+sum+"}\n  areaMigrateConfigChecksums: {automation: "+sum+"}\n  areaDatabaseSecrets: {automation: dci-devicechain-db-automation}\n"+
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
