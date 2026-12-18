// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// The instance document mounted on an area-bound area is refused, naming every credential path
// and none of the credentials.
func TestAreaBoundLoadRefusesTheInstanceDocument(t *testing.T) {
	_, err := AreaBoundInstanceConfiguration([]byte(richInstanceDocument), "automation", PurposeRuntime)
	if err == nil {
		t.Fatal("the rich instance document loads as an area-bound document")
	}
	for _, path := range []string{
		"infrastructure.serviceAuth.secret",
		"infrastructure.nats.auth.areaPasswords.automation",
		"infrastructure.nats.auth.password",
		"infrastructure.nats.auth.calloutIssuerSeed",
		"infrastructure.secrets.rootKey",
		"persistence.rdb.configuration.password",
		"persistence.rdb.configuration.username",
		"persistence.rdb.configuration.shards.password",
		"persistence.tsdb.configuration.password",
	} {
		if !strings.Contains(err.Error(), path) {
			t.Errorf("the refusal does not name %s: %v", path, err)
		}
	}
	assertNoPlantedValue(t, "the refusal", err.Error())
}

func TestCheckAreaDocumentListsEveryPathSortedAndOnlyPaths(t *testing.T) {
	got, err := CheckAreaDocument([]byte(richInstanceDocument), "automation", PurposeRuntime)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"infrastructure.blob.backend",
		"infrastructure.blob.bucket",
		"infrastructure.commandDelivery.hostname",
		"infrastructure.commandDelivery.port",
		"infrastructure.messaging.wireFormat",
		"infrastructure.nats.auth.areaLogins",
		"infrastructure.nats.auth.areaPasswords.automation",
		"infrastructure.nats.auth.calloutIssuerPublic",
		"infrastructure.nats.auth.calloutIssuerSeed",
		"infrastructure.nats.auth.calloutXKeyPublic",
		"infrastructure.nats.auth.calloutXKeySeed",
		"infrastructure.nats.auth.identityAccount",
		"infrastructure.nats.auth.identityPassword",
		"infrastructure.nats.auth.password",
		"infrastructure.nats.auth.sysPassword",
		"infrastructure.nats.auth.sysUser",
		"infrastructure.nats.auth.user",
		"infrastructure.nats.streamReplicas",
		"infrastructure.secrets.backend",
		"infrastructure.secrets.kekProvider",
		"infrastructure.secrets.rootKey",
		"infrastructure.serviceAuth.secret",
		"persistence.rdb.configuration.password",
		"persistence.rdb.configuration.shards.group",
		"persistence.rdb.configuration.shards.hostname",
		"persistence.rdb.configuration.shards.password",
		"persistence.rdb.configuration.shards.port",
		"persistence.rdb.configuration.shards.sslMode",
		"persistence.rdb.configuration.shards.username",
		"persistence.rdb.configuration.username",
		"persistence.tsdb.configuration.hostname",
		"persistence.tsdb.configuration.password",
		"persistence.tsdb.type",
	}
	if !slices.Equal(got, want) {
		t.Errorf("refused paths:\n got %q\nwant %q", got, want)
	}
	assertNoPlantedValue(t, "the refused paths", strings.Join(got, " "))
}

// The open datastore map: each credential key is refused on its own, and the host keys are not.
func TestCheckAreaDocumentRefusesEachDatastoreCredential(t *testing.T) {
	for _, tc := range []struct{ doc, want string }{
		{`{"persistence":{"rdb":{"configuration":{"hostname":"pg","password":"p"}}}}`, "persistence.rdb.configuration.password"},
		{`{"persistence":{"rdb":{"configuration":{"hostname":"pg","username":"u"}}}}`, "persistence.rdb.configuration.username"},
		{`{"persistence":{"rdb":{"configuration":{"hostname":"pg","shards":[]}}}}`, "persistence.rdb.configuration.shards"},
		{`{"persistence":{"rdb":{"configuration":{"hostname":"pg","shards":[{"password":"p"},{"username":"u"}]}}}}`, "persistence.rdb.configuration.shards.password persistence.rdb.configuration.shards.username"},
		{`{"persistence":{"rdb":{"configuration":{"hostname":"pg","passWord":"p"}}}}`, "persistence.rdb.configuration.passWord"},
		{`{"persistence":{"rdb":{"configuration":{"hostname":"pg","port":5432,"sslMode":"require","maxConnections":4}}}}`, ""},
	} {
		got, err := CheckAreaDocument([]byte(tc.doc), "automation", PurposeRuntime)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Join(got, " ") != tc.want {
			t.Errorf("%s: refused %q, want %q", tc.doc, got, tc.want)
		}
	}
}

func TestCheckAreaDocumentComparesKeysExactly(t *testing.T) {
	for _, tc := range []struct{ doc, want string }{
		// The Go spelling, which encoding/json would decode into the same fields.
		{`{"Infrastructure":{"Nats":{"Hostname":"n","Port":1}}}`, "Infrastructure.Nats.Hostname Infrastructure.Nats.Port"},
		{`{"infrastructure":{"nats":{"hostname":"n","port":1,"PORT":2}}}`, "infrastructure.nats.PORT"},
		{`{"infrastructure":{"serviceauth":{"secret":"s"}}}`, "infrastructure.serviceauth.secret"},
		// A Unicode case fold encoding/json also honours: K (U+212A) folds to k.
		{"{\"infrastructure\":{\"metrics\":{\"enabled\":true},\"tracing\":{\"Known\":1}}}", "infrastructure.tracing.Known"},
	} {
		got, err := CheckAreaDocument([]byte(tc.doc), "automation", PurposeRuntime)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Join(got, " ") != tc.want {
			t.Errorf("%s: refused %q, want %q", tc.doc, got, tc.want)
		}
	}
}

func TestCheckAreaDocumentReportsWhatIsNestedInAnAcceptedLeaf(t *testing.T) {
	got, err := CheckAreaDocument([]byte(`{"infrastructure":{"logging":{"level":{"a":{"b":1},"c":{}}},"http":{"trustedProxies":["x",{"d":1}]}}}`), "automation", PurposeRuntime)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"infrastructure.http.trustedProxies.d", "infrastructure.logging.level.a.b", "infrastructure.logging.level.c"}
	if !slices.Equal(got, want) {
		t.Errorf("refused %q, want %q", got, want)
	}
}

func TestAreaBoundLoadRefusesAnEmptyDocument(t *testing.T) {
	for _, doc := range []string{"", "   ", "\n", "{}", "null"} {
		if _, err := AreaBoundInstanceConfiguration([]byte(doc), "automation", PurposeRuntime); err == nil {
			t.Errorf("%q loads as an area-bound document", doc)
		}
	}
	if _, err := AreaBoundInstanceConfiguration([]byte(richRuntimeDocument), "device-management", PurposeRuntime); err == nil {
		t.Error("a document loads for an area that is not area-bound")
	}
}

// The reduced document loads through the one defaulting path, and the counterweight to every
// refusal above: a document of accepted keys is not refused.
func TestAreaBoundLoadAcceptsTheReducedDocument(t *testing.T) {
	reduced, err := AreaDocument([]byte(richInstanceDocument), "automation", PurposeRuntime)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := AreaBoundInstanceConfiguration(reduced, "automation", PurposeRuntime)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Infrastructure.Nats.Hostname != "nats.dc-system" || cfg.Infrastructure.UserManagement.InternalPort != 8090 {
		t.Errorf("decoded %+v", cfg.Infrastructure)
	}
	if cfg.Infrastructure.Nats.StreamMaxBytes != DefaultStreamMaxBytes || cfg.Infrastructure.Shutdown.DrainSeconds == nil {
		t.Error("defaults were not applied")
	}
	if cfg.Infrastructure.ServiceAuth.Secret != "" || cfg.Infrastructure.Secrets.RootKey != "" || cfg.Infrastructure.Nats.Auth.Password != "" {
		t.Error("a credential reached the area's configuration")
	}
	if _, ok := cfg.Persistence.Rdb.Configuration["password"]; ok {
		t.Error("the database credential reached the area's configuration")
	}
}

func TestAreaBoundLoadErrorsCarryNoValue(t *testing.T) {
	for _, tc := range []struct{ doc, value string }{
		// Out of range for a uint32: encoding/json's own message quotes the number.
		{`{"infrastructure":{"nats":{"hostname":"n","port":987654321987},"userManagement":{"hostname":"u","port":1}}}`, "987654321987"},
		{`{"infrastructure":{"nats":{"hostname":"n","port":"planted-port-text"},"userManagement":{"hostname":"u","port":1}}}`, "planted-port-text"},
		{`{"infrastructure":{"nats":{"hostname":"n","port":1},"userManagement":{"hostname":"u","port":1}}} planted-trailing`, "planted-trailing"},
		{`{"infrastructure":{"nats":{"hostname":"planted-syntax`, "planted-syntax"},
	} {
		_, err := AreaBoundInstanceConfiguration([]byte(tc.doc), "automation", PurposeRuntime)
		if err == nil {
			t.Errorf("%s loads", tc.doc)
			continue
		}
		if strings.Contains(err.Error(), tc.value) {
			t.Errorf("the error quotes the document: %v", err)
		}
	}
}

func TestAreaBoundLoadStillValidates(t *testing.T) {
	// Accepted keys only, but the broker endpoint is missing: Validate's refusal, not a pass.
	_, err := AreaBoundInstanceConfiguration([]byte(`{"infrastructure":{"userManagement":{"hostname":"u","port":1}}}`), "automation", PurposeRuntime)
	if err == nil || !strings.Contains(err.Error(), "infrastructure.nats hostname and port are required") {
		t.Errorf("err = %v", err)
	}
}

// A repeated key is refused, naming its path and no value. The premise is checked first: the
// strict decode MERGES a repeated object (and reuses a map field), while a walk of the decoded
// map sees only the last copy, so without this refusal the walk would pass a credential the
// load then carries.
func TestAreaDocumentRefusesARepeatedKey(t *testing.T) {
	rdbRepeated := `{"infrastructure":{"logging":{"level":"info"}},"persistence":{"rdb":{"type":"postgres",` +
		`"configuration":{"password":"planted-repeat-pw"},"configuration":{"hostname":"pg"}}}}`
	topRepeated := `{"infrastructure":{"serviceAuth":{"secret":"planted-repeat-secret"}},` +
		`"persistence":{"rdb":{"type":"postgres","configuration":{"hostname":"pg"}}},"infrastructure":{"logging":{"level":"info"}}}`
	escapedRepeated := `{"persistence":{"rdb":{"type":"postgres","configuration":{"password":"planted-repeat-pw","passw\u006frd":"x","hostname":"pg"}}}}`

	// Negative control: the hole is real. A plain strict decode loads the hidden credentials.
	for doc, hidden := range map[string]func(*InstanceConfiguration) bool{
		rdbRepeated: func(c *InstanceConfiguration) bool {
			return c.Persistence.Rdb.Configuration["password"] == "planted-repeat-pw"
		},
		topRepeated: func(c *InstanceConfiguration) bool {
			return c.Infrastructure.ServiceAuth.Secret == "planted-repeat-secret"
		},
	} {
		var cfg InstanceConfiguration
		if err := json.Unmarshal([]byte(doc), &cfg); err != nil {
			t.Fatal(err)
		}
		if !hidden(&cfg) {
			t.Fatalf("premise: a strict decode of %s does not carry the repeated credential", doc)
		}
	}

	for _, tc := range []struct{ doc, path string }{
		{rdbRepeated, "persistence.rdb.configuration"},
		{topRepeated, "infrastructure"},
		{escapedRepeated, "persistence.rdb.configuration.password"},
	} {
		_, err := CheckAreaDocument([]byte(tc.doc), "automation", PurposeRuntime)
		if err == nil {
			t.Errorf("CheckAreaDocument passes a repeated key: %s", tc.doc)
			continue
		}
		if !strings.Contains(err.Error(), "repeats the key "+tc.path+";") {
			t.Errorf("the refusal does not name %s: %v", tc.path, err)
		}
		if strings.Contains(err.Error(), "planted-repeat") {
			t.Errorf("the refusal carries a value: %v", err)
		}
		if _, err := AreaBoundInstanceConfiguration([]byte(tc.doc), "automation", PurposeRuntime); err == nil {
			t.Errorf("a document with a repeated key loads: %s", tc.doc)
		}
		if _, err := AreaDocument([]byte(tc.doc), "automation", PurposeRuntime); err == nil {
			t.Errorf("the reducer accepts a repeated key: %s", tc.doc)
		}
	}
}

// The counterweight: the same key in different objects is not a repeat — sibling objects, and
// each element of an array of objects.
func TestAreaDocumentAllowsTheSameKeyInDifferentObjects(t *testing.T) {
	if _, err := AreaBoundInstanceConfiguration([]byte(richRuntimeDocument), "automation", PurposeRuntime); err != nil {
		t.Fatalf("the reduced document (hostname under several objects) is refused: %v", err)
	}
	got, err := CheckAreaDocument([]byte(`{"infrastructure":{"x":[{"a":1},{"a":2}]}}`), "automation", PurposeRuntime)
	if err != nil {
		t.Fatalf("the same key in two array elements is refused as a repeat: %v", err)
	}
	if !slices.Equal(got, []string{"infrastructure.x.a"}) {
		t.Errorf("refused %q", got)
	}
}

// An array element that is not a scalar or null is refused at any depth: a nested array has no
// object to walk, so it must be named by its own path rather than skipped.
func TestNestedArraysAreRefusedThroughBothAPIs(t *testing.T) {
	for _, tc := range []struct{ doc, want string }{
		{`{"persistence":{"rdb":{"configuration":{"hostname":[[{"password":"secret"}]]}}}}`, "persistence.rdb.configuration.hostname"},
		{`{"persistence":{"rdb":{"configuration":{"hostname":[["x"]]}}}}`, "persistence.rdb.configuration.hostname"},
		{`{"persistence":{"rdb":{"configuration":{"hostname":["a",[[]]]}}}}`, "persistence.rdb.configuration.hostname"},
		{`{"infrastructure":{"http":{"trustedProxies":["x",[["y"]]]}}}`, "infrastructure.http.trustedProxies"},
		{`{"infrastructure":{"bogus":[[1]]}}`, "infrastructure.bogus"},
		{`{"infrastructure":{"bogus":{"a":[["s"]]}}}`, "infrastructure.bogus.a"},
	} {
		got, err := CheckAreaDocument([]byte(tc.doc), "automation", PurposeRuntime)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Join(got, " ") != tc.want {
			t.Errorf("%s: refused %q, want %q", tc.doc, got, tc.want)
		}
		if _, err := AreaBoundInstanceConfiguration([]byte(tc.doc), "automation", PurposeRuntime); err == nil {
			t.Errorf("%s: loads as an area-bound document", tc.doc)
		} else if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: the refusal does not name %s: %v", tc.doc, tc.want, err)
		}
	}
}

// 🔴 THE MIGRATION JOB'S DOCUMENT LOADS FOR ITS OWN PURPOSE AND NO OTHER. The migrate reduction
// carries the database configuration in full, owner credential included, and no endpoint: it
// loads for PurposeMigrate, keeping that credential, and Validate's endpoint requirement (the
// broker, user-management), which no migration needs, is not asked of it. The controls are the
// same bytes loaded for the runtime purpose, refused for the credential they carry, and the
// runtime and instance documents loaded for the migrate purpose, refused for their endpoints and
// shared secrets.
func TestAreaBoundLoadOfTheMigrateDocument(t *testing.T) {
	migrate, err := AreaDocument([]byte(richInstanceDocument), "automation", PurposeMigrate)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := AreaBoundInstanceConfiguration(migrate, "automation", PurposeMigrate)
	if err != nil {
		t.Fatalf("the migrate document does not load for the migrate purpose: %v", err)
	}
	if got := cfg.Persistence.Rdb.Configuration["username"]; got != plantedRdbUser {
		t.Errorf("the migrate load lost the owner's login: username %v", got)
	}
	if cfg.Infrastructure.Nats.StreamMaxBytes != DefaultStreamMaxBytes {
		t.Error("defaults were not applied")
	}

	// Control: the same bytes, loaded as a serving pod's, are refused for the credential.
	_, err = AreaBoundInstanceConfiguration(migrate, "automation", PurposeRuntime)
	if err == nil || !strings.Contains(err.Error(), "persistence.rdb.configuration.password") {
		t.Errorf("the migrate document loads for the runtime purpose: %v", err)
	}
	assertNoPlantedValue(t, "the runtime refusal", errString(err))

	for name, doc := range map[string]string{"the runtime document": richRuntimeDocument, "the instance document": richInstanceDocument} {
		_, err := AreaBoundInstanceConfiguration([]byte(doc), "automation", PurposeMigrate)
		if err == nil || !strings.Contains(err.Error(), "infrastructure.") {
			t.Errorf("%s loads for the migrate purpose: %v", name, err)
		}
		assertNoPlantedValue(t, name+"'s refusal", errString(err))
	}
}

// A migrate document that names no relational store has nothing to migrate with, and is refused
// rather than started on defaults. An unknown purpose is refused outright.
func TestAreaBoundMigrateLoadStillValidates(t *testing.T) {
	_, err := AreaBoundInstanceConfiguration([]byte(`{"persistence":{"rdb":{"type":"postgres"}}}`), "automation", PurposeMigrate)
	if err == nil || !strings.Contains(err.Error(), "relational store") {
		t.Errorf("a migrate document with no store configuration: err = %v", err)
	}
	if _, err := AreaBoundInstanceConfiguration([]byte(`{"persistence":{"rdb":{"type":"postgres","configuration":{"hostname":"pg"}}}}`), "automation", "other"); err == nil {
		t.Error("an unknown purpose loads")
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
