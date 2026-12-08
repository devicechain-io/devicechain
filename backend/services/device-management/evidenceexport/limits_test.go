// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package evidenceexport

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/bulkevidence"
	"github.com/devicechain-io/dc-microservice/core"
)

// The replica's limits are what the operator documentation states and what the chart's
// spool floor is sized from, so they are pinned as literals: a change is a decision, not a
// drift.
func TestReplicaLimitsArePinned(t *testing.T) {
	for name, tc := range map[string]struct{ got, want int64 }{
		"exports per replica":          {MaxActive, 2},
		"spool floor, bytes (288 MiB)": {MinSpoolBytes, 301_989_888},
		"request budget":               {int64(requestLimit), int64(120 * time.Second)},
		"capture and staging budget":   {int64(captureLimit), int64(30 * time.Second)},
	} {
		if tc.got != tc.want {
			t.Errorf("%s = %d, want %d", name, tc.got, tc.want)
		}
	}
	// The floor is two files at the format's ceiling plus 32 MiB of filesystem headroom.
	if MinSpoolBytes != MaxActive*bulkevidence.MaxFileSize+32<<20 {
		t.Errorf("the spool floor no longer covers %d files at the ceiling", MaxActive)
	}
}

// sizedSource stages a body of exactly size bytes for each tenant it knows and reports it
// honestly, so the signed trailer and the staged file are the real ones and the file's
// length is controlled to the byte. The body is not a valid evidence body; the service never
// parses what it stages, and the format's own tests cover that side.
type sizedSource struct {
	mu      sync.Mutex
	size    map[string]int64 // per tenant
	extra   int64            // written after the counted body, never reported
	block   chan struct{}    // when set, held after the body is staged
	entered chan string      // signalled with the tenant once its body is staged
}

func (s *sizedSource) FleetEvidenceStatus(ctx context.Context, token string) (string, error) {
	tenant, _ := core.TenantFromContext(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.size[tenant]; !ok || token != fixtureChange {
		return "", nil
	}
	return "OPEN", nil
}

func (s *sizedSource) WriteFleetEvidenceBody(ctx context.Context, token, issuer string, w io.Writer) (bulkevidence.BodySummary, error) {
	tenant, _ := core.TenantFromContext(ctx)
	s.mu.Lock()
	size, extra, block, entered := s.size[tenant], s.extra, s.block, s.entered
	s.mu.Unlock()
	hash := sha256.New()
	chunk := bytes.Repeat([]byte{'x'}, 1<<20)
	for left := size; left > 0; {
		n := min(left, int64(len(chunk)))
		if _, err := w.Write(chunk[:n]); err != nil {
			return bulkevidence.BodySummary{}, err
		}
		hash.Write(chunk[:n])
		left -= n
	}
	if extra > 0 {
		if _, err := w.Write(chunk[:extra]); err != nil {
			return bulkevidence.BodySummary{}, err
		}
	}
	if entered != nil {
		entered <- tenant
	}
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return bulkevidence.BodySummary{}, ctx.Err()
		}
	}
	return sizedSummary(issuer, tenant, size, fmt.Sprintf("sha256:%x", hash.Sum(nil))), nil
}

func sizedSummary(issuer, tenant string, size int64, digest string) bulkevidence.BodySummary {
	return bulkevidence.BodySummary{IssuerID: issuer, TenantID: tenant, ChangeToken: fixtureChange,
		CapturedAt: "2026-01-01T00:00:00.000000000Z", Counts: bulkevidence.Counts{Headers: 1, Contracts: 1, Targets: 1},
		BodyBytes: size, BodySHA256: digest}
}

// capBody is the body length whose signed file is exactly bulkevidence.MaxFileSize bytes.
// The trailer's length depends only on the widths of what it carries, so one signature over
// a nine-digit body length measures it.
func capBody(t *testing.T, h *harness, tenant string) int64 {
	t.Helper()
	trailer, err := h.keys.Sign(context.Background(),
		sizedSummary(h.issuer, tenant, 100_000_000, "sha256:"+strings.Repeat("0", 64)))
	if err != nil {
		t.Fatal(err)
	}
	return bulkevidence.MaxFileSize - int64(len(trailer))
}

// countingResponse is a ResponseWriter that counts the body instead of keeping it.
type countingResponse struct {
	header http.Header
	code   int
	n      int64
	text   bytes.Buffer
}

func (c *countingResponse) Header() http.Header { return c.header }
func (c *countingResponse) WriteHeader(code int) {
	if c.code == 0 {
		c.code = code
	}
}
func (c *countingResponse) Write(p []byte) (int, error) {
	if c.code == 0 {
		c.code = http.StatusOK
	}
	if c.text.Len() < 64 {
		c.text.Write(p[:min(len(p), 64)])
	}
	c.n += int64(len(p))
	return len(p), nil
}

func serve(s *Service, ctx context.Context) *countingResponse {
	w := &countingResponse{header: http.Header{}}
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, fixturePath, nil)
	r.Header.Set("Authorization", "Bearer fixture")
	s.Handler(auth.BearerAuth{Verify: func(string, func(string) string) (*auth.Claims, string, error) {
		return accessClaims(fixtureTenant, "alice"), fixtureTenant, nil
	}}).ServeHTTP(w, r)
	return w
}

func assertReleased(t *testing.T, h *harness, tenant string) {
	t.Helper()
	if live := h.spool.live.Load(); live != 0 {
		t.Fatalf("%d staged files outlived the request", live)
	}
	if names, err := h.spool.entries(); err != nil || len(names) != 0 {
		t.Fatalf("spool still names %v (%v)", names, err)
	}
	if !h.svc.admit(tenant) {
		t.Fatal("the request kept its export slot")
	}
	h.svc.release(tenant)
}

// A signed file of exactly 128 MiB, trailer included, is served whole; one byte more is
// refused 413 EVIDENCE_TOO_LARGE before the first byte, whichever guard sees it first: the
// signed trailer that would cross the ceiling, or staged bytes that would overrun the
// spool slot.
func TestTheFileCeilingIsInclusiveAndOneByteOverIs413(t *testing.T) {
	h := newHarness(t)
	src := &sizedSource{size: map[string]int64{}}
	h.svc.opts.Source = src
	body := capBody(t, h, fixtureTenant)

	src.size[fixtureTenant] = body
	w := serve(h.svc, t.Context())
	if w.code != http.StatusOK || w.n != bulkevidence.MaxFileSize ||
		w.header.Get("Content-Length") != strconv.FormatInt(bulkevidence.MaxFileSize, 10) {
		t.Fatalf("a file at the ceiling = %d, %d bytes (Content-Length %s) %q", w.code, w.n, w.header.Get("Content-Length"), w.text.String())
	}
	assertReleased(t, h, fixtureTenant)

	for name, setup := range map[string]func(){
		"signed trailer crosses the ceiling": func() { src.size[fixtureTenant], src.extra = body+1, 0 },
		"staged bytes overrun the slot":      func() { src.size[fixtureTenant], src.extra = body, 1 },
	} {
		t.Run(name, func(t *testing.T) {
			setup()
			w := serve(h.svc, t.Context())
			if w.code != http.StatusRequestEntityTooLarge || strings.TrimSpace(w.text.String()) != "EVIDENCE_TOO_LARGE" {
				t.Fatalf("one byte over = %d %q, want 413 EVIDENCE_TOO_LARGE", w.code, w.text.String())
			}
			if w.header.Get("Content-Disposition") != "" {
				t.Fatal("a refusal carried an attachment")
			}
			assertReleased(t, h, fixtureTenant)
		})
	}
}

// Two exports from different tenants each stage a file at the ceiling on one replica at the
// same time, and both are served whole; meanwhile a third tenant, and a second export from
// a tenant already exporting, are refused 429 EVIDENCE_BUSY without staging anything.
func TestTwoCeilingExportsRunWhileAThirdAndASameTenantExportAre429(t *testing.T) {
	h := newHarness(t)
	h.standing.members["tenant-b/bob"] = true
	h.standing.members["tenant-c/carol"] = true
	src := &sizedSource{size: map[string]int64{}, block: make(chan struct{}), entered: make(chan string, 4)}
	h.svc.opts.Source = src
	for _, tenant := range []string{fixtureTenant, "tenant-b", "tenant-c"} {
		src.size[tenant] = capBody(t, h, tenant)
	}
	srv := httptest.NewServer(h.svc.Handler(auth.BearerAuth{Verify: func(token string, _ func(string) string) (*auth.Claims, string, error) {
		c := accessClaims("tenant-"+token, map[string]string{"a": "alice", "b": "bob", "c": "carol"}[token])
		return c, c.Tenant, nil
	}}))
	defer srv.Close()
	type result struct {
		code   int
		length int64
		read   int64
		body   string
		retry  string
	}
	get := func(who string) result {
		r, _ := http.NewRequest(http.MethodGet, srv.URL+fixturePath, nil)
		r.Header.Set("Authorization", "Bearer "+who)
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			return result{body: err.Error()}
		}
		defer resp.Body.Close()
		var head bytes.Buffer
		n, _ := io.Copy(io.MultiWriter(io.Discard, limitWriter{&head, 64}), resp.Body)
		return result{resp.StatusCode, resp.ContentLength, n, strings.TrimSpace(head.String()), resp.Header.Get("Retry-After")}
	}
	busy := func(who, why string) {
		t.Helper()
		r := get(who)
		if r.code != http.StatusTooManyRequests || r.body != "EVIDENCE_BUSY" || r.retry == "" {
			t.Fatalf("%s = %d %q (Retry-After %q), want 429 EVIDENCE_BUSY", why, r.code, r.body, r.retry)
		}
	}
	results := make(chan result, 2)
	stage := func(who, tenant string, live int64) {
		t.Helper()
		go func() { results <- get(who) }()
		select {
		case got := <-src.entered:
			if got != tenant {
				t.Fatalf("staged %s, want %s", got, tenant)
			}
		case <-time.After(30 * time.Second):
			t.Fatalf("%s's export did not stage", tenant)
		}
		if n := h.spool.live.Load(); n != live {
			t.Fatalf("live %d with %s staged, want %d", n, tenant, live)
		}
	}
	stage("a", fixtureTenant, 1)
	// The replica still has a free slot, so only the tenant's own limit refuses this.
	busy("a", "a second export for one tenant")
	stage("b", "tenant-b", 2)
	busy("c", "a third tenant")
	if live := h.spool.live.Load(); live != 2 {
		t.Fatalf("a refused export staged: live %d", live)
	}
	close(src.block)
	for range 2 {
		r := <-results
		if r.code != http.StatusOK || r.length != bulkevidence.MaxFileSize || r.read != bulkevidence.MaxFileSize {
			t.Fatalf("a ceiling export = %d, %d of %d bytes %q", r.code, r.read, r.length, r.body)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		// A served export discards its file, then releases its slot, after the client has
		// read the last byte; on Windows the file is removed after the count drops.
		h.svc.mu.Lock()
		slots := len(h.svc.exports)
		h.svc.mu.Unlock()
		if names, _ := h.spool.entries(); h.spool.live.Load() == 0 && len(names) == 0 && slots == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	for _, tenant := range []string{fixtureTenant, "tenant-b"} {
		assertReleased(t, h, tenant)
	}
}

type limitWriter struct {
	w *bytes.Buffer
	n int
}

func (l limitWriter) Write(p []byte) (int, error) {
	if room := l.n - l.w.Len(); room > 0 {
		l.w.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

// A capture still staging when the request's budget runs out is refused, nothing it staged
// survives, nothing is signed, and its slot is free for the next export.
func TestAStagingTimeoutLeavesNothingInTheSpool(t *testing.T) {
	h := newHarness(t)
	src := &sizedSource{size: map[string]int64{fixtureTenant: 8 << 20}, block: make(chan struct{}), entered: make(chan string, 1)}
	h.svc.opts.Source = src
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	staged := make(chan int64, 1)
	go func() {
		<-src.entered
		staged <- h.spool.live.Load()
	}()
	w := serve(h.svc, ctx)
	if w.code != http.StatusServiceUnavailable || strings.TrimSpace(w.text.String()) != "EVIDENCE_UNAVAILABLE" {
		t.Fatalf("a timed-out capture = %d %q, want 503 EVIDENCE_UNAVAILABLE", w.code, w.text.String())
	}
	if live := <-staged; live != 1 {
		t.Fatalf("live %d while the capture was staged, want 1", live)
	}
	if _, signs := h.signer.counts(); signs != 0 {
		t.Fatal("a timed-out capture was signed")
	}
	assertReleased(t, h, fixtureTenant)
}
