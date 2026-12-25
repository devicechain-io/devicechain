// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
)

type waitRoot struct{}

func (*waitRoot) Waits(ctx context.Context) string {
	return strconv.FormatBool(core.EvidenceWaitFromContext(ctx))
}

// The enqueue-time evidence wait reaches a resolver only from a verified service caller that sent the header;
// a caller that does not send it, or sends another value, is read as before.
func TestServeHTTP_EvidenceWaitHeader(t *testing.T) {
	iss, v := testIssuerValidator(t)
	gate := core.NewReadinessGate()
	gate.MarkReady(v)
	schema := MustParseSchema(`schema { query: Query } type Query { waits: String! }`, &waitRoot{})
	srv := httptest.NewServer(NewHttpHandler(schema, map[ContextKey]interface{}{}, gate))
	defer srv.Close()
	svc, err := iss.IssueService("command-delivery", []string{string(auth.DeviceRead)}, "jti-svc")
	if err != nil {
		t.Fatal(err)
	}
	access, err := iss.IssueAccess("tenant-a", "alice", nil, []string{string(auth.DeviceRead)}, "jti-acc")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, token, header string
		want                string
	}{
		{"service, asked", svc.Token, core.EvidenceWaitEnqueue, "true"},
		{"service, not asked", svc.Token, "", "false"},
		{"service, another value", svc.Token, "always", "false"},
		{"member, asked", access.Token, core.EvidenceWaitEnqueue, "false"},
	} {
		body, _ := json.Marshal(map[string]string{"query": "query{waits}"})
		req, _ := http.NewRequest(http.MethodPost, srv.URL, bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tc.token)
		req.Header.Set(auth.ServiceTenantHeader, "tenant-a")
		if tc.header != "" {
			req.Header.Set(core.EvidenceWaitHeader, tc.header)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		var out struct {
			Data struct{ Waits string } `json:"data"`
		}
		if err := json.Unmarshal(raw, &out); err != nil || out.Data.Waits != tc.want {
			t.Fatalf("%s: got %s (%v), want %s", tc.name, raw, err, tc.want)
		}
	}
}
