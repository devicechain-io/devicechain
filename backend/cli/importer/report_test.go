// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package importer

import (
	"bytes"
	"encoding/json"
	"fmt"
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
	put(t, dir, rule, document("NOTIFICATION_RULE", `"unrecognized":true,"other":false,"extra":null`))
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
		"SHARED_SCOPE": 2, "missing profile or mapping": 2, "unknown field": 3, "missing section": 1}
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

func TestItemSourceID(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, device, document("DEVICE", `"name":"A\nB\u001b[31mC\u202eD\u0000","extra":true`))
	r, err := Assess(dir, strings.NewReader(declaration))
	if err != nil {
		t.Fatal(err)
	}
	var data, plain bytes.Buffer
	var decoded Report
	if r.Write(&data, true) != nil || json.Unmarshal(data.Bytes(), &decoded) != nil || r.Write(&plain, false) != nil {
		t.Fatal("report encoding failed")
	}
	counts := map[string]int{}
	items := 0
	for _, f := range decoded.Findings {
		counts[f.Status]++
		if f.ID != "" {
			items++
			if f.SourceID != fixtureID || !strings.HasPrefix(f.ID, "vc-") || f.Name != "A BCD" {
				t.Errorf("wrong identity or unsafe name on %s", f.Reason)
			}
		}
	}
	out := plain.String()
	if items < 2 || strings.Count(out, fixtureID+` "A BCD"`) != items || strings.Contains(out, "vc-") {
		t.Error("text must identify every item by exported UUID and clean name")
	}
	for status, n := range counts {
		if strings.Count(out, fmt.Sprintf("%s (%d)\n", status, n)) != 1 {
			t.Errorf("expected one counted heading for %s", status)
		}
	}
}

func TestUnknownFieldNamesOnly(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, device, `{"entityType":"DEVICE","entity":{"id":{"entityType":"DEVICE","id":"`+fixtureID+`"},
		"zebra":"privateValue","canary=hidden":true},"zebra":false,"attributes":{"Alpha_2":[]},
		"credentials":{"credentialsType":"MQTT_BASIC","extra":"privateValue","credentialsValue":"privateValue"}}`)
	r, err := Assess(dir, strings.NewReader(declaration))
	if err != nil || r.Totals["unknown field"] != 5 {
		t.Fatal("lost hidden or repeated fields")
	}
	for asJSON, want := range map[bool]string{false: "Alpha_2, extra, zebra", true: `"Fields":["Alpha_2","extra","zebra"]`} {
		var out bytes.Buffer
		if r.Write(&out, asJSON) != nil || strings.Contains(out.String(), "privateValue") || strings.Contains(out.String(), "canary") ||
			!strings.Contains(out.String(), want) {
			t.Error("expected sorted distinct field names without unsafe keys or values")
		}
	}
}

func TestRegistryBookkeeping(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "asset_profile/"+fixtureID+".json", document("ASSET_PROFILE",
		`"createdTime":1,"version":2,"default":true,"image":"demo","defaultDashboardId":null,
		"defaultEdgeRuleChainId":null,"defaultQueueName":null,"defaultRuleChainId":null`))
	put(t, dir, "customer/"+fixtureID+".json", document("CUSTOMER",
		`"email":"privateValue","phone":"privateValue","address":"privateValue"`))
	put(t, dir, "device_profile/"+fixtureID+".json", document("DEVICE_PROFILE",
		`"firmwareId":null,"softwareId":null,"provisionDeviceKey":null,"default":false,"image":null`))
	r, err := Assess(dir, strings.NewReader(declaration))
	if err != nil || r.Totals["unknown field"] != 0 || r.Totals["contact details"] != 3 {
		t.Fatalf("wrong registry accounting: %v, %v", r.Totals, err)
	}
	for _, f := range r.Findings {
		if f.Status == "loss" && (f.Kind != "CUSTOMER" || f.Reason != "contact details") {
			t.Errorf("unexpected loss %s", f.Reason)
		}
	}
	var out bytes.Buffer
	if r.Write(&out, false) != nil || strings.Contains(out.String(), "privateValue") || !strings.Contains(out.String(), "contact details") {
		t.Error("expected contact loss without private values")
	}
}

func TestDisplayLimits(t *testing.T) {
	entity := object{"name": strings.Repeat("界", 100)}
	for i := 20; i > 0; i-- {
		entity[fmt.Sprintf("field%02d", i)] = true
	}
	entity[strings.Repeat("A", 65)] = true
	item := Item{Kind: "ASSET", ID: fixtureID, Doc: object{"entity": entity}}
	r, err := (manifest{}).inventory([]Item{item})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range r.Findings {
		if f.Reason == "unknown field" {
			if f.Count != 21 || len(f.Fields) != 12 || f.Fields[0] != "field01" || f.Fields[11] != "field12" ||
				f.Name != strings.Repeat("界", 95)+"…" {
				t.Fatal("display limits changed counts, ordering or Unicode text")
			}
			return
		}
	}
	t.Fatal("missing unknown field finding")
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
