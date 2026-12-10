// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bulkchange

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/userclient"
	graphql "github.com/graph-gophers/graphql-go"
)

// stateUnservedSDL is the served schema with fleet state summaries taken out: what a build from
// before they were served answers. It fails rather than return a schema that still declares them.
func stateUnservedSDL(t *testing.T) string {
	t.Helper()
	sdl := servedSDL(t)
	before, rest, found := strings.Cut(sdl, "\n# Fleet state summaries (Preview)\n")
	if !found {
		t.Fatal("the fleet state summary section marker is missing from the served schema")
	}
	_, after, found := strings.Cut(rest, "\n# Fleet operation readiness (Preview)\n")
	if !found {
		t.Fatal("the section after the fleet state summaries moved")
	}
	sdl = before + "\n# Fleet operation readiness (Preview)\n" + after
	// The Query field, with the description above it and its arguments.
	lines := strings.Split(sdl, "\n")
	field := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == "fleetStateSummary(" {
			field = i
		}
	}
	if field < 0 {
		t.Fatal("the fleetStateSummary field is missing from the served schema")
	}
	start := field - 1
	if strings.TrimSpace(lines[start]) != `"""` {
		t.Fatal("the fleetStateSummary description is not a block above the field")
	}
	for start--; strings.TrimSpace(lines[start]) != `"""`; start-- {
	}
	end := field
	for !strings.HasPrefix(lines[end], "    )") {
		end++
	}
	out := strings.Join(append(append([]string{}, lines[:start]...), lines[end+1:]...), "\n")
	if strings.Contains(out, "fleetStateSummary") || strings.Contains(out, "FleetState") {
		t.Fatal("the unserved schema still declares fleet state summaries")
	}
	if _, err := graphql.ParseSchema(out, nil, graphql.UseFieldResolvers()); err != nil {
		t.Fatalf("the unserved schema does not parse: %v", err)
	}
	return out
}

// The document and the exact variables each request sends are valid against the served schema.
// The SDL lives outside this module; run with -count=1 after schema edits.
func TestStateDocumentMatchesServedSchema(t *testing.T) {
	schema, err := graphql.ParseSchema(servedSDL(t), nil, graphql.UseFieldResolvers())
	if err != nil {
		t.Fatal(err)
	}
	for _, by := range StateDimensions() {
		for name, request := range map[string]StateRequest{
			"snapshot":     {Snapshot: "s", By: by, First: 50},
			"group":        {Group: "g", By: by, First: 1},
			"group pinned": {Group: "g", GroupVersion: 3, By: by, First: 200},
		} {
			vars, err := request.Variables()
			if err != nil {
				t.Fatalf("%s/%s: %v", by, name, err)
			}
			raw, _ := json.Marshal(vars)
			var sent map[string]any
			if err := json.Unmarshal(raw, &sent); err != nil {
				t.Fatal(err)
			}
			if errs := schema.ValidateWithVariables(stateQuery, sent); len(errs) != 0 {
				t.Errorf("%s/%s: %v", by, name, errs)
			}
		}
	}
	if len(StateDimensions()) != 2 {
		t.Fatalf("dimensions: %v", StateDimensions())
	}
}

func TestStateRequestIsValidatedBeforeItIsSent(t *testing.T) {
	for name, request := range map[string]StateRequest{
		"no source":           {By: "config-sync", First: 50},
		"two sources":         {Snapshot: "s", Group: "g", By: "config-sync", First: 50},
		"blank source":        {Snapshot: "  ", By: "config-sync", First: 50},
		"version on snapshot": {Snapshot: "s", GroupVersion: 1, By: "config-sync", First: 50},
		"negative version":    {Group: "g", GroupVersion: -1, By: "config-sync", First: 50},
		"unknown dimension":   {Group: "g", By: "firmware", First: 50},
		"served spelling":     {Group: "g", By: "CONFIG_SYNC", First: 50},
		"first zero":          {Group: "g", By: "config-sync"},
		"first too large":     {Group: "g", By: "config-sync", First: 201},
	} {
		if vars, err := request.Variables(); err == nil {
			t.Errorf("%s: accepted as %v", name, vars)
		}
	}
	vars, err := StateRequest{Group: " g ", GroupVersion: 2, By: "device-type", First: 7}.Variables()
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(vars)
	if string(raw) != `{"first":7,"groupBy":"DEVICE_TYPE","target":{"groupToken":"g","groupVersion":2}}` {
		t.Fatalf("variables: %s", raw)
	}
	vars, _ = StateRequest{Snapshot: "s", By: "config-sync", First: 50}.Variables()
	raw, _ = json.Marshal(vars)
	if string(raw) != `{"first":50,"groupBy":"CONFIG_SYNC","target":{"snapshotToken":"s"}}` {
		t.Fatalf("variables: %s", raw)
	}
}

func TestStateReadsASummaryAndPrintsEveryDevice(t *testing.T) {
	version := 4
	var sent map[string]any
	a := testAPI(t, servedSDL(t), func(query string, vars map[string]any) any {
		if !strings.Contains(query, "fleetStateSummary(") {
			t.Errorf("unexpected document: %s", query)
		}
		sent = vars
		return data("summary", StateSummary{GroupBy: "CONFIG_SYNC", AsOf: "2027-01-06T12:00:00Z", GroupVersion: &version, DeviceCount: 10000,
			Buckets:    []StateBucket{{"IN_SYNC", 4100}, {"PENDING", 2400}},
			OtherCount: 3500, TruncatedBuckets: true})
	})
	summary, err := a.State(t.Context(), StateRequest{Group: "fleet", By: "config-sync", First: 2})
	if err != nil {
		t.Fatal(err)
	}
	if sent["groupBy"] != "CONFIG_SYNC" || sent["first"] != float64(2) || sent["target"].(map[string]any)["groupToken"] != "fleet" {
		t.Fatalf("sent: %v", sent)
	}
	var table bytes.Buffer
	if err := PrintState(&table, summary, false); err != nil {
		t.Fatal(err)
	}
	want := "groupBy: CONFIG_SYNC\nasOf: 2027-01-06T12:00:00Z\ngroupVersion: 4\ndevices: 10000\n" +
		"VALUE           DEVICES\nIN_SYNC         4100\nPENDING         2400\n(other values)  3500\n"
	if table.String() != want {
		t.Fatalf("table:\n%s\nwant:\n%s", table.String(), want)
	}
	var out bytes.Buffer
	if err := PrintState(&out, summary, true); err != nil {
		t.Fatal(err)
	}
	var decoded StateSummary
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil || decoded.OtherCount != 3500 || !decoded.TruncatedBuckets ||
		len(decoded.Buckets) != 2 || decoded.DeviceCount != 10000 {
		t.Fatalf("json lost the summary: %s %v", out.String(), err)
	}

	// An empty target: a device count of zero, no table, and JSON buckets that are [] not null.
	a = testAPI(t, servedSDL(t), func(string, map[string]any) any {
		return data("summary", map[string]any{"groupBy": "DEVICE_TYPE", "asOf": "2027-01-06T12:00:00Z", "deviceCount": 0,
			"buckets": nil, "otherCount": 0, "truncatedBuckets": false})
	})
	summary, err = a.State(t.Context(), StateRequest{Snapshot: "none", By: "device-type", First: 50})
	if err != nil {
		t.Fatal(err)
	}
	table.Reset()
	if err := PrintState(&table, summary, false); err != nil || table.String() != "groupBy: DEVICE_TYPE\nasOf: 2027-01-06T12:00:00Z\ndevices: 0\n" {
		t.Fatalf("empty table: %q %v", table.String(), err)
	}
	out.Reset()
	if err := PrintState(&out, summary, true); err != nil || !strings.Contains(out.String(), `"buckets":[]`) {
		t.Fatalf("empty json: %s %v", out.String(), err)
	}

	a = testAPI(t, servedSDL(t), func(string, map[string]any) any { return data("summary", nil) })
	if _, err := a.State(t.Context(), StateRequest{Snapshot: "s", By: "config-sync", First: 50}); err == nil {
		t.Fatal("a missing summary became a success")
	}
}

// Served codes are displayed, a code no server emits gets the generic refusal, and
// every code remains available for matching.
func TestStateRefusalKeepsTheServedCode(t *testing.T) {
	const reflected = "synthetic-bearer-in-code"
	for _, code := range []string{"SNAPSHOT_NOT_FOUND", "SNAPSHOT_INCOMPLETE", "GROUP_NOT_FOUND", "TARGET_TOO_LARGE", "INVALID_REQUEST", "FORBIDDEN", "A_CODE_THIS_BUILD_HAS_NEVER_SEEN", reflected} {
		a := testAPI(t, servedSDL(t), func(string, map[string]any) any {
			return map[string]any{"errors": []any{map[string]any{"message": "refused because of reasons", "extensions": map[string]any{"code": code}}}}
		}, func() string {
			t.Error("a coded refusal triggered a version probe")
			return servedSDL(t)
		})
		_, err := a.State(t.Context(), StateRequest{Snapshot: "s", By: "config-sync", First: 50})
		want := code + ": "
		if code == reflected || code == "A_CODE_THIS_BUILD_HAS_NEVER_SEEN" {
			want = "userclient: GraphQL request refused"
		}
		if !userclient.AllHaveCode(err, code) || !strings.HasPrefix(err.Error(), want) ||
			strings.Contains(err.Error(), "refused because of reasons") || strings.Contains(err.Error(), reflected) {
			t.Fatalf("%s: %v", code, err)
		}
	}
	// An uncoded failure gets the generic refusal.
	a := testAPI(t, servedSDL(t), func(string, map[string]any) any {
		return map[string]any{"errors": []any{map[string]any{"message": "database is down"}}}
	})
	_, err := a.State(t.Context(), StateRequest{Snapshot: "s", By: "config-sync", First: 50})
	if err == nil || !strings.HasPrefix(err.Error(), "userclient: GraphQL request refused (http") || strings.Contains(err.Error(), "database is down") {
		t.Fatalf("uncoded: %v", err)
	}
}

// An instance from before fleet state summaries says so; one partway through an upgrade says
// retry. Neither is reported as a GraphQL validation error, and the probe asks about the summary's
// own type: an instance that serves bulk changes and not summaries is still "does not serve".
func TestStateUnservedAndUpgrading(t *testing.T) {
	unserved := stateUnservedSDL(t)
	if !strings.Contains(unserved, "type BulkChange ") {
		t.Fatal("the unserved fixture must still serve bulk changes")
	}
	for _, served := range []bool{false, true} {
		schema := unserved
		if served {
			schema = servedSDL(t)
		}
		probes, operations := 0, 0
		a := testAPI(t, schema, func(string, map[string]any) any {
			operations++
			return map[string]any{"errors": []any{map[string]any{"message": `Cannot query field "fleetStateSummary" on type "Query".`}}}
		}, func() string {
			probes++
			return schema
		})
		_, err := a.State(t.Context(), StateRequest{Snapshot: "s", By: "config-sync", First: 50})
		want := "this instance does not serve fleet state summaries"
		if served {
			want = "still upgrading; retry"
		}
		if err == nil || err.Error() != want || probes != 1 || operations != map[bool]int{false: 0, true: 1}[served] {
			t.Fatalf("served=%v err=%v probes=%d operations=%d", served, err, probes, operations)
		}
	}
}

// The fleet state promise scripts rely on: a refusal's error STARTS with the served codes,
// in served order, deduplicated and comma-joined, and repeats no server text.
func TestStateRefusalStartsWithEveryServedCodeInOrder(t *testing.T) {
	a := testAPI(t, servedSDL(t), func(string, map[string]any) any {
		return map[string]any{"errors": []any{
			map[string]any{"message": "server words one", "extensions": map[string]any{"code": "SNAPSHOT_NOT_FOUND"}},
			map[string]any{"message": "server words two", "extensions": map[string]any{"code": "GROUP_NOT_FOUND"}},
			map[string]any{"message": "server words three", "extensions": map[string]any{"code": "SNAPSHOT_NOT_FOUND"}},
		}}
	})
	_, err := a.State(t.Context(), StateRequest{Snapshot: "s", By: "config-sync", First: 50})
	if err == nil || !strings.HasPrefix(err.Error(), "SNAPSHOT_NOT_FOUND,GROUP_NOT_FOUND: ") || strings.Contains(err.Error(), "server words") {
		t.Fatalf("got %v", err)
	}
}
