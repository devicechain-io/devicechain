// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package evidenceexport

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
)

// A request that cannot be served is refused on what the replica already holds: a malformed
// change token, the tenant's export slot taken, or the replica's slots full never reach the
// tenant-lifecycle fence or user-management's standing check.
func TestAMalformedTokenOrABusySlotReachesNoRemoteCheck(t *testing.T) {
	h := newHarness(t)
	var lifecycle atomic.Int32
	h.active = func(context.Context, string) bool { lifecycle.Add(1); return true }
	alice := accessClaims(fixtureTenant, "alice")
	remote := func() int {
		asked, _ := h.standing.calls()
		return asked + int(lifecycle.Load())
	}

	if meta, err := h.svc.Metadata(claimsContext(alice), "bad token!"); err != nil || meta != nil {
		t.Fatalf("malformed token: metadata = %+v, %v; want null", meta, err)
	}
	if w := download(h.svc, alice, DownloadPath+"?token=bad%20token!"); w.Code != http.StatusNotFound {
		t.Fatalf("malformed token: download = %d %q", w.Code, w.Body)
	}
	if n := remote(); n != 0 {
		t.Fatalf("a malformed token reached %d remote checks", n)
	}

	if !h.svc.admit(fixtureTenant) {
		t.Fatal("setup: slot")
	}
	if w := download(h.svc, alice, fixturePath); w.Code != http.StatusTooManyRequests {
		t.Fatalf("tenant busy: download = %d %q", w.Code, w.Body)
	}
	h.svc.release(fixtureTenant)
	if !h.svc.admit("tenant-x") || !h.svc.admit("tenant-y") {
		t.Fatal("setup: replica slots")
	}
	if w := download(h.svc, alice, fixturePath); w.Code != http.StatusTooManyRequests {
		t.Fatalf("replica full: download = %d %q", w.Code, w.Body)
	}
	if n := remote(); n != 0 {
		t.Fatalf("a busy slot reached %d remote checks", n)
	}

	// Control: with the slots free the same request does the remote checks and is served.
	h.svc.release("tenant-x")
	h.svc.release("tenant-y")
	if w := download(h.svc, alice, fixturePath); w.Code != http.StatusOK {
		t.Fatalf("control: download = %d %q", w.Code, w.Body)
	}
	if remote() == 0 {
		t.Fatal("control: the served download made no remote check")
	}
}

// One tenant can hold at most authPerTenant remote authorizations in flight on a replica,
// across both surfaces; the rest wait. Another tenant is not held behind it.
func TestRemoteAuthorizationIsBoundedPerTenant(t *testing.T) {
	h := newHarness(t)
	h.standing.block = make(chan struct{})
	h.standing.members["tenant-b/bob"] = true
	alice := claimsContext(accessClaims(fixtureTenant, "alice"))

	var wg sync.WaitGroup
	failures := make(chan string, 16)
	for range 6 {
		wg.Go(func() {
			if meta, err := h.svc.Metadata(alice, fixtureChange); err != nil || meta == nil {
				failures <- "metadata failed"
			}
		})
	}
	waitInflight(t, h.standing, authPerTenant)
	time.Sleep(200 * time.Millisecond) // anything not bounded would have entered by now
	if _, peak := h.standing.calls(); peak != authPerTenant {
		t.Fatalf("one tenant held %d standing calls in flight, want %d", peak, authPerTenant)
	}
	wg.Go(func() {
		if meta, err := h.svc.Metadata(claimsContext(accessClaims("tenant-b", "bob")), fixtureChange); err != nil || meta != nil {
			failures <- "tenant-b metadata failed"
		}
	})
	waitInflight(t, h.standing, authPerTenant+1)
	close(h.standing.block)
	wg.Wait()
	close(failures)
	for f := range failures {
		t.Fatal(f)
	}
	if asked, _ := h.standing.calls(); asked != 7 {
		t.Fatalf("%d standing calls answered, want 7", asked)
	}
	h.svc.mu.Lock()
	gates := len(h.svc.vouching)
	h.svc.mu.Unlock()
	if gates != 0 {
		t.Fatalf("%d per-tenant authorization gates outlived their callers", gates)
	}
}

func waitInflight(t *testing.T, f *fakeStanding, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		f.mu.Lock()
		n := f.inflight
		f.mu.Unlock()
		if n == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d standing calls in flight, waited for %d", n, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A GET that declares a body is refused before anything is checked or staged, and the
// refusal is written without waiting for the body: on HTTP/1 the server would otherwise
// read an unconsumed small body before sending the response, and a client that never sends
// it would hold the handler, its staged file and its slot.
func TestAGETWithABodyIsRefusedWithoutWaitingForIt(t *testing.T) {
	h := newHarness(t)
	srv := httptest.NewServer(h.svc.Handler(auth.BearerAuth{Verify: func(string, func(string) string) (*auth.Claims, string, error) {
		return accessClaims(fixtureTenant, "alice"), fixtureTenant, nil
	}}))
	t.Cleanup(srv.Close)
	addr := strings.TrimPrefix(srv.URL, "http://")
	exchange := func(extra string) *http.Response {
		t.Helper()
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		req := "GET " + fixturePath + " HTTP/1.1\r\nHost: evidence\r\nAuthorization: Bearer fixture\r\n" + extra + "\r\n"
		if _, err := conn.Write([]byte(req)); err != nil {
			t.Fatal(err)
		}
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			t.Fatalf("%q: no response while the declared body is withheld: %v", extra, err)
		}
		return resp
	}
	// Control: the same request without a body is served over the same server.
	if resp := exchange(""); resp.StatusCode != http.StatusOK {
		t.Fatalf("control: GET without a body = %d", resp.StatusCode)
	} else {
		_, _ = io.Copy(io.Discard, resp.Body)
	}
	// The control's handler releases its staged file just after the response is written, so
	// the client can see the response first. Wait for that release, so the check at the end
	// measures only the refused requests.
	for deadline := time.Now().Add(2 * time.Second); h.spool.live.Load() != 0; {
		if time.Now().After(deadline) {
			t.Fatalf("control: %d staged files still held after the download", h.spool.live.Load())
		}
		time.Sleep(5 * time.Millisecond)
	}
	asked, _ := h.standing.calls()
	statuses, _ := h.source.calls()
	for _, header := range []string{"Content-Length: 5\r\n", "Transfer-Encoding: chunked\r\n"} {
		resp := exchange(header)
		if resp.StatusCode != http.StatusBadRequest || !resp.Close {
			t.Fatalf("%q: = %d (close %v), want 400 and the connection closed", header, resp.StatusCode, resp.Close)
		}
	}
	if now, _ := h.standing.calls(); now != asked {
		t.Fatal("a GET with a body reached the standing check")
	}
	if now, _ := h.source.calls(); len(now) != len(statuses) {
		t.Fatal("a GET with a body reached the evidence source")
	}
	if live := h.spool.live.Load(); live != 0 {
		t.Fatalf("%d staged files are held", live)
	}
}

// A grant removed after the first standing check and before the first byte is caught: the
// standing is asked again just before the response, and the staged file is not sent.
func TestAGrantRevokedWhileStagingGetsNoEvidence(t *testing.T) {
	h := newHarness(t)
	h.standing.revokeAfter = 1
	w := download(h.svc, accessClaims(fixtureTenant, "alice"), fixturePath)
	if w.Code != http.StatusForbidden || w.Header().Get("Content-Disposition") != "" {
		t.Fatalf("download = %d %q %v, want 403 and no attachment", w.Code, w.Body, w.Header())
	}
	if asked, _ := h.standing.calls(); asked != 2 {
		t.Fatalf("standing asked %d times, want 2", asked)
	}
	if _, signs := h.signer.counts(); signs != 1 {
		t.Fatalf("signed %d times: the recheck must follow staging", signs)
	}
	if live := h.spool.live.Load(); live != 0 {
		t.Fatalf("%d staged files outlived the refusal", live)
	}
	if !h.svc.admit(fixtureTenant) {
		t.Fatal("the refusal kept its slot")
	}
}
