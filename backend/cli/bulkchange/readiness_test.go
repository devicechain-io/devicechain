// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bulkchange

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
)

type fakeClient struct {
	enforcement string
	orphans     *int
	err         error
	wantQuery   string
}

func (c fakeClient) Query(_ context.Context, endpoint, query string, _ map[string]any, out any) error {
	if endpoint != "test" || !strings.Contains(query, "fleetOperationReadiness") {
		return errors.New("wrong query")
	}
	if c.wantQuery != "" && query != c.wantQuery {
		return errors.New("wrong readiness spelling: " + query)
	}
	if c.err != nil {
		return c.err
	}
	b, _ := json.Marshal(map[string]any{"fleetOperationReadiness": Readiness{ProtocolVersion: 1, Enforcement: c.enforcement, ExecutableKinds: []string{}, OrphanedAttributeRows: c.orphans}})
	return json.Unmarshal(b, out)
}

func TestReadinessQuerySpellings(t *testing.T) {
	const fields = " { protocolVersion enforcement executableKinds orphanedAttributeRows"
	const kindFields = " driverProtocol kindAvailability { kind requiredDriverProtocol available }"
	zero := 0
	for _, tc := range []struct {
		name  string
		query string
		run   func(context.Context, Client, string, io.Writer, bool) error
	}{
		{"bulk-change", "query { fleetOperationReadiness: bulkChangeReadiness" + fields + kindFields + " } }", RunReadiness},
		{"fleet-op", "query { fleetOperationReadiness" + fields + " } }", RunLegacyReadiness},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			if err := tc.run(context.Background(), fakeClient{enforcement: "ENFORCED", orphans: &zero, wantQuery: tc.query}, "test", &out, true); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestReadinessExitAndJSON(t *testing.T) {
	for _, state := range []string{"NOT_INSTALLED", "DISABLED", "UNREADABLE", "ENFORCED", "FUTURE"} {
		for _, n := range []int{0, 1} {
			orphans := n
			var out bytes.Buffer
			err := RunReadiness(context.Background(), fakeClient{enforcement: state, orphans: &orphans}, "test", &out, true)
			if (err == nil) != (state == "ENFORCED" && orphans == 0) {
				t.Fatalf("%s/%d: %v", state, orphans, err)
			}
			var got Readiness
			if e := json.Unmarshal(out.Bytes(), &got); e != nil {
				t.Fatal(e)
			}
			if got.Enforcement != state || got.OrphanedAttributeRows == nil || *got.OrphanedAttributeRows != orphans || got.ProtocolVersion != 1 || got.ExecutableKinds == nil {
				t.Fatalf("lost facts: %+v", got)
			}
		}
	}
	var out bytes.Buffer
	err := RunReadiness(context.Background(), fakeClient{enforcement: "NOT_INSTALLED"}, "test", &out, false)
	if err == nil || !strings.Contains(err.Error(), "expected until the release that installs enforcement") {
		t.Fatalf("missing expectation: %v", err)
	}
	for _, fact := range []string{"protocolVersion", "enforcement", "executableKinds", "orphanedAttributeRows"} {
		if !strings.Contains(out.String(), fact) {
			t.Fatalf("missing %s", fact)
		}
	}
	if err := RunReadiness(context.Background(), fakeClient{err: errors.New("offline")}, "test", &out, true); err == nil {
		t.Fatal("query failure succeeded")
	}
}

// A count the server could not read is answered as null; the command reports it as unknown and
// is not ready, even when enforcement is in place.
func TestReadinessUnknownOrphanCountIsNotReady(t *testing.T) {
	var out bytes.Buffer
	err := RunReadiness(context.Background(), fakeClient{enforcement: "ENFORCED"}, "test", &out, false)
	if err == nil || !strings.Contains(out.String(), "unknown") {
		t.Fatalf("an unknown orphan count must not be ready: %v; output: %s", err, out.String())
	}
}

func TestReadinessOldResponderAfterSuccessfulDiscovery(t *testing.T) {
	zero, driver := 0, 2
	old := Readiness{ProtocolVersion: 1, Enforcement: "ENFORCED", ExecutableKinds: []string{"config.set"}, OrphanedAttributeRows: &zero}
	newer := old
	newer.DriverProtocol = &driver
	newer.KindAvailability = []KindAvailability{{Kind: "facets.set", RequiredDriverProtocol: 2, Available: true}}

	responses := 0
	a := testAPI(t, bulkChangeTestSDL(t), func(query string, _ map[string]any) any {
		switch query {
		case readinessQuery:
			responses++
			if responses == 1 {
				return data("fleetOperationReadiness", newer)
			}
			if responses == 2 {
				return map[string]any{"errors": []any{map[string]string{"message": "Cannot query field driverProtocol on type BulkChangeReadiness"}}}
			}
			// A successful response with capability fields absent also fails closed.
			return data("fleetOperationReadiness", old)
		case writerReadinessQuery:
			return data("fleetOperationReadiness", old)
		case statusQuery:
			return data("change", nil)
		default:
			t.Errorf("unexpected query %s", query)
			return nil
		}
	})

	for i := range 3 {
		var out bytes.Buffer
		if err := RunReadiness(t.Context(), a.Client, a.Endpoint, &out, true); err != nil {
			t.Fatal(err)
		}
		var got Readiness
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if got.DriverProtocol == nil || *got.DriverProtocol != 2 || len(got.KindAvailability) != 1 || !got.KindAvailability[0].Available {
				t.Fatalf("the first answering pod lost its capability: %s", &out)
			}
		} else if got.DriverProtocol != nil || got.KindAvailability != nil || got.ProtocolVersion != old.ProtocolVersion {
			t.Fatalf("an older answering pod must leave kind capability unavailable and retain writer facts: %s", &out)
		}
	}
	if responses != 3 {
		t.Fatalf("got %d readiness responses, want 3", responses)
	}
	if _, err := a.Get(t.Context(), "absent"); err == nil || err.Error() != "bulk change token not found" {
		t.Fatalf("a successful null token lookup must remain distinct from unavailable kind discovery: %v", err)
	}
}
