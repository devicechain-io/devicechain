// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dcctl/internal/apitest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	shadowFrom = "2026-01-01T00:00:00Z"
	shadowTo   = "2026-01-02T00:00:00Z"
	statusJSON = `{"epoch":7,"status":{"state":"BLOCKED","code":"EMPTY_TARGET","evaluatedAt":"2026-01-01T01:02:03Z"}}`
	plansJSON  = `{"results":[{"version":2,"epoch":7,"shadow":true,"evaluatedAt":"2026-01-01T01:02:03Z","targetRejectedCode":null,"ceilingExceeded":false,"memberCount":9,"inSyncCount":4,"driftedCount":3,"keyUndeclaredCount":1,"declaredTypeMismatchCount":1,"plannedLines":2,"joinedCount":5,"leftCount":0,"backlogReconciles":2,"bulkChangeReady":true}],"pagination":{"pageStart":8,"pageEnd":8,"totalRecords":8}}`
	reportJSON = `{"from":"2026-01-01T00:00:00Z","to":"2026-01-02T00:00:00Z","plansRecorded":9,"wouldBeBulkChanges":3,"wouldBeLines":14,"refusals":[{"code":"EMPTY_TARGET","count":2},{"code":"NOT_ACTIVATED","count":1}],"statusTimes":[{"state":"BLOCKED","code":"EMPTY_TARGET","seconds":3600.5},{"state":"CONVERGING","code":null,"seconds":82798.5},{"state":null,"code":null,"seconds":1}],"ownerStandingChanges":[{"code":"OWNER_NOT_QUALIFIED","count":4}],"shadowDwellSeconds":90001.25}`
	countBasis = "Counts are from the desired record, not from device reports."
)

const reportCountBasis = "Counted from the desired record: the configuration DeviceChain holds for each device, not what the device has reported."

func runIntentShadow(t *testing.T, areaOff bool, respond func(string, map[string]any) string, args ...string) (string, error) {
	t.Helper()
	var operations atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/automation/graphql" {
			assert.Equal(t, "Bearer tenant-access", r.Header.Get("Authorization"))
			if areaOff {
				assert.Equal(t, http.MethodOptions, r.Method)
				w.WriteHeader(http.StatusNotFound)
				return
			}
		}
		if apitest.ServeCapabilities(t, w, r) {
			return
		}
		var body struct {
			Query     string
			Variables map[string]any
		}
		if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&body)) {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		expiry := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
		switch {
		case strings.Contains(body.Query, "login("):
			assert.Equal(t, "/api/user-management/graphql", r.URL.Path)
			fmt.Fprintf(w, `{"data":{"login":{"identityToken":"identity","expiresAt":%q,"memberships":[{"tenant":"acme"}]}}}`, expiry)
		case strings.Contains(body.Query, "selectTenant("):
			assert.Equal(t, "/api/user-management/graphql", r.URL.Path)
			fmt.Fprintf(w, `{"data":{"selectTenant":{"accessToken":"tenant-access","expiresAt":%q}}}`, expiry)
		default:
			operations.Add(1)
			assert.Equal(t, "/api/automation/graphql", r.URL.Path)
			assert.True(t, strings.HasPrefix(body.Query, "query "), "%s", body.Query)
			fmt.Fprint(w, respond(body.Query, body.Variables))
		}
	}))
	defer srv.Close()
	out, err := executeIntent(t, append(args, "--server", strings.TrimPrefix(srv.URL, "http://"),
		"--tenant", "acme", "--email", "ops@example.com", "--password", "pw")...)
	if areaOff {
		assert.Zero(t, operations.Load())
	} else {
		assert.Equal(t, int32(1), operations.Load())
	}
	return out, err
}

func TestIntentShadowReads(t *testing.T) {
	for _, tc := range []struct {
		name     string
		field    string
		response string
		wantJSON string
		flags    []string
		vars     map[string]any
		table    []string
	}{
		{
			name: "status", field: "intent", response: statusJSON, wantJSON: statusJSON,
			vars:  map[string]any{"token": "lamps"},
			table: []string{"state: BLOCKED\n", "code: EMPTY_TARGET\n", "evaluatedAt: 2026-01-01T01:02:03Z\n", "epoch: 7\n"},
		},
		{
			name: "plans", field: "intentPlans", response: plansJSON,
			wantJSON: strings.TrimSuffix(plansJSON, "}") + `,"countBasis":"desired-record"}`,
			flags:    []string{"--page-number", "2", "--page-size", "7"},
			vars:     map[string]any{"token": "lamps", "criteria": map[string]any{"pageNumber": float64(2), "pageSize": float64(7)}},
			table:    []string{"version\tepoch\t", "2\t7\t", "2026-01-01T01:02:03Z", "pageStart: 8\npageEnd: 8\ntotalRecords: 8\n", countBasis},
		},
		{
			name: "shadow-report", field: "intentShadowReport", response: reportJSON,
			wantJSON: strings.TrimSuffix(reportJSON, "}") + `,"countBasis":"desired-record"}`,
			flags:    []string{"--from", shadowFrom, "--to", shadowTo},
			vars:     map[string]any{"token": "lamps", "from": shadowFrom, "to": shadowTo},

			table: []string{"from: " + shadowFrom, "to: " + shadowTo, "plansRecorded: 9", "wouldBeBulkChanges: 3",
				"wouldBeLines: 14", "Entries into BLOCKED by code", "EMPTY_TARGET\t2\nNOT_ACTIVATED\t1", "Time in each status",
				"BLOCKED\tEMPTY_TARGET\t3600.5", "CONVERGING\t-\t82798.5", "no status\t-\t1",
				"Owner-standing changes", "OWNER_NOT_QUALIFIED\t4", "shadowDwellSeconds: 90001.25", reportCountBasis},
		},
	} {
		for _, format := range []string{"table", "json"} {
			t.Run(tc.name+"/"+format, func(t *testing.T) {
				args := append([]string{tc.name, "lamps", "-o", format}, tc.flags...)
				out, err := runIntentShadow(t, false, func(doc string, vars map[string]any) string {
					assert.Contains(t, doc, tc.field+"(")
					assert.Equal(t, tc.vars, vars)
					return fmt.Sprintf(`{"data":{%q:%s}}`, tc.field, tc.response)
				}, args...)
				require.NoError(t, err)
				if format == "json" {
					require.JSONEq(t, tc.wantJSON, out)
					return
				}
				for _, fragment := range tc.table {
					assert.Contains(t, out, fragment)
				}
			})
		}
		t.Run(tc.name+"/area disabled", func(t *testing.T) {
			args := append([]string{tc.name, "lamps"}, tc.flags...)
			out, err := runIntentShadow(t, true, nil, args...)
			require.ErrorContains(t, err, "this instance does not serve intents (automation route absent)")
			require.Empty(t, out)
		})
	}
}

func TestIntentStatusAbsent(t *testing.T) {
	for _, response := range []string{`{"epoch":8,"status":null}`, `{"epoch":8}`} {
		for _, format := range []string{"table", "json"} {
			out, err := runIntentShadow(t, false, func(string, map[string]any) string {
				return `{"data":{"intent":` + response + `}}`
			}, "status", "lamps", "-o", format)
			require.NoError(t, err)
			if format == "json" {
				require.JSONEq(t, `{"epoch":8,"status":null}`, out)
			} else {
				require.Equal(t, "no status\n", out)
			}
		}
	}
}

func TestIntentShadowReportOpenEndAndRefusals(t *testing.T) {
	out, err := runIntentShadow(t, false, func(doc string, vars map[string]any) string {
		assert.Contains(t, doc, "intentShadowReport(")
		assert.Equal(t, map[string]any{"token": "lamps", "from": shadowFrom}, vars)
		return `{"data":{"intentShadowReport":{"from":"2026-01-01T00:00:00Z","to":"2026-01-02T00:00:00Z","plansRecorded":0,"wouldBeBulkChanges":0,"wouldBeLines":0,"refusals":[],"statusTimes":[],"ownerStandingChanges":[],"shadowDwellSeconds":null}}}`
	}, "shadow-report", "lamps", "--from", shadowFrom)
	require.NoError(t, err)
	assert.Contains(t, out, "to: "+shadowTo)
	assert.Contains(t, out, "shadowDwellSeconds: -")

	for _, tc := range []struct{ code, from, to, want string }{
		{"INVALID_WINDOW", "yesterday", shadowTo, "Use RFC 3339 timestamps and set --from before now and --to after --from"},
		{"WINDOW_TOO_LARGE", shadowFrom, shadowTo, "Choose a shorter window with --from and --to"},
		{"NOT_FOUND", shadowFrom, shadowTo, "NOT_FOUND: "},
	} {
		t.Run(tc.code, func(t *testing.T) {
			out, err := runIntentShadow(t, false, func(_ string, vars map[string]any) string {
				assert.Equal(t, map[string]any{"token": "lamps", "from": tc.from, "to": tc.to}, vars)
				return fmt.Sprintf(`{"errors":[{"message":"server detail","extensions":{"code":%q}}]}`, tc.code)
			}, "shadow-report", "lamps", "--from", tc.from, "--to", tc.to)
			require.ErrorContains(t, err, tc.want)
			require.ErrorContains(t, err, tc.code)
			require.NotContains(t, err.Error(), "server detail")
			require.Empty(t, out)
		})
	}
}
