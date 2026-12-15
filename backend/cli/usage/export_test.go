// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	activeAlpha = `{"id":"a1","token":"alpha","purgeState":"active","tier":{"token":"partner"}}`
	activeBeta  = `{"id":"b1","token":"beta","purgeState":"active","tier":{"token":"basic"}}`
	firstDay    = `{"tenant":"alpha","day":"2024-01-01","eventsIngested":4294967297,"devicesActive":2,"devicesPeak":1,"devicesAvg":0.5,"complete":true}`
	secondDay   = `{"tenant":"alpha","day":"2024-01-02","eventsIngested":0,"devicesActive":0,"devicesPeak":0,"devicesAvg":0,"complete":false}`
	csvHeader   = "tenant,tier,day,eventsIngested,devicesActive,devicesPeak,devicesAvg,complete\n"
)

type fixture struct {
	initial, final string
	registryReads  int
	days           map[string]string
	admissions     map[string]string
	fetched        []string
	refuse         string
	dimensions     bool
}

func (f *fixture) Query(_ context.Context, endpoint, query string, vars map[string]any, out any) error {
	switch endpoint {
	case "registry":
		if query != registryQuery || len(vars) != 0 {
			return fmt.Errorf("unexpected registry operation")
		}
		if f.refuse == "registry" {
			return fmt.Errorf("forbidden")
		}
		f.registryReads++
		data := f.initial
		if f.registryReads > 1 {
			data = f.final
		}
		return json.Unmarshal([]byte(data), out)
	case "events":
		tenant, _ := vars["tenant"].(string)
		f.fetched = append(f.fetched, tenant)
		want := usageQuery
		if f.dimensions {
			want = usageQueryWithDimensions
		}
		if query != want || vars["from"] != "2024-01-01" || vars["to"] != "2024-01-02" {
			return fmt.Errorf("unexpected usage operation")
		}
		if f.refuse == tenant {
			return fmt.Errorf("forbidden")
		}
		return json.Unmarshal([]byte(f.days[tenant]), out)
	case "ai", "connectors":
		if vars["from"] != "2024-01-01" || vars["to"] != "2024-01-02" || vars["tenant"] != "alpha" {
			return fmt.Errorf("unexpected admission variables: %v", vars)
		}
		f.fetched = append(f.fetched, endpoint)
		return json.Unmarshal([]byte(f.admissions[endpoint]), out)
	default:
		return fmt.Errorf("unexpected endpoint %q", endpoint)
	}
}

func registry(entries ...string) string {
	return `{"tenants":[` + strings.Join(entries, ",") + `]}`
}

func report(days ...string) string {
	return `{"tenantEventUsage":[` + strings.Join(days, ",") + `]}`
}

func TestParseRange(t *testing.T) {
	for _, tc := range []struct{ from, to, want string }{
		{"2024-01-01", "2024-12-31", ""},
		{"2024-02-29", "2024-02-29", ""},
		{"2024-01-01", "2025-01-01", "at most 366 days"},
		{"2024-01-02", "2024-01-01", "on or after"},
		{"2024-01-01T00:00:00Z", "2024-01-01", "--from"},
		{"2024-01-01", "2024-02-30", "--to"},
		{"0000-01-01", "0000-01-02", "--from"},
		{"1969-12-31", "1970-01-01", "--from"},
	} {
		_, err := ParseRange(tc.from, tc.to)
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("ParseRange(%q, %q) error = %v, want %q", tc.from, tc.to, err, tc.want)
		}
	}
}

func TestExportStableOutput(t *testing.T) {
	roster := registry(activeBeta, activeAlpha)
	sameTenantNewTier := strings.Replace(activeAlpha, "partner", "upgraded", 1)
	betaDays := strings.ReplaceAll(report(firstDay, secondDay), "alpha", "beta")
	f := func() *fixture {
		return &fixture{initial: roster, final: registry(activeBeta, sameTenantNewTier),
			days: map[string]string{"alpha": report(secondDay, firstDay), "beta": betaDays}}
	}
	for _, tc := range []struct{ format, want string }{
		{"csv", csvHeader +
			"alpha,partner,2024-01-01,4294967297,2,1,0.5,true\nalpha,partner,2024-01-02,0,0,0,0,false\n" +
			"beta,basic,2024-01-01,4294967297,2,1,0.5,true\nbeta,basic,2024-01-02,0,0,0,0,false\n"},
		{"json", `[{"tenant":"alpha","tier":"partner","day":"2024-01-01","eventsIngested":4294967297,"devicesActive":2,"devicesPeak":1,"devicesAvg":0.5,"complete":true},
{"tenant":"alpha","tier":"partner","day":"2024-01-02","eventsIngested":0,"devicesActive":0,"devicesPeak":0,"devicesAvg":0,"complete":false},
{"tenant":"beta","tier":"basic","day":"2024-01-01","eventsIngested":4294967297,"devicesActive":2,"devicesPeak":1,"devicesAvg":0.5,"complete":true},
{"tenant":"beta","tier":"basic","day":"2024-01-02","eventsIngested":0,"devicesActive":0,"devicesPeak":0,"devicesAvg":0,"complete":false}]
`},
	} {
		t.Run(tc.format, func(t *testing.T) {
			fixture := f()
			var out bytes.Buffer
			if err := exportFixture(t, fixture, "", tc.format, "-", &out); err != nil {
				t.Fatal(err)
			}
			if out.String() != tc.want {
				t.Fatalf("got %q, want %q", out.String(), tc.want)
			}
			if !slices.Equal(fixture.fetched, []string{"alpha", "beta"}) || fixture.registryReads != 2 {
				t.Fatalf("fetched %v, registry reads %d", fixture.fetched, fixture.registryReads)
			}
		})
	}
}

func TestExportAppendsDimensionsAndDistinguishesZeroFromUnavailable(t *testing.T) {
	roster := registry(activeAlpha)
	first := strings.TrimSuffix(firstDay, "}") + `,"registeredDevices":0,"commandsAccepted":null}`
	second := strings.TrimSuffix(secondDay, "}") + `,"registeredDevices":null,"commandsAccepted":12}`
	for _, tc := range []struct{ format, want string }{
		{"csv", strings.TrimSuffix(csvHeader, "\n") + ",registeredDevices,commandsAccepted\n" +
			"alpha,partner,2024-01-01,4294967297,2,1,0.5,true,0,\nalpha,partner,2024-01-02,0,0,0,0,false,,12\n"},
		{"json", `[{"tenant":"alpha","tier":"partner","day":"2024-01-01","eventsIngested":4294967297,"devicesActive":2,"devicesPeak":1,"devicesAvg":0.5,"complete":true,"registeredDevices":0,"commandsAccepted":null},
{"tenant":"alpha","tier":"partner","day":"2024-01-02","eventsIngested":0,"devicesActive":0,"devicesPeak":0,"devicesAvg":0,"complete":false,"registeredDevices":null,"commandsAccepted":12}]
`},
	} {
		t.Run(tc.format, func(t *testing.T) {
			f := &fixture{initial: roster, final: roster, dimensions: true, days: map[string]string{"alpha": report(second, first)}}
			var out bytes.Buffer
			if err := exportFixture(t, f, "", tc.format, "-", &out); err != nil {
				t.Fatal(err)
			}
			if out.String() != tc.want {
				t.Fatalf("got %q, want %q", out.String(), tc.want)
			}
		})
	}
}

func TestExportDimensionsRefusesMissingOrInvalidCountWithoutPublishing(t *testing.T) {
	second := strings.TrimSuffix(secondDay, "}") + `,"registeredDevices":null,"commandsAccepted":12}`
	for _, invalid := range []string{"", `,"commandsAccepted":-1`, `,"commandsAccepted":1.5`} {
		roster := registry(activeAlpha)
		days := report(strings.TrimSuffix(firstDay, "}")+`,"registeredDevices":1`+invalid+"}", second)
		f := &fixture{initial: roster, final: roster, dimensions: true, days: map[string]string{"alpha": days}}
		assertNoExport(t, f, "", "usage row for 2024-01-01 is missing or has an invalid")
	}
}

func TestExportEmptyRegistry(t *testing.T) {
	for format, want := range map[string]string{"csv": csvHeader, "json": "[]\n"} {
		t.Run(format, func(t *testing.T) {
			f := &fixture{initial: registry(), final: registry()}
			var out bytes.Buffer
			if err := exportFixture(t, f, "", format, "-", &out); err != nil || out.String() != want {
				t.Fatalf("got %q, %v, want %q", out.String(), err, want)
			}
		})
	}
}

func TestExportRejectsInvalidUsageRows(t *testing.T) {
	for _, tc := range []struct{ name, response, want string }{
		{"missing day", report(firstDay), "expected 2 usage days"},
		{"extra day", report(firstDay, secondDay, secondDay), "expected 2 usage days"},
		{"duplicate day", report(firstDay, firstDay), "expected one usage row for 2024-01-02"},
		{"out-of-range day", report(firstDay, strings.Replace(secondDay, "01-02", "01-03", 1)), "expected one usage row for 2024-01-02"},
		{"malformed day", report(firstDay, strings.Replace(secondDay, "01-02", "1-2", 1)), "expected one usage row for 2024-01-02"},
		{"wrong tenant", report(firstDay, strings.Replace(secondDay, "alpha", "beta", 1)), "unexpected tenant"},
		{"missing complete", report(firstDay, strings.Replace(secondDay, `,"complete":false`, "", 1)), "missing complete"},
		{"null complete", report(firstDay, strings.Replace(secondDay, "false", "null", 1)), "missing complete"},
		{"missing figures", report(firstDay, strings.Replace(secondDay, `,"eventsIngested":0`, "", 1)), "missing one or more usage figures"},
		{"null average", report(firstDay, strings.Replace(secondDay, `"devicesAvg":0`, `"devicesAvg":null`, 1)), "missing one or more usage figures"},
		{"malformed count", report(firstDay, strings.Replace(secondDay, `"eventsIngested":0`, `"eventsIngested":0.5`, 1)), "cannot unmarshal"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			roster := registry(activeAlpha)
			f := &fixture{initial: roster, final: roster, days: map[string]string{"alpha": tc.response}}
			assertNoExport(t, f, "", `tenant "alpha":`, tc.want)
		})
	}
}

func TestExportChecksTheSelectedRegistryEntries(t *testing.T) {
	active := registry(activeAlpha)
	purging := registry(strings.Replace(activeAlpha, `"active"`, `"purging"`, 1))
	for _, tc := range []struct {
		name, initial, final, token, want string
		wantFetch                         bool
	}{
		{"exact token absent", active, active, "Alpha", "was not found", false},
		{"purging before collection", purging, purging, "", `tenant "alpha" has purge state "purging"`, false},
		{"purging during collection", active, purging, "", `tenant "alpha" has purge state "purging"`, true},
		{"vanished", active, registry(), "", `tenant "alpha" vanished`, true},
		{"reused", active, registry(strings.Replace(activeAlpha, "a1", "a2", 1)), "", `tenant token "alpha" was reused`, true},
		{"missing roster", `{"tenants":null}`, active, "", "missing the tenants list", false},
		{"malformed recheck", active, `{"tenants":42}`, "", "recheck registry before publication", true},
		{"missing ID", registry(strings.Replace(activeAlpha, `"id":"a1",`, "", 1)), active, "", "registry entry is missing", false},
		{"duplicate token", registry(activeAlpha, activeAlpha), active, "", "more than once", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fixture{initial: tc.initial, final: tc.final, days: map[string]string{"alpha": report(firstDay, secondDay)}}
			assertNoExport(t, f, tc.token, tc.want)
			if (len(f.fetched) > 0) != tc.wantFetch {
				t.Fatalf("fetched %v, want fetch = %t", f.fetched, tc.wantFetch)
			}
		})
	}
}

func TestExportOnlyChecksSelectedTenantPurgeState(t *testing.T) {
	purgingBeta := strings.Replace(activeBeta, `"active"`, `"purging"`, 1)
	roster := registry(activeAlpha, purgingBeta)
	f := &fixture{initial: roster, final: roster, days: map[string]string{"alpha": report(firstDay, secondDay)}}
	var out bytes.Buffer
	if err := exportFixture(t, f, "alpha", "csv", "-", &out); err != nil || !slices.Equal(f.fetched, []string{"alpha"}) {
		t.Fatalf("fetched %v, error %v", f.fetched, err)
	}
}

func TestExportDoesNotPublishAfterAuthorityRefusal(t *testing.T) {
	roster := registry(activeBeta, activeAlpha)
	for _, tc := range []struct{ refuse, want string }{
		{"registry", "tenant:read): forbidden"},
		{"beta", "usage:read): forbidden"},
	} {
		t.Run(tc.refuse, func(t *testing.T) {
			fixtureForRefusal := func() *fixture {
				return &fixture{initial: roster, final: roster, refuse: tc.refuse,
					days: map[string]string{"alpha": report(firstDay, secondDay)}}
			}
			assertNoExport(t, fixtureForRefusal(), "", tc.want)
			dir := t.TempDir()
			path := filepath.Join(dir, "invoice.json")
			if err := os.WriteFile(path, []byte("previous invoice"), 0o600); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			f := fixtureForRefusal()
			err := exportFixture(t, f, "", "json", path, &out)
			if err == nil || out.Len() != 0 {
				t.Fatalf("stdout %q, error %v", out.String(), err)
			}
			data, err := os.ReadFile(path)
			if err != nil || string(data) != "previous invoice" {
				t.Fatalf("existing invoice changed: %q, %v", data, err)
			}
			if tc.refuse == "beta" && !slices.Equal(f.fetched, []string{"alpha", "beta"}) {
				t.Fatalf("failure did not follow earlier success: fetched %v", f.fetched)
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 1 {
				t.Fatalf("staged file was left behind: %v, %v", entries, err)
			}
		})
	}
}

func TestExportReplacesDestinationByRename(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "export.csv")
	old := filepath.Join(dir, "old.csv")
	if err := os.WriteFile(path, []byte("old report"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(path, old); err != nil {
		t.Fatal(err)
	}
	roster := registry(activeAlpha)
	f := &fixture{initial: roster, final: roster, days: map[string]string{"alpha": report(firstDay, secondDay)}}
	var out bytes.Buffer
	if err := exportFixture(t, f, "", "csv", path, &out); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != csvHeader+"alpha,partner,2024-01-01,4294967297,2,1,0.5,true\nalpha,partner,2024-01-02,0,0,0,0,false\n" || out.Len() != 0 {
		t.Fatalf("got file %q, stdout %q, error %v", data, out.String(), err)
	}
	before, err := os.ReadFile(old)
	if err != nil || string(before) != "old report" {
		t.Fatalf("original file was overwritten in place: %q, %v", before, err)
	}
}

func assertNoExport(t *testing.T, f *fixture, token string, want ...string) {
	t.Helper()
	var out bytes.Buffer
	err := exportFixture(t, f, token, "json", "-", &out)
	if err == nil || out.Len() != 0 {
		t.Fatalf("got stdout %q, error %v, want no output and an error", out.String(), err)
	}
	for _, part := range want {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("error %q does not include %q", err, part)
		}
	}
}

func exportFixture(t *testing.T, f *fixture, tenant, format, path string, out *bytes.Buffer) error {
	t.Helper()
	days, err := ParseRange("2024-01-01", "2024-01-02")
	if err != nil {
		t.Fatal(err)
	}
	urls := Endpoints{Registry: "registry", Events: "events"}
	if _, ok := f.admissions["ai"]; ok {
		urls.AI = "ai"
	}
	if _, ok := f.admissions["connectors"]; ok {
		urls.Connectors = "connectors"
	}
	return Export(context.Background(), f, urls, tenant, days, format, path, out, f.dimensions)
}

const (
	receiptOne = `{"tenant":"alpha","day":"2024-01-01","count":0,"quality":"LOWER_BOUND"}`
	receiptTwo = `{"tenant":"alpha","day":"2024-01-02","count":4294967298,"quality":"LOWER_BOUND"}`
)

func admissionFixture() *fixture {
	roster := registry(activeAlpha)
	return &fixture{
		initial: roster, final: roster,
		days: map[string]string{"alpha": report(secondDay, firstDay)},
		admissions: map[string]string{
			"ai":         `{"tenantInferenceUsage":[` + receiptTwo + "," + receiptOne + "]}",
			"connectors": `{"tenantConnectorUsage":[` + strings.Replace(receiptOne, `"count":0`, `"count":7`, 1) + "," + strings.Replace(receiptTwo, "4294967298", "9", 1) + "]}",
		},
	}
}

func TestAdmissionExportJoinsByDay(t *testing.T) {
	for format, want := range map[string]string{
		"csv": strings.TrimSuffix(csvHeader, "\n") + ",aiAdmissions,aiQuality,connectorAdmissions,connectorQuality\n" +
			"alpha,partner,2024-01-01,4294967297,2,1,0.5,true,0,LOWER_BOUND,7,LOWER_BOUND\n" +
			"alpha,partner,2024-01-02,0,0,0,0,false,4294967298,LOWER_BOUND,9,LOWER_BOUND\n",
		"json": `[{"tenant":"alpha","tier":"partner","day":"2024-01-01","eventsIngested":4294967297,"devicesActive":2,"devicesPeak":1,"devicesAvg":0.5,"complete":true,"aiAdmissions":0,"aiQuality":"LOWER_BOUND","connectorAdmissions":7,"connectorQuality":"LOWER_BOUND"},
{"tenant":"alpha","tier":"partner","day":"2024-01-02","eventsIngested":0,"devicesActive":0,"devicesPeak":0,"devicesAvg":0,"complete":false,"aiAdmissions":4294967298,"aiQuality":"LOWER_BOUND","connectorAdmissions":9,"connectorQuality":"LOWER_BOUND"}]
`,
	} {
		t.Run(format, func(t *testing.T) {
			f := admissionFixture()
			var out bytes.Buffer
			if err := exportFixture(t, f, "", format, "-", &out); err != nil || out.String() != want {
				t.Fatalf("got %q, %v, want %q", out.String(), err, want)
			}
		})
	}
}

func TestAdmissionExportRejectsInvalidCoverage(t *testing.T) {
	for _, tc := range []struct{ name, old, replacement, want string }{
		{"missing day", receiptTwo + ",", "", "expected 2 admission days"},
		{"extra day", receiptTwo, receiptTwo + "," + receiptOne, "expected 2 admission days"},
		{"duplicate", receiptTwo, receiptOne, "expected one admission row for 2024-01-02"},
		{"outside range", "2024-01-02", "2024-01-03", "expected one admission row for 2024-01-02"},
		{"wrong tenant", "alpha", "beta", "unexpected tenant"},
		{"missing count", `"count":0,`, "", "invalid admission count"},
		{"null count", `"count":0`, `"count":null`, "invalid admission count"},
		{"negative count", "4294967298", "-1", "invalid admission count"},
		{"fraction", "4294967298", "1.5", "cannot unmarshal"},
		{"missing quality", `,"quality":"LOWER_BOUND"`, "", "expected LOWER_BOUND"},
		{"wrong quality", "LOWER_BOUND", "COMPLETE", "expected LOWER_BOUND"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := admissionFixture()
			f.admissions["ai"] = strings.Replace(f.admissions["ai"], tc.old, tc.replacement, 1)
			assertNoExport(t, f, "", `tenant "alpha"`, "AI admissions", tc.want)
		})
	}
	f := admissionFixture()
	f.admissions["connectors"] = `{"tenantConnectorUsage":null}`
	assertNoExport(t, f, "", "connector admissions", "expected 2 admission days")
}

func TestAdmissionExportRechecksPurgeAfterCollection(t *testing.T) {
	f := admissionFixture()
	f.final = registry(strings.Replace(activeAlpha, "active", "purging", 1))
	assertNoExport(t, f, "", "purging")
	if !slices.Equal(f.fetched, []string{"alpha", "ai", "connectors"}) || f.registryReads != 2 {
		t.Fatalf("fetched %v, registry reads %d", f.fetched, f.registryReads)
	}
}

// The admission columns were published before the dimensions existed, so a
// request for both keeps them where they were and appends the dimensions after.
func TestExportWithAdmissionsAndDimensionsAppendsDimensionsLast(t *testing.T) {
	first := strings.TrimSuffix(firstDay, "}") + `,"registeredDevices":3,"commandsAccepted":null}`
	second := strings.TrimSuffix(secondDay, "}") + `,"registeredDevices":null,"commandsAccepted":0}`
	for format, want := range map[string]string{
		"csv": strings.TrimSuffix(csvHeader, "\n") + ",aiAdmissions,aiQuality,connectorAdmissions,connectorQuality,registeredDevices,commandsAccepted\n" +
			"alpha,partner,2024-01-01,4294967297,2,1,0.5,true,0,LOWER_BOUND,7,LOWER_BOUND,3,\n" +
			"alpha,partner,2024-01-02,0,0,0,0,false,4294967298,LOWER_BOUND,9,LOWER_BOUND,,0\n",
		"json": `[{"tenant":"alpha","tier":"partner","day":"2024-01-01","eventsIngested":4294967297,"devicesActive":2,"devicesPeak":1,"devicesAvg":0.5,"complete":true,"aiAdmissions":0,"aiQuality":"LOWER_BOUND","connectorAdmissions":7,"connectorQuality":"LOWER_BOUND","registeredDevices":3,"commandsAccepted":null},
{"tenant":"alpha","tier":"partner","day":"2024-01-02","eventsIngested":0,"devicesActive":0,"devicesPeak":0,"devicesAvg":0,"complete":false,"aiAdmissions":4294967298,"aiQuality":"LOWER_BOUND","connectorAdmissions":9,"connectorQuality":"LOWER_BOUND","registeredDevices":null,"commandsAccepted":0}]
`,
	} {
		t.Run(format, func(t *testing.T) {
			f := admissionFixture()
			f.dimensions = true
			f.days["alpha"] = report(second, first)
			var out bytes.Buffer
			if err := exportFixture(t, f, "", format, "-", &out); err != nil || out.String() != want {
				t.Fatalf("got %q, %v, want %q", out.String(), err, want)
			}
		})
	}
}
