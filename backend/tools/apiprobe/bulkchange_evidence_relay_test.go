// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestEvidenceRelayRequiresLocalHTTP(t *testing.T) {
	for _, origin := range []string{"http://localhost:8080", "http://127.0.0.1:8080"} {
		if _, err := evidenceUpstream(origin); err != nil {
			t.Errorf("rejected local HTTP origin %q: %v", origin, err)
		}
	}
	for _, origin := range []string{"http://example.invalid:8080", "https://127.0.0.1:8080", "//localhost:8080"} {
		if _, err := evidenceUpstream(origin); err == nil {
			t.Errorf("accepted nonlocal or non-HTTP origin %q", origin)
		}
	}
}

func TestEvidenceRelayRoutesAndCutsOnlyCandidateDownloads(t *testing.T) {
	const prefixBytes = 64 << 10
	payload := strings.Repeat("0123456789", 8000)
	origin := func(name string) string {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case name == "candidate" && r.URL.Path == "/bulk-change-evidence" && r.URL.Query().Get("token") == "cut me":
				w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
				fmt.Fprint(w, payload)
			case name == "candidate" && r.URL.Path == "/bulk-change-evidence":
				http.Error(w, "EVIDENCE_PURGED", http.StatusGone)
			default:
				fmt.Fprintf(w, "%s %s", name, r.URL.RequestURI())
			}
		}))
		t.Cleanup(server.Close)
		return server.URL
	}
	dir := t.TempDir()
	baseURL, client := startEvidenceTestRelay(t, dir, origin("auth"), origin("candidate"), origin("baseline"))

	get := func(path string) (*http.Response, string, error) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, baseURL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		return resp, string(body), err
	}
	check := func(path string, status int, want string) {
		t.Helper()
		resp, got, err := get(path)
		if resp.StatusCode != status || got != want || err != nil {
			t.Fatalf("%s: got HTTP %d %q (%v), want HTTP %d %q", path, resp.StatusCode, got, err, status, want)
		}
	}
	writeRelayTestFile(t, dir, "cut", nil)
	const dm = "/api/device-management"
	check("/api/user-management/graphql", http.StatusOK, "auth /api/user-management/graphql")
	check(dm+"/graphql?op=Status", http.StatusOK, "candidate /graphql?op=Status")
	check("/api/event-management/graphql", http.StatusNotFound, "404 page not found\n")
	writeRelayTestFile(t, dir, "baseline", nil)
	check(dm+"/bulk-change-evidence?token=old", http.StatusOK, "baseline /bulk-change-evidence?token=old")
	if err := os.Remove(filepath.Join(dir, "baseline")); err != nil {
		t.Fatal(err)
	}
	check(dm+"/bulk-change-evidence?token=gone", http.StatusGone, "EVIDENCE_PURGED\n")
	if _, err := os.Stat(filepath.Join(dir, "headers")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an unsuccessful or noncandidate download produced headers observation: %v", err)
	}

	resp, got, err := get(dm + "/bulk-change-evidence?token=cut+me")
	if resp.StatusCode != http.StatusOK || resp.ContentLength != int64(len(payload)) ||
		got != payload[:prefixBytes] || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("cut download: HTTP %d, Content-Length %d, prefix length %d, read error %v",
			resp.StatusCode, resp.ContentLength, len(got), err)
	}
	read := func(name string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	var requested, headers, length int64
	if _, err := fmt.Sscan(read("request"), &requested); err != nil || requested <= 0 {
		t.Fatalf("invalid request observation: %q", read("request"))
	}
	if _, err := fmt.Sscan(read("headers"), &headers, &length); err != nil || headers < requested || length != int64(len(payload)) {
		t.Fatalf("invalid headers observation: %q", read("headers"))
	}
	if got := read("cut-bytes"); got != strconv.Itoa(prefixBytes)+"\n" {
		t.Errorf("cut-bytes = %q, want %d", got, prefixBytes)
	}
}

// The hold forwards the headers and a prefix at once and then holds the BODY, reading
// nothing more from the candidate: a held header would trip dcctl's response-header timeout,
// and a body the relay kept reading would let device-management finish and close its spool.
func TestEvidenceRelayHoldsTheBodyNotTheHeaders(t *testing.T) {
	payload := bytes.Repeat([]byte("0123456789abcdef"), 2<<20) // 32 MiB, more than any loopback buffer
	for _, end := range []string{"released", "canceled", "expired"} {
		t.Run(end, func(t *testing.T) {
			if end == "expired" {
				saved := evidenceHoldLimit
				evidenceHoldLimit = 700 * time.Millisecond
				t.Cleanup(func() { evidenceHoldLimit = saved })
			}
			upstreamDone := make(chan struct{})
			candidate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(upstreamDone)
				w.Header().Set("Content-Type", "application/octet-stream")
				w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
				_, _ = w.Write(payload)
			}))
			t.Cleanup(candidate.Close)
			other := httptest.NewServer(http.NotFoundHandler())
			t.Cleanup(other.Close)
			dir := t.TempDir()
			baseURL, client := startEvidenceTestRelay(t, dir, other.URL, candidate.URL, other.URL)
			writeRelayTestFile(t, dir, "hold", nil)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/device-management/bulk-change-evidence?token=t", nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK || resp.ContentLength != int64(len(payload)) {
				t.Fatalf("held response: HTTP %d, Content-Length %d", resp.StatusCode, resp.ContentLength)
			}
			if end != "expired" {
				// These cases control when the hold ends. The headers must arrive first,
				// even if scheduling the request and the relay takes several seconds.
				_, err := os.Stat(filepath.Join(dir, "released"))
				if err == nil {
					t.Fatal("the relay withheld the response headers until the hold ended")
				}
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
			}
			prefix := make([]byte, evidenceHoldPrefix)
			if _, err := io.ReadFull(resp.Body, prefix); err != nil || !bytes.Equal(prefix, payload[:evidenceHoldPrefix]) {
				t.Fatalf("the prefix did not reach the client before the hold: %v", err)
			}
			var at, forwarded int64
			waitRelayObservation(t, dir, "held", &at, &forwarded)
			if forwarded != evidenceHoldPrefix {
				t.Fatalf("held after %d bytes, want %d", forwarded, evidenceHoldPrefix)
			}
			// Held: nothing more reaches the client, and the candidate is still writing. The
			// second half is Linux's: the rig's relay runs there, and Windows loopback completes
			// a send the receiver has not taken, so there the candidate finishes regardless.
			upstreamWatch := upstreamDone
			if runtime.GOOS != "linux" {
				t.Logf("%s: not asserting that the candidate is back-pressured", runtime.GOOS)
				upstreamWatch = nil
			}
			// Expiry can finish this read during the first select. Closing the
			// channel leaves completion observable when we check again below.
			more := make(chan struct{})
			var next [1]byte
			var nextErr error
			go func() {
				defer close(more)
				_, nextErr = io.ReadFull(resp.Body, next[:])
			}()
			select {
			case <-more:
				if end != "expired" {
					t.Fatalf("a byte past the prefix arrived during the hold (%v)", nextErr)
				}
			case <-upstreamWatch:
				t.Fatal("the candidate finished writing while the body was held")
			case <-time.After(300 * time.Millisecond):
			}

			switch end {
			case "released":
				if err := os.Remove(filepath.Join(dir, "hold")); err != nil {
					t.Fatal(err)
				}
			case "canceled":
				cancel()
			}
			select {
			case <-more:
			case <-time.After(10 * time.Second):
				t.Fatal("the held body was not released")
			}
			if end != "canceled" {
				if nextErr != nil {
					t.Fatalf("reading the first byte after the hold: %v", nextErr)
				}
				rest, err := io.ReadAll(resp.Body)
				all := append(append(prefix, next[0]), rest...)
				if err != nil || !bytes.Equal(all, payload) {
					t.Fatalf("released body: %d of %d bytes, %v", len(all), len(payload), err)
				}
			}
			select {
			case <-upstreamDone:
			case <-time.After(10 * time.Second):
				t.Fatal("the candidate's handler never finished")
			}
			data := waitRelayFile(t, dir, "released")
			if fields := strings.Fields(data); len(fields) != 2 || fields[1] != end {
				t.Fatalf("released = %q, want %s", data, end)
			}
		})
	}
}

func waitRelayFile(t *testing.T, dir, name string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	path := filepath.Join(dir, name)
	for {
		data, err := os.ReadFile(path)
		if err == nil && len(data) > 0 {
			return string(data)
		}
		// On Windows the destination can be visible while the publishing rename
		// still holds it open. Wait until the observation can be read.
		const windowsSharingViolation syscall.Errno = 32
		sharing := runtime.GOOS == "windows" && errors.Is(err, windowsSharingViolation)
		if err != nil && !errors.Is(err, os.ErrNotExist) && !sharing {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("no readable %s observation: %v (last read error: %v)", name, ctx.Err(), err)
		case <-tick.C:
		}
	}
}

func waitRelayObservation(t *testing.T, dir, name string, values ...any) {
	t.Helper()
	data := waitRelayFile(t, dir, name)
	if _, err := fmt.Sscan(data, values...); err != nil {
		t.Fatalf("invalid %s observation %q: %v", name, data, err)
	}
}

func startEvidenceTestRelay(t *testing.T, dir, auth, candidate, baseline string) (string, *http.Client) {
	t.Helper()
	tlsFixture := httptest.NewTLSServer(http.NotFoundHandler())
	defer tlsFixture.Close()
	pair := tlsFixture.TLS.Certificates[0]
	key, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	certFile := writeRelayTestFile(t, dir, "cert.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]}))
	keyFile := writeRelayTestFile(t, dir, "key.pem", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}))
	client := tlsFixture.Client()

	ctx, cancel := context.WithCancel(t.Context())
	reader, writer := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := bcEvidenceRelay(ctx, []string{"--auth", auth, "--candidate", candidate, "--baseline", baseline,
			"--cert", certFile, "--key", keyFile, "--control", dir}, writer)
		writer.CloseWithError(err)
		done <- err
	}()
	t.Cleanup(func() {
		cancel()
		reader.Close()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("relay exited with %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("relay failed to stop on context cancellation")
		}
	})
	line, err := bufio.NewReader(reader).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	address := strings.TrimSpace(line)
	host, _, err := net.SplitHostPort(address)
	if err != nil || host != "127.0.0.1" {
		t.Fatalf("relay listens on %q, want IPv4 loopback", address)
	}
	return "https://" + address, client
}

func writeRelayTestFile(t *testing.T, dir, name string, content []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
