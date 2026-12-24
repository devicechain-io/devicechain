// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/userclient"
	"github.com/devicechain-io/dcctl/bulkchange"
	"github.com/spf13/cobra"
)

// stateCommandClient answers `bulk-change state` and records what it was sent.
func stateCommandClient(t *testing.T, answer func() (any, error)) (query *string, variables *map[string]any, calls *int) {
	t.Helper()
	previous := bulkChangeSession
	t.Cleanup(func() { bulkChangeSession = previous })
	query, variables, calls = new(string), new(map[string]any), new(int)
	bulkChangeSession = func(*cobra.Command) (bulkchange.Client, string, string, error) {
		return bulkCommandClient(func(q string, vars map[string]any) (any, error) {
			*query, *variables = q, vars
			*calls++
			return answer()
		}), "test", "tenant", nil
	}
	return query, variables, calls
}

func TestBulkChangeStateSendsItsFlagsAndPrintsTheSummary(t *testing.T) {
	summary := bulkchange.StateSummary{GroupBy: "CONFIG_SYNC", AsOf: "2027-01-06T12:00:00Z", DeviceCount: 10000,
		Buckets:    []bulkchange.StateBucket{{Value: "IN_SYNC", Count: 4100}, {Value: "PENDING", Count: 2400}},
		OtherCount: 3500, TruncatedBuckets: true}
	query, variables, _ := stateCommandClient(t, func() (any, error) { return map[string]any{"summary": summary}, nil })

	out, err := executeBulkCommand(t, "state", "--snapshot", "snap-1", "--first", "2", "--tenant", "tenant")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(*query, "fleetStateSummary(") {
		t.Fatalf("document: %s", *query)
	}
	target := (*variables)["target"].(map[string]any)
	if target["snapshotToken"] != "snap-1" || len(target) != 1 || (*variables)["groupBy"] != "CONFIG_SYNC" || (*variables)["first"] != 2 {
		t.Fatalf("variables: %v", *variables)
	}
	for _, line := range []string{"groupBy: CONFIG_SYNC", "devices: 10000", "IN_SYNC         4100", "PENDING         2400", "(other values)  3500"} {
		if !strings.Contains(out, line) {
			t.Errorf("table lacks %q:\n%s", line, out)
		}
	}

	out, err = executeBulkCommand(t, "state", "--group", "fleet", "--group-version", "3", "--by", "device-type", "-o", "json", "--tenant", "tenant")
	if err != nil {
		t.Fatal(err)
	}
	target = (*variables)["target"].(map[string]any)
	if target["groupToken"] != "fleet" || target["groupVersion"] != 3 || (*variables)["groupBy"] != "DEVICE_TYPE" || (*variables)["first"] != 50 {
		t.Fatalf("variables: %v", *variables)
	}
	var decoded bulkchange.StateSummary
	if err := json.Unmarshal([]byte(out), &decoded); err != nil || decoded.OtherCount != 3500 || !decoded.TruncatedBuckets || decoded.DeviceCount != 10000 {
		t.Fatalf("json: %s %v", out, err)
	}
}

func TestBulkChangeStateRejectsInvalidInputBeforeAuthentication(t *testing.T) {
	_, _, calls := stateCommandClient(t, func() (any, error) { return nil, nil })
	sessions := 0
	inner := bulkChangeSession
	bulkChangeSession = func(c *cobra.Command) (bulkchange.Client, string, string, error) {
		sessions++
		return inner(c)
	}
	for name, args := range map[string][]string{
		"no source":           {"state"},
		"two sources":         {"state", "--snapshot", "s", "--group", "g"},
		"version on snapshot": {"state", "--snapshot", "s", "--group-version", "1"},
		"version zero":        {"state", "--group", "g", "--group-version", "0"},
		"unknown dimension":   {"state", "--group", "g", "--by", "firmware"},
		"first zero":          {"state", "--group", "g", "--first", "0"},
		"first too large":     {"state", "--group", "g", "--first", "201"},
		"csv":                 {"state", "--group", "g", "-o", "csv"},
		"a token argument":    {"state", "change-1", "--group", "g"},
	} {
		if out, err := executeBulkCommand(t, args...); err == nil {
			t.Errorf("%s: accepted: %s", name, out)
		}
	}
	if sessions != 0 || *calls != 0 {
		t.Fatalf("invalid input reached authentication: sessions=%d calls=%d", sessions, *calls)
	}
}

// A refusal exits non-zero and says the server's code first.
func TestBulkChangeStateReportsARefusalByItsCode(t *testing.T) {
	stateCommandClient(t, func() (any, error) {
		return nil, &userclient.GraphQLError{URL: "test", Messages: []string{`no live target snapshot has token "gone"`}, Codes: []string{"SNAPSHOT_NOT_FOUND"}}
	})
	out, err := executeBulkCommand(t, "state", "--snapshot", "gone", "--tenant", "tenant")
	if err == nil || !strings.HasPrefix(err.Error(), "SNAPSHOT_NOT_FOUND: ") || exitCode(err) != 1 {
		t.Fatalf("err=%v out=%s", err, out)
	}
}
