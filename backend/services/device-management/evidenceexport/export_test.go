// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package evidenceexport

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/evidencekeys"
	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/bulkevidence"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// download runs one request through the real handler with a bearer whose verifier returns
// claims as given (the bearer itself is proven by the main package's served tests).
func download(s *Service, c *auth.Claims, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.Header.Set("Authorization", "Bearer fixture")
	s.Handler(auth.BearerAuth{Verify: func(string, func(string) string) (*auth.Claims, string, error) {
		return c, c.Tenant, nil
	}}).ServeHTTP(w, r)
	return w
}

const fixturePath = DownloadPath + "?token=" + fixtureChange

type writeDeadlineRecorder struct {
	*httptest.ResponseRecorder
	deadline             time.Time
	deadlineAtFirstWrite time.Time
}

func (w *writeDeadlineRecorder) SetWriteDeadline(deadline time.Time) error {
	w.deadline = deadline
	return nil
}

func (w *writeDeadlineRecorder) Write(p []byte) (int, error) {
	if w.Body.Len() == 0 {
		w.deadlineAtFirstWrite = w.deadline
	}
	return w.ResponseRecorder.Write(p)
}

func TestDownloadSetsWriteDeadlineBeforeSendingEvidence(t *testing.T) {
	h := newHarness(t)
	w := &writeDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	deadline := time.Now().Add(requestLimit / 2)
	ctx, cancel := context.WithDeadline(t.Context(), deadline)
	defer cancel()
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, fixturePath, nil)
	r.Header.Set("Authorization", "Bearer fixture")
	h.svc.Handler(auth.BearerAuth{Verify: func(string, func(string) string) (*auth.Claims, string, error) {
		return accessClaims(fixtureTenant, "alice"), fixtureTenant, nil
	}}).ServeHTTP(w, r)
	if w.Code != http.StatusOK || w.Body.Len() == 0 {
		t.Fatalf("download = %d %q, want an evidence body", w.Code, w.Body)
	}
	if !w.deadlineAtFirstWrite.Equal(deadline) {
		t.Fatalf("write deadline at first body write = %v, want request deadline %v", w.deadlineAtFirstWrite, deadline)
	}
}

// The positive control every refusal below is measured against: alice in tenant-a gets a
// complete file, signed by the instance key, that the offline verifier accepts for
// tenant-a and change-1, and refuses for tenant-b.
func TestADownloadIsACompleteSignedFileTheVerifierAccepts(t *testing.T) {
	h := newHarness(t)
	w := download(h.svc, accessClaims(fixtureTenant, "alice"), fixturePath)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d %q", w.Code, w.Body)
	}
	for header, want := range map[string]string{
		"Content-Type": "application/octet-stream", "Cache-Control": "private, no-store",
		"Content-Disposition": "attachment; filename=bulk-change.dcevidence", "X-Content-Type-Options": "nosniff",
	} {
		if got := w.Header().Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
	if got := w.Header().Get("Content-Length"); got != strconv.Itoa(w.Body.Len()) {
		t.Fatalf("Content-Length %s for %d bytes", got, w.Body.Len())
	}
	raw := w.Body.Bytes()
	result, err := bulkevidence.Verify(bytes.NewReader(raw), h.trust(t),
		bulkevidence.Expected{IssuerID: h.issuer, TenantID: fixtureTenant, ChangeToken: fixtureChange})
	if err != nil {
		t.Fatalf("the served file does not verify: %v", err)
	}
	if result.Manifest.TenantID != fixtureTenant || result.Manifest.IssuerID != h.issuer {
		t.Fatalf("verified manifest %+v", result.Manifest)
	}
	if _, err := bulkevidence.Verify(bytes.NewReader(raw), h.trust(t),
		bulkevidence.Expected{IssuerID: h.issuer, TenantID: "tenant-b"}); err == nil {
		t.Fatal("the file verified for another tenant")
	}
	if live := h.spool.live.Load(); live != 0 {
		t.Fatalf("%d staged files outlived the response", live)
	}
	if !h.svc.admit(fixtureTenant) {
		t.Fatal("the download kept its slot")
	}
}

// Every refusal of the shared check happens before any evidence read, any capture, any
// issuer read and any signature, on both tenant surfaces.
func TestBothSurfacesRefuseBeforeReadingAnything(t *testing.T) {
	for name, tc := range map[string]struct {
		alter func(*harness, *auth.Claims)
		want  int
		// bearerTenant is the tenant the bearer resolves, when it differs from the claim's.
		bearerTenant string
		// system runs the metadata in a system context (no HTTP request can carry one).
		system bool
	}{
		"missing export grant": {want: 403, alter: func(_ *harness, c *auth.Claims) {
			c.Authorities = []string{string(auth.DeviceRead)}
		}},
		"missing device read": {want: 403, alter: func(_ *harness, c *auth.Claims) {
			c.Authorities = []string{string(auth.FleetExportEvidence)}
		}},
		"service token":  {want: 403, alter: func(_ *harness, c *auth.Claims) { c.TokenType = auth.TokenTypeService }},
		"identity token": {want: 403, alter: func(_ *harness, c *auth.Claims) { c.TokenType = auth.TokenTypeIdentity }},
		"service account": {want: 403, alter: func(_ *harness, c *auth.Claims) {
			c.Subject = auth.ServiceAccountSubject("ci")
		}},
		"agent origin":  {want: 403, alter: func(_ *harness, c *auth.Claims) { c.ClientId = "agent" }},
		"scoped member": {want: 403, alter: func(_ *harness, c *auth.Claims) { c.ScopeAnchors = []string{"group:floor"} }},
		// Standing would vouch for an empty name here, so only the claim check refuses it.
		"no username": {want: 403, alter: func(h *harness, c *auth.Claims) {
			c.Username = ""
			h.standing.members[fixtureTenant+"/"] = true
		}},
		// Every person's access token names its sign-in. One that does not is refused
		// locally: there is no fallback to the email-bound answer.
		"no session id": {want: 403, alter: func(_ *harness, c *auth.Claims) { c.SessionID = "" }},
		// The member still qualifies by email, but the sign-in this token descends from is
		// over (signed out, or its identity deleted and its email re-created).
		"sign-in ended since the token was minted": {want: 403, alter: func(h *harness, c *auth.Claims) {
			h.standing.ended = map[string]bool{string(c.SessionID): true}
		}},
		"standing revoked since the token was minted": {want: 403, alter: func(h *harness, _ *auth.Claims) {
			h.standing.members = map[string]bool{}
		}},
		"standing unanswerable": {want: 503, alter: func(h *harness, _ *auth.Claims) {
			h.standing.err = errors.New("user-management down")
		}},
		"standing not wired": {want: 503, alter: func(h *harness, _ *auth.Claims) {
			h.svc.opts.Standing = func() model.PrincipalSessionStandingChecker { return nil }
		}},
		"tenant not active": {want: 503, alter: func(h *harness, _ *auth.Claims) {
			h.active = func(context.Context, string) bool { return false }
		}},
		// alice is a member of tenant-b too, with both grants, so only the token's own tenant
		// claim stands between a tenant-a token and tenant-b's data.
		"tenant mismatch": {want: 403, alter: func(h *harness, _ *auth.Claims) {
			h.standing.members["tenant-b/alice"] = true
		}, bearerTenant: "tenant-b"},
		"system context": {want: 0, alter: func(*harness, *auth.Claims) {}, system: true},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			c := accessClaims(fixtureTenant, "alice")
			tc.alter(h, c)
			tenant := c.Tenant
			if tc.bearerTenant != "" {
				tenant = tc.bearerTenant
			}
			ctx := core.WithTenant(auth.WithClaims(context.Background(), c), tenant)
			if tc.system {
				ctx = core.WithSystemContext(ctx)
			}
			if meta, err := h.svc.Metadata(ctx, fixtureChange); err == nil || meta != nil {
				t.Fatalf("metadata answered %+v, %v", meta, err)
			}
			if !tc.system {
				w := httptest.NewRecorder()
				r := httptest.NewRequest(http.MethodGet, fixturePath, nil)
				r.Header.Set("Authorization", "Bearer fixture")
				h.svc.Handler(auth.BearerAuth{Verify: func(string, func(string) string) (*auth.Claims, string, error) {
					return c, tenant, nil
				}}).ServeHTTP(w, r)
				if w.Code != tc.want {
					t.Fatalf("download = %d %q, want %d", w.Code, w.Body, tc.want)
				}
			}
			statuses, captures := h.source.calls()
			issuers, signs := h.signer.counts()
			if len(statuses)+len(captures)+issuers+signs != 0 {
				t.Fatalf("a refused caller reached statuses=%v captures=%v issuer=%d sign=%d", statuses, captures, issuers, signs)
			}
		})
	}
}

// The standing check asks user-management for both authorities, not just one, about the
// sign-in the token descends from, not just its email.
func TestStandingIsAskedForBothAuthorities(t *testing.T) {
	h := newHarness(t)
	if _, err := h.svc.Metadata(claimsContext(accessClaims(fixtureTenant, "alice")), fixtureChange); err != nil {
		t.Fatal(err)
	}
	want := []string{string(auth.DeviceRead), string(auth.FleetExportEvidence)}
	if len(h.standing.asked) != 1 || strings.Join(h.standing.asked[0], ",") != strings.Join(want, ",") {
		t.Fatalf("standing asked for %v, want %v", h.standing.asked, want)
	}
	wantSession := []model.PrincipalSession{{Principal: "alice", Sid: "sid-alice"}}
	if !slices.Equal(h.standing.sessions[0], wantSession) {
		t.Fatalf("standing asked about %v, want %v", h.standing.sessions[0], wantSession)
	}
}

// A token without a sid is refused before user-management is asked anything.
func TestASidlessTokenNeverReachesStanding(t *testing.T) {
	h := newHarness(t)
	c := accessClaims(fixtureTenant, "alice")
	c.SessionID = ""
	if _, err := h.svc.Metadata(claimsContext(c), fixtureChange); !errors.Is(err, auth.ErrForbidden) {
		t.Fatalf("metadata err = %v, want forbidden", err)
	}
	if w := download(h.svc, c, fixturePath); w.Code != http.StatusForbidden {
		t.Fatalf("download = %d %q, want 403", w.Code, w.Body)
	}
	if asked, _ := h.standing.calls(); asked != 0 {
		t.Fatalf("standing was asked %d times for a sid-less token", asked)
	}
}

// A token that names no change in the caller's tenant is null on the metadata and
// EVIDENCE_NOT_FOUND on the download, whether it exists in another tenant or nowhere or is
// malformed, and none of them reaches a capture, the issuer or the signer.
func TestAForeignOrUnknownTokenIsAbsentAndReachesNoCapture(t *testing.T) {
	h := newHarness(t)
	h.standing.members["tenant-b/bob"] = true
	bob := accessClaims("tenant-b", "bob")
	for _, token := range []string{fixtureChange, "nowhere", "bad token!"} {
		meta, err := h.svc.Metadata(claimsContext(bob), token)
		if err != nil || meta != nil {
			t.Fatalf("%q: metadata = %+v, %v; want null", token, meta, err)
		}
		w := download(h.svc, bob, DownloadPath+"?token="+strings.ReplaceAll(token, " ", "%20"))
		if w.Code != http.StatusNotFound || strings.TrimSpace(w.Body.String()) != "EVIDENCE_NOT_FOUND" {
			t.Fatalf("%q: download = %d %q", token, w.Code, w.Body)
		}
	}
	_, captures := h.source.calls()
	issuers, signs := h.signer.counts()
	if len(captures)+issuers+signs != 0 {
		t.Fatalf("an absent token reached captures=%v issuer=%d sign=%d", captures, issuers, signs)
	}
}

func TestMetadataReportsStableCodesAndTheRoute(t *testing.T) {
	h := newHarness(t)
	ctx := claimsContext(accessClaims(fixtureTenant, "alice"))
	meta, err := h.svc.Metadata(ctx, fixtureChange)
	if err != nil || meta == nil || meta.Code != nil || meta.EvidenceState != "OPEN" || meta.DownloadRoute == nil ||
		*meta.DownloadRoute != "/api/device-management/bulk-change-evidence?token=change-1" {
		t.Fatalf("metadata = %+v, %v", meta, err)
	}
	for statusErr, code := range map[error]string{
		model.ErrFleetEvidenceNotReady: "EVIDENCE_NOT_READY", model.ErrFleetEvidencePurged: "EVIDENCE_PURGED",
		bulkevidence.ErrLimit: "EVIDENCE_TOO_LARGE", errors.New("anything else"): "EVIDENCE_UNAVAILABLE",
	} {
		h.source.statusErr = statusErr
		meta, err := h.svc.Metadata(ctx, fixtureChange)
		if err != nil || meta == nil || meta.Code == nil || *meta.Code != code || meta.DownloadRoute != nil {
			t.Fatalf("%v: metadata = %+v, %v; want code %s", statusErr, meta, err, code)
		}
	}
	if issuers, signs := h.signer.counts(); issuers+signs != 0 {
		t.Fatal("metadata reached the signer")
	}
}

// What fails after authorization fails before the first byte, with a code, no attachment,
// the slot released and nothing left staged.
func TestEveryFailureBeforeServingSendsOnlyACode(t *testing.T) {
	for name, tc := range map[string]struct {
		setup  func(*harness)
		status int
		code   string
	}{
		"not ready":         {func(h *harness) { h.source.statusErr = model.ErrFleetEvidenceNotReady }, 409, "EVIDENCE_NOT_READY"},
		"capture too large": {func(h *harness) { h.source.captureErr = model.ErrFleetEvidenceTooLarge }, 413, "EVIDENCE_TOO_LARGE"},
		"capture purged":    {func(h *harness) { h.source.captureErr = model.ErrFleetEvidencePurged }, 410, "EVIDENCE_PURGED"},
		"capture failed":    {func(h *harness) { h.source.captureErr = errors.New("connection reset") }, 503, "EVIDENCE_UNAVAILABLE"},
		"signer failed":     {func(h *harness) { h.signer.signErr = errors.New("seed mismatch") }, 503, "EVIDENCE_UNAVAILABLE"},
		"slot exceeded":     {func(h *harness) { h.spool.slot = 2048; h.source.extra = 4096 }, 413, "EVIDENCE_TOO_LARGE"},
		"no signer": {func(h *harness) {
			h.signer.Signer = nil
			h.svc.opts.Signer = nil
		}, 503, "EVIDENCE_UNAVAILABLE"},
		"no spool": {func(h *harness) { h.svc.opts.Spool = nil }, 503, "EVIDENCE_UNAVAILABLE"},
		"issuer not initialized": {func(h *harness) {
			h.signer.Signer = newKeyring(t)
		}, 503, "EVIDENCE_UNAVAILABLE"},
		"tenant deleted while staging": {func(h *harness) {
			calls := 0
			h.active = func(context.Context, string) bool { calls++; return calls < 2 }
		}, 503, "EVIDENCE_UNAVAILABLE"},
		"tenant deleted before serving": {func(h *harness) {
			calls := 0
			h.active = func(context.Context, string) bool { calls++; return calls < 3 }
		}, 503, "EVIDENCE_UNAVAILABLE"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			tc.setup(h)
			w := download(h.svc, accessClaims(fixtureTenant, "alice"), fixturePath)
			if w.Code != tc.status || strings.TrimSpace(w.Body.String()) != tc.code {
				t.Fatalf("download = %d %q, want %d %s", w.Code, w.Body, tc.status, tc.code)
			}
			if w.Header().Get("Content-Disposition") != "" || w.Header().Get("Cache-Control") != "private, no-store" {
				t.Fatalf("refusal headers %v", w.Header())
			}
			if live := h.spool.live.Load(); live != 0 {
				t.Fatalf("%d staged files outlived the refusal", live)
			}
			if !h.svc.admit(fixtureTenant) {
				t.Fatal("the refusal kept its slot")
			}
		})
	}
}

// The signer is never reached for a capture that did not complete, and a tenant check sits
// between the capture and the signature.
func TestNothingIsSignedUnlessTheCaptureCompletedAndTheTenantIsStillActive(t *testing.T) {
	h := newHarness(t)
	h.source.captureErr = model.ErrFleetEvidenceTooLarge
	download(h.svc, accessClaims(fixtureTenant, "alice"), fixturePath)
	if _, signs := h.signer.counts(); signs != 0 {
		t.Fatal("an incomplete capture was signed")
	}
	h = newHarness(t)
	calls := 0
	h.active = func(context.Context, string) bool { calls++; return calls < 2 }
	download(h.svc, accessClaims(fixtureTenant, "alice"), fixturePath)
	if _, signs := h.signer.counts(); signs != 0 {
		t.Fatal("a capture for a tenant deleted while staging was signed")
	}
}

// A cold lifecycle cache is waited for, not read as an answer either way.
func TestAColdLifecycleIsWaitedForAndThenRefused(t *testing.T) {
	h := newHarness(t)
	h.svc.wait = lifecycleWait
	warm := time.Now().Add(300 * time.Millisecond)
	h.active = func(context.Context, string) bool { return time.Now().After(warm) }
	if w := download(h.svc, accessClaims(fixtureTenant, "alice"), fixturePath); w.Code != http.StatusOK {
		t.Fatalf("a cache that warmed within the wait was refused: %d %q", w.Code, w.Body)
	}
	h = newHarness(t)
	h.svc.wait = lifecycleWait
	h.active = func(context.Context, string) bool { return false }
	start := time.Now()
	if w := download(h.svc, accessClaims(fixtureTenant, "alice"), fixturePath); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("a cache that never warmed = %d", w.Code)
	}
	if waited := time.Since(start); waited < lifecycleWait || waited > lifecycleWait+2*time.Second {
		t.Fatalf("waited %s for a cold lifecycle, want about %s", waited, lifecycleWait)
	}
}

func TestAdmissionIsOnePerTenantAndMaxActivePerReplica(t *testing.T) {
	s := New(Options{})
	if !s.admit("a") || s.admit("a") || !s.admit("b") || s.admit("c") {
		t.Fatal("admission ignored the tenant or the replica limit")
	}
	s.release("a")
	if !s.admit("c") {
		t.Fatal("a released slot stayed taken")
	}
}

func TestTheHandlerServesOnlyGETOnItsPath(t *testing.T) {
	h := newHarness(t)
	c := accessClaims(fixtureTenant, "alice")
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, fixturePath, nil)
	h.svc.Handler(auth.BearerAuth{}).ServeHTTP(w, r)
	if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != http.MethodGet {
		t.Fatalf("POST = %d", w.Code)
	}
	if w := download(h.svc, c, DownloadPath+"/trust"); w.Code != http.StatusNotFound {
		t.Fatalf("a sub-path = %d", w.Code)
	}
	w = httptest.NewRecorder()
	h.svc.Handler(auth.BearerAuth{Verify: func(string, func(string) string) (*auth.Claims, string, error) {
		return nil, "", errors.New("bad signature")
	}}).ServeHTTP(w, httptest.NewRequest(http.MethodGet, fixturePath, nil))
	if w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") != "Bearer" {
		t.Fatalf("no credential = %d %v", w.Code, w.Header())
	}
}

// A replica whose secret store has no evidence table (its migration not applied, or a store
// that cannot be reached) refuses with EVIDENCE_UNAVAILABLE, and so does the operator plane:
// nothing falls back to signing without the instance key.
func TestAnUnmigratedSignerStoreRefusesEverywhere(t *testing.T) {
	h := newHarness(t)
	db, err := gorm.Open(sqlite.Open("file::memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := db.DB()
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = pool.Close() })
	kek, err := secrets.NewInstanceKeyProvider(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	unmigrated := evidencekeys.New(secrets.NewStore(db, kek))
	h.signer.Signer = unmigrated
	w := download(h.svc, accessClaims(fixtureTenant, "alice"), fixturePath)
	if w.Code != http.StatusServiceUnavailable || strings.TrimSpace(w.Body.String()) != "EVIDENCE_UNAVAILABLE" {
		t.Fatalf("download over an unmigrated store = %d %q", w.Code, w.Body)
	}
	op := NewOperator(unmigrated)
	if _, err := op.Initialize(operatorContext("*")); err == nil {
		t.Fatal("initialize over an unmigrated store succeeded")
	}
	if _, _, err := op.Trust(operatorContext("*")); err == nil {
		t.Fatal("trust over an unmigrated store succeeded")
	}
	if live := h.spool.live.Load(); live != 0 {
		t.Fatalf("%d staged files outlived the refusal", live)
	}
}

type firmwareSource struct{ *fakeSource }

func (firmwareSource) FleetEvidenceExtraAuthorities(context.Context, string) ([]string, error) {
	return []string{string(auth.ArtifactRead)}, nil
}

// A firmware change's evidence names its artifact, so the live standing check just before the first byte
// also asks for artifact:read; an ordinary change's asks for the two it always did.
func TestFirmwareDownloadAsksStandingForArtifactRead(t *testing.T) {
	h := newHarness(t)
	if w := download(h.svc, accessClaims(fixtureTenant, "alice"), fixturePath); w.Code != http.StatusOK {
		t.Fatalf("ordinary status %d", w.Code)
	}
	ordinary := h.standing.asked[len(h.standing.asked)-1]
	if slices.Contains(ordinary, string(auth.ArtifactRead)) {
		t.Fatalf("an ordinary change asked for %v", ordinary)
	}
	h.svc.opts.Source = firmwareSource{h.source}
	if w := download(h.svc, accessClaims(fixtureTenant, "alice"), fixturePath); w.Code != http.StatusOK {
		t.Fatalf("firmware status %d", w.Code)
	}
	last := h.standing.asked[len(h.standing.asked)-1]
	if !slices.Contains(last, string(auth.ArtifactRead)) || !slices.Contains(last, string(auth.FleetExportEvidence)) {
		t.Fatalf("the last standing check asked for %v", last)
	}
}
