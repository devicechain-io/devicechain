// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package importer

import (
	"bytes"
	"maps"
	"slices"
	"strings"
	"testing"
)

const declaration = `{"source":"demo","tenant":"one","options":["credentials","attributes","relations","calculatedFields"],"expected":{"DEVICE":1,"RULE_CHAIN":1},"mapping":{}}`

func TestMissingCoverage(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "asset/"+fixtureID+".json", document("ASSET", `"name":"demo"`))
	report, err := Assess(dir, strings.NewReader(strings.Replace(declaration, "DEVICE", "ASSET", 1)))
	if err != nil || !report.Blocked {
		t.Fatal("incomplete checkout must block")
	}
	for _, kind := range []string{"RULE_CHAIN", "CLIENT_SCOPE", "telemetry", "users", "alarm history"} {
		if !slices.ContainsFunc(report.Findings, func(f Finding) bool {
			return f.Kind == kind && (f.Reason == "missing kind" || f.Reason == "not exported")
		}) {
			t.Errorf("missing coverage suppressed for %s", kind)
		}
	}
	for _, jsonMode := range []bool{false, true} {
		var out bytes.Buffer
		if report.Write(&out, jsonMode) != nil || strings.Contains(out.String(), "read=0") || strings.Contains(out.String(), `"Count":0`) ||
			!strings.Contains(out.String(), "RULE_CHAIN") || !strings.Contains(out.String(), "missing kind") {
			t.Error("missing kind suppressed or rendered as zero")
		}
	}
}

func TestInventoryOrderAndAccounting(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, device, `{"entityType":"DEVICE","entity":{"id":{"entityType":"DEVICE","id":"`+fixtureID+`"}},
		"calculatedFields":[{"type":"SIMPLE"},{"type":"ALARM"},{"type":"other"}],
		"attributes":{"SHARED_SCOPE":[{},{}]},"relations":[{}]}`)
	put(t, dir, "rule_chain/"+fixtureID+".json", `{"entityType":"RULE_CHAIN","entity":{"id":{"entityType":"RULE_CHAIN","id":"`+fixtureID+`"}},
		"metaData":{"nodes":[{"configuration":{"jsScript":"demo"}},{}],"connections":[{}]}}`)
	put(t, dir, "device_profile/"+fixtureID+".json", document("DEVICE_PROFILE", `"profileData":{"alarms":[{}]}`))
	put(t, dir, rule, document("NOTIFICATION_RULE", `"unrecognized":true`))
	items, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	m := manifest{Source: "demo", Tenant: "one", Options: options}
	r, err := m.inventory(items)
	if err != nil || r.Read != 4 || r.Moved != 0 || r.Findings[0].Status != "blocked" {
		t.Fatal("wrong totals or priority")
	}
	want := map[string]int{"calculation": 1, "calculated alarm": 1, "legacy alarm": 1, "unknown calculation": 1,
		"rule chain": 1, "chain node": 2, "script": 1, "notification": 1, "connection": 1, "relation copy": 1,
		"SHARED_SCOPE": 2, "missing profile or mapping": 2, "unknown field": 1, "missing section": 1}
	if !maps.Equal(r.Totals, want) {
		t.Errorf("totals %v, want %v", r.Totals, want)
	}
	slices.Reverse(items)
	other, err := m.inventory(items)
	for _, asJSON := range []bool{false, true} {
		var a, b bytes.Buffer
		if err != nil || r.Write(&a, asJSON) != nil || other.Write(&b, asJSON) != nil || !bytes.Equal(a.Bytes(), b.Bytes()) {
			t.Error("input order changed the report")
		}
	}
}

func TestCredentialSecrecy(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, device, `{"entityType":"DEVICE","entity":{"id":{"entityType":"DEVICE","id":"`+fixtureID+`"}},
		"credentials":{"credentialsType":"MQTT_BASIC","credentialsValue":"purple-canary"}}`)
	r, err := Assess(dir, strings.NewReader(declaration))
	for _, asJSON := range []bool{false, true} {
		var out bytes.Buffer
		if err != nil || r.Write(&out, asJSON) != nil || !strings.Contains(out.String(), "basic credentials") || strings.Contains(out.String(), "purple-canary") {
			t.Error("credential classification missing or private value exposed")
		}
	}
}

func TestManifestRequired(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, device, document("DEVICE", `"tenantId":{"id":"one"}`))
	for _, input := range []string{strings.Replace(declaration, "one", "other", 1), "{}", declaration + "{}", strings.Replace(declaration, "mapping", "canary", 1),
		strings.Replace(declaration, "demo", "canary!", 1), strings.Replace(declaration, "1", "-1", 1)} {
		r, err := Assess(dir, strings.NewReader(input))
		if err == nil || r.Read != 0 || strings.Contains(err.Error(), "canary") {
			t.Fatal("manifest or tenant refusal failed")
		}
	}
}
