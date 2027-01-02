// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package importer

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
)

type entityTenant struct {
	saved       Journal
	rows        map[string]object
	writes      []string
	lose, stall int
}

func (f *entityTenant) serve(t *testing.T, w http.ResponseWriter, r *http.Request, q string, v object) {
	const stamp = "2098-01-01T00:00:00Z"
	data := loginData(q, "operator", "one", "device:read,device:write", stamp)
	switch {
	case data != nil:
	case strings.Contains(q, "ByToken("):
		if f.stall > 0 && len(f.writes) == f.stall {
			http.Error(w, "private-answer", http.StatusBadGateway)
			return
		}
		rows := []object{}
		if row := f.rows[v["tokens"].([]any)[0].(string)]; row != nil {
			rows = append(rows, row)
		}
		data = object{"rows": rows}
	default:
		req := obj(v["request"])
		kind := strings.Split(strings.TrimPrefix(q, "mutation($request:"), "CreateRequest!")[0]
		if !slices.Contains([]string{"CustomerType", "AssetType", "Customer", "Asset"}, kind) ||
			strings.Count(q, "create") != 1 || strings.Contains(q, "inviteMember") || !strings.Contains(r.URL.Path, "device-management") {
			t.Error("unexpected access or ownership write")
			http.Error(w, "private-answer", http.StatusBadRequest)
			return
		}
		token := req["token"].(string)
		f.writes = append(f.writes, kind)
		n := len(f.writes)
		if len(f.saved.Entities) != n || f.rows[token] != nil {
			t.Error("create without fresh durable intent")
		}
		if strings.Contains(fmt.Sprint(req), "private-") {
			t.Error("sent private fields")
		}
		if !strings.HasSuffix(kind, "Type") {
			parent := req[strings.ToLower(kind)+"TypeToken"]
			if len(req) != 4 || parent != "demo"+kind || f.rows[parent.(string)] == nil {
				t.Error("unapproved fields or missing type")
			}
			req["parent"] = object{"token": parent, "id": f.rows[parent.(string)]["id"]}
		}
		req["id"], req["createdAt"], req["updatedAt"] = strconv.Itoa(n), stamp, stamp
		f.rows[token] = req
		if f.lose == n {
			http.Error(w, "private-answer", http.StatusBadGateway)
			return
		}
		data = object{"create" + kind: req}
	}
	_ = json.NewEncoder(w).Encode(object{"data": data})
}

func reviewedEntities(t *testing.T, missing bool) (*entityTenant, func() Report) {
	t.Helper()
	dir := t.TempDir()
	const second = "00000000-0000-4000-8000-000000000002"
	const profile = "00000000-0000-4000-8000-000000000003"
	put(t, dir, "customer/"+fixtureID+".json", document("CUSTOMER", `"title":"Demo","email":"private-contact","private-field":"private-info"`))
	put(t, dir, "customer/"+second+".json", strings.Replace(document("CUSTOMER", `"name":"demo","phone":"private-contact"`), fixtureID, second, 1))
	put(t, dir, "asset/"+fixtureID+".json", document("ASSET", `"name":"demo","label":"private-label","type":"private-type",
		"assetProfileId":{"id":"`+profile+`"},"customerId":{"id":"`+second+`"}`))
	want := "0"
	if !missing {
		want = "1"
		put(t, dir, "asset_profile/"+profile+".json", strings.Replace(document("ASSET_PROFILE", `"name":"demo"`), fixtureID, profile, 1))
	}
	input := `{"source":"demo","tenant":"one","options":[],"expected":{"CUSTOMER":2,"ASSET":1,"ASSET_PROFILE":` + want +
		`},"mapping":{"` + fixtureID + `":"demoCustomer","` + second + `":"demoCustomer","` + profile + `":"demoAsset"}}`
	f := &entityTenant{rows: map[string]object{}}
	s := httptest.NewTLSServer(schemaHandler(t, func(w http.ResponseWriter, r *http.Request, q string, v object) {
		f.serve(t, w, r, q, v)
	}))
	t.Cleanup(s.Close)
	d := Destination{Server: strings.TrimPrefix(s.URL, "https://"), Tenant: "one", Email: "operator", transport: s.Client().Transport.(*http.Transport)}
	run := func() Report {
		r, err := d.Check(t.Context(), dir, strings.NewReader(input), "demo", nil)
		raw, _ := json.Marshal([]any{r, f.saved})
		var buf bytes.Buffer
		if r.Write(&buf, false) != nil || strings.Contains(fmt.Sprint(string(raw), buf.String(), err), "private-") {
			t.Fatal("private detail escaped")
		}
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	pre := run()
	if len(f.writes) != 0 || !missing && pre.Approval == "" {
		t.Fatal("review failed")
	}
	f.saved.Approval = pre.Approval
	d.CreateEntities = true
	d.Save = func(j Journal) error {
		f.saved = j
		f.saved.Entities = slices.Clone(j.Entities)
		return nil
	}
	return f, func() Report {
		j := f.saved
		j.Entities = slices.Clone(j.Entities)
		d.Journal = &j
		return run()
	}
}

func TestCustomersKeepSourceIdentity(t *testing.T) {
	f, run := reviewedEntities(t, false)
	r := run()
	if r.Blocked || r.Moved != 4 || len(f.rows) != 5 || f.rows["demoAsset"]["name"] != "demo" {
		t.Fatal("missing entity or type", r.Totals)
	}
	names := map[any]bool{}
	for _, row := range f.rows {
		if row["customerTypeToken"] != nil {
			names[row["name"]] = true
		}
	}
	if !names["Demo"] || !names["demo"] {
		t.Fatal("case-distinct customers merged")
	}
}

func TestEntitiesNoMembership(t *testing.T) {
	f, run := reviewedEntities(t, false)
	r := run()
	if r.Blocked || !slices.Equal(f.writes, []string{"AssetType", "CustomerType", "Asset", "Customer", "Customer"}) ||
		r.Totals["contact details"] != 2 || r.Totals["customer access"] != 2 || r.Totals["pending ownership"] != 1 {
		t.Fatal("unexpected writes or missing review findings", f.writes)
	}
}

func TestAssetMissingProfile(t *testing.T) {
	f, run := reviewedEntities(t, true)
	if r := run(); !r.Blocked || r.Totals["missing asset profile"] != 1 || len(f.writes) != 0 {
		t.Fatal("accepted missing asset profile")
	}
}

func TestEntityLostReplyAndDrift(t *testing.T) {
	f, run := reviewedEntities(t, false)
	f.lose, f.stall = 5, 5
	if !run().Blocked || len(f.writes) != 5 {
		t.Fatal("accepted unknown commit")
	}
	f.stall = 0
	for range 2 {
		if r := run(); r.Blocked || r.Moved != 4 || len(f.writes) != 5 {
			t.Fatal("failed to recover without writes")
		}
	}
	for token, row := range f.rows {
		if row["customerTypeToken"] != nil {
			for key, value := range (object{"id": "98", "createdAt": "2099-01-01T00:00:00Z", "name": "private-drift"}) {
				old := row[key]
				row[key] = value
				r := run()
				if !r.Blocked || len(f.writes) != 5 || !slices.ContainsFunc(r.Findings, func(f Finding) bool {
					return f.ID == token && f.Reason == "entity conflict"
				}) {
					t.Fatal("unreported drift", key)
				}
				row[key] = old
			}
			return
		}
	}
	t.Fatal("missing customer")
}

func TestEntityRejectsUnjournaledMatch(t *testing.T) {
	f, run := reviewedEntities(t, false)
	if run().Blocked {
		t.Fatal("setup")
	}
	f.saved.Entities = f.saved.Entities[:4]
	if r := run(); !r.Blocked || r.Totals["entity conflict"] != 1 || len(f.writes) != 5 {
		t.Fatal("adopted a matching row without intent")
	}
}
