// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package evidenceexport

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/bulkevidence"
)

func TestOpenSpoolRefusesAnythingButAWritableBoundedDirectory(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "a-file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		dir      string
		capacity int64
	}{
		"relative":        {"spool", MinSpoolBytes},
		"unclean":         {dir + string(filepath.Separator) + "." + string(filepath.Separator) + "x", MinSpoolBytes},
		"missing":         {filepath.Join(dir, "missing"), MinSpoolBytes},
		"not a directory": {file, MinSpoolBytes},
	} {
		if _, err := OpenSpool(tc.dir, tc.capacity); err == nil {
			t.Errorf("%s: OpenSpool(%q, %d) accepted", name, tc.dir, tc.capacity)
		}
	}
	if _, err := OpenSpool(dir, MinSpoolBytes); err != nil {
		t.Fatalf("the positive control was refused: %v", err)
	}
}

func TestOpenSpoolRequiresFilesystemHeadroom(t *testing.T) {
	dir := t.TempDir()
	const floor = 288 << 20
	if _, err := OpenSpool(dir, floor-1); err == nil {
		t.Error("a spool one byte below 288 MiB was accepted")
	}
	if _, err := OpenSpool(dir, floor); err != nil {
		t.Errorf("a spool of 288 MiB was refused: %v", err)
	}
}

// The chart's two variables are the only way in. Unset is a named refusal, not a fallback
// to the system temporary directory (read-only on the default deployment).
func TestSpoolFromEnv(t *testing.T) {
	dir := t.TempDir()
	env := func(vars map[string]string) func(string) string {
		return func(k string) string { return vars[k] }
	}
	if _, err := SpoolFromEnv(env(nil)); !errors.Is(err, ErrSpoolNotConfigured) {
		t.Fatalf("unset = %v", err)
	}
	if _, err := SpoolFromEnv(env(map[string]string{SpoolDirEnv: dir, SpoolBytesEnv: "lots"})); err == nil {
		t.Fatal("a non-numeric size was accepted")
	}
	if _, err := SpoolFromEnv(env(map[string]string{SpoolDirEnv: dir, SpoolBytesEnv: "1048576"})); err == nil {
		t.Fatal("a spool smaller than its slots was accepted")
	}
	s, err := SpoolFromEnv(env(map[string]string{SpoolDirEnv: dir, SpoolBytesEnv: strconv.FormatInt(MinSpoolBytes, 10)}))
	if err != nil || s.dir != dir || s.slot != bulkevidence.MaxFileSize {
		t.Fatalf("spool = %+v, %v", s, err)
	}
}

// A container restart keeps its emptyDir: whatever a previous process staged is removed when
// the spool opens.
func TestOpenSpoolRemovesStaleStagedFiles(t *testing.T) {
	dir := t.TempDir()
	stale := filepath.Join(dir, "dc-bulk-evidence-123")
	other := filepath.Join(dir, "unrelated")
	for _, f := range []string{stale, other} {
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := OpenSpool(dir, MinSpoolBytes); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale staged file survived: %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("an unrelated file was removed: %v", err)
	}
}

// Staged files are private, counted against their slot whichever writer API reaches them,
// and gone once discarded.
func TestASpoolFileIsPrivateBoundedAndReleased(t *testing.T) {
	s, err := OpenSpool(t.TempDir(), MinSpoolBytes)
	if err != nil {
		t.Fatal(err)
	}
	s.slot = 8
	f, err := s.create()
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if names, _ := s.entries(); len(names) != 0 {
			t.Fatalf("a staged file has a name others can open: %v", names)
		}
		if info, err := f.file.Stat(); err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("staged file mode %v, %v; want 0600", info.Mode(), err)
		}
	}
	if _, err := io.WriteString(f, "12345"); err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(f, strings.NewReader("6789")); !errors.Is(err, bulkevidence.ErrLimit) {
		t.Fatalf("io.Copy wrote past the slot: %v", err)
	}
	if f.written != 5 || s.live.Load() != 1 {
		t.Fatalf("written=%d live=%d", f.written, s.live.Load())
	}
	f.discard()
	if err := f.file.Close(); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("close after first discard = %v, want os.ErrClosed (the staged file was already closed)", err)
	}
	f.discard()
	if s.live.Load() != 0 {
		t.Fatalf("live=%d after discard", s.live.Load())
	}
	if names, _ := s.entries(); len(names) != 0 {
		t.Fatalf("discarded file still named: %v", names)
	}
}

// Over a real listener: two downloads stage at once, a third is refused EVIDENCE_BUSY
// without staging, and a client that goes away mid-capture releases its slot and its file.
func TestOverARealListenerTheSpoolIsBoundedAndReleased(t *testing.T) {
	h := newHarness(t)
	h.standing.members["tenant-b/bob"] = true
	h.standing.members["tenant-c/carol"] = true
	block := make(chan struct{})
	h.source.block, h.source.entered = block, make(chan struct{}, 4)
	srv := httptest.NewServer(h.svc.Handler(auth.BearerAuth{Verify: func(token string, _ func(string) string) (*auth.Claims, string, error) {
		c := accessClaims(fixtureTenant, "alice")
		if token != "a" {
			c = accessClaims("tenant-"+token, map[string]string{"b": "bob", "c": "carol"}[token])
		}
		return c, c.Tenant, nil
	}}))
	defer srv.Close()
	get := func(ctx context.Context, who string) (*http.Response, error) {
		r, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+fixturePath, nil)
		r.Header.Set("Authorization", "Bearer "+who)
		return http.DefaultClient.Do(r)
	}
	// Tenant-a's capture blocks after its first bytes are staged.
	ctxA, cancelA := context.WithCancel(context.Background())
	doneA := make(chan error, 1)
	go func() {
		resp, err := get(ctxA, "a")
		if err == nil {
			resp.Body.Close()
		}
		doneA <- err
	}()
	<-h.source.entered
	if h.spool.live.Load() != 1 {
		t.Fatalf("live=%d while one capture is staged", h.spool.live.Load())
	}
	// Tenant-a already holds its tenant slot.
	resp, err := get(context.Background(), "a")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests || strings.TrimSpace(string(body)) != "EVIDENCE_BUSY" ||
		resp.Header.Get("Retry-After") == "" {
		t.Fatalf("second download for one tenant = %d %q", resp.StatusCode, body)
	}
	// Fill the replica's second slot directly, then a third tenant is refused.
	if !h.svc.admit("tenant-x") {
		t.Fatal("second replica slot unavailable")
	}
	resp, err = get(context.Background(), "c")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("third download = %d, want 429", resp.StatusCode)
	}
	h.svc.release("tenant-x")
	if _, captures := h.source.calls(); len(captures) != 1 {
		t.Fatalf("refused downloads captured: %v", captures)
	}
	// The client goes away mid-capture: the capture ends, the slot and the file are released.
	cancelA()
	<-doneA
	deadline := time.Now().Add(5 * time.Second)
	for (h.spool.live.Load() != 0 || !h.svc.admit(fixtureTenant)) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if h.spool.live.Load() != 0 {
		t.Fatalf("live=%d after the client went away", h.spool.live.Load())
	}
	h.svc.release(fixtureTenant)
	if _, signs := h.signer.counts(); signs != 0 {
		t.Fatal("an abandoned capture was signed")
	}
	// And the next download is complete and verifies.
	close(block)
	resp, err = get(context.Background(), "a")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentLength != int64(len(raw)) {
		t.Fatalf("download after release = %d, %d of %d bytes", resp.StatusCode, len(raw), resp.ContentLength)
	}
	if _, err := bulkevidence.Verify(bytes.NewReader(raw), h.trust(t),
		bulkevidence.Expected{IssuerID: h.issuer, TenantID: fixtureTenant}); err != nil {
		t.Fatal(err)
	}
}

// A recipient that stops reading is bounded by the request's write deadline: the transfer
// ends, and the slot and the staged file are released.
func TestASlowRecipientIsCutOffAndReleased(t *testing.T) {
	h := newHarness(t)
	h.source.extra = 0
	srv := httptest.NewUnstartedServer(h.svc.Handler(auth.BearerAuth{Verify: func(string, func(string) string) (*auth.Claims, string, error) {
		c := accessClaims(fixtureTenant, "alice")
		return c, c.Tenant, nil
	}}))
	srv.Start()
	defer srv.Close()
	r, _ := http.NewRequest(http.MethodGet, srv.URL+fixturePath, nil)
	r.Header.Set("Authorization", "Bearer a")
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	// Read only the headers, then abandon the body: the server finishes or fails its write and
	// releases what it held either way.
	resp.Body.Close()
	deadline := time.Now().Add(5 * time.Second)
	for (h.spool.live.Load() != 0 || !h.svc.admit(fixtureTenant)) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if h.spool.live.Load() != 0 {
		t.Fatalf("live=%d after the recipient left", h.spool.live.Load())
	}
}
