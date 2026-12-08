// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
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
	if cmd.Short != "Failed-event replay is not available in this release" ||
		!strings.Contains(cmd.Long, "planned for a later release") ||
		!strings.Contains(cmd.Long, "including dry runs") {
		t.Errorf("replay help must describe the release lock: %q / %q", cmd.Short, cmd.Long)
	}
	for _, name := range []string{"id", "reason", "device", "source-area", "since", "until", "limit", "dry-run", "request-id", "output"} {
		if cmd.Flags().Lookup(name) == nil {
			t.Errorf("replay flag --%s was removed", name)
		}
	}
	if flag := cmd.Flags().Lookup("dry-run"); flag != nil && !strings.Contains(flag.Usage, "unavailable in this release") {
		t.Errorf("dry-run help must describe the release lock: %q", flag.Usage)
	}
}

func TestEventsFailedReplayRefusesBeforeRequest(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Error(w, "unexpected request", http.StatusBadRequest)
	}))
	defer server.Close()

	cmd, _, err := rootCmd.Find([]string{"events", "failed", "replay"})
	if err != nil || cmd.Name() != "replay" || cmd.RunE == nil {
		t.Fatalf("events failed replay not found: %v", err)
	}
	ctx := cmd.Context()
	cmd.SetContext(context.Background())
	t.Cleanup(func() { cmd.SetContext(ctx) })
	cmd.InheritedFlags()

	for _, tc := range []struct {
		name  string
		flags map[string]string
	}{
		{name: "without credentials or with an invalid selector", flags: map[string]string{
			"tenant": "", "email": "", "password": "", "since": "invalid",
		}},
		{name: "submission", flags: map[string]string{
			"tenant": "acme", "email": "ops@example.invalid", "password": "pw",
			"server": strings.TrimPrefix(server.URL, "http://"), "device": "sensor-17", "dry-run": "false",
		}},
		{name: "dry run", flags: map[string]string{
			"tenant": "acme", "email": "ops@example.invalid", "password": "pw",
			"server": strings.TrimPrefix(server.URL, "http://"), "device": "sensor-17", "dry-run": "true",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for name, value := range tc.flags {
				flag := cmd.Flags().Lookup(name)
				if flag == nil {
					t.Fatalf("missing --%s", name)
				}
				previous := flag.Value.String()
				t.Cleanup(func() {
					if err := flag.Value.Set(previous); err != nil {
						t.Error(err)
					}
				})
				if err := flag.Value.Set(value); err != nil {
					t.Fatal(err)
				}
			}
			requests.Store(0)
			const want = "Failed-event replay is not available in this release. It is planned for a later release."
			if err := cmd.RunE(cmd, nil); err == nil || err.Error() != want {
				t.Errorf("replay returned %v, want %q", err, want)
			}
			if got := requests.Load(); got != 0 {
				t.Errorf("replay sent %d requests, want zero", got)
			}
		})
	}
}

func TestBrokerReplayGrantsHelp(t *testing.T) {
	flag := brokerPermissionsCmd.Flags().Lookup("failed-event-replay")
	if flag == nil || !strings.Contains(flag.Usage, "do not unlock replay in this release") {
		t.Errorf("broker grants help must describe the release lock: %v", flag)
	}
}
