// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package importer

import (
	"encoding/json"
	"net/http"
	"testing"
)

const attributeExport = `"attributes":{"SERVER_SCOPE":[
	{"key":"amount","longValue":9007199254740993,"lastUpdateTs":4},
	{"key":"active","booleanValue":true},
	{"key":"lastConnectTime","longValue":7},
	{"key":"ambiguous","longValue":1,"strValue":"private-text"},
	{"key":"bad","jsonValue":"[1] 2"},
	{"key":"overflow","longValue":9223372036854775808},
	{"key":"secret","strValue":"private-text"},
	{"key":"nested","jsonValue":"{\"password\":\"private-text\"}"},
	{"key":"note","strValue":"  private-text\n"},
	{"key":"doc","jsonValue":"{ \"n\": 9007199254740993 }"}],
	"SHARED_SCOPE":[{"key":"flag","booleanValue":false},{"key":"amount","doubleValue":1.25e1}]}`

type attributeTenant struct {
	values                   map[string]object
	reads, writes, checked   int
	drift, lost, unavailable bool
	replace                  bool
}

func (f *deviceTenant) serveAttribute(t *testing.T, w http.ResponseWriter, q string, v object) {
	a := f.attrs
	if a == nil {
		t.Error("attributes enabled by default")
		return
	}
	var data object
	if q == readAttribute {
		a.reads++
		if a.unavailable && a.writes > 0 {
			http.Error(w, "private-answer", http.StatusBadGateway)
			return
		}
		c := obj(v["criteria"])
		key := c["scope"].(string) + "/" + c["attrKeys"].([]any)[0].(string)
		if a.replace && a.reads == 5 {
			f.live[f.sent[0]]["createdAt"] = "2099-01-01T00:00:00Z"
		}
		if a.drift && a.reads == 6 {
			a.values[key] = object{"id": "8", "entityType": "device", "entity": f.live[f.sent[0]],
				"scope": "SERVER", "attrKey": "amount", "valueType": "LONG", "value": "private-drift", "createdAt": "2098-01-01T00:00:00Z"}
		}
		rows := []object{}
		if a.values[key] != nil {
			rows = append(rows, a.values[key])
		}
		data = object{"entityAttributes": object{"pagination": object{"totalRecords": len(rows)}, "results": rows}}
	} else {
		a.writes++
		if len(f.saved.Attributes) != a.writes || f.identities <= a.checked {
			t.Error("attribute sent before intent or recheck")
		}
		a.checked = f.identities
		row := obj(v["request"])
		key := row["scope"].(string) + "/" + row["attrKey"].(string)
		row["entity"], row["id"], row["createdAt"] = f.live[row["entity"].(string)], "9", "2098-01-01T00:00:00Z"
		a.values[key] = row
		if a.lost {
			http.Error(w, "private-lost", http.StatusBadGateway)
			return
		}
		data = object{"setEntityAttribute": object{"id": "9"}}
	}
	_ = json.NewEncoder(w).Encode(object{"data": data})
}

func stagedAttributes(t *testing.T) (*attributeTenant, func() (Report, error)) {
	t.Helper()
	f, run := stageImport(t, 1, attributeExport)
	if r, err := run(); err != nil || r.Moved != 1 {
		t.Fatal("device setup", err)
	}
	f.set = true
	f.attrs = &attributeTenant{values: map[string]object{}}
	return f.attrs, run
}

func TestAttributeExactNumbersAndReplay(t *testing.T) {
	a, run := stagedAttributes(t)
	a.lost = true
	for range 2 {
		r, err := run()
		if err != nil || r.Blocked || a.writes != 5 || r.Totals["verified attribute"] != 5 ||
			r.Totals["system attribute"] != 2 || r.Totals["private attribute"] != 2 ||
			r.Totals["invalid attribute"] != 3 || r.Totals["attribute timestamp"] != 1 {
			t.Fatal("attribute accounting or replay", err, a.writes, r.Totals)
		}
		for key, want := range map[string]string{
			"SERVER/amount": "LONG:9007199254740993",
			"SERVER/note":   "STRING:  private-text\n",
			"SERVER/doc":    `JSON:{ "n": 9007199254740993 }`,
			"SHARED/flag":   "BOOLEAN:false",
			"SHARED/amount": "DOUBLE:12.5",
		} {
			got := a.values[key]
			if got == nil || got["valueType"].(string)+":"+got["value"].(string) != want {
				t.Fatal("typed attribute changed")
			}
		}
	}
}

func TestAttributeOwnerReplaced(t *testing.T) {
	a, run := stagedAttributes(t)
	a.replace = true
	if _, err := run(); err != uncertainDevice || a.writes != 0 {
		t.Fatal("accepted replacement device")
	}
}

func TestAttributeDriftBeforeWrite(t *testing.T) {
	a, run := stagedAttributes(t)
	a.drift = true
	if _, err := run(); err != uncertainAttribute || a.writes != 0 {
		t.Fatal("overwrote drift or continued after conflict")
	}
}

func TestAttributeLostReplyAndReadback(t *testing.T) {
	a, run := stagedAttributes(t)
	a.lost, a.unavailable = true, true
	if _, err := run(); err != uncertainAttribute || a.writes != 1 {
		t.Fatal("advanced without readback")
	}
	a.unavailable = false
	if _, err := run(); err != nil || a.writes != 5 {
		t.Fatal("failed to recover durable intent", err)
	}
	a.values["SERVER/amount"]["value"] = "private-change"
	if _, err := run(); err != uncertainAttribute || a.writes != 5 {
		t.Fatal("accepted drift on replay")
	}
}

func TestAttributeUndeliveredWrite(t *testing.T) {
	a, run := stagedAttributes(t)
	a.lost, a.unavailable = true, true
	if _, err := run(); err != uncertainAttribute || a.writes != 1 {
		t.Fatal("advanced without readback")
	}
	// The write never arrived, so the saved intent is sent once more.
	delete(a.values, "SERVER/amount")
	a.unavailable, a.writes = false, 0
	if _, err := run(); err != nil || a.writes != 5 {
		t.Fatal("undelivered write not recovered", err, a.writes)
	}
	// A settled attribute that disappeared is a conflict, never a retry.
	delete(a.values, "SHARED/amount")
	if _, err := run(); err != uncertainAttribute || a.writes != 5 {
		t.Fatal("recreated a deleted attribute")
	}
}
