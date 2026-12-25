// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package commandpull

import (
	"context"
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-event-sources/processor"
	"github.com/devicechain-io/dc-microservice/graphql/schemaplane"
	graphql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
)

const documentResponse = `{"pullCommands":[],"acknowledgeCommandDelivery":"ACCEPTED","respondToPulledCommand":"ACCEPTED"}`

// The target SDL is outside this module; Go's test cache does not track it.
// Run these contract tests with -count=1.
type documentCall struct {
	target string
	tenant string
	query  string
	vars   map[string]any
}
type documentRecorder struct {
	calls     []documentCall
	responses map[string]string
}

func (r *documentRecorder) Query(_ context.Context, target, tenant, query string, vars map[string]any, out any) error {
	// Serialize just as svcclient does: pointers and input objects become wire values.
	body, err := json.Marshal(vars)
	if err != nil {
		return err
	}
	var wire map[string]any
	if err = json.Unmarshal(body, &wire); err != nil {
		return err
	}
	r.calls = append(r.calls, documentCall{target, tenant, query, wire})
	if r.responses != nil {
		return json.Unmarshal([]byte(r.responses[tenant]), out)
	}
	return json.Unmarshal([]byte(documentResponse), out)
}

func TestCommandPullPreservesTenantDeviceAndLimit(t *testing.T) {
	r := &documentRecorder{responses: map[string]string{
		"acme":   `{"pullCommands":[{"token":"c1"}]}`,
		"globex": `{"pullCommands":[{"token":"c2"}]}`,
	}}
	b := New(r, "device-management", "command-delivery")
	for _, tc := range []struct {
		tenant, device, command string
		limit                   int
	}{
		{"acme", "d1", "c1", 3},
		{"globex", "d1", "c2", 7},
		{"globex", "d2", "c2", 1},
	} {
		r.calls = nil
		cmds, err := b.Pull(t.Context(), processor.PullDevice{Token: tc.device, Unit: processor.PullUnit{Tenant: tc.tenant}}, tc.limit)
		require.NoError(t, err)
		require.Equal(t, []documentCall{
			{"command-delivery", tc.tenant, pullMutation, map[string]any{"deviceToken": tc.device, "limit": float64(tc.limit)}},
		}, r.calls)
		require.Equal(t, []processor.PulledCommand{{Token: tc.command}}, cmds)
	}
}

func TestCommandSettlementPreservesTenantAndDevice(t *testing.T) {
	r := &documentRecorder{responses: map[string]string{
		"acme":   `{"acknowledgeCommandDelivery":"RECORDED","respondToPulledCommand":"NOT_ANSWERABLE"}`,
		"globex": `{"acknowledgeCommandDelivery":"NOT_FOUND","respondToPulledCommand":"RECORDED"}`,
	}}
	b := New(r, "device-management", "command-delivery")
	for _, tc := range []struct {
		tenant        string
		ack, response processor.PullAnswer
	}{
		{"acme", processor.AnswerRecorded, processor.AnswerNotAnswered},
		{"globex", processor.AnswerNotFound, processor.AnswerRecorded},
	} {
		r.calls = nil
		device := processor.PullDevice{Token: "d1", Unit: processor.PullUnit{Tenant: tc.tenant}}
		ack, err := b.Ack(t.Context(), device, "c1")
		require.NoError(t, err)
		require.Equal(t, tc.ack, ack)
		response, err := b.Respond(t.Context(), device, "c1", true, nil, nil)
		require.NoError(t, err)
		require.Equal(t, tc.response, response)
		require.Equal(t, []documentCall{
			{"command-delivery", tc.tenant, ackMutation, map[string]any{"deviceToken": "d1", "token": "c1"}},
			{"command-delivery", tc.tenant, respondMutation, map[string]any{
				"deviceToken": "d1", "token": "c1", "success": true, "payload": nil, "error": nil,
			}},
		}, r.calls)
	}
}

func validateDocuments(t *testing.T, calls []documentCall, floors map[string]int) {
	t.Helper()
	for target, floor := range floors {
		t.Run(target, func(t *testing.T) {
			dir := filepath.Join("..", "..", target, "graphql")
			sdl, served, err := schemaplane.SDLAt(dir, schemaplane.MountTenant)
			if err != nil || !served {
				t.Fatalf("target SDL %s: served=%v err=%v", dir, served, err)
			}
			schema, err := graphql.ParseSchema(sdl, nil, graphql.UseFieldResolvers(), graphql.MaxDepth(30), graphql.MaxQueryLength(100000))
			if err != nil {
				t.Fatal(err)
			}
			seen := map[string]bool{}
			var recorded documentCall
			for _, c := range calls {
				if c.target != target {
					continue
				}
				seen[c.query] = true
				recorded = c
				if errs := schema.ValidateWithVariables(c.query, c.vars); len(errs) != 0 {
					t.Errorf("%s: %v", c.query, errs)
				}
			}
			if len(seen) < floor {
				t.Fatalf("recorded %d distinct operations, want at least %d", len(seen), floor)
			}
			// NEGATIVE CONTROL: corrupt a selection in an ACTUALLY recorded document.
			field := regexp.MustCompile(`\{\s*(?:\w+\s*:\s*)?(\w+)`).FindStringSubmatchIndex(recorded.query)
			if field == nil {
				t.Fatal("recorded document has no selection")
			}
			name := recorded.query[field[2]:field[3]] + "Misspelled"
			bad := recorded.query[:field[2]] + name + recorded.query[field[3]:]
			errs := schema.ValidateWithVariables(bad, recorded.vars)
			if len(errs) != 1 || !strings.Contains(errs[0].Message, `Cannot query field "`+name+`"`) || errs[0].Rule != "FieldsOnCorrectTypeRule" {
				t.Fatalf("misspelled selection must fail FieldsOnCorrectTypeRule: %v", errs)
			}
		})
	}
	for _, c := range calls {
		if _, ok := floors[c.target]; !ok {
			t.Errorf("unvalidated target %q", c.target)
		}
	}
}

func TestEveryCrossServiceDocumentValidates(t *testing.T) {
	ctx := context.Background()
	r := &documentRecorder{}

	b := New(r, "device-management", "command-delivery")
	if _, err := b.Authenticate(ctx, "tenant", "credential"); err != nil {
		t.Fatal(err)
	}
	device := processor.PullDevice{Token: "device", Unit: processor.PullUnit{Tenant: "tenant", DeviceID: "17", Generation: "0"}}
	if _, err := b.Pull(ctx, device, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Ack(ctx, device, "command"); err != nil {
		t.Fatal(err)
	}
	payload, failure := "payload", "failure"
	for _, value := range []*string{nil, &payload} {
		if _, err := b.Respond(ctx, device, "command", false, value, &failure); err != nil {
			t.Fatal(err)
		}
	}
	validateDocuments(t, r.calls, map[string]int{"device-management": 1, "command-delivery": 3})
}
