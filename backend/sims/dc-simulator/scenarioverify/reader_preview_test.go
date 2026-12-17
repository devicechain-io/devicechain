// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package scenarioverify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/userclient"
	"github.com/devicechain-io/dc-simulator/sim"
)

// PreviewResult serves only a human-readable degraded string. Pin the two gate
// constants and the tenant refusal in PreviewRule itself to their sources.
func TestPreviewBusyReasonsMatchService(t *testing.T) {
	for _, tc := range []struct{ file, prefix, reason string }{
		{"preview_gate.go", "const previewInstanceBusy = ", previewInstanceBusy},
		{"preview_gate.go", "const previewBurstBusy = ", previewBurstBusy},
		{"resolvers_preview_rule.go", "degradedPreview(", previewTenantBusy},
	} {
		src, err := os.ReadFile("../../../services/event-processing/graphql/" + tc.file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(src), tc.prefix+strconv.Quote(tc.reason)) {
			t.Errorf("check previewRule busy refusals: %s no longer serves %q", tc.file, tc.reason)
		}
	}
}

// Keep the real session and decoder, but no network, so synctest can advance
// through the whole backoff and measure the elapsed time exactly.
type previewTransport func() string

func (reply previewTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	defer req.Body.Close()
	body := `{"data":{"login":{"identityToken":"i"},"selectTenant":{"accessToken":"a","refreshToken":"r","expiresAt":"2099-01-01T00:00:00Z"}}}`
	if req.URL.Path == "/preview" {
		body = reply()
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func (reply previewTransport) read(ctx context.Context) (Preview, error) {
	r := Reader{
		previewSession: userclient.NewTenantSession(&http.Client{Transport: reply}, "http://x/user", "e", "p", "t"),
		endpoints:      sim.Endpoints{EventProcessingGraphQL: "http://x/preview"},
	}
	return r.Preview(ctx, "{}", "profile", time.Now().Add(-time.Hour), time.Now())
}

func degradedReply(reason string) string {
	return fmt.Sprintf(`{"data":{"previewRule":{"ok":true,"degraded":%q,"firings":[]}}}`, reason)
}

const eastQuayReply = `{"data":{"previewRule":{"ok":true,"degraded":%s,
	"firings":[{"occurredAt":"2026-01-01T00:00:00Z","series":"hp-east-quay","signal":"raised"}]}}}`

func TestPreviewBusyUntilLastAttempt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reasons := []string{previewInstanceBusy, previewTenantBusy, previewBurstBusy}
		calls := 0
		last := time.Now()
		reply := previewTransport(func() string {
			calls++
			if calls > 1 {
				base := min(500*time.Millisecond<<(calls-2), 8*time.Second)
				if d := time.Since(last); d < base/2 || d > 3*base/2 {
					t.Errorf("attempt %d waited %v, want jitter around %v", calls, d, base)
				}
			}
			last = time.Now()
			if calls >= previewAttempts {
				return fmt.Sprintf(eastQuayReply, "null")
			}
			return degradedReply(reasons[(calls-1)%len(reasons)])
		})
		p, err := reply.read(t.Context())
		if err != nil || calls != previewAttempts || correlationFires(p) != nil || correlationControlIsRed(p) == nil {
			t.Fatalf("want the final East Quay firing, got %+v, %v after %d calls", p, err, calls)
		}
	})
}

func TestPreviewBusyExhaustionIsRed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		calls := 0
		reply := previewTransport(func() string {
			calls++
			if calls > 12 {
				// End even an unbounded retry without aborting an in-flight HTTP call.
				return `{"errors":[{"message":"exceeded the preview retry bound"}]}`
			}
			return degradedReply(previewInstanceBusy)
		})
		p, err := reply.read(t.Context())
		want := fmt.Sprintf("12 attempts in %s", time.Since(start).Round(time.Millisecond))
		if err != nil || calls != 12 || !strings.Contains(p.Degraded, want) || !strings.Contains(p.Degraded, previewInstanceBusy) ||
			correlationFires(p) == nil || correlationControlIsRed(p) == nil {
			t.Fatalf("want both judges red with %q, got %+v, %v after %d calls", want, p, err, calls)
		}
	})
}

// Twelve slow refusals would run for minutes: no attempt starts after previewStartLimit, and the last
// refusal still fails both judges.
func TestPreviewBusyRetriesStopAtTheStartLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		reply := previewTransport(func() string {
			calls++
			time.Sleep(30 * time.Second)
			return degradedReply(previewTenantBusy)
		})
		p, err := reply.read(t.Context())
		if err != nil || calls != 4 || !strings.Contains(p.Degraded, "after 4 attempts") || !strings.Contains(p.Degraded, previewTenantBusy) ||
			correlationFires(p) == nil || correlationControlIsRed(p) == nil {
			t.Fatalf("want a refusal after 4 slow attempts, got %+v, %v after %d calls", p, err, calls)
		}
	})
}

// A slow admitted answer is never cut short by the limit.
func TestPreviewSlowAdmittedAnswerIsKept(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		reply := previewTransport(func() string {
			calls++
			if calls < 3 {
				time.Sleep(45 * time.Second)
				return degradedReply(previewInstanceBusy)
			}
			time.Sleep(5 * time.Minute)
			return fmt.Sprintf(eastQuayReply, "null")
		})
		p, err := reply.read(t.Context())
		if err != nil || calls != 3 || correlationFires(p) != nil {
			t.Fatalf("want the slow admitted answer, got %+v, %v after %d calls", p, err, calls)
		}
	})
}

func TestPreviewOnlyRetriesBusy(t *testing.T) {
	const partial = "the window holds more in-scope events than the preview scan limit; the result is truncated"
	for _, tc := range []struct {
		name, body string
		wantErr    bool
	}{
		{"partial scan", degradedReply(partial), false},
		{"combined", degradedReply(previewInstanceBusy + "; " + partial), false},
		{"busy with firings", fmt.Sprintf(eastQuayReply, strconv.Quote(previewTenantBusy)), false},
		{"refused", `{"data":{"previewRule":{"ok":false,"diagnostics":[{"message":"bad rule"}]}}}`, false},
		{"error", `{"errors":[{"message":"unavailable"}]}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			reply := previewTransport(func() string {
				calls++
				if calls > 1 {
					return fmt.Sprintf(eastQuayReply, "null")
				}
				return tc.body
			})
			p, err := reply.read(t.Context())
			if calls != 1 || (err != nil) != tc.wantErr || correlationFires(p) == nil || correlationControlIsRed(p) == nil {
				t.Fatalf("want immediate failure, got %+v, %v after %d calls", p, err, calls)
			}
		})
	}
}

func TestPreviewBackoffHonorsCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
		defer cancel()
		start := time.Now()
		reply := previewTransport(func() string { return degradedReply(previewBurstBusy) })
		_, err := reply.read(ctx)
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != time.Millisecond {
			t.Fatalf("backoff ended after %s with %v", time.Since(start), err)
		}
	})
}

// previewRule's server may spend config.PreviewBudget on one replay and then answers with a
// typed truncated result. The verifier's client must outwait that, or the truncated answer is
// replaced by a transport timeout and the day has NO VERDICT.
func TestPreviewClientOutwaitsTheServerBudget(t *testing.T) {
	c := previewHTTP("")
	tr, ok := c.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("preview transport is %T, want *http.Transport", c.Transport)
	}
	if tr.ResponseHeaderTimeout <= config.PreviewBudget {
		t.Fatalf("preview header timeout %v does not outwait the server budget %v", tr.ResponseHeaderTimeout, config.PreviewBudget)
	}
	if tr.ResponseHeaderTimeout != config.PreviewClientHeaderTimeout {
		t.Fatalf("preview header timeout %v, want %v", tr.ResponseHeaderTimeout, config.PreviewClientHeaderTimeout)
	}
	if c.Timeout < tr.ResponseHeaderTimeout {
		t.Fatalf("preview call timeout %v is below its header timeout %v", c.Timeout, tr.ResponseHeaderTimeout)
	}
}

func TestPreviewClientIsBuiltByNewReaderAndIsNotTheSharedOne(t *testing.T) {
	shared := &http.Client{Timeout: 60 * time.Second}
	hs := &sim.Handshake{Tenant: "t", SimEmail: "e", SimPassword: "p", Endpoints: sim.Endpoints{
		UserGraphQL: "http://x/u", UpdateMgmtGraphQL: "http://x/up", DeviceMgmtGraphQL: "http://x/d", CommandMgmtGraphQL: "http://x/c",
		EventProcessingGraphQL: "http://x/e", EventMgmtWS: "ws://x/m", DeviceStateGraphQL: "http://x/s",
	}}
	r, err := NewReader(hs, shared)
	if err != nil {
		t.Fatal(err)
	}
	if r.previewClient == nil || r.previewClient == shared {
		t.Fatal("NewReader must give previewRule its own client")
	}
	if tr, ok := r.previewClient.Transport.(*http.Transport); !ok || tr.ResponseHeaderTimeout != config.PreviewClientHeaderTimeout {
		t.Fatalf("preview client transport = %#v", r.previewClient.Transport)
	}
}

// Preview must travel over the preview session, not the shared one.
func TestPreviewUsesThePreviewSession(t *testing.T) {
	serve := func(tok string, onPreview func(auth string), t *testing.T) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct{ Query string }
			_ = json.NewDecoder(r.Body).Decode(&req)
			var data any
			switch {
			case strings.Contains(req.Query, "login("):
				data = map[string]any{"login": map[string]any{"identityToken": "identity"}}
			case strings.Contains(req.Query, "selectTenant("), strings.Contains(req.Query, "refresh("):
				data = map[string]any{"selectTenant": map[string]any{"accessToken": tok, "refreshToken": "r", "expiresAt": "2099-01-01T00:00:00Z"}, "refresh": map[string]any{"accessToken": tok, "refreshToken": "r", "expiresAt": "2099-01-01T00:00:00Z"}}
			default:
				onPreview(r.Header.Get("Authorization"))
				data = map[string]any{"previewRule": map[string]any{"ok": true, "firings": []any{}}}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
		}))
	}
	var got []string
	a := serve("shared", func(string) {}, t)
	b := serve("preview", func(auth string) { got = append(got, auth) }, t)
	defer a.Close()
	defer b.Close()
	r := &Reader{
		session:        userclient.NewTenantSession(a.Client(), a.URL, "e", "p", "t"),
		previewSession: userclient.NewTenantSession(b.Client(), b.URL, "e", "p", "t"),
		endpoints:      sim.Endpoints{EventProcessingGraphQL: b.URL},
	}
	if _, err := r.Preview(t.Context(), "{}", "profile", time.Now().Add(-time.Hour), time.Now()); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "Bearer preview" {
		t.Fatalf("previewRule was sent with %v, want the preview session's token", got)
	}
}
