// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package ticket

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
)

const (
	base   = "https://desk.invalid/demo/"
	path   = base + "v1/tickets"
	one    = `{"externalKey":"toy-a","id":"red","number":"One","url":"https://desk.invalid/view","status":"NEW","statusLabel":"Fresh","updatedAt":"2030-01-01T00:00:00Z"}`
	absent = `{"error":"ticket_not_found"}`
)

var (
	a     = Reference{"toy-a", ""}
	b     = Reference{"toy-b", "blue"}
	two   = strings.NewReplacer("toy-a", b.Key, "red", b.ID).Replace(one)
	stamp = time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
)

func TestExternalKey(t *testing.T) {
	first := rdb.TenantIncarnation{Known: true}
	at := time.UnixMicro(1234567)
	key, err := ExternalKey("toy", "blue", first, "bell", at)
	if err != nil || key != "dc1-07bbdf6bbde8f44a6cf18aee88c003ab1cd44b04" {
		t.Fatal(key, err)
	}
	retry, _ := ExternalKey("toy", "blue", first, "bell", at.Add(999).In(time.FixedZone("toy", 3600)))
	if retry != key {
		t.Fatal("retry changed key")
	}
	seen := map[string]bool{key: true}
	for _, c := range []struct {
		instance, tenant, alarm string
		epoch, raised           time.Time
	}{
		{"box", "blue", "bell", time.Time{}, at},
		{"toy", "green", "bell", time.Time{}, at},
		{"toy", "blue", "horn", time.Time{}, at},
		{"toy", "blue", "bell", time.Time{}, at.Add(time.Microsecond)},
		{"toy", "blue", "bell", stamp, at},
	} {
		got, err := ExternalKey(c.instance, c.tenant, rdb.TenantIncarnation{Known: true, Epoch: c.epoch}, c.alarm, c.raised)
		if err != nil || seen[got] {
			t.Fatal(got, err)
		}
		seen[got] = true
	}
	if _, err := ExternalKey("toy", "blue", rdb.TenantIncarnation{}, "bell", at); err == nil {
		t.Fatal("unknown incarnation")
	}
}

func TestContract(t *testing.T) {
	in := Create{"Bell", "Too warm", "MAJOR", Alarm{"bell", "heat", stamp}, Device{"box", "Box"}, "https://toy.invalid/"}
	put, err := CreateRequest(base, a, in)
	const body = `{"title":"Bell","description":"Too warm","severity":"MAJOR","alarm":{"token":"bell","key":"heat","raisedAt":"2030-01-01T00:00:00Z"},"device":{"token":"box","name":"Box"},"link":"https://toy.invalid/"}`
	if err != nil || put.Method != "PUT" || put.URL != path+"/toy-a" || string(put.Body) != body {
		t.Fatal(put, err)
	}
	get, err := LookupRequest(base, a)
	if err != nil || get.Method != "GET" || get.URL != put.URL || get.Body != nil {
		t.Fatal(get, err)
	}
	poll, err := StatusRequest(base, []Reference{a, b})
	if err != nil || poll.Method != "GET" || poll.URL != path+"?keys=toy-a,toy-b" || poll.Body != nil {
		t.Fatal(poll, err)
	}
	want := Ticket{a.Key, "red", "One", "https://desk.invalid/view", New, "Fresh", stamp}
	for _, got := range []Result{put.Read(201, []byte(one)), put.Read(200, []byte(one)), get.Read(200, []byte(one)), poll.Read(200, batch(one))} {
		if got.Outcome != Found || !slices.Equal(got.Tickets, []Ticket{want}) {
			t.Fatal(got)
		}
	}
	check(t, get, 404, absent, SurelyAbsent)
	check(t, put, 404, absent, Unclear)
	check(t, poll, 404, absent, Unclear)
	check(t, get, 201, one, Unclear)
	for _, code := range []int{400, 401, 403, 422} {
		check(t, put, code, one, Refused)
	}
	for _, code := range []int{202, 301, 429, 500} {
		check(t, put, code, one, Unclear)
	}
	in.Title = strings.Repeat("山", 160)
	if _, err := CreateRequest(base, a, in); err != nil {
		t.Fatal(err)
	}
	in.Title += "山"
	if _, err := CreateRequest(base, a, in); err == nil {
		t.Fatal("long title")
	}
}

func TestRequestBounds(t *testing.T) {
	var refs []Reference
	for i := range MaxBatch + 1 {
		refs = append(refs, Reference{Key: "toy-" + strconv.Itoa(i)})
	}
	if _, err := StatusRequest(base, refs[:50]); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]Reference{nil, refs, {a, a}, {{Key: "x,y"}}, {{Key: "../x"}}} {
		if _, err := StatusRequest(base, bad); err == nil {
			t.Fatal("accepted invalid keys", bad)
		}
	}
}

func check(t *testing.T, r Request, code int, body string, want Outcome) {
	t.Helper()
	if got := r.Read(code, []byte(body)); got.Outcome != want || len(got.Tickets) != 0 {
		t.Fatalf("HTTP %d: got %+v, want %d and no tickets", code, got, want)
	}
}

func TestBare404IsUnclear(t *testing.T) {
	get, _ := LookupRequest(base, a)
	for _, body := range []string{"", "missing", "{}", absent + "{}", `{"error":"x","error":"ticket_not_found"}`, `{"error":"ticket_not_found","extra":true}`} {
		check(t, get, 404, body, Unclear)
	}
}

func batch(rows ...string) []byte {
	return []byte(`{"tickets":[` + strings.Join(rows, ",") + `]}`)
}

func TestForeignKeyRejectsWholeReply(t *testing.T) {
	get, _ := LookupRequest(base, a)
	check(t, get, 200, two, WrongRecord)
	poll, _ := StatusRequest(base, []Reference{a, b})
	check(t, poll, 200, string(batch(one, strings.Replace(two, b.Key, "toy-c", 1))), WrongRecord)
}

func TestStatusIdentity(t *testing.T) {
	poll, _ := StatusRequest(base, []Reference{a, b})
	check(t, poll, 200, string(batch(one, one)), WrongRecord)
	check(t, poll, 200, string(batch(one, strings.Replace(two, "blue", "green", 1))), WrongRecord)
	check(t, poll, 200, string(batch(one, strings.Replace(two, b.Key, "", 1))), WrongRecord)
	check(t, poll, 200, string(batch()), Found)
	if got := poll.Read(200, batch(two, one)); got.Outcome != Found || len(got.Tickets) != 2 {
		t.Fatal(got)
	}
}

func TestStrictReply(t *testing.T) {
	get, _ := LookupRequest(base, a)
	for _, body := range []string{one + " garbage", one + one, strings.Replace(one, "red", "red\",\"id\":\"red", 1),
		strings.Replace(one, "red", strings.Repeat("x", 129), 1), strings.Replace(one, "Fresh", strings.Repeat("山", 257), 1),
		strings.Replace(one, "updatedAt", "extra", 1), strings.Replace(one, "2030", "never", 1),
		strings.Replace(one, "statusLabel", "StatusLabel", 1), strings.Replace(one, "Fresh", "\xff", 1)} {
		check(t, get, 200, body, Unclear)
	}
	poll, _ := StatusRequest(base, []Reference{a})
	for _, body := range []string{`{}`, `{"tickets":null}`, `{"tickets":[],"tickets":[]}`, string(batch(one, one)) + "!"} {
		check(t, poll, 200, body, Unclear)
	}
}

func TestStatusAndLink(t *testing.T) {
	get, _ := LookupRequest(base, a)
	for _, s := range []State{New, Done, InProgress, OnHold, Cancelled, Other} {
		if got := get.Read(200, []byte(strings.Replace(one, "NEW", string(s), 1))); got.Outcome != Found || got.Tickets[0].Status != s {
			t.Fatal(got)
		}
	}
	for _, link := range []string{"http://desk.invalid", "https://else.invalid", "https://desk.invalid:444", "https://toy@desk.invalid", "/view"} {
		body := strings.NewReplacer("NEW", "UNLISTED", "https://desk.invalid/view", link).Replace(one)
		got := get.Read(200, []byte(body))
		if got.Outcome != Found || got.Tickets[0].URL != "" || got.Tickets[0].Status != Other || got.Tickets[0].StatusLabel != "Fresh" {
			t.Fatal(got)
		}
	}
}

func FuzzRead(f *testing.F) {
	f.Add(200, []byte(one))
	f.Add(200, batch(one, two))
	f.Add(404, []byte(absent))
	get, _ := LookupRequest(base, a)
	poll, _ := StatusRequest(base, []Reference{a, b})
	f.Fuzz(func(t *testing.T, code int, raw []byte) {
		for _, r := range []Request{get, poll} {
			got := r.Read(code, raw)
			seen := map[string]bool{}
			for _, row := range got.Tickets {
				id, ok := r.expected[row.ExternalKey]
				if got.Outcome != Found || !ok || seen[row.ExternalKey] || row.ID == "" || (id != "" && id != row.ID) {
					t.Fatal("unbound ticket")
				}
				seen[row.ExternalKey] = true
			}
		}
	})
}

// A desk that describes its ticket further than the contract asks stays readable.
func TestExtraMembersAreIgnored(t *testing.T) {
	get, _ := LookupRequest(base, a)
	body := strings.Replace(one, `"updatedAt"`, `"team":{"name":"toy"},"updatedAt"`, 1)
	if got := get.Read(200, []byte(body)); got.Outcome != Found || len(got.Tickets) != 1 || got.Tickets[0].ExternalKey != a.Key {
		t.Fatal(got)
	}
}
