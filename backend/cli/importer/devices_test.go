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

type deviceTenant struct {
	modelTenant
	live                  map[string]object
	previewed, sent       []string
	batches               []int
	refuse, exists        int
	lost, failRead, reset bool
	badReply, failSave    bool
	drop                  bool
	attrs                 *attributeTenant
	set                   bool
}

func (f *deviceTenant) handle(t *testing.T, w http.ResponseWriter, r *http.Request, q string, v object) {
	if q == readAttribute || q == setAttribute {
		f.serveAttribute(t, w, q, v)
		return
	}
	if q != preview && q != createDevices && q != readDevices {
		f.serve(t, w, q, v)
		return
	}
	var rows []object
	if q == readDevices {
		if f.failRead && len(f.sent) > 0 {
			http.Error(w, "private-answer", http.StatusBadGateway)
			return
		}
		rows = []object{}
		for _, token := range v["tokens"].([]any) {
			if row := f.live[token.(string)]; row != nil {
				rows = append(rows, row)
			}
		}
		_ = json.NewEncoder(w).Encode(object{"data": object{"devicesByToken": rows}})
		return
	}
	input := v["rows"].([]any)
	if q == createDevices {
		if len(f.saved.Devices) != len(f.sent)+len(input) || f.saved.Devices[len(f.sent)].ID != 0 {
			t.Error("write before durable intent")
		}
		f.batches = append(f.batches, len(input))
		if f.drop {
			http.Error(w, "private-lost", http.StatusBadGateway)
			return
		}
	}
	for i, value := range input {
		row := obj(value)
		token := row["token"].(string)
		outcome := "CREATED"
		if len(row) != 3 || row["deviceTypeToken"] != "demo" || !strings.HasPrefix(row["name"].(string), "private-") {
			t.Error("unexpected device input")
		}
		if q == preview {
			f.previewed = append(f.previewed, token)
		} else {
			f.sent = append(f.sent, token)
			n := len(f.sent)
			if n == f.refuse {
				outcome = "REFUSED"
			} else {
				if n == f.exists {
					outcome = "EXISTS"
				}
				f.live[token] = object{"id": strconv.Itoa(n), "token": token, "name": row["name"],
					"deviceType": f.typ, "createdAt": "2098-01-01T00:00:00Z"}
			}
		}
		rows = append(rows, object{"row": i + 1, "token": token, "outcome": outcome, "message": "private-answer"})
	}
	if q == createDevices {
		if f.reset {
			f.recreate = true
		}
		if f.badReply {
			rows[0]["outcome"] = "private-answer"
		}
		if f.lost {
			http.Error(w, "private-answer", http.StatusBadGateway)
			return
		}
	}
	_ = json.NewEncoder(w).Encode(object{"data": object{"importDevices": object{"dryRun": q == preview, "rows": rows}}})
}

func stagedDevices(t *testing.T, count int) (*deviceTenant, func() (Report, error)) {
	t.Helper()
	return stageImport(t, count, "")
}

func stageImport(t *testing.T, count int, attributes string) (*deviceTenant, func() (Report, error)) {
	t.Helper()
	dir := t.TempDir()
	put(t, dir, "device_profile/"+fixtureID+".json", document("DEVICE_PROFILE", `"name":"demo"`))
	for i := 1; i <= count; i++ {
		id := fmt.Sprintf("00000000-0000-4000-8000-%012d", i)
		body := document("DEVICE", `"deviceProfileId":{"id":"`+fixtureID+`"},"name":"private-name","label":"private-label",
			"private_field":true,"additionalInfo":{"lastConnectedGateway":"private-link"}`)
		if attributes != "" {
			body = body[:len(body)-1] + "," + attributes + "}"
		}
		put(t, dir, "device/"+id+".json", strings.Replace(body, fixtureID, id, 1))
	}
	input := strings.Replace(modelInput, `"DEVICE":1`, `"DEVICE":`+strconv.Itoa(count), 1)
	if attributes != "" {
		input = strings.Replace(input, `"options":[]`, `"options":["attributes"]`, 1)
	}
	f := &deviceTenant{live: map[string]object{}}
	s := httptest.NewTLSServer(schemaHandler(t, func(w http.ResponseWriter, r *http.Request, q string, v object) { f.handle(t, w, r, q, v) }))
	t.Cleanup(s.Close)
	d := Destination{Server: strings.TrimPrefix(s.URL, "https://"), Tenant: "one", Email: "operator", transport: s.Client().Transport.(*http.Transport)}
	run := func() (Report, error) {
		f.previewed, f.identities = nil, 0
		j := f.saved
		j.Devices = slices.Clone(j.Devices)
		j.Attributes = slices.Clone(j.Attributes)
		if f.set {
			f.attrs.checked = 1
			d.CreateDevices, d.SetAttributes = false, true
		}
		d.Journal = &j
		if j.Approval == "" {
			d.Journal = nil
		}
		report, err := d.Check(t.Context(), dir, strings.NewReader(input), "demo", nil)
		var out bytes.Buffer
		if report.Write(&out, false) != nil || report.Write(&out, true) != nil ||
			strings.Contains(fmt.Sprint(err, out.String()), "private-") || strings.Contains(out.String(), "private_field") {
			t.Fatal("device disclosure")
		}
		return report, err
	}
	approval, err := run()
	if err != nil || approval.Approval == "" {
		t.Fatal("review", err)
	}
	f.saved.Approval = approval.Approval
	d.Save = func(j Journal) error {
		if f.failSave {
			return fmt.Errorf("private-save")
		}
		raw, _ := json.Marshal(j)
		if bytes.Contains(raw, []byte("private")) {
			t.Error("device journal disclosure")
		}
		return json.Unmarshal(raw, &f.saved)
	}
	d.CreateDevices = true
	if _, err := run(); err == nil || len(f.writes) != 0 {
		t.Fatal("unverified model admitted")
	}
	d.CreateDevices = false
	if r, err := run(); err != nil || r.Blocked || r.Totals["dry run"] != count || len(f.sent) != 0 {
		t.Fatal("model preparation", err)
	}
	d.CreateDevices = true
	return f, run
}

func TestDeviceUndeliveredBatch(t *testing.T) {
	f, run := stagedDevices(t, 2)
	f.drop = true
	if r, err := run(); err != nil || !r.Blocked || len(f.batches) != 1 || len(f.saved.Devices) != 2 {
		t.Fatal("missing durable batch after lost send", err)
	}
	f.drop = false
	if r, err := run(); err != nil || r.Moved != 2 || !slices.Equal(f.batches, []int{2, 2}) || !slices.Equal(f.sent, f.previewed) {
		t.Fatal("did not verify the original batch exactly once", err)
	}
}

func TestDevicePartialIntentNeverResent(t *testing.T) {
	f, run := stagedDevices(t, 2)
	f.lost, f.failRead = true, true
	if _, err := run(); err != uncertainDevice {
		t.Fatal("expected unsettled intent")
	}
	delete(f.live, f.sent[1])
	f.failRead = false
	if r, err := run(); err != nil || !r.Blocked || r.Moved != 1 || len(f.batches) != 1 || len(f.previewed) != 0 {
		t.Fatal("partly present batch reentered dispatch", err)
	}
}

func TestDeviceBatchIntentAndReplay(t *testing.T) {
	f, run := stagedDevices(t, 600)
	r, err := run()
	if err != nil || r.Blocked || r.Moved != 600 || !slices.Equal(f.batches, []int{250, 250, 100}) ||
		!slices.Equal(f.previewed, f.sent) || r.Totals["new credentials"] != 600 || r.Totals["gateway link"] != 600 || r.Totals["device label"] != 600 {
		t.Fatalf("batch accounting %v %v %d", err, f.batches, r.Moved)
	}
	for i, receipt := range f.saved.Devices {
		if receipt.ID != uint64(i+1) || receipt.CreatedAt == "" || receipt.Fingerprint == "" {
			t.Fatal("missing device evidence")
		}
	}
	if r, err := run(); err != nil || r.Blocked || r.Moved != 600 || len(f.sent) != 600 {
		t.Fatal("replay wrote again or lost a receipt", err)
	}
}

func TestDeviceLostReply(t *testing.T) {
	f, run := stagedDevices(t, 2)
	f.lost = true
	if r, err := run(); err != nil || r.Moved != 2 || len(f.sent) != 2 {
		t.Fatal("lost reply left exact readback unresolved", err)
	}
	f, run = stagedDevices(t, 2)
	f.lost, f.failRead = true, true
	if _, err := run(); err != uncertainDevice || len(f.sent) != 2 {
		t.Fatal("accepted unknown result")
	}
	f.failRead = false
	if r, err := run(); err != nil || r.Moved != 2 || len(f.sent) != 2 || f.saved.Devices[1].ID != 2 {
		t.Fatal("lost reply not recovered by readback", err)
	}
}

func TestDeviceAbsenceAndIntent(t *testing.T) {
	f, run := stagedDevices(t, 2)
	f.failSave = true
	if _, err := run(); err != uncertainDevice || len(f.sent) != 0 || len(f.saved.Devices) != 0 {
		t.Fatal("sent after failed journal save")
	}
	f.failSave = false
	f.live[f.previewed[0]] = object{"token": f.previewed[0], "id": "1", "createdAt": "2098-01-01T00:00:00Z",
		"name": "private-name", "deviceType": f.typ}
	if r, err := run(); err != nil || !r.Blocked || r.Totals["collision"] != 1 || len(f.sent) != 0 {
		t.Fatal("sent without verified absence", err)
	}
}

func TestDeviceInvalidAnswer(t *testing.T) {
	f, run := stagedDevices(t, 2)
	f.badReply = true
	if r, err := run(); err != nil || !r.Blocked || r.Moved != 0 || len(f.sent) != 2 {
		t.Fatal("adopted a malformed answer", err)
	}
}

func TestDevicePartialTotals(t *testing.T) {
	f, run := stagedDevices(t, 600)
	f.refuse = 557
	for range 2 {
		r, err := run()
		if err != nil || !r.Blocked || r.Moved != 599 || r.Totals["verified device"] != 599 || r.Totals["refused row"] != 1 || len(f.sent) != 600 {
			t.Fatalf("incorrect partial counts: %v moved %d totals %v", err, r.Moved, r.Totals)
		}
	}
}

func TestDeviceUnrelatedExists(t *testing.T) {
	f, run := stagedDevices(t, 251)
	f.exists = 1
	for range 2 {
		r, err := run()
		if err != nil || !r.Blocked || r.Totals["collision"] != 1 || r.Moved != 249 || len(f.sent) != 250 {
			t.Fatal("adopted unrelated device or continued after collision", err)
		}
	}
}

func TestDeviceReplacement(t *testing.T) {
	f, run := stagedDevices(t, 1)
	if r, err := run(); err != nil || r.Moved != 1 {
		t.Fatal("initial creation", err)
	}
	row := f.live[f.sent[0]]
	for key, value := range (object{"createdAt": "2099-01-01T00:00:00Z", "id": "2", "name": "private-other"}) {
		old := row[key]
		row[key] = value
		if r, err := run(); err != nil || !r.Blocked || r.Moved != 0 || len(f.sent) != 1 {
			t.Fatal("accepted drift in", key, err)
		}
		row[key] = old
	}
}

func TestDeviceTenantRecreatedBetweenBatches(t *testing.T) {
	f, run := stagedDevices(t, 251)
	f.reset = true
	if _, err := run(); err != changedApproval || len(f.sent) != 250 {
		t.Fatal("crossed tenant incarnation", err, len(f.sent))
	}
}
