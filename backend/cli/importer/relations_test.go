// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package importer

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/devicechain-io/dcctl/apiclient"
)

func relationFixture(n int) ([]Item, func(int, int, string) object) {
	items := make([]Item, n)
	for i := range items {
		items[i] = Item{Kind: "ASSET", ID: fmt.Sprintf("00000000-0000-4000-8000-%012d", i+1), Doc: object{"entity": object{}}}
	}
	return items, func(a, b int, kind string) object {
		ref := func(i int) object { return object{"entityType": items[i].Kind, "id": items[i].ID} }
		row := object{"from": ref(a), "to": ref(b), "type": kind, "typeGroup": "COMMON", "version": 1}
		for _, i := range []int{a, b} {
			rows, _ := items[i].Doc["relations"].([]any)
			items[i].Doc["relations"] = append(rows, row)
		}
		return row
	}
}

func TestNineUniqueRelations(t *testing.T) {
	items, connect := relationFixture(10)
	for i := range 9 {
		connect(i, i+1, "Contains")
	}
	r := Report{Totals: map[string]int{}}
	plan := manifest{}.relations(items, &r)
	if r.Blocked || r.Totals["unique relation"] != 9 || len(plan.Plain) != 9 {
		t.Fatal(r.Totals)
	}
}

func TestRejectInvalidRelations(t *testing.T) {
	for _, reason := range []string{"cycle", "two parents", "too deep", "version", "additionalInfo"} {
		t.Run(reason, func(t *testing.T) {
			items, connect := relationFixture(65)
			copy := connect(0, 1, "Contains")
			switch reason {
			case "cycle":
				connect(1, 0, "Contains")
			case "two parents":
				connect(2, 1, "Contains")
			case "too deep":
				for i := 1; i < 64; i++ {
					connect(i, i+1, "Contains")
				}
			default:
				other := object{}
				for k, v := range copy {
					other[k] = v
				}
				other[reason] = "private-detail"
				items[1].Doc["relations"] = []any{other}
			}
			r := Report{Totals: map[string]int{}}
			manifest{}.relations(items, &r)
			if !r.Blocked {
				t.Fatal("accepted invalid export", r.Totals)
			}
		})
	}
}

func TestUnassignedAndDangling(t *testing.T) {
	items, connect := relationFixture(3)
	items[1].Kind = "DEVICE"
	connect(0, 2, "Contains")
	connect(0, 1, "Created")
	for i, id := range []string{"13814000-1dd2-11b2-8080-808080808080", "00000000-0000-0000-0000-000000000000"} {
		items[i].Doc["entity"] = object{"customerId": object{"id": id}}
	}
	obj(items[1].Doc["entity"])["additionalInfo"] = object{"lastConnectedGateway": "private-stale"}
	r := Report{Totals: map[string]int{}}
	plan := manifest{}.relations(items[:2], &r)
	if len(plan.Ownership)+len(plan.Plain)+r.Totals["pending ownership"] != 0 ||
		r.Totals["missing endpoint"] != 1 || r.Totals["unsupported relation"] != 1 || r.Totals["stale gateway"] != 1 {
		t.Fatal(r.Totals)
	}
}

func relationServer(t *testing.T, d Destination) (*httptest.Server, *[]object) {
	var writes []object
	server := httptest.NewTLSServer(schemaHandler(t, func(w http.ResponseWriter, r *http.Request, q string, v object) {
		if data := loginData(q, "operator", "one", "device:read,device:write", "2098-01-01T00:00:00Z"); data != nil {
			_ = json.NewEncoder(w).Encode(object{"data": data})
			return
		}
		switch q {
		case readRelation:
			filter := obj(v["criteria"])
			typ := filter["relationshipType"]
			rt := object{"token": typ, "tracked": typ == "assigned"}
			results := []object{}
			for _, row := range writes {
				if row["target"] == filter["target"] && row["relationshipType"] == typ {
					ref := func(k string) object {
						token := row[k].(string)
						return object{"token": token, "id": d.endpointIDs[token]}
					}
					const stamp = "2098-01-01T00:00:00Z"
					results = append(results, object{"source": ref("source"), "target": ref("target"), "token": row["token"],
						"sourceType": row["sourceType"], "targetType": row["targetType"], "metadata": row["metadata"],
						"id": row["id"], "createdAt": stamp, "updatedAt": stamp, "relationshipType": rt})
				}
			}
			page := object{"pagination": object{"totalRecords": len(results)}, "results": results}
			_ = json.NewEncoder(w).Encode(object{"data": object{"types": []object{rt}, "entityRelationships": page}})
		case setParent, createRelation:
			req := obj(v["request"])
			if q == setParent {
				req = object{"token": "generated", "sourceType": "asset", "targetType": "asset",
					"source": v["parent"], "target": v["child"], "relationshipType": "contains"}
			}
			writes = append(writes, req)
			req["id"] = strconv.Itoa(len(writes))
			if len(d.Journal.Relations) != len(writes) {
				t.Error("write without fresh intent")
			}
			http.Error(w, "private-lost", http.StatusBadGateway)
		default:
			t.Error("unexpected operation")
		}
	}))
	t.Cleanup(server.Close)
	return server, &writes
}

func TestRelationshipStagesAndRecovery(t *testing.T) {
	items, connect := relationFixture(4)
	items[2].Kind, items[3].Kind = "DEVICE", "CUSTOMER"
	connect(0, 1, "Contains")
	connect(2, 0, "demo")
	connect(1, 2, "Contains")
	obj(items[2].Doc["entity"])["customerId"] = object{"id": items[3].ID}
	m := manifest{PlainRelations: map[string]string{"demo": "link"}}
	r := Report{Totals: map[string]int{}, OwnershipApproval: "reviewed"}
	plan := m.relations(items, &r)
	d := Destination{CreateRelations: true, Journal: &Journal{Approval: "demo", Run: fixtureID}, endpointIDs: map[string]string{}}
	for i, item := range items {
		d.endpointIDs[m.token(item)] = strconv.Itoa(i + 1)
	}
	s, writes := relationServer(t, d)
	client := apiclient.NewTenantSession(s.Client(), s.URL+"/api/user-management/graphql", "operator", "demo", "one")
	var saved []string
	d.Save = func(j Journal) error {
		saved = slices.Clone(j.Relations)
		return nil
	}
	run := func() error {
		d.Journal.Relations = slices.Clone(saved)
		return d.restoreRelations(t.Context(), client, s.URL+"/api/device-management/graphql", plan, &r, func() error { return nil })
	}
	if err := run(); err != nil || len(*writes) != 2 || (*writes)[0]["relationshipType"] != "contains" || (*writes)[1]["relationshipType"] != "link" {
		t.Fatal("plain stage leaked ownership or missed a link", err, len(*writes))
	}
	d.CreateRelations = false
	d.AssignOwnership = d.Journal.Approval
	if run() == nil || len(*writes) != 2 {
		t.Fatal("ordinary approval authorized ownership")
	}
	d.AssignOwnership = r.OwnershipApproval
	for range 2 {
		if err := run(); err != nil || len(*writes) != 4 {
			t.Fatal("failed to settle or replay lost reply", err, len(*writes))
		}
	}
	for i, target := range []int{1, 3} {
		req := (*writes)[i+2]
		if req["source"] != m.token(items[2]) || req["target"] != m.token(items[target]) || req["sourceType"] != "device" ||
			req["targetType"] != strings.ToLower(items[target].Kind) || req["relationshipType"] != "assigned" {
			t.Fatal("ownership direction or type")
		}
	}
	(*writes)[0]["id"] = "78"
	if run() == nil || len(*writes) != 4 {
		t.Fatal("accepted replaced parent edge")
	}
}
