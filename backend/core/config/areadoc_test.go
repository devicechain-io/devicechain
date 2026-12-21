// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// Planted values. Each one is a credential, or stands in for one, that must never reach a
// runtime document or an error message.
const (
	plantedServiceSecret  = "planted-service-auth-secret-7f3a"
	plantedRootKey        = "cGxhbnRlZC1yb290LWtleS1wbGFudGVkLXJvb3Qta2V5"
	plantedNatsPassword   = "planted-nats-shared-password-91c2"
	plantedAreaPassword   = "planted-area-password-4d1e"
	plantedSysPassword    = "planted-sys-password-0b77"
	plantedIdentityPass   = "planted-identity-password-a3f0"
	plantedCalloutSeed    = "SAPLANTEDCALLOUTISSUERSEED"
	plantedXKeySeed       = "SXPLANTEDCALLOUTXKEYSEED"
	plantedRdbPassword    = "planted-rdb-password-55aa"
	plantedRdbUser        = "planted-rdb-user"
	plantedShardPassword  = "planted-shard-password-e9e9"
	plantedTsdbPassword   = "planted-tsdb-password-c4c4"
	plantedBlobBucketName = "planted-bucket"
)

var plantedValues = []string{
	plantedServiceSecret, plantedRootKey, plantedNatsPassword, plantedAreaPassword,
	plantedSysPassword, plantedIdentityPass, plantedCalloutSeed, plantedXKeySeed,
	plantedRdbPassword, plantedRdbUser, plantedShardPassword, plantedTsdbPassword,
	plantedBlobBucketName,
}

// richInstanceDocument is an instance document of the shape the chart renders: every
// runtime-allowed key, beside every credential the instance document carries.
const richInstanceDocument = `{
  "infrastructure": {
    "userManagement": {"hostname": "dc-user-management", "port": 8080, "internalPort": 8090},
    "deviceManagement": {"hostname": "dc-device-management", "port": 8080},
    "commandDelivery": {"hostname": "dc-command-delivery", "port": 8080},
    "nats": {
      "hostname": "nats.dc-system", "port": 4222, "streamReplicas": 3,
      "tls": {"enabled": true, "ca": "-----BEGIN CERTIFICATE-----\nplanted-ca\n-----END CERTIFICATE-----\n"},
      "auth": {
        "user": "dc", "password": "` + plantedNatsPassword + `",
        "sysUser": "sys", "sysPassword": "` + plantedSysPassword + `",
        "identityAccount": true, "identityPassword": "` + plantedIdentityPass + `",
        "calloutIssuerPublic": "APUBLIC", "calloutIssuerSeed": "` + plantedCalloutSeed + `",
        "calloutXKeyPublic": "XPUBLIC", "calloutXKeySeed": "` + plantedXKeySeed + `",
        "areaLogins": true, "areaPasswords": {"automation": "` + plantedAreaPassword + `"}
      }
    },
    "serviceAuth": {"secret": "` + plantedServiceSecret + `"},
    "secrets": {"backend": "postgres", "kekProvider": "instance", "rootKey": "` + plantedRootKey + `"},
    "blob": {"backend": "s3", "bucket": "` + plantedBlobBucketName + `"},
    "tracing": {"enabled": true, "protocol": "grpc", "endpoint": "otel:4317", "insecure": true, "samplingRatio": 0.25},
    "metrics": {"enabled": true},
    "logging": {"level": "debug"},
    "shutdown": {"drainSeconds": 5, "terminationGracePeriodSeconds": 30},
    "graphql": {"maxSubscriptionMessageBytes": 4194304},
    "http": {"trustedProxies": ["10.0.0.0/8"]},
    "messaging": {"wireFormat": "json"},
    "tokenAudience": {"enforcement": "enforce", "areaBaseUrl": "https://dc.example.com/api",
      "mcpResources": ["https://dc.example.com/api/mcp"], "externalResources": []}
  },
  "persistence": {
    "rdb": {"type": "postgres", "configuration": {
      "hostname": "pg", "port": 5432, "sslMode": "prefer", "maxConnections": 10,
      "username": "` + plantedRdbUser + `", "password": "` + plantedRdbPassword + `",
      "shards": [{"group": 1, "hostname": "pg-1", "port": 5432, "username": "s1", "password": "` + plantedShardPassword + `", "sslMode": "prefer"}]
    }},
    "tsdb": {"type": "postgres", "configuration": {"hostname": "ts", "password": "` + plantedTsdbPassword + `"}}
  }
}`

// The exact bytes the runtime reducer must write for richInstanceDocument: the allow-listed
// leaves, sorted, HTML-escaped, no trailing newline.
const richRuntimeDocument = `{"infrastructure":{"deviceManagement":{"hostname":"dc-device-management","port":8080},` +
	`"graphql":{"maxSubscriptionMessageBytes":4194304},"http":{"trustedProxies":["10.0.0.0/8"]},` +
	`"logging":{"level":"debug"},"metrics":{"enabled":true},` +
	`"nats":{"hostname":"nats.dc-system","port":4222,"tls":{"ca":"-----BEGIN CERTIFICATE-----\nplanted-ca\n-----END CERTIFICATE-----\n","enabled":true}},` +
	`"shutdown":{"drainSeconds":5,"terminationGracePeriodSeconds":30},` +
	`"tokenAudience":{"areaBaseUrl":"https://dc.example.com/api","enforcement":"enforce","externalResources":[],"mcpResources":["https://dc.example.com/api/mcp"]},` +
	`"tracing":{"enabled":true,"endpoint":"otel:4317","insecure":true,"protocol":"grpc","samplingRatio":0.25},` +
	`"userManagement":{"hostname":"dc-user-management","internalPort":8090,"port":8080}},` +
	`"persistence":{"rdb":{"configuration":{"hostname":"pg","maxConnections":10,"port":5432,"sslMode":"prefer"},"type":"postgres"}}}`

func assertNoPlantedValue(t *testing.T, what string, text string) {
	t.Helper()
	for _, v := range plantedValues {
		if strings.Contains(text, v) {
			t.Errorf("%s carries planted value %q", what, v)
		}
	}
}

func TestAreaDocumentRuntimeIsExactlyTheAllowList(t *testing.T) {
	got, err := AreaDocument([]byte(richInstanceDocument), "automation", PurposeRuntime)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != richRuntimeDocument {
		t.Errorf("runtime document:\n got %s\nwant %s", got, richRuntimeDocument)
	}
	assertNoPlantedValue(t, "the runtime document", string(got))
}

// The counterweight to the test above: the migrate document is the database configuration in
// full, credential and shards included, and nothing else.
func TestAreaDocumentMigrateKeepsTheDatabaseCredential(t *testing.T) {
	got, err := AreaDocument([]byte(richInstanceDocument), "automation", PurposeMigrate)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"persistence":{"rdb":{"configuration":{"hostname":"pg","maxConnections":10,"password":"` + plantedRdbPassword +
		`","port":5432,"shards":[{"group":1,"hostname":"pg-1","password":"` + plantedShardPassword +
		`","port":5432,"sslMode":"prefer","username":"s1"}],"sslMode":"prefer","username":"` + plantedRdbUser + `"},"type":"postgres"}}}`
	if string(got) != want {
		t.Errorf("migrate document:\n got %s\nwant %s", got, want)
	}
}

// A migrate-only area (device-management's replacement preflight) gets the same database-only
// document an area-bound area's migration Job does, loads it for that purpose, and is refused a
// runtime reduction and the instance document.
func TestAMigrateOnlyAreaGetsTheDatabaseDocumentAlone(t *testing.T) {
	for _, area := range MigrateDocumentAreas() {
		if slices.Contains(AreaDocumentAreas(), area) {
			t.Errorf("%s is both area-bound and migrate-only", area)
		}
		got, err := AreaDocument([]byte(richInstanceDocument), area, PurposeMigrate)
		if err != nil {
			t.Fatal(err)
		}
		want, err := AreaDocument([]byte(richInstanceDocument), "automation", PurposeMigrate)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != string(want) {
			t.Errorf("%s migrate document:\n got %s\nwant %s", area, got, want)
		}
		if _, err := AreaBoundInstanceConfiguration(got, area, PurposeMigrate); err != nil {
			t.Errorf("%s does not load its own migrate document: %v", area, err)
		}
		if _, err := AreaDocument([]byte(richInstanceDocument), area, PurposeRuntime); err == nil {
			t.Errorf("%s was given a runtime reduction", area)
		}
		if _, err := AreaBoundInstanceConfiguration([]byte(richInstanceDocument), area, PurposeMigrate); err == nil {
			t.Errorf("%s loaded the instance document for its migrate purpose", area)
		}
	}
	if len(MigrateDocumentAreas()) == 0 {
		t.Fatal("no migrate-only area: device-management's replacement preflight reads the database through one")
	}
}

func TestAreaDocumentOutputPassesCheckAndIsIdempotent(t *testing.T) {
	for _, purpose := range []Purpose{PurposeRuntime, PurposeMigrate} {
		t.Run(string(purpose), func(t *testing.T) {
			once, err := AreaDocument([]byte(richInstanceDocument), "automation", purpose)
			if err != nil {
				t.Fatal(err)
			}
			refused, err := CheckAreaDocument(once, "automation", purpose)
			if err != nil {
				t.Fatal(err)
			}
			if len(refused) != 0 {
				t.Errorf("the reducer's own output is refused: %v", refused)
			}
			twice, err := AreaDocument(once, "automation", purpose)
			if err != nil {
				t.Fatal(err)
			}
			if string(once) != string(twice) {
				t.Errorf("not idempotent:\n once %s\ntwice %s", once, twice)
			}
		})
	}
	// Negative control: the same check refuses the unreduced document, so the green above is
	// the reducer's doing and not a check that passes everything.
	refused, err := CheckAreaDocument([]byte(richInstanceDocument), "automation", PurposeRuntime)
	if err != nil {
		t.Fatal(err)
	}
	if len(refused) == 0 {
		t.Fatal("CheckAreaDocument accepts the rich instance document")
	}
}

// An unknown key planted at every depth the allow-list reaches is absent from the output.
func TestAreaDocumentDropsAnUnknownKeyAtAnyDepth(t *testing.T) {
	_, accept, err := AreaDocumentPaths(PurposeRuntime)
	if err != nil {
		t.Fatal(err)
	}
	prefixes := map[string]bool{"": true}
	for _, p := range accept {
		parts := strings.Split(p, ".")
		for i := 1; i < len(parts); i++ {
			prefixes[strings.Join(parts[:i], ".")] = true
		}
	}
	for prefix := range prefixes {
		t.Run("at "+prefix, func(t *testing.T) {
			var doc map[string]any
			if err := json.Unmarshal([]byte(richInstanceDocument), &doc); err != nil {
				t.Fatal(err)
			}
			obj := doc
			if prefix != "" {
				for _, key := range strings.Split(prefix, ".") {
					obj = obj[key].(map[string]any)
				}
			}
			obj["plantedUnknownKey"] = map[string]any{"password": plantedServiceSecret}
			raw, _ := json.Marshal(doc)
			got, err := AreaDocument(raw, "automation", PurposeRuntime)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != richRuntimeDocument {
				t.Errorf("the planted key changed the output:\n got %s", got)
			}
		})
	}
}

func TestAreaDocumentRefusesACaseVariantOfAnAllowedKey(t *testing.T) {
	for _, tc := range []struct {
		doc     string
		purpose Purpose
	}{
		{`{"Infrastructure":{"nats":{"hostname":"n","port":1}}}`, PurposeRuntime},
		{`{"infrastructure":{"NATS":{"hostname":"n","port":1}}}`, PurposeRuntime},
		{`{"infrastructure":{"nats":{"hostname":"n","Port":1}}}`, PurposeRuntime},
		{`{"persistence":{"rdb":{"configuration":{"PASSWORD":"x","hostname":"h"}}}}`, PurposeMigrate},
		{`{"persistence":{"rdb":{"configuration":{"shards":[{"HostName":"x"}],"hostname":"h"}}}}`, PurposeMigrate},
	} {
		out, err := AreaDocument([]byte(tc.doc), "automation", tc.purpose)
		if err == nil {
			t.Errorf("%s (%s): reduced to %s, want a refusal", tc.doc, tc.purpose, out)
			continue
		}
		if !strings.Contains(err.Error(), "only when case is ignored") {
			t.Errorf("%s (%s): %v", tc.doc, tc.purpose, err)
		}
	}
	// Control: the exact spelling of the same documents reduces.
	if _, err := AreaDocument([]byte(`{"infrastructure":{"nats":{"hostname":"n","port":1}}}`), "automation", PurposeRuntime); err != nil {
		t.Errorf("the exactly spelt document is refused: %v", err)
	}
	// A key that is a case variant only of a key of ANOTHER purpose is not this purpose's
	// concern: it is dropped like any other key outside the list.
	out, err := AreaDocument([]byte(`{"persistence":{"rdb":{"configuration":{"PASSWORD":"x","hostname":"h"}}}}`), "automation", PurposeRuntime)
	if err != nil || string(out) != `{"persistence":{"rdb":{"configuration":{"hostname":"h"}}}}` {
		t.Errorf("runtime reduction = %s, %v", out, err)
	}
}

func TestAreaDocumentRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, doc, area string
		purpose         Purpose
		want            string
	}{
		{"not area-bound", richInstanceDocument, "device-management", PurposeRuntime, "not an area-bound area"},
		{"not area-bound", richInstanceDocument, "event-management", PurposeMigrate, "not an area-bound area"},
		{"unknown purpose", richInstanceDocument, "automation", "serve", "unknown purpose"},
		{"empty purpose", richInstanceDocument, "automation", "", "unknown purpose"},
		{"empty", "", "automation", PurposeRuntime, "the document is empty"},
		{"whitespace", " \n\t ", "automation", PurposeRuntime, "the document is empty"},
		{"empty object", "{}", "automation", PurposeRuntime, "the document is empty"},
		{"null", "null", "automation", PurposeRuntime, "not a JSON object"},
		{"array", "[]", "automation", PurposeRuntime, "not a JSON object"},
		{"not JSON", `{"infrastructure": ` + plantedServiceSecret, "automation", PurposeRuntime, "not valid JSON"},
		{"trailing", `{"logging":1} {}`, "automation", PurposeRuntime, "trailing data"},
		{"nothing kept", `{"infrastructure":{"serviceAuth":{"secret":"` + plantedServiceSecret + `"}}}`, "automation", PurposeRuntime, "none of the keys"},
		{"object in a leaf", `{"infrastructure":{"logging":{"level":{"secret":"` + plantedServiceSecret + `"}}}}`, "automation", PurposeRuntime, "infrastructure.logging.level holds an object"},
		{"scalar for an object", `{"infrastructure":{"nats":"` + plantedServiceSecret + `"}}`, "automation", PurposeRuntime, "infrastructure.nats holds a value"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := AreaDocument([]byte(tc.doc), tc.area, tc.purpose)
			if err == nil {
				t.Fatalf("reduced to %s, want an error containing %q", out, tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q, want it to contain %q", err, tc.want)
			}
			assertNoPlantedValue(t, "the error", err.Error())
		})
	}
}

// The lists: sorted and unique in the source (so a review reads them), emit inside accept, and
// every path a real field. A typo in a path would otherwise drop a setting silently.
func TestAreaDocumentPathsAreWellFormed(t *testing.T) {
	for purpose, lists := range areaDocumentPaths {
		if !slices.IsSorted(lists.emit) || len(slices.Compact(slices.Clone(lists.emit))) != len(lists.emit) {
			t.Errorf("%s emit list is not sorted and unique", purpose)
		}
		// (That every emitted path is accepted is not asserted here: AreaDocumentPaths builds
		// accept by appending acceptOnly to emit, so it could not fail. The behaviour is
		// TestAnAcceptOnlyKeyLoadsButIsNotEmitted.)
		_, accept, err := AreaDocumentPaths(purpose)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range accept {
			if !pathNamesAField(p) {
				t.Errorf("%s: %s names no field of InstanceConfiguration", purpose, p)
			}
		}
	}
	// Control: the field check is not vacuous.
	if pathNamesAField("infrastructure.tracing.samplingRatoi") {
		t.Error("pathNamesAField accepts a misspelt path")
	}
}

// rdbMapKeys are the keys rdb.PostgresConfig and rdb.ShardConfig decode. core/config cannot
// import core/rdb, so they are restated; core/rdb's strict decode refuses anything else.
var rdbMapKeys = map[string][]string{
	"":       {"hostname", "maxConnections", "password", "port", "sslMode", "username", "shards"},
	"shards": {"group", "hostname", "password", "port", "sslMode", "username"},
}

func pathNamesAField(path string) bool {
	parts := strings.Split(path, ".")
	t := reflect.TypeOf(InstanceConfiguration{})
	for i, key := range parts {
		for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice {
			t = t.Elem()
		}
		if t.Kind() == reflect.Map {
			rest := parts[i:]
			switch {
			case len(rest) == 1:
				return slices.Contains(rdbMapKeys[""], rest[0])
			case len(rest) == 2 && rest[0] == "shards":
				return slices.Contains(rdbMapKeys["shards"], rest[1])
			}
			return false
		}
		if t.Kind() != reflect.Struct {
			return false
		}
		found := false
		for f := range t.Fields() {
			name := f.Name
			if tag, _, _ := strings.Cut(f.Tag.Get("json"), ","); tag != "" {
				name = tag
			}
			if strings.EqualFold(name, key) {
				t, found = f.Type, true
				break
			}
		}
		if !found {
			return false
		}
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t.Kind() != reflect.Struct
}

// testdata/area_document_paths_v1.11.0.json is the accept list of each area-bound area and
// purpose in the release an upgrade starts from: {"areas":{"<area>":{"<purpose>":[path...]}}}.
// A pod of that release is still running while this one rolls out and reads the document this
// release writes, so everything this release EMITS must be in it. A new key goes into accept
// (acceptOnly) first and into emit one minor later.
//
// v1.11.0 is the first release with area documents. Until it is tagged the file is the list
// v1.11.0 will ship, and keeping it equal to accept is part of adding a key. REGENERATION
// RECIPE, when the release an upgrade starts from moves: git worktree add <temp-dir> <tag>; in
// that worktree print AreaDocumentPaths' accept list for every area and purpose; write the JSON
// above under the tag's name; delete the old file. The snapshot MUST come from the tag's code.
func TestAreaDocumentEmitsOnlyWhatThePreviousReleaseAccepts(t *testing.T) {
	snapshot := loadAreaDocumentSnapshot(t)
	for _, area := range AreaDocumentAreas() {
		for _, problem := range emitsOutsideSnapshot(t, snapshot, area) {
			t.Error(problem)
		}
	}
}

// Negative control for the rule above: a key added to emit and not to the snapshot is caught.
func TestAreaDocumentSnapshotRuleCatchesANewEmittedKey(t *testing.T) {
	snapshot := loadAreaDocumentSnapshot(t)
	saved := areaDocumentPaths[PurposeRuntime]
	t.Cleanup(func() { areaDocumentPaths[PurposeRuntime] = saved })
	areaDocumentPaths[PurposeRuntime] = struct{ emit, acceptOnly []string }{
		emit: append(slices.Clone(saved.emit), "infrastructure.nats.streamReplicas"),
	}
	problems := emitsOutsideSnapshot(t, snapshot, "automation")
	if len(problems) != 1 || !strings.Contains(problems[0], "emits infrastructure.nats.streamReplicas,") {
		t.Errorf("problems = %q, want exactly the planted key", problems)
	}
}

type areaDocumentSnapshot struct {
	Areas map[string]map[Purpose][]string `json:"areas"`
}

func loadAreaDocumentSnapshot(t *testing.T) areaDocumentSnapshot {
	t.Helper()
	raw, err := os.ReadFile("testdata/area_document_paths_v1.11.0.json")
	if err != nil {
		t.Fatal(err)
	}
	var snapshot areaDocumentSnapshot
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Areas) == 0 {
		t.Fatal("the snapshot has no areas")
	}
	return snapshot
}

func emitsOutsideSnapshot(t *testing.T, snapshot areaDocumentSnapshot, area string) []string {
	t.Helper()
	frozen, ok := snapshot.Areas[area]
	if !ok {
		// An area that becomes area-bound later has no pod of the earlier release to break;
		// give it an entry (its first release's accept lists) when that happens.
		return []string{"the snapshot has no entry for " + area}
	}
	var problems []string
	for _, purpose := range slices.Sorted(maps.Keys(areaDocumentPaths)) {
		emit, _, err := AreaDocumentPaths(purpose)
		if err != nil {
			t.Fatal(err)
		}
		if len(frozen[purpose]) == 0 {
			problems = append(problems, fmt.Sprintf("the snapshot has no %s list for %s", purpose, area))
			continue
		}
		for _, p := range emit {
			if !slices.Contains(frozen[purpose], p) {
				problems = append(problems, fmt.Sprintf("%s (%s) emits %s, which the release an upgrade starts from does not accept: "+
					"its pods would refuse this release's document while the upgrade rolls. Add the key to acceptOnly "+
					"in this release and to emit in the next", area, purpose, p))
			}
		}
	}
	return problems
}

// The accept-then-emit rollout, end to end: a key held in acceptOnly is ACCEPTED by the loader
// (a pod of this release must start on the next release's document) but is NOT written by the
// reduction. Controls: without the key in acceptOnly the loader refuses the very same document,
// and with it in emit the reduction writes it.
func TestAnAcceptOnlyKeyLoadsButIsNotEmitted(t *testing.T) {
	const key = "infrastructure.nats.streamReplicas" // in richInstanceDocument, not in the runtime lists
	saved := areaDocumentPaths[PurposeRuntime]
	t.Cleanup(func() { areaDocumentPaths[PurposeRuntime] = saved })
	set := func(emit, acceptOnly []string) {
		areaDocumentPaths[PurposeRuntime] = struct{ emit, acceptOnly []string }{emit: emit, acceptOnly: acceptOnly}
	}

	// The document a next-release writer would produce: today's reduction plus the new key.
	base, err := AreaDocument([]byte(richInstanceDocument), "automation", PurposeRuntime)
	if err != nil {
		t.Fatal(err)
	}
	var tree map[string]map[string]map[string]any
	if err := json.Unmarshal(base, &tree); err != nil {
		t.Fatal(err)
	}
	tree["infrastructure"]["nats"]["streamReplicas"] = 3
	withKey, err := json.Marshal(tree)
	if err != nil {
		t.Fatal(err)
	}
	doc := string(withKey)

	// Control 1: not listed anywhere, the loader refuses the document and names the key.
	if _, err := AreaBoundInstanceConfiguration([]byte(doc), "automation", PurposeRuntime); err == nil || !strings.Contains(err.Error(), key) {
		t.Fatalf("an unlisted key: err = %v, want a refusal naming %s", err, key)
	}

	set(slices.Clone(saved.emit), []string{key})
	cfg, err := AreaBoundInstanceConfiguration([]byte(doc), "automation", PurposeRuntime)
	if err != nil {
		t.Fatalf("the loader refused an acceptOnly key: %v", err)
	}
	if cfg.Infrastructure.Nats.StreamReplicas != 3 {
		t.Errorf("the acceptOnly key was accepted but not decoded: streamReplicas = %d", cfg.Infrastructure.Nats.StreamReplicas)
	}
	out, err := AreaDocument([]byte(richInstanceDocument), "automation", PurposeRuntime)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "streamReplicas") {
		t.Errorf("the reduction wrote an acceptOnly key: %s", out)
	}
	if _, err := AreaBoundInstanceConfiguration(out, "automation", PurposeRuntime); err != nil {
		t.Errorf("the reduction is not loadable: %v", err)
	}

	// Control 2: moved to emit, the same reduction now writes it, so the omission above is the
	// acceptOnly status and not an accident of the document.
	set(append(slices.Clone(saved.emit), key), nil)
	out, err = AreaDocument([]byte(richInstanceDocument), "automation", PurposeRuntime)
	if err != nil || !strings.Contains(string(out), "streamReplicas") {
		t.Errorf("an emitted key is missing from the reduction: %s, %v", out, err)
	}
}
