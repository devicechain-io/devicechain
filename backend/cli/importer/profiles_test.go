// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package importer

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

var modelInput = `{"metrics":{"` + fixtureID + `":[{"key":"private-reading","dataType":"DOUBLE","unit":"m"}]},` + checkInput[1:]

type modelTenant struct {
	profile, typ                  object
	writes                        []string
	previews, identities          int
	recreate                      bool
	revoke, loseMetric, denyLogin bool
	interruptPublish              bool
	recreateAfter, profileReads   int
	editDraft, editPublished      string
	collision                     bool
	saved                         Journal
}

func (f *modelTenant) serve(t *testing.T, w http.ResponseWriter, q string, v object) {
	const stamp = "2098-01-01T00:00:00Z"
	request := obj(v["request"])
	page := func(o object) object {
		rows := []object{}
		if o != nil {
			rows = append(rows, o)
		}
		return object{"results": rows, "pagination": object{"totalRecords": len(rows)}}
	}
	created := stamp
	if q == identity {
		f.identities++
		if f.recreate && f.identities > 1 || f.recreateAfter > 0 && len(f.writes) >= f.recreateAfter {
			created = "2099-01-01T00:00:00Z"
		}
	}
	data := loginData(q, "operator", "one", "device:read,device:write", created)
	if f.denyLogin && strings.Contains(q, "login(") || f.revoke && q == identity && f.identities > 1 {
		http.Error(w, "private-canary", http.StatusUnauthorized)
		return
	}
	if request == nil {
		request = object{}
	}
	write := func(op string) {
		if len(f.saved.Steps) != len(f.writes)+1 || f.saved.Steps[len(f.writes)].ID != "" {
			t.Error("mutation without prior intent")
		}
		f.writes = append(f.writes, op)
		request["id"], request["createdAt"], request["updatedAt"] = strconv.Itoa(len(f.writes)), stamp, stamp
	}
	switch {
	case data != nil:
	case strings.Contains(q, "query ProductProfiles("):
		data = object{"deviceProfiles": page(f.profile)}
	case strings.Contains(q, "query ProductDeviceTypes("):
		data = object{"deviceTypes": page(f.typ)}
	case q == types || strings.Contains(q, "deviceTypesByToken("):
		data = object{"deviceTypesByToken": page(f.typ)["results"]}
	case strings.Contains(q, "deviceProfilesByToken("):
		if strings.Count(q, "capabilityBindings") != 2 {
			t.Error("missing draft or published binding selection")
		}
		f.profileReads++
		if f.profileReads == 3 && f.editDraft != "" {
			switch f.editDraft {
			case "capabilityBindings":
				f.profile[f.editDraft] = []object{{"endpointKey": "demo"}}
			case "location":
				f.profile["location"] = object{}
			case "detectionRules":
				f.profile["detectionRules"] = []object{{"token": "demo", "definition": "{}"}}
			default:
				f.profile["description"] = "unreviewed"
			}
		}
		data = object{"deviceProfilesByToken": page(f.profile)["results"]}
	case strings.Contains(q, "createDeviceProfile("):
		write("profile")
		f.profile = request
		f.profile["capabilityBindings"] = []object{}
	case strings.Contains(q, "createMetricDefinition("):
		write("metric")
		if request["deviceProfileToken"] != f.profile["token"] {
			t.Error("metric on wrong draft")
		}
		f.profile["metricDefinitions"] = []object{request}
		if f.loseMetric {
			http.Error(w, "private-canary", http.StatusBadGateway)
			return
		}
	case strings.Contains(q, "publishDeviceProfile("):
		write("publish")
		f.profile["activeVersion"], f.profile["updatedAt"] = 1, "2098-01-02T00:00:00Z"
		f.profile["activeProfileVersion"] = object{"version": 1, "label": v["label"], "publishedAt": stamp, "capabilityBindings": []object{},
			"metrics": []object{{"metricKey": "private-reading", "dataType": "DOUBLE", "unit": "m"}}}
		if f.editPublished != "" {
			obj(f.profile["activeProfileVersion"])[f.editPublished] = []object{{"endpointKey": "demo"}}
		}
	case strings.Contains(q, "createDeviceType("):
		write("type")
		request["profile"] = object{"token": request["profileToken"]}
		f.typ = request
	case q == preview:
		f.previews++
		row := obj(v["rows"].([]any)[0])
		outcome := "CREATED"
		if f.collision {
			outcome = "EXISTS"
		}
		data = object{"importDevices": object{"dryRun": true, "rows": []object{{"row": 1, "token": row["token"], "outcome": outcome}}}}
	default:
		t.Error("unexpected operation")
	}
	_ = json.NewEncoder(w).Encode(object{"data": data})
}

func approvedModel(t *testing.T) (*modelTenant, func() (Report, error)) {
	t.Helper()
	dir := t.TempDir()
	put(t, dir, "device_profile/"+fixtureID+".json", document("DEVICE_PROFILE", `"name":"private-canary","description":"demo"`))
	put(t, dir, device, document("DEVICE", `"deviceProfileId":{"id":"`+fixtureID+`"},"name":"demo"`))
	f := new(modelTenant)
	s := httptest.NewTLSServer(schemaHandler(t, func(w http.ResponseWriter, r *http.Request, q string, v object) { f.serve(t, w, q, v) }))
	t.Cleanup(s.Close)
	d := Destination{Server: strings.TrimPrefix(s.URL, "https://"), Tenant: "one", Email: "operator", transport: s.Client().Transport.(*http.Transport)}
	run := func() (Report, error) {
		return d.Check(t.Context(), dir, strings.NewReader(modelInput), "demo", nil)
	}
	review, err := run()
	if err != nil || review.Approval == "" || len(f.writes) != 0 {
		t.Fatalf("model review failed: %v", err)
	}
	f.saved.Approval = review.Approval
	return f, func() (Report, error) {
		j := f.saved
		j.Steps = append([]Receipt(nil), j.Steps...)
		d.Journal = &j
		d.Save = func(state Journal) error {
			if f.interruptPublish && len(state.Steps) == 3 && state.Steps[2].Version == 1 {
				return uncertainModel
			}
			body, _ := json.Marshal(state)
			if strings.Contains(string(body), "private-") {
				t.Error("private fields in journal")
			}
			return json.Unmarshal(body, &f.saved)
		}
		f.identities = 0
		return run()
	}
}

func TestModelRefusesRenewalAtDispatch(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("dispatched under a replacement bearer")
	}))
	defer s.Close()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, s.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer replacement")
	transport := reviewedTransport{s.Client().Transport, s.URL, "reviewed"}
	if _, err := transport.RoundTrip(req); err != changedApproval {
		t.Fatal("expected refusal before dispatch", err)
	}
}

func TestModelRechecksEachWrite(t *testing.T) {
	for _, after := range []int{1, 2, 3} {
		f, run := approvedModel(t)
		f.recreateAfter = after
		if _, err := run(); err != changedApproval || len(f.writes) != after || len(f.saved.Steps) != after {
			t.Errorf("tenant replaced after %d writes: %v, writes %v, steps %d", after, err, f.writes, len(f.saved.Steps))
		}
	}
}

func TestModelRereadsDraftBeforePublish(t *testing.T) {
	for _, field := range []string{"description", "location", "detectionRules"} {
		f, run := approvedModel(t)
		f.editDraft = field
		if _, err := run(); err != uncertainModel || len(f.writes) != 2 || len(f.saved.Steps) != 2 {
			t.Errorf("%s edited after metric readback: %v, writes %v", field, err, f.writes)
		}
	}
}

func TestModelRejectsCapabilityBindings(t *testing.T) {
	for _, published := range []bool{false, true} {
		f, run := approvedModel(t)
		want := 2
		if published {
			f.editPublished = "capabilityBindings"
			want = 3
		} else {
			f.editDraft = "capabilityBindings"
		}
		if _, err := run(); err != uncertainModel || len(f.writes) != want {
			t.Errorf("binding on published=%v: %v, writes %v", published, err, f.writes)
		}
	}
}

func TestModelRunWithoutSteps(t *testing.T) {
	f, run := approvedModel(t)
	f.saved.Run = "00000000-0000-4000-8000-000000000001"
	if _, err := run(); err != uncertainModel || len(f.writes) != 0 {
		t.Fatal("accepted run without initial intent", err, f.writes)
	}
}

func TestModelBlockedPreview(t *testing.T) {
	f, run := approvedModel(t)
	f.collision = true
	r, err := run()
	if err != nil || !r.Blocked || r.Approval != "" || r.Totals["collision"] != 1 || len(f.writes) != 4 {
		t.Fatal("missing collision after model creation", err, r.Totals)
	}
}

func TestModelLostReplyAndReplay(t *testing.T) {
	f, run := approvedModel(t)
	f.loseMetric = true
	for i := 1; i <= 2; i++ {
		r, err := run()
		if err != nil || r.Blocked || strings.Join(f.writes, ",") != "profile,metric,publish,type" ||
			f.previews != i || r.Totals["dry run"] != 1 || r.Totals["pending row"] != 0 {
			t.Fatalf("run %d: %v, writes %v previews %d", i, err, f.writes, f.previews)
		}
	}
	if f.saved.Steps[2].Version != 1 || f.saved.Steps[3].ID != "4" {
		t.Fatal("missing creation evidence")
	}
	f.profile["description"] = "different"
	if _, err := run(); err == nil || len(f.writes) != 4 {
		t.Fatal("accepted draft field drift")
	}
	f.profile["description"] = "demo"
	f.profile["id"] = "5"
	if _, err := run(); err == nil || len(f.writes) != 4 {
		t.Fatal("reused replaced profile")
	}
}

func TestInterruptedPublication(t *testing.T) {
	f, run := approvedModel(t)
	f.interruptPublish = true
	if _, err := run(); err == nil || len(f.writes) != 3 || f.saved.Steps[2].ID != "" {
		t.Fatal("failed receipt did not stop at durable publication intent")
	}
	f.interruptPublish = false
	if _, err := run(); err != nil || strings.Join(f.writes, ",") != "profile,metric,publish,type" {
		t.Fatalf("publication repeated or recovery failed: %v %v", err, f.writes)
	}
}

func TestExistingDraft(t *testing.T) {
	f, run := approvedModel(t)
	f.profile = object{"token": (manifest{Source: "demo", Tenant: "one"}).token(Item{Kind: "DEVICE_PROFILE", ID: fixtureID}), "name": "private-canary"}
	if _, err := run(); err == nil || len(f.writes) != 0 {
		t.Fatal("adopted a pre-existing profile")
	}
}

func TestForeignProfile(t *testing.T) {
	f, run := approvedModel(t)
	if _, err := run(); err != nil {
		t.Fatal(err)
	}
	// A replacement keeps every field, creation timestamp and run marker.
	f.profile["id"] = "6"
	if _, err := run(); err == nil || len(f.writes) != 4 {
		t.Fatal("adopted a foreign profile")
	}
}

func TestRecheckBeforeFirstWrite(t *testing.T) {
	f, run := approvedModel(t)
	f.saved.Approval = strings.Repeat("a", 64)
	if _, err := run(); err != changedApproval || len(f.writes) != 0 {
		t.Fatal("changed approval reached the writer")
	}
}

func TestAuthorityBeforeFirstWrite(t *testing.T) {
	f, run := approvedModel(t)
	f.denyLogin = true
	if _, err := run(); err != signIn || len(f.writes) != 0 {
		t.Fatal("sign-in refusal was not classified safely")
	}
	f.denyLogin = false
	f.revoke = true
	if _, err := run(); err != signIn || len(f.writes) != 0 {
		t.Fatal("lost authority reached the writer")
	}
}

func TestTenantRecreatedBeforeFirstWrite(t *testing.T) {
	f, run := approvedModel(t)
	f.identities, f.recreate = 0, true
	if _, err := run(); err != changedApproval || len(f.writes) != 0 {
		t.Fatalf("a tenant recreated after the dry runs was written to: %v, %d writes", err, len(f.writes))
	}
}

func TestMissingDeviceProfile(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, device, document("DEVICE", `"deviceProfileId":{"id":"`+fixtureID+`"},"name":"demo"`))
	r, err := Assess(dir, strings.NewReader(modelInput))
	if err != nil || !r.Blocked || r.Totals["missing profile or mapping"] != 1 {
		t.Fatal("missing profile allowed")
	}
}
