// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package evidenceexport

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/evidencekeys"
	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/bulkevidence"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// The pinned v1 body is the core package's golden vector: tenant "tenant-a", change
// "change-1", issued by "instance-1". The fixture rebinds the issuer to the keyring's, so
// the keyring's real signature over it is the only thing that decides verification.
const (
	fixtureTenant = "tenant-a"
	fixtureChange = "change-1"
)

func pinnedBody(t testing.TB) (body string, m bulkevidence.Manifest) {
	t.Helper()
	vector, err := os.ReadFile("../../../core/bulkevidence/golden_test.go")
	if err != nil {
		t.Fatal(err)
	}
	_, wire, ok := strings.Cut(string(vector), "const goldenBundle = `")
	body, tail, okTrailer := strings.Cut(wire, "{\"manifest\":")
	if !ok || !okTrailer {
		t.Fatal("missing pinned evidence fixture")
	}
	trailer, _, _ := strings.Cut("{\"manifest\":"+tail, "\n")
	var pinned bulkevidence.Trailer
	if err := json.Unmarshal([]byte(trailer), &pinned); err != nil {
		t.Fatal(err)
	}
	return body, pinned.Manifest
}

// fakeSource is the evidence model as the service sees it: tenant-scoped by context. Only
// tenant-a's change-1 exists. It records every call so a test can prove a refused caller
// reached no read and no capture.
type fakeSource struct {
	t        testing.TB
	body     string
	manifest bulkevidence.Manifest

	mu         sync.Mutex
	statuses   []string // tenant/token per status call
	captures   []string // tenant/token per capture call
	statusErr  error
	captureErr error
	// extra is written after the body, before the capture returns, to grow a staged file.
	extra int
	// block, when set, is waited on inside the capture (after the first body bytes).
	block chan struct{}
	// entered is signalled when a capture starts.
	entered chan struct{}
}

func newFakeSource(t testing.TB) *fakeSource {
	body, m := pinnedBody(t)
	return &fakeSource{t: t, body: body, manifest: m}
}

func (s *fakeSource) FleetEvidenceStatus(ctx context.Context, token string) (string, error) {
	tenant, _ := core.TenantFromContext(ctx)
	s.mu.Lock()
	s.statuses = append(s.statuses, tenant+"/"+token)
	err := s.statusErr
	s.mu.Unlock()
	if tenant != fixtureTenant || token != fixtureChange {
		return "", nil
	}
	return "OPEN", err
}

func (s *fakeSource) WriteFleetEvidenceBody(ctx context.Context, token, issuer string, w io.Writer) (bulkevidence.BodySummary, error) {
	tenant, _ := core.TenantFromContext(ctx)
	s.mu.Lock()
	s.captures = append(s.captures, tenant+"/"+token)
	err, extra, block, entered := s.captureErr, s.extra, s.block, s.entered
	s.mu.Unlock()
	if tenant != fixtureTenant || token != fixtureChange {
		return bulkevidence.BodySummary{}, gorm.ErrRecordNotFound
	}
	body := strings.ReplaceAll(s.body, "instance-1", issuer)
	if _, werr := io.WriteString(w, body[:10]); werr != nil {
		return bulkevidence.BodySummary{}, werr
	}
	if entered != nil {
		entered <- struct{}{}
	}
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return bulkevidence.BodySummary{}, ctx.Err()
		}
	}
	if _, werr := io.WriteString(w, body[10:]); werr != nil {
		return bulkevidence.BodySummary{}, werr
	}
	if extra > 0 {
		if _, werr := w.Write(bytes.Repeat([]byte{'x'}, extra)); werr != nil {
			return bulkevidence.BodySummary{}, werr
		}
	}
	if err != nil {
		return bulkevidence.BodySummary{}, err
	}
	m := s.manifest
	return bulkevidence.BodySummary{IssuerID: issuer, TenantID: m.TenantID, ChangeToken: m.ChangeToken,
		CapturedAt: m.CapturedAt, Counts: m.Counts, BodyBytes: int64(len(body)),
		BodySHA256: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(body)))}, nil
}

func (s *fakeSource) calls() (statuses, captures []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.statuses...), append([]string(nil), s.captures...)
}

// countingSigner wraps the real keyring and counts what reached it.
type countingSigner struct {
	Signer
	mu      sync.Mutex
	issuers int
	signs   int
	signErr error
}

func (c *countingSigner) Issuer(ctx context.Context) (string, error) {
	c.mu.Lock()
	c.issuers++
	c.mu.Unlock()
	return c.Signer.Issuer(ctx)
}

func (c *countingSigner) Sign(ctx context.Context, body bulkevidence.BodySummary) ([]byte, error) {
	c.mu.Lock()
	c.signs++
	err := c.signErr
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return c.Signer.Sign(ctx, body)
}

func (c *countingSigner) counts() (int, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.issuers, c.signs
}

// newKeyring is the real keyring over the real envelope-encrypting secret store, on SQLite.
func newKeyring(t testing.TB) *evidencekeys.Keyring {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file::memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	// One connection: every connection to file::memory: is a database of its own.
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = pool.Close() })
	if err := rdb.RegisterTenantScoping(db); err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&secrets.Secret{}); err != nil {
		t.Fatal(err)
	}
	root := make([]byte, 32)
	_, _ = rand.Read(root)
	kek, err := secrets.NewInstanceKeyProvider(root)
	if err != nil {
		t.Fatal(err)
	}
	return evidencekeys.New(secrets.NewStore(db, kek))
}

type fakeStanding struct {
	mu      sync.Mutex
	members map[string]bool
	err     error
	asked   [][]string
	// sessions records the sign-ins each call asked about.
	sessions [][]model.PrincipalSession
	// ended names sign-ins that are over: a member asked about one does not qualify.
	ended map[string]bool
	// revokeAfter, when positive, empties members once that many calls have been answered:
	// a grant removed while the caller's export is staging.
	revokeAfter int
	// block, when set, holds every call until it is closed; inflight and peak count the
	// calls held at once.
	block    chan struct{}
	inflight int
	peak     int
}

func (f *fakeStanding) PrincipalSessionStanding(ctx context.Context, sessions []model.PrincipalSession, authorities []string) (map[model.PrincipalSession]bool, error) {
	tenant, _ := core.TenantFromContext(ctx)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.block != nil {
		f.inflight++
		f.peak = max(f.peak, f.inflight)
		f.mu.Unlock()
		select {
		case <-f.block:
		case <-ctx.Done():
		}
		f.mu.Lock()
		f.inflight--
	}
	if f.revokeAfter > 0 && len(f.asked) == f.revokeAfter {
		f.members = map[string]bool{}
	}
	f.asked = append(f.asked, authorities)
	f.sessions = append(f.sessions, sessions)
	if f.err != nil {
		return nil, f.err
	}
	out := map[model.PrincipalSession]bool{}
	for _, s := range sessions {
		out[s] = f.members[tenant+"/"+s.Principal] && s.Sid != "" && !f.ended[s.Sid]
	}
	return out, nil
}

func (f *fakeStanding) calls() (asked, peak int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.asked), f.peak
}

func accessClaims(tenant, user string) *auth.Claims {
	return &auth.Claims{Tenant: tenant, Username: user, TokenType: auth.TokenTypeAccess, SessionID: auth.SessionID("sid-" + user),
		Authorities: []string{string(auth.DeviceRead), string(auth.FleetExportEvidence)}}
}

func claimsContext(c *auth.Claims) context.Context {
	return core.WithTenant(auth.WithClaims(context.Background(), c), c.Tenant)
}

// harness is one service over real keys and spool, a fake source, and a standing check in
// which tenant-a/alice qualifies.
type harness struct {
	svc      *Service
	source   *fakeSource
	signer   *countingSigner
	keys     *evidencekeys.Keyring
	spool    *Spool
	standing *fakeStanding
	active   func(context.Context, string) bool
	issuer   string
}

func newHarness(t testing.TB) *harness {
	t.Helper()
	h := &harness{source: newFakeSource(t), keys: newKeyring(t),
		standing: &fakeStanding{members: map[string]bool{fixtureTenant + "/alice": true}}}
	issuer, err := h.keys.Initialize(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	h.issuer = issuer
	h.signer = &countingSigner{Signer: h.keys}
	h.spool, err = OpenSpool(t.TempDir(), MinSpoolBytes)
	if err != nil {
		t.Fatal(err)
	}
	h.active = func(context.Context, string) bool { return true }
	h.build()
	return h
}

func (h *harness) build() {
	h.svc = New(Options{Source: h.source, Signer: h.signer, Spool: h.spool,
		TenantActive: func(ctx context.Context, tenant string) bool { return h.active(ctx, tenant) },
		Standing:     func() model.PrincipalSessionStandingChecker { return h.standing }})
	// A short wait keeps the refusal cases fast; the cold-cache test restores the real one.
	h.svc.wait = 50 * time.Millisecond
}

func (h *harness) trust(t testing.TB) bulkevidence.Trust {
	t.Helper()
	raw, err := h.keys.TrustBundle(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	trust, err := bulkevidence.ParseTrust(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	return trust
}
