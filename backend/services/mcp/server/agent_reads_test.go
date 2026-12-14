// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	coreauth "github.com/devicechain-io/dc-microservice/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Hold both list requests open together. The same two command tokens exist in
// both tenants, and command-delivery can return their causes in any order.
func TestListCommands_ConcurrentTenantsKeepCallerAndJoinByToken(t *testing.T) {
	iss, validator := mustIssuerValidator(t)
	tenants := []string{"acme", "beta"}
	tokens := make(map[string]string)
	tenantByAuth := make(map[string]string)
	for _, tenant := range tenants {
		tok, err := iss.IssueOAuthAccess(tenant, "a@b.c", []string{"viewer"}, []string{"command:read", "device:read"},
			coreauth.ScopeReadOnly, []string{testResource}, false, "mcp", "j-"+tenant)
		if err != nil {
			t.Fatal(err)
		}
		tokens[tenant] = tok.Token
		tenantByAuth["Bearer "+tok.Token] = tenant
	}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	overlap := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Query string }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		tenant := tenantByAuth[r.Header.Get("Authorization")]
		op := operationName(document{text: req.Query})
		if tenant == "" {
			t.Errorf("%s: missing or unknown caller", op)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch op {
		case "ListCommands":
			// An unbuffered send can complete only when the other list receives it.
			select {
			case overlap <- struct{}{}:
			case <-overlap:
			case <-ctx.Done():
				t.Error("list requests did not overlap")
				return
			}
			fmt.Fprintf(w, `{"data":{"commands":{"results":[{"token":"c1","deviceToken":%q},{"token":"c2","deviceToken":%q}],"pagination":{"totalRecords":2}}}}`, tenant, tenant)
		case "CommandCauses":
			fmt.Fprintf(w, `{"data":{"commandsByToken":[{"token":"c2","cause":{"ruleId":%q}},{"token":"c1","cause":{"ruleId":%q}}]}}`, tenant+"/c2", tenant+"/c1")
		default:
			t.Errorf("unexpected operation %q", op)
		}
	}))
	t.Cleanup(up.Close)
	handler, _ := New(testResource, "https://as.example.com", validator, testClient(up.URL), DefaultLimits())
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)

	type result struct {
		tenant string
		res    *mcp.CallToolResult
		err    error
	}
	results := make(chan result, len(tenants))
	for _, tenant := range tenants {
		cs := connect(t, ts, tokens[tenant])
		go func() {
			res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "list_commands", Arguments: map[string]any{}})
			results <- result{tenant, res, err}
		}()
	}
	for range tenants {
		got := <-results
		mustSucceed(t, got.res, got.err)
		var out ListCommandsOutput
		decodeStructured(t, got.res, &out)
		if out.CauseUnavailable || len(out.Commands) != 2 {
			t.Fatalf("%s: incomplete commands: %+v", got.tenant, out)
		}
		for i, token := range []string{"c1", "c2"} {
			c := out.Commands[i]
			if c.DeviceToken != got.tenant || c.Token != token || c.Cause == nil || c.Cause.RuleID != got.tenant+"/"+token {
				t.Errorf("%s: want %s with its own cause, got command=%+v cause=%+v", got.tenant, token, c, c.Cause)
			}
		}
	}
}

func TestGetProposal_RejectsMissingGraphQLAnswer(t *testing.T) {
	for _, area := range []string{"device-management", "command-delivery"} {
		t.Run(area, func(t *testing.T) {
			req := authedReq("caller")
			req.Extra.TokenInfo.Scopes = []string{coreauth.ScopeActCommands}
			in := GetProposalInput{Area: area, Token: "p1"}
			for _, body := range []string{
				`{}`,
				`{"data":null}`,
				`{"data":{}}`,
				`{"data":{"agentProposal":null}}`,
				`{"data":{"agentProposal":{}}}`,
			} {
				_, url := newRecordingUpstream(t, body)
				res, out, err := NewTools(testClient(url)).GetProposal(t.Context(), req, in)
				if err == nil || res != nil || !reflect.DeepEqual(out, Proposal{}) {
					t.Errorf("response %s: want error and no proposal, got result=%v token=%q err=%v", body, res != nil, out.Token, err)
				}
			}

			_, url := newRecordingUpstream(t, `{"data":{"agentProposal":{"token":"p1","state":"PROPOSED","approvals":[]}}}`)
			res, out, err := NewTools(testClient(url)).GetProposal(t.Context(), req, in)
			if err != nil || res == nil || res.IsError || out.Token != in.Token || out.State != "PROPOSED" {
				t.Fatalf("populated proposal: result=%v proposal=%+v err=%v", res, out, err)
			}
		})
	}
}
