// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/graphql/schemaplane"
)

func TestParseWhen(t *testing.T) {
	timeNow = func() time.Time { return time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC) }
	defer func() { timeNow = time.Now }()

	got, err := parseWhen("since", "6h")
	if err != nil || !got.Equal(time.Date(2026, 11, 3, 6, 0, 0, 0, time.UTC)) {
		t.Fatalf("6h -> %v, %v", got, err)
	}
	got, err = parseWhen("since", "2026-09-04T00:00:00Z")
	if err != nil || !got.Equal(time.Date(2026, 9, 4, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("rfc3339 -> %v, %v", got, err)
	}
	for _, bad := range []string{"yesterday", "-1h", "2026-09-04"} {
		if _, err := parseWhen("since", bad); err == nil {
			t.Fatalf("%q was accepted", bad)
		}
	}
}

// The command is registered under `events failed`, and its input is refused before any
// network call when it is wrong. Each case fails before the session is built.
func TestEventsFailedRefusesBadInput(t *testing.T) {
	reset := func() {
		evTenant, evEmail, evPassword = "acme", "a@b.c", "pw"
		evReason, evDevice, evSince, evUntil = "", "", "", ""
		evLimit, evSummary, evOutput = 100, false, "table"
		for _, n := range []string{"reason", "device", "until", "limit"} {
			if f := eventsFailedCmd.Flags().Lookup(n); f != nil {
				f.Changed = false
			}
		}
	}
	defer reset()
	cases := map[string]struct {
		mutate func()
		want   string
	}{
		"no tenant":  {func() { evTenant = "" }, "--tenant is required"},
		"no email":   {func() { evEmail = "" }, "--email and --password"},
		"bad format": {func() { evOutput = "yaml" }, "--output must be"},
		"bad limit":  {func() { evLimit = 0 }, "--limit must be"},
		"bad reason": {func() { evReason = "nope" }, "--reason"},
		"bad since":  {func() { evSince = "soon" }, "--since"},
		"bad until":  {func() { evUntil = "later" }, "--until"},
		"empty window": {func() {
			evSince, evUntil = "2026-11-02T00:00:00Z", "2026-11-01T00:00:00Z"
		}, "is later than --until"},
		"summary with a list filter": {func() {
			evSummary = true
			eventsFailedCmd.Flags().Lookup("device").Changed = true
		}, "does not apply to --summary"},
	}
	for name, c := range cases {
		reset()
		c.mutate()
		err := runEventsFailed(eventsFailedCmd, nil)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: err = %v, want containing %q", name, err, c.want)
		}
	}
}

func TestEventsFailedIsRegistered(t *testing.T) {
	c, _, err := rootCmd.Find([]string{"events", "failed"})
	if err != nil || c != eventsFailedCmd {
		t.Fatalf("events failed not found: %v", err)
	}
}

func TestEventsFailedReplayHelp(t *testing.T) {
	cmd, _, err := rootCmd.Find([]string{"events", "failed", "replay"})
	if err != nil || cmd.Name() != "replay" {
		t.Fatalf("events failed replay not found: %v", err)
	}
	if !strings.Contains(cmd.Short, "(Preview)") ||
		!strings.Contains(cmd.Long, "--failed-event-replay") {
		t.Errorf("replay help must say how it is switched on: %q / %q", cmd.Short, cmd.Long)
	}
	if !strings.Contains(cmd.Long, "device:write") || !strings.Contains(cmd.Long, "--since and --until must be RFC3339 times in both runs") {
		t.Errorf("replay help must say what it needs and how a submission is recovered: %q", cmd.Long)
	}
	for _, name := range []string{"id", "reason", "device", "source-area", "since", "until", "limit", "dry-run", "request-id", "output"} {
		if cmd.Flags().Lookup(name) == nil {
			t.Errorf("replay flag --%s was removed", name)
		}
	}
}

// replayServer answers sign-in, and the replay documents with the given availability. A
// negative control in the test turns availability on and expects the mutation.
func replayServer(t *testing.T, available bool) (host string, documents func() []string) {
	t.Helper()
	sdl, served, err := schemaplane.SDLAt(filepath.Join("..", "..", "services", "event-management", "graphql"), schemaplane.MountTenant)
	if err != nil || !served {
		t.Fatalf("read the served event-management schema: %v", err)
	}
	var mu sync.Mutex
	var seen []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			_ = json.NewEncoder(w).Encode(map[string]any{"format": 1, "schema": sdl})
			return
		}
		var body struct{ Query string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		reply := func(data string) { _, _ = io.WriteString(w, `{"data":`+data+`}`) }
		job := `{"id":"job-1","dryRun":false,"truncated":false,"complete":true,"counts":[{"status":"REPLAYED","count":1}],` +
			`"items":[{"failureId":"f1","status":"REPLAYED","detailCode":"COMMITTED"}]}`
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "event-management") {
			mu.Lock()
			seen = append(seen, body.Query)
			mu.Unlock()
		}
		switch {
		case strings.Contains(body.Query, "failedEventReplayAvailable"):
			reply(fmt.Sprintf(`{"failedEventReplayAvailable":%t}`, available))
		case strings.Contains(body.Query, "replayFailedEvents("):
			reply(`{"replayFailedEvents":` + job + `}`)
		case strings.Contains(body.Query, "failedEventReplays("):
			reply(`{"failedEventReplays":[{"id":"job-1","createdAt":"2027-01-01T00:00:00Z","requestedBy":"ops","complete":true,"counts":[{"status":"REPLAYED","count":1}]}]}`)
		case strings.Contains(body.Query, "failedEventReplay("):
			reply(`{"failedEventReplay":` + job + `}`)
		case strings.Contains(body.Query, "login("):
			reply(`{"login":{"identityToken":"idt","memberships":[{"tenant":"acme","tenantName":"Acme","roles":[]}]}}`)
		case strings.Contains(body.Query, "selectTenant("):
			reply(`{"selectTenant":{"accessToken":"act"}}`)
		default:
			http.Error(w, "unexpected request", http.StatusBadRequest)
		}
	}))
	t.Cleanup(server.Close)
	return strings.TrimPrefix(server.URL, "http://"), func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), seen...)
	}
}

// runEventsCommand runs one `events failed` subcommand with the given flags and restores them.
func runEventsCommand(t *testing.T, name string, flags map[string]string, args ...string) (string, error) {
	t.Helper()
	cmd, _, err := rootCmd.Find([]string{"events", "failed", name})
	if err != nil || cmd.Name() != name {
		t.Fatalf("events failed %s not found: %v", name, err)
	}
	previous := cmd.Context()
	cmd.SetContext(t.Context())
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.InheritedFlags()
	defer func() {
		cmd.SetContext(previous)
		cmd.SetOut(nil)
		cmd.SetErr(nil)
	}()
	for flagName, value := range flags {
		flag := cmd.Flags().Lookup(flagName)
		if flag == nil {
			t.Fatalf("missing --%s", flagName)
		}
		old, changed := flag.Value.String(), flag.Changed
		defer func() {
			if err := flag.Value.Set(old); err != nil {
				t.Error(err)
			}
			flag.Changed = changed
		}()
		if err := cmd.Flags().Set(flagName, value); err != nil {
			t.Fatal(err)
		}
	}
	err = cmd.RunE(cmd, args)
	return out.String(), err
}

func replayFlags(host string, more map[string]string) map[string]string {
	flags := map[string]string{"tenant": "acme", "email": "ops@example.invalid", "password": "pw", "server": host}
	for k, v := range more {
		flags[k] = v
	}
	return flags
}

// While the instance has replay off, neither a submission nor a dry run sends the mutation.
// The last case is the control: with replay on, the same command does send it.
func TestEventsFailedReplayAsksTheInstanceFirst(t *testing.T) {
	for _, tc := range []struct {
		name, dryRun string
		available    bool
	}{
		{"submission while off", "false", false},
		{"dry run while off", "true", false},
		{"submission while on", "false", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host, documents := replayServer(t, tc.available)
			out, err := runEventsCommand(t, "replay", replayFlags(host, map[string]string{"device": "sensor-17", "dry-run": tc.dryRun}))
			sent := strings.Contains(strings.Join(documents(), "\n"), "replayFailedEvents(")
			if sent != tc.available {
				t.Fatalf("mutation sent = %t with replay available = %t (err %v)", sent, tc.available, err)
			}
			if !tc.available {
				if err == nil || !strings.Contains(err.Error(), "switched off on this instance") {
					t.Fatalf("err = %v, want the switched-off message", err)
				}
				return
			}
			if err != nil || !strings.Contains(out, "REPLAYED") {
				t.Fatalf("out %q, err %v", out, err)
			}
		})
	}
}

func TestEventsFailedReplaysListsAndShowsJobs(t *testing.T) {
	host, _ := replayServer(t, false)
	out, err := runEventsCommand(t, "replays", replayFlags(host, nil))
	if err != nil || !strings.Contains(out, "job-1") || !strings.Contains(out, "REPLAYED=1") {
		t.Fatalf("list: out %q, err %v", out, err)
	}
	out, err = runEventsCommand(t, "replays", replayFlags(host, nil), "job-1")
	if err != nil || !strings.Contains(out, "COMMITTED") {
		t.Fatalf("one job: out %q, err %v", out, err)
	}
	for name, flags := range map[string]map[string]string{
		"--limit must be":  {"limit": "51"},
		"--output must be": {"output": "yaml"},
	} {
		if _, err := runEventsCommand(t, "replays", replayFlags(host, flags)); err == nil || !strings.Contains(err.Error(), name) {
			t.Fatalf("err = %v, want %q", err, name)
		}
	}
}

func TestBrokerReplayGrantsHelp(t *testing.T) {
	flag := brokerPermissionsCmd.Flags().Lookup("failed-event-replay")
	if flag == nil || !strings.Contains(flag.Usage, "dcctl upgrade --failed-event-replay") {
		t.Errorf("broker grants help must say what switches replay on: %v", flag)
	}
}
