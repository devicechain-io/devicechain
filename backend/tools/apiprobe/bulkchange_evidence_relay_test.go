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
	"strconv"
	"strings"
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
		resp, err := client.Get(baseURL + path)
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

func TestEvidenceRelayHoldWaitsForReleaseOrCancellation(t *testing.T) {
	body := []byte("staged response")
	for _, cancelRequest := range []bool{false, true} {
		name := "release"
		if cancelRequest {
			name = "cancel"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeRelayTestFile(t, dir, "hold", nil)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			resp := &http.Response{
				Request:       httptest.NewRequestWithContext(ctx, http.MethodGet, "/bulk-change-evidence", nil),
				Body:          io.NopCloser(bytes.NewReader(body)),
				ContentLength: int64(len(body)),
			}
			done := make(chan error, 1)
			go func() { done <- observeEvidenceTransfer(resp, dir) }()
			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
			for {
				if _, err := os.Stat(filepath.Join(dir, "headers")); err == nil {
					break
				} else if !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
				select {
				case err := <-done:
					t.Fatalf("hold ended before headers were observed: %v", err)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case <-ticker.C:
				}
			}
			select {
			case err := <-done:
				t.Fatalf("hold ended before release or cancellation: %v", err)
			case <-time.After(150 * time.Millisecond):
			}
			if cancelRequest {
				cancel()
			} else if err := os.Remove(filepath.Join(dir, "hold")); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if cancelRequest {
					if !errors.Is(err, context.Canceled) {
						t.Fatalf("held transfer returned %v, want context canceled", err)
					}
				} else if err != nil {
					t.Fatal(err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("held transfer did not end")
			}
			got, err := io.ReadAll(resp.Body)
			if err != nil || !bytes.Equal(got, body) {
				t.Fatalf("hold changed response body: %q, %v", got, err)
			}
		})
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
	client.Timeout = 5 * time.Second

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
