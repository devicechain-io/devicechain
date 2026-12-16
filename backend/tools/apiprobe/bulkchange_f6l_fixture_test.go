// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/devicechain-io/dc-microservice/governance"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/graphql/schemaplane"
)

// fakeFixtureAPI answers the fixture's documents the way device-management does,
// and records which devices were created and tagged so a test can see the cohort.
type fakeFixtureAPI struct {
	mu      sync.Mutex
	created map[string]int
	tagged  map[string]int
	// Plants, each applied by the fake rather than by the code under test.
	refuseFacet string
	wrongToken  int
	countDelta  int
	unpublished bool
	// lostReplies facet batches are applied but answer with a transport error,
	// as a timed-out request on a loaded instance does.
	lostReplies int
}

func (a *fakeFixtureAPI) Query(_ context.Context, _, doc string, vars map[string]any, out any) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	var reply any
	switch doc {
	case bcCreateDevicesDoc:
		req := vars["req"].(map[string]any)
		first, n := req["startIndex"].(int), req["count"].(int)
		tmpl := req["tokenTemplate"].(string)
		var devices []map[string]any
		for i := range n {
			num := first + i
			tok := strings.Replace(tmpl, "{n:06d}", fmt.Sprintf("%06d", num), 1)
			if num == a.wrongToken {
				tok += "x"
			}
			a.created[tok]++
			devices = append(devices, map[string]any{"token": tok})
		}
		reply = map[string]any{"createDevices": devices}
	case f6lImportFacetDoc:
		var rows []map[string]any
		for i, r := range vars["rows"].([]map[string]any) {
			tok := r["token"].(string)
			outcome := "SET"
			if _, ok := a.created[tok]; !ok || tok == a.refuseFacet {
				outcome = "REFUSED"
			} else if a.tagged[tok] > 0 {
				outcome = "EXISTS"
			} else {
				a.tagged[tok]++
			}
			rows = append(rows, map[string]any{"row": i + 1, "token": tok, "outcome": outcome})
		}
		if a.lostReplies > 0 {
			a.lostReplies--
			return fmt.Errorf("userclient: call dm: context deadline exceeded")
		}
		reply = map[string]any{"rows": rows}
	case f6lCountDoc:
		var version any = 1
		if a.unpublished {
			version = nil
		}
		group := vars["tokens"].([]string)[0]
		reply = map[string]any{"groups": []any{map[string]any{"token": group, "activeVersion": version,
			"members": map[string]any{"pagination": map[string]any{"totalRecords": len(a.tagged) + a.countDelta}}}}}
	default:
		reply = map[string]any{"ok": map[string]any{"token": tokenOf(vars)}}
	}
	body, err := json.Marshal(reply)
	if err != nil {
		return err
	}
	return json.Unmarshal(body, out)
}

func newFakeFixtureAPI() *fakeFixtureAPI {
	return &fakeFixtureAPI{created: map[string]int{}, tagged: map[string]int{}}
}

func TestF6LFixturePopulatesExactlyTheCohort(t *testing.T) {
	const count = 2_500 // three batches, the last one partial
	f := newF6LFixture("f6l-test", count)
	api := newFakeFixtureAPI()
	recorded, err := f6lPopulate(context.Background(), api, "dm", f, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if len(api.created) != count || len(api.tagged) != count {
		t.Fatalf("created %d, tagged %d, want %d each", len(api.created), len(api.tagged), count)
	}
	for n := 1; n <= count; n++ {
		if tok := f.device(n); api.created[tok] != 1 || api.tagged[tok] != 1 {
			t.Fatalf("%s created %d times, tagged %d times", tok, api.created[tok], api.tagged[tok])
		}
	}
	if len(recorded) == 0 {
		t.Fatal("a receipt with no entities is refused by every reader")
	}
	if f6lTargets != 100_000 || f.device(f6lTargets) != "f6l-test-100000" {
		t.Fatalf("device tokens must stay distinct at the gate's size: %s", f.device(f6lTargets))
	}
}

// A facet batch whose reply was lost is sent again; the repeat reports EXISTS for
// the devices it already tagged. A batch that never answers still fails the fixture.
func TestF6LFixtureResendsALostFacetBatch(t *testing.T) {
	const count = 2_500
	f := newF6LFixture("f6l-test", count)
	api := newFakeFixtureAPI()
	api.lostReplies = f6lFacetAttempts - 1
	if _, err := f6lPopulate(context.Background(), api, "dm", f, io.Discard); err != nil {
		t.Fatalf("a lost reply that a resend recovers failed the fixture: %v", err)
	}
	for n := 1; n <= count; n++ {
		if tok := f.device(n); api.tagged[tok] != 1 {
			t.Fatalf("%s tagged %d times", tok, api.tagged[tok])
		}
	}
	api = newFakeFixtureAPI()
	api.lostReplies = 1_000
	if _, err := f6lPopulate(context.Background(), api, "dm", f, io.Discard); err == nil {
		t.Fatal("a facet batch that never answered passed")
	}
}

// Every plant leaves the cohort short or unproven, and each must fail the fixture.
func TestF6LFixtureRefusesAShortCohort(t *testing.T) {
	f := newF6LFixture("f6l-test", 2_500)
	for _, tc := range []struct {
		name  string
		plant func(*fakeFixtureAPI)
	}{
		{"refused-facet", func(a *fakeFixtureAPI) { a.refuseFacet = f.device(1_234) }},
		// A stray member elsewhere makes the count right. Only the row outcome sees it.
		{"refused-facet-masked", func(a *fakeFixtureAPI) { a.refuseFacet, a.countDelta = f.device(1_234), 1 }},
		{"renamed-device", func(a *fakeFixtureAPI) { a.wrongToken = 2_001 }},
		{"short-group", func(a *fakeFixtureAPI) { a.countDelta = -1 }},
		{"long-group", func(a *fakeFixtureAPI) { a.countDelta = 1 }},
		{"unpublished-group", func(a *fakeFixtureAPI) { a.unpublished = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newFakeFixtureAPI()
			tc.plant(api)
			if _, err := f6lPopulate(context.Background(), api, "dm", f, io.Discard); err == nil {
				t.Fatal("a short or unproven cohort passed")
			}
		})
	}
}

// The tier must entitle one 100k change at the gate's posting rate, or the run
// measures governance instead of the planner.
func TestF6LFixtureTierEntitlesTheGate(t *testing.T) {
	config, err := f6lTierConfig()
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]int
	if err := json.Unmarshal([]byte(config), &got); err != nil {
		t.Fatal(err)
	}
	for field, floor := range map[string]int{
		governance.FleetTargetsPerOperationField: f6lTargets,
		governance.FleetUnpostedLinesField:       f6lTargets,
		governance.FleetEvidenceOpenLinesField:   f6lTargets,
		governance.FleetRetainedLinesField:       f6lTargets,
		governance.FleetAttemptsPerSecondField:   300,
	} {
		if got[field] < floor {
			t.Errorf("%s = %d, the gate needs at least %d", field, got[field], floor)
		}
	}
}

func TestF6LFixtureEnvNamesNoCredential(t *testing.T) {
	env := f6lEnv("/r/receipt.json", newF6LFixture("f6l-test", 1))
	want := "F6L_RECEIPT=/r/receipt.json\nF6L_GROUP=f6l-test-group\nF6L_KEY=f6l-test-mode\n"
	if env != want {
		t.Fatalf("env fragment:\n%s\nwant:\n%s", env, want)
	}
}

func TestF6LFixtureDocumentsValidateAgainstTheServedSchemas(t *testing.T) {
	config, err := f6lTierConfig()
	if err != nil {
		t.Fatal(err)
	}
	f := newF6LFixture("f6l-test", 1)
	for _, c := range []struct {
		area, mount, name, doc string
		vars                   map[string]any
	}{
		{"user-management", schemaplane.MountAdmin, "createTenantTier", f6lCreateTierDoc, map[string]any{
			"req": map[string]any{"token": f.Tier, "name": "t", "config": config}}},
		{"device-management", schemaplane.MountTenant, "setFacetKey", f6lSetFacetDoc, map[string]any{
			"req": map[string]any{"memberType": "device", "key": f.Facet, "valueType": "STRING", "label": "l"}}},
		{"device-management", schemaplane.MountTenant, "importFacetValues", f6lImportFacetDoc, map[string]any{
			"rows": []any{map[string]any{"memberType": "device", "token": f.device(1), "key": f.Facet, "value": "on"}}}},
		{"device-management", schemaplane.MountTenant, "createEntityGroup", f6lCreateGroupDoc, map[string]any{
			"req": map[string]any{"token": f.Group, "memberType": "device", "membershipMode": "dynamic", "selector": "true", "name": "g"}}},
		{"device-management", schemaplane.MountTenant, "publishEntityGroup", f6lPublishDoc, map[string]any{"token": f.Group}},
		{"device-management", schemaplane.MountTenant, "entityGroupsByToken", f6lCountDoc, map[string]any{"tokens": []any{f.Group}}},
	} {
		schema := servedSchema(t, c.area, c.mount)
		if errs := schema.ValidateWithVariables(c.doc, c.vars); len(errs) > 0 {
			t.Errorf("%s does not validate against %s: %v", c.name, c.area, errs)
		}
		if err := gqlcore.CheckWork(c.doc); err != nil {
			t.Errorf("%s exceeds the served root-field ceiling: %v", c.name, err)
		}
	}
}
