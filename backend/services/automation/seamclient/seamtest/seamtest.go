// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package seamtest stands in for device-management's intent observation seam, and for the mint
// in front of it, over real HTTP, so a test drives the production client end to end. It builds no
// client: each test builds its own svcclient client against these servers.
package seamtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
)

// Secret is the shared service secret MintServer accepts.
const Secret = "seamtest-shared-secret"

// MintServer is user-management's shared-secret mint: it answers any subject a long-lived token.
// It is a fixture, not a caller, so it checks the secret and not the path.
func MintServer(t testing.TB) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(auth.ServiceSecretHeader) != Secret {
			http.Error(w, "refused", http.StatusUnauthorized)
			return
		}
		var req auth.ServiceTokenRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		_ = json.NewEncoder(w).Encode(auth.ServiceTokenResponse{Token: "seamtest-" + req.Subject, ExpiresAt: 1 << 40})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// Request is one GraphQL request the fake received.
type Request struct {
	Query     string
	Variables map[string]any
	Tenant    string
	// Authorization is the request's Authorization header, as sent.
	Authorization string
}

// Field is the top-level field the request selects: configurationKeyStateDigest or
// groupTargetsIntersect.
func (r Request) Field() string {
	for _, f := range []string{"configurationKeyStateDigest", "groupTargetsIntersect"} {
		if strings.Contains(r.Query, f+"(") {
			return f
		}
	}
	return ""
}

// Reply is one scripted answer: an HTTP status and a raw body.
type Reply struct {
	Status int
	Body   string
}

// Responder answers one request.
type Responder func(Request) Reply

// DeviceManagement is the fake seam. Respond decides each answer; it may be replaced between calls.
type DeviceManagement struct {
	*httptest.Server
	mu       sync.Mutex
	requests []Request
	respond  Responder
}

// NewDeviceManagement starts the fake, answering with respond.
func NewDeviceManagement(t testing.TB, respond Responder) *DeviceManagement {
	t.Helper()
	d := &DeviceManagement{respond: respond}
	d.Server = httptest.NewServer(http.HandlerFunc(d.serve))
	t.Cleanup(d.Close)
	return d
}

func (d *DeviceManagement) serve(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	req := Request{Query: body.Query, Variables: body.Variables, Tenant: r.Header.Get(auth.ServiceTenantHeader),
		Authorization: r.Header.Get("Authorization")}
	d.mu.Lock()
	d.requests = append(d.requests, req)
	respond := d.respond
	d.mu.Unlock()
	rep := respond(req)
	if rep.Status == 0 {
		rep.Status = http.StatusOK
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(rep.Status)
	_, _ = w.Write([]byte(rep.Body))
}

// Respond replaces the responder.
func (d *DeviceManagement) Respond(r Responder) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.respond = r
}

// Requests is every request received so far.
func (d *DeviceManagement) Requests() []Request {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]Request(nil), d.requests...)
}

// Data is a 200 answering field with value, a JSON fragment.
func Data(field, value string) Reply {
	return Reply{Body: fmt.Sprintf(`{"data":{%q:%s}}`, field, value)}
}

// Errors is a 200 carrying GraphQL errors and no data; code may be empty.
func Errors(code string, messages ...string) Reply {
	var errs []string
	for _, m := range messages {
		e := fmt.Sprintf(`{"message":%q`, m)
		if code != "" {
			e += fmt.Sprintf(`,"extensions":{"code":%q}`, code)
		}
		errs = append(errs, e+"}")
	}
	return Reply{Body: `{"errors":[` + strings.Join(errs, ",") + `]}`}
}

// Accepted is a digest answer for version with n members, all declaring the key LONG.
func Accepted(version, n int64) Reply {
	decl := "[]"
	if n > 0 {
		decl = fmt.Sprintf(`[{"declaredValueType":"LONG","count":%d}]`, n)
	}
	return Data("configurationKeyStateDigest", fmt.Sprintf(`{"rejected":false,"code":null,"reason":null,`+
		`"resolvedVersion":%d,"memberCount":%d,"digest":"sha256:%064d","declarations":%s,"presentCount":0,"oversizeCount":0}`,
		version, n, 0, decl))
}

// Intersects is an intersection answer.
func Intersects(v bool) Reply {
	return Data("groupTargetsIntersect", fmt.Sprintf(`{"rejected":false,"code":null,"reason":null,"intersects":%t}`, v))
}

// OldPod is what a device-management of v1.10, which serves no seam, answers the digest document
// with: graphql-go's validation errors, with no code and no data, under a 200. Captured by
// validating the registered document against the v1.10.1 schema.
func OldPod(field string) Reply {
	return Errors("", `Unknown type "IntentSeamTargetInput".`,
		fmt.Sprintf(`Cannot query field %q on type "Query".`, field))
}
