// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/userclient"
	graphql "github.com/graph-gophers/graphql-go"
)

type fakeClient struct {
	supports        []Support
	probeErr        error
	queryErr        error
	probes, queries int
	query           func(string, map[string]any) any
}

func (f *fakeClient) Probe(context.Context, string, string, map[string]any) (Support, error) {
	f.probes++
	if len(f.supports) == 0 {
		return Supported, f.probeErr
	}
	return f.supports[(f.probes-1)%len(f.supports)], f.probeErr
}
func (f *fakeClient) Query(_ context.Context, _ string, doc string, vars map[string]any, out any) error {
	f.queries++
	if f.queryErr != nil {
		return f.queryErr
	}
	value := any(map[string]any{"intent": Intent{Token: "chosen"}})
	if f.query != nil {
		value = f.query(doc, vars)
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func TestSupportAndRefusals(t *testing.T) {
	for _, tc := range []struct {
		name string
		f    fakeClient
		want string
	}{
		{"route", fakeClient{supports: []Support{RouteAbsent}}, "this instance does not serve intents (automation route absent)"},
		{"field", fakeClient{supports: []Support{FieldAbsent}}, "this instance does not serve intents (intent field absent)"},
		{"alternating", fakeClient{supports: []Support{FieldAbsent, Supported}}, "still upgrading; retry"},
		{"unknown", fakeClient{probeErr: errors.New("connection closed")}, "still upgrading; retry"},
		{"cannot query", fakeClient{queryErr: &userclient.GraphQLError{Messages: []string{"Cannot query field intent"}}}, "still upgrading; retry"},
		{"route after positive", fakeClient{queryErr: &userclient.StatusError{URL: "automation", StatusCode: 404}}, "still upgrading; retry"},
		{"scoped", fakeClient{queryErr: &userclient.GraphQLError{Messages: []string{"SCOPED_MEMBER_REFUSED: tenant-wide authority required"}}}, "SCOPED_MEMBER_REFUSED: tenant-wide authority required"},
		{"extension code", fakeClient{queryErr: &userclient.GraphQLError{Messages: []string{"tenant-wide authority required"}, Codes: []string{"SCOPED_MEMBER_REFUSED"}}}, "SCOPED_MEMBER_REFUSED"},
		{"issuer extension code", fakeClient{probeErr: &userclient.GraphQLError{Messages: []string{"sign-in refused"}, Codes: []string{"FORBIDDEN"}}}, "FORBIDDEN"},
		{"503", fakeClient{probeErr: &userclient.StatusError{URL: "issuer", StatusCode: 503, Body: "area mint unconfigured"}}, "returned 503: area mint unconfigured"},
		{"403", fakeClient{queryErr: &userclient.StatusError{URL: "issuer", StatusCode: 403, Body: "OVER_CEILING"}}, "returned 403: OVER_CEILING"},
		{"issuer 404", fakeClient{queryErr: &userclient.StatusError{URL: "issuer", StatusCode: 404, Body: "issuer failure"}}, "returned 404: issuer failure"},
		{"real missing", fakeClient{queryErr: &userclient.GraphQLError{Messages: []string{"NOT_FOUND"}}}, "NOT_FOUND"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &API{Client: &tc.f, Endpoint: "automation"}
			_, err := a.Get(t.Context(), "chosen")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
			if tc.name == "503" && err != tc.f.probeErr || tc.name == "403" && err != tc.f.queryErr {
				t.Fatal("HTTP refusal was rewritten")
			}
			if (tc.name == "route" || tc.name == "field") && (tc.f.probes != 3 || tc.f.queries != 0 || strings.Contains(err.Error(), "not found")) {
				t.Fatalf("unsafe support decision: %+v / %v", tc.f, err)
			}
		})
	}
}

func TestPositiveEvidenceSurvivesLaterOldPods(t *testing.T) {
	f := &fakeClient{}
	a := &API{Client: f}
	if _, err := a.Get(t.Context(), "chosen"); err != nil {
		t.Fatal(err)
	}
	f.supports = []Support{FieldAbsent}
	for range 2 {
		if _, err := a.Get(t.Context(), "chosen"); err == nil || err.Error() != "still upgrading; retry" {
			t.Fatalf("positive evidence erased: %v", err)
		}
	}
}

func TestWalksEveryPageAndValidatesProductionDocuments(t *testing.T) {
	raw, err := os.ReadFile("../../services/automation/graphql/schema.graphql")
	if err != nil {
		t.Fatal(err)
	}
	schema, err := graphql.ParseSchema(string(raw), nil, graphql.UseStringDescriptions())
	if err != nil {
		t.Fatal(err)
	}
	for _, versions := range []bool{false, true} {
		f := &fakeClient{}
		pages := 0
		f.query = func(doc string, vars map[string]any) any {
			if errs := schema.ValidateWithVariables(doc, vars); len(errs) != 0 {
				t.Fatalf("production document invalid: %v", errs)
			}
			criteria := vars["criteria"].(map[string]any)
			pages++
			if criteria["pageNumber"] != pages || criteria["pageSize"] != pageSize {
				t.Fatalf("wrong page: %v", criteria)
			}
			field := "intents"
			var rows any = []Intent{{Token: fmt.Sprint(pages), Lifecycle: "SHADOW"}}
			if versions {
				field, rows = "intentVersions", []Version{{Version: 4 - pages}}
				if vars["token"] != "chosen" {
					t.Fatal("lost token")
				}
			} else if criteria["lifecycle"] != "SHADOW" {
				t.Fatal("lost lifecycle filter")
			}
			return map[string]any{field: map[string]any{"results": rows, "pagination": map[string]int{"pageStart": pages, "pageEnd": pages, "totalRecords": 3}}}
		}
		a := &API{Client: f}
		if versions {
			rows, err := a.Versions(t.Context(), "chosen")
			if err != nil || len(rows) != 3 || rows[2].Version != 1 {
				t.Fatalf("truncated versions: %v %v", rows, err)
			}
		} else {
			rows, err := a.List(t.Context(), "SHADOW")
			if err != nil || len(rows) != 3 || rows[2].Token != "3" {
				t.Fatalf("truncated intents: %v %v", rows, err)
			}
		}
		if pages != 3 {
			t.Fatalf("walked %d pages", pages)
		}
	}
	f := &fakeClient{query: func(doc string, vars map[string]any) any {
		if errs := schema.ValidateWithVariables(doc, vars); len(errs) > 0 {
			t.Fatal(errs)
		}
		return map[string]any{"intent": Intent{Token: "chosen"}}
	}}
	if _, err := (&API{Client: f}).Get(t.Context(), "chosen"); err != nil {
		t.Fatal(err)
	}
}

func TestPaginationFailsClosed(t *testing.T) {
	for _, body := range []string{
		`{}`, `{"intents":{"results":[]}}`,
		`{"intents":{"results":[],"pagination":{"pageStart":1,"pageEnd":0,"totalRecords":1}}}`,
		`{"intents":{"results":[{}],"pagination":{"pageStart":1,"pageEnd":1,"totalRecords":3}}}`,
	} {
		var value any
		if err := json.Unmarshal([]byte(body), &value); err != nil {
			t.Fatal(err)
		}
		f := &fakeClient{query: func(string, map[string]any) any { return value }}
		rows, err := (&API{Client: f}).List(t.Context(), "")
		if err == nil || rows != nil {
			t.Fatalf("partial success: %v %v", rows, err)
		}
	}
	f := &fakeClient{}
	a := &API{Client: f}
	if _, err := a.List(t.Context(), "invalid"); err == nil {
		t.Fatal("invalid lifecycle accepted")
	}
	if _, err := a.Get(t.Context(), " "); err == nil {
		t.Fatal("empty token accepted")
	}
	if _, err := a.Versions(t.Context(), " "); err == nil {
		t.Fatal("empty versions token accepted")
	}
	if f.probes != 0 || f.queries != 0 {
		t.Fatal("invalid input dispatched")
	}
}
