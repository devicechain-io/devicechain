// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"slices"
	"strings"
	"testing"
)

// The instance document mounted on an area-bound area is refused, naming every credential path
// and none of the credentials.
func TestAreaBoundLoadRefusesTheInstanceDocument(t *testing.T) {
	_, err := AreaBoundInstanceConfiguration([]byte(richInstanceDocument), "automation")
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
		if _, err := AreaBoundInstanceConfiguration([]byte(doc), "automation"); err == nil {
			t.Errorf("%q loads as an area-bound document", doc)
		}
	}
	if _, err := AreaBoundInstanceConfiguration([]byte(richRuntimeDocument), "device-management"); err == nil {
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
	cfg, err := AreaBoundInstanceConfiguration(reduced, "automation")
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
		_, err := AreaBoundInstanceConfiguration([]byte(tc.doc), "automation")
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
	_, err := AreaBoundInstanceConfiguration([]byte(`{"infrastructure":{"userManagement":{"hostname":"u","port":1}}}`), "automation")
	if err == nil || !strings.Contains(err.Error(), "infrastructure.nats hostname and port are required") {
		t.Errorf("err = %v", err)
	}
}
