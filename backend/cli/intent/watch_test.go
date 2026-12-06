// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/userclient"
	"github.com/stretchr/testify/require"
)

type watchTestClient struct {
	probes  int
	queries []string
	query   func(string, any) error
}

func (c *watchTestClient) Probe(context.Context, string, string, map[string]any) (Support, error) {
	c.probes++
	return Supported, nil
}

func (c *watchTestClient) Query(_ context.Context, _, _ string, vars map[string]any, out any) error {
	after, _ := vars["after"].(string)
	c.queries = append(c.queries, after)
	return c.query(after, out)
}

func TestWatchStopsOnExpiredCursor(t *testing.T) {
	expired := &userclient.GraphQLError{Messages: []string{"expired"}, Codes: []string{"CURSOR_EXPIRED"}}
	client := &watchTestClient{query: func(string, any) error { return expired }}
	api := &API{Client: client}
	err := api.watch(t.Context(), "intent", "saved", func(record WatchRecord) error {
		t.Errorf("unexpected record after expiry: %+v", record)
		return nil
	}, io.Discard, func(context.Context, time.Duration) error { return errors.New("unexpected wait") }, noWatchJitter)
	require.ErrorContains(t, err, "CURSOR_EXPIRED")
	require.Equal(t, []string{"saved"}, client.queries)
}

func TestWatchDoesNotAdvancePastFailedOutput(t *testing.T) {
	outputErr := errors.New("stdout failed")
	client := &watchTestClient{query: func(_ string, out any) error {
		out.(*watchResponse).Page = &WatchPage{
			Edges:      []WatchEdge{{Cursor: "written", Event: WatchEvent{ID: "1"}}, {Cursor: "unwritten", Event: WatchEvent{ID: "2"}}},
			NextCursor: "page",
		}
		return nil
	}}
	api := &API{Client: client}
	cursor := "saved"
	_, err := api.pollWatch(t.Context(), "intent", &cursor, func(record WatchRecord) error {
		if record.Event != nil && record.Event.ID == "2" {
			return outputErr
		}
		return nil
	})
	require.ErrorIs(t, err, outputErr)
	require.Equal(t, "written", cursor, "the checkpoint must cover only successfully written output")
}

func TestWatchKeepsCursorOnOldPodAndCapsBackoff(t *testing.T) {
	old := &userclient.GraphQLError{Messages: []string{`Cannot query field "intentEvents" on type "Query".`}}
	queries := 0
	client := &watchTestClient{query: func(_ string, out any) error {
		queries++
		if queries == 1 || queries > 7 {
			out.(*watchResponse).Page = &WatchPage{NextCursor: "renewed"}
			return nil
		}
		return old
	}}
	api := &API{Client: client}
	var waits []time.Duration
	stop := errors.New("stop")
	err := api.watch(t.Context(), "intent", "saved", func(WatchRecord) error { return nil }, io.Discard,
		func(_ context.Context, delay time.Duration) error {
			waits = append(waits, delay)
			if len(waits) == 13 {
				return stop
			}
			return nil
		}, noWatchJitter)
	require.ErrorIs(t, err, stop)
	require.Equal(t, 30*time.Second, waits[6], "rolling errors must use the failure backoff")
	require.Equal(t, 15*time.Second, waits[12], "idle polling must have its own lower cap")
	require.Equal(t, "saved", client.queries[0])
	for _, sent := range client.queries[1:] {
		require.Equal(t, "renewed", sent, "an old pod cannot replace the checkpoint")
	}
}

func TestWatchHonorsRetryAfterAndKeepsCursor(t *testing.T) {
	schema, err := os.ReadFile("../../services/automation/graphql/schema.graphql")
	require.NoError(t, err)
	const cursor = "saved"
	var polls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			_ = json.NewEncoder(w).Encode(map[string]any{"format": 1, "schema": string(schema)})
			return
		}
		var body struct {
			Query     string
			Variables struct{ After string }
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		expiry := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
		switch {
		case strings.Contains(body.Query, "login("):
			_, _ = fmt.Fprintf(w, `{"data":{"login":{"identityToken":"fixture-identity","expiresAt":%q}}}`, expiry)
		case strings.Contains(body.Query, "selectTenant("):
			_, _ = fmt.Fprintf(w, `{"data":{"selectTenant":{"accessToken":"fixture-access","expiresAt":%q}}}`, expiry)
		default:
			if body.Variables.After != cursor {
				t.Errorf("poll cursor = %q, want %q", body.Variables.After, cursor)
			}
			if polls.Add(1) == 1 {
				w.Header().Set("Retry-After", "45")
				http.Error(w, "rate limited", http.StatusTooManyRequests)
				return
			}
			_, _ = io.WriteString(w, `{"data":{"intentEvents":{"edges":[],"nextCursor":"renewed"}}}`)
		}
	}))
	defer srv.Close()

	session := userclient.NewTenantSession(srv.Client(), srv.URL, "fixture", "fixture", "tenant")
	api := &API{Client: NewClient(session), Endpoint: srv.URL}
	stop := errors.New("stop")
	var waits []time.Duration
	err = api.watch(t.Context(), "intent", cursor, func(WatchRecord) error { return nil }, io.Discard,
		func(_ context.Context, delay time.Duration) error {
			waits = append(waits, delay)
			if len(waits) == 2 {
				return stop
			}
			return nil
		}, noWatchJitter)
	require.ErrorIs(t, err, stop)
	require.EqualValues(t, 2, polls.Load())
	require.Equal(t, 45*time.Second, waits[0], "Retry-After must override the shorter poll backoff")
}

func noWatchJitter(delay time.Duration) time.Duration { return delay }
