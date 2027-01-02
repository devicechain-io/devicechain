// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package ticket

import (
	"encoding/json/v2"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/devicechain-io/dc-microservice/httpsink"
)

const MaxBatch = 50

var (
	errRequest = errors.New("ticket: invalid request")
	safeKey    = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,44}$`)
)

func CreateRequest(base string, ref Reference, in Create) (Request, error) {
	r, err := request(base, []Reference{ref}, false)
	if err != nil || !text(in.Title, 160) || !text(in.Description, 4096) || !text(in.Severity, 16) ||
		!text(in.Alarm.Token, 128) || !text(in.Alarm.Key, 256) || in.Alarm.RaisedAt.IsZero() ||
		!text(in.Device.Token, 128) || !text(in.Device.Name, 256) || !text(in.Link, 2048) {
		return Request{}, errRequest
	}
	r.Method = http.MethodPut
	r.Body, err = json.Marshal(in)
	if err != nil {
		return Request{}, errRequest
	}
	return r, nil
}

func LookupRequest(base string, ref Reference) (Request, error) {
	return request(base, []Reference{ref}, false)
}

func StatusRequest(base string, refs []Reference) (Request, error) {
	return request(base, refs, true)
}

func request(base string, refs []Reference, batch bool) (Request, error) {
	u, err := httpsink.ValidateURL(base)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || strings.ContainsAny(base, "?#") ||
		len(refs) == 0 || len(refs) > MaxBatch {
		return Request{}, errRequest
	}
	r := Request{Method: http.MethodGet, URL: strings.TrimRight(base, "/") + "/v1/tickets",
		origin: origin(u), expected: make(map[string]string), batch: batch}
	var keys []string
	for _, ref := range refs {
		_, duplicate := r.expected[ref.Key]
		if duplicate || !safeKey.MatchString(ref.Key) || !text(ref.ID, 128) {
			return Request{}, errRequest
		}
		r.expected[ref.Key] = ref.ID
		keys = append(keys, ref.Key)
	}
	if batch {
		r.URL += "?keys=" + strings.Join(keys, ",")
	} else {
		r.URL += "/" + keys[0]
	}
	return r, nil
}

func origin(u *url.URL) string {
	return strings.TrimSuffix(strings.ToLower(u.Host), ":443")
}

func text(s string, limit int) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= limit && !strings.ContainsRune(s, 0)
}

// Pointers distinguish required (possibly empty) strings from missing or null.
type record struct {
	Key       string    `json:"externalKey"`
	ID        string    `json:"id"`
	Number    string    `json:"number"`
	URL       *string   `json:"url"`
	Status    State     `json:"status"`
	Label     *string   `json:"statusLabel"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Read never exposes a decoder error or a partial batch. Only a positive
// lookup protocol response can establish absence, even after a lost create.
// A desk may add members to a ticket: they are ignored.
func (r Request) Read(code int, body []byte) Result {
	if len(r.expected) == 0 {
		return Result{}
	}
	switch code {
	case 400, 401, 403, 422:
		return Result{Outcome: Refused}
	case 404:
		var miss struct {
			Error string `json:"error"`
		}
		if r.Method == http.MethodGet && !r.batch && json.Unmarshal(body, &miss, json.RejectUnknownMembers(true)) == nil && miss.Error == "ticket_not_found" {
			return Result{Outcome: SurelyAbsent}
		}
		return Result{}
	case 201:
		if r.Method != http.MethodPut {
			return Result{}
		}
	case 200:
	default:
		return Result{}
	}

	var reply struct {
		Tickets []record `json:"tickets"`
	}
	if r.batch {
		if json.Unmarshal(body, &reply) != nil || reply.Tickets == nil {
			return Result{}
		}
	} else {
		var one record
		if json.Unmarshal(body, &one) != nil {
			return Result{}
		}
		reply.Tickets = []record{one}
	}

	seen := make(map[string]bool)
	for _, rec := range reply.Tickets {
		id, asked := r.expected[rec.Key]
		if !asked || seen[rec.Key] || strings.TrimSpace(rec.ID) == "" || (id != "" && rec.ID != id) {
			return Result{Outcome: WrongRecord}
		}
		seen[rec.Key] = true
	}
	result := Result{Outcome: Found}
	for _, rec := range reply.Tickets {
		if !text(rec.ID, 128) || !text(rec.Number, 128) || strings.TrimSpace(rec.Number) == "" ||
			!text(string(rec.Status), 64) || strings.TrimSpace(string(rec.Status)) == "" ||
			rec.Label == nil || !text(*rec.Label, 256) || rec.URL == nil || !text(*rec.URL, 2048) || rec.UpdatedAt.IsZero() {
			return Result{}
		}
		switch rec.Status {
		case New, InProgress, OnHold, Done, Cancelled, Other:
		default:
			rec.Status = Other
		}
		t := Ticket{rec.Key, rec.ID, rec.Number, "", rec.Status, *rec.Label, rec.UpdatedAt}
		if u, err := httpsink.ValidateURL(*rec.URL); err == nil && u.Scheme == "https" && origin(u) == r.origin {
			t.URL = *rec.URL
		}
		result.Tickets = append(result.Tickets, t)
	}
	return result
}
