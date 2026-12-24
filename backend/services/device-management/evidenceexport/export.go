// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package evidenceexport serves signed bulk-change evidence on the tenant data plane: the
// advisory metadata query and the authenticated download. Both pass one authorization
// check. Publishing the instance's public trust and initializing its issuer are the
// operator's, on the admin plane (admin.go); nothing here can create an issuer or a key.
package evidenceexport

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/bulkevidence"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

const (
	// DownloadPath is the route on device-management's HTTP surface. The public front ends
	// forward /api/device-management/<path> to it unchanged, query included.
	DownloadPath = "/bulk-change-evidence"
	// PublicDownloadPrefix is the instance-relative route the metadata advertises.
	PublicDownloadPrefix = "/api/device-management" + DownloadPath

	// requestLimit bounds one download end to end, the transfer included.
	requestLimit = 2 * time.Minute
	// captureLimit bounds the part that holds a database connection and a lock: the
	// snapshot read, staging and signing. A slow recipient only holds its spool slot.
	captureLimit = 30 * time.Second
	// lifecycleWait is how long a check waits for a cold tenant-lifecycle cache to warm
	// before refusing. The lifecycle read is fail-closed: an unverified tenant is refused.
	lifecycleWait = 3 * time.Second
)

// The stable refusal codes. A code is the whole plain-text body of a refused download and
// the metadata's code field; the CLI matches them exactly.
var (
	ErrNotFound = errors.New("EVIDENCE_NOT_FOUND")
	ErrBusy     = errors.New("EVIDENCE_BUSY")
)

// errRequestBody refuses a download request that declares a body. The download reads none,
// and on HTTP/1 the server would read an unconsumed small body before sending the response,
// so a client that declares one and never sends it would hold the handler, its staged file
// and its export slot past the request's deadline.
var errRequestBody = errors.New("a download request carries no body")

// Source reads one tenant's operation. Every read is tenant-scoped by the caller's context.
type Source interface {
	FleetEvidenceStatus(ctx context.Context, token string) (string, error)
	WriteFleetEvidenceBody(ctx context.Context, token, issuerID string, dst io.Writer) (bulkevidence.BodySummary, error)
}

// Signer is the instance keyring as the download uses it: it reads the existing issuer and
// signs. Neither call creates an issuer or a key.
type Signer interface {
	Issuer(ctx context.Context) (string, error)
	Sign(ctx context.Context, body bulkevidence.BodySummary) ([]byte, error)
}

// Options are the service's dependencies. A nil Signer, Spool, TenantActive or Standing
// leaves the service built and refusing every download with EVIDENCE_UNAVAILABLE.
type Options struct {
	Source Source
	Signer Signer
	Spool  *Spool
	// TenantActive reports a fresh, successful answer that the tenant is active and that
	// its data is not being erased here. It must not block; the service waits for it.
	TenantActive func(ctx context.Context, tenant string) bool
	// Standing returns the checker that confirms, with user-management, that the sign-in
	// the caller's token descends from is still open and its membership and grants still
	// qualify. It is read per request, so late wiring is seen.
	Standing func() model.PrincipalSessionStandingChecker
}

// Service is the tenant-plane evidence surface of one replica.
type Service struct {
	opts Options
	// wait is lifecycleWait; tests shorten it.
	wait time.Duration

	mu      sync.Mutex
	exports map[string]struct{}
	// vouching is each tenant's gate on the remote half of the authorization.
	vouching map[string]*vouchGate
}

// vouchGate bounds one tenant's remote authorizations in flight; refs counts the callers
// holding or waiting on it, so the gate is dropped with its last caller.
type vouchGate struct {
	slots chan struct{}
	refs  int
}

// authPerTenant is how many remote authorizations (the tenant-lifecycle fence and the
// user-management standing call) one tenant may have in flight on a replica, across both
// surfaces. The rest wait for a turn: the export limits protect the capture and the spool,
// and this protects the shared database and user-management from one tenant's callers.
const authPerTenant = 2

// New builds the service. It never fails: a missing dependency is a refusal at use.
func New(opts Options) *Service {
	return &Service{opts: opts, wait: lifecycleWait, exports: make(map[string]struct{}),
		vouching: make(map[string]*vouchGate)}
}

// The authorization is the one check both tenant surfaces pass before anything reads evidence:
//   - a verified human ACCESS token for the tenant in context (no service, agent-origin,
//     service-account, identity or system caller) that names its sign-in (a "sid" claim);
//   - a whole-tenant membership (a scoped one is refused);
//   - device:read and fleet:export-evidence on the token;
//   - an active tenant whose data is not being erased (fail-closed);
//   - the same two authorities held NOW, by a current enabled whole-tenant membership,
//     through the sign-in the token descends from, as user-management answers it, so a
//     token minted before a revocation, a sign-out, or a delete and re-create of its
//     email is refused.
//
// It is the local half (claims) and then the remote half (vouch), always both, in that
// order. A surface may refuse on what it already holds between the two, so a request that
// cannot be served costs no database or user-management call.

// claims is the local half of the authorization: the token alone. It returns the tenant and the
// token's username with the sign-in it descends from.
//
// A token without a sid is refused here: standing is asked about the sign-in, and there is no
// fallback to the email alone. Every person's access token user-management mints names its
// sign-in, so only a token that is not a person's own session lacks one.
func (s *Service) claims(ctx context.Context) (string, model.PrincipalSession, error) {
	none := model.PrincipalSession{}
	c, ok := auth.ClaimsFromContext(ctx)
	if !ok || c == nil {
		return "", none, auth.ErrUnauthenticated
	}
	tenant, _ := core.TenantFromContext(ctx)
	if c.TokenType != auth.TokenTypeAccess || tenant == "" || c.Tenant != tenant || core.IsSystemContext(ctx) ||
		auth.IsAgentOrigin(c) || strings.HasPrefix(c.Subject, auth.ServiceAccountSubjectPrefix) || c.Username == "" ||
		c.SessionID == "" {
		return "", none, auth.ErrForbidden
	}
	if _, scoped := auth.ScopeFromContext(ctx); scoped {
		return "", none, auth.ErrScopeUnsupported
	}
	if err := auth.Authorize(ctx, auth.DeviceRead); err != nil {
		return "", none, err
	}
	if err := auth.Authorize(ctx, auth.FleetExportEvidence); err != nil {
		return "", none, err
	}
	return tenant, model.PrincipalSession{Principal: c.Username, Sid: string(c.SessionID)}, nil
}

// vouch is the remote half of the authorization: the tenant's lifecycle and the caller's standing,
// taken under the tenant's authorization gate.
func (s *Service) vouch(ctx context.Context, tenant string, who model.PrincipalSession) error {
	done, err := s.enterVouch(ctx, tenant)
	if err != nil {
		return err
	}
	defer done()
	if err := s.checkTenant(ctx, tenant); err != nil {
		return err
	}
	return s.checkStanding(ctx, who)
}

// checkStanding asks user-management whether the sign-in who's token descends from is still
// open and holds both authorities now.
func (s *Service) checkStanding(ctx context.Context, who model.PrincipalSession, extra ...string) error {
	var standing model.PrincipalSessionStandingChecker
	if s.opts.Standing != nil {
		standing = s.opts.Standing()
	}
	if standing == nil {
		return model.ErrFleetEvidenceUnavailable
	}
	answer, err := standing.PrincipalSessionStanding(ctx, []model.PrincipalSession{who},
		append([]string{string(auth.DeviceRead), string(auth.FleetExportEvidence)}, extra...))
	if err != nil {
		return model.ErrFleetEvidenceUnavailable
	}
	if !answer[who] {
		return auth.ErrForbidden
	}
	return nil
}

// enterVouch waits for one of the tenant's authPerTenant turns. The returned func gives
// the turn back; a caller whose context ends while waiting is refused as unavailable.
func (s *Service) enterVouch(ctx context.Context, tenant string) (func(), error) {
	s.mu.Lock()
	g := s.vouching[tenant]
	if g == nil {
		g = &vouchGate{slots: make(chan struct{}, authPerTenant)}
		s.vouching[tenant] = g
	}
	g.refs++
	s.mu.Unlock()
	leave := func() {
		s.mu.Lock()
		if g.refs--; g.refs == 0 {
			delete(s.vouching, tenant)
		}
		s.mu.Unlock()
	}
	select {
	case g.slots <- struct{}{}:
		return func() { <-g.slots; leave() }, nil
	case <-ctx.Done():
		leave()
		return nil, model.ErrFleetEvidenceUnavailable
	}
}

// checkTenant waits up to lifecycleWait for a fresh answer that the tenant is active.
func (s *Service) checkTenant(ctx context.Context, tenant string) error {
	if s.opts.TenantActive == nil {
		return model.ErrFleetEvidenceUnavailable
	}
	deadline := time.Now().Add(s.wait)
	for {
		if ctx.Err() != nil {
			return model.ErrFleetEvidenceUnavailable
		}
		if s.opts.TenantActive(ctx, tenant) {
			return nil
		}
		if time.Now().After(deadline) {
			return model.ErrFleetEvidenceUnavailable
		}
		select {
		case <-ctx.Done():
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// Metadata is the advisory answer of the GraphQL query. It never signs or stages. It is nil
// for a token that names no bulk change in the caller's tenant, malformed tokens included,
// exactly as for one that exists only in another tenant. An authorization failure is an
// error, never a Metadata.
type Metadata struct {
	EvidenceState string
	DownloadRoute *string
	Code          *string
}

func (s *Service) lookup(ctx context.Context, token string) (string, error) {
	if core.ValidateToken(token) != nil {
		return "", ErrNotFound
	}
	if s.opts.Source == nil {
		return "", model.ErrFleetEvidenceUnavailable
	}
	state, err := s.opts.Source.FleetEvidenceStatus(ctx, token)
	if err == nil && state == "" {
		return "", ErrNotFound
	}
	return state, err
}

// Metadata answers the GraphQL field. A malformed token is absent for every caller the
// token alone authorizes, so it is answered before the remote half of the check.
func (s *Service) Metadata(ctx context.Context, token string) (*Metadata, error) {
	tenant, who, err := s.claims(ctx)
	if err != nil {
		return nil, err
	}
	if core.ValidateToken(token) != nil {
		return nil, nil
	}
	if err := s.vouch(ctx, tenant, who); err != nil {
		return nil, err
	}
	state, err := s.lookup(ctx, token)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	meta := &Metadata{EvidenceState: state}
	if err != nil {
		code, _ := refusal(err)
		meta.Code = &code
		return meta, nil
	}
	route := DownloadRoute(token)
	meta.DownloadRoute = &route
	return meta, nil
}

// DownloadRoute is the instance-relative route for one change's evidence.
func DownloadRoute(token string) string {
	return PublicDownloadPrefix + "?" + url.Values{"token": {token}}.Encode()
}

func (s *Service) admit(tenant string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, busy := s.exports[tenant]; busy || len(s.exports) >= MaxActive {
		return false
	}
	s.exports[tenant] = struct{}{}
	return true
}

// busy reports, without taking anything, whether admit would refuse tenant now. It lets a
// download that would be refused skip the remote checks; admit still decides.
func (s *Service) busy(tenant string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, taken := s.exports[tenant]
	return taken || len(s.exports) >= MaxActive
}

func (s *Service) release(tenant string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.exports, tenant)
}

// refusal maps an error to its stable code and HTTP status. Anything not named is
// EVIDENCE_UNAVAILABLE: a failure is never reported as a plausible answer.
func refusal(err error) (string, int) {
	switch {
	case errors.Is(err, auth.ErrUnauthenticated):
		return "authentication required", http.StatusUnauthorized
	case errors.Is(err, auth.ErrForbidden), errors.Is(err, auth.ErrScopeUnsupported):
		return "forbidden", http.StatusForbidden
	case errors.Is(err, ErrNotFound), errors.Is(err, gorm.ErrRecordNotFound):
		return ErrNotFound.Error(), http.StatusNotFound
	case errors.Is(err, model.ErrFleetEvidenceNotReady):
		return model.ErrFleetEvidenceNotReady.Error(), http.StatusConflict
	case errors.Is(err, model.ErrFleetEvidencePurged):
		return model.ErrFleetEvidencePurged.Error(), http.StatusGone
	case errors.Is(err, model.ErrFleetEvidenceTooLarge), errors.Is(err, bulkevidence.ErrLimit):
		return model.ErrFleetEvidenceTooLarge.Error(), http.StatusRequestEntityTooLarge
	case errors.Is(err, ErrBusy):
		return ErrBusy.Error(), http.StatusTooManyRequests
	case errors.Is(err, errRequestBody):
		return errRequestBody.Error(), http.StatusBadRequest
	default:
		return model.ErrFleetEvidenceUnavailable.Error(), http.StatusServiceUnavailable
	}
}

func refuse(w http.ResponseWriter, err error) {
	code, status := refusal(err)
	if status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable {
		w.Header().Set("Retry-After", "5")
	}
	http.Error(w, code, status)
}

// Handler serves DownloadPath. bearer is the data plane's: a tenant access token, verified,
// with the plane's audience policy.
func (s *Service) Handler(bearer auth.BearerAuth) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		if r.URL.Path != DownloadPath {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if r.ContentLength != 0 {
			// Closing the connection is what keeps the refusal itself from waiting on the
			// body: the server reads an unconsumed body only on a connection it reuses.
			w.Header().Set("Connection", "close")
			refuse(w, errRequestBody)
			return
		}
		result, err := bearer.Authenticate(r)
		if err != nil {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		ctx := core.WithTenant(auth.WithClaims(r.Context(), result.Claims), result.Tenant)
		ctx, cancel := context.WithTimeout(ctx, requestLimit)
		defer cancel()
		// Everything the replica can refuse on its own is refused before the remote half of
		// the check: the token's claims, a malformed change token, and a busy slot.
		tenant, who, err := s.claims(ctx)
		if err != nil {
			refuse(w, err)
			return
		}
		token := r.URL.Query().Get("token")
		if core.ValidateToken(token) != nil {
			refuse(w, ErrNotFound)
			return
		}
		if s.busy(tenant) {
			refuse(w, ErrBusy)
			return
		}
		if err := s.vouch(ctx, tenant, who); err != nil {
			refuse(w, err)
			return
		}
		rc := http.NewResponseController(w)
		deadline, _ := ctx.Deadline()
		if err := rc.SetWriteDeadline(deadline); err != nil && !errors.Is(err, http.ErrNotSupported) {
			refuse(w, err)
			return
		}
		s.download(ctx, w, tenant, who, token)
	})
}

func (s *Service) download(ctx context.Context, w http.ResponseWriter, tenant string, who model.PrincipalSession, token string) {
	if !s.admit(tenant) {
		refuse(w, ErrBusy)
		return
	}
	defer s.release(tenant)
	captureCtx, cancel := context.WithTimeout(ctx, captureLimit)
	defer cancel()
	if _, err := s.lookup(captureCtx, token); err != nil {
		refuse(w, err)
		return
	}
	// A firmware change's evidence names the artifact it installs, so the caller's standing now must
	// include reading artifacts as well.
	var extra []string
	if firmware, ok := s.opts.Source.(interface {
		FleetEvidenceExtraAuthorities(ctx context.Context, token string) ([]string, error)
	}); ok {
		var err error
		if extra, err = firmware.FleetEvidenceExtraAuthorities(captureCtx, token); err != nil {
			refuse(w, err)
			return
		}
	}
	file, err := s.stage(captureCtx, tenant, token)
	if err != nil {
		log.Warn().Err(err).Str("tenant", tenant).Msg("Bulk-change evidence download refused before any byte was sent.")
		refuse(w, err)
		return
	}
	defer file.discard()
	cancel()
	// The length served is the length counted through the slot, and it must be the file's.
	info, err := file.file.Stat()
	if err == nil && info.Size() != file.written {
		err = errors.New("staged evidence length disagrees with its count")
	}
	if err == nil {
		_, err = file.file.Seek(0, io.SeekStart)
	}
	if err != nil {
		refuse(w, err)
		return
	}
	// The last checks before the first byte: a tenant deleted or fenced, or a grant
	// revoked, while this file was staged gets nothing.
	if err := s.checkTenant(ctx, tenant); err != nil {
		refuse(w, err)
		return
	}
	if err := s.recheckStanding(ctx, tenant, who, extra...); err != nil {
		refuse(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", "attachment; filename=bulk-change.dcevidence")
	w.Header().Set("Content-Length", strconv.FormatInt(file.written, 10))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.Copy(w, io.LimitReader(file.file, file.written))
}

// recheckStanding is the standing half of vouch again, under the tenant's gate.
func (s *Service) recheckStanding(ctx context.Context, tenant string, who model.PrincipalSession, extra ...string) error {
	done, err := s.enterVouch(ctx, tenant)
	if err != nil {
		return err
	}
	defer done()
	return s.checkStanding(ctx, who, extra...)
}

// stage captures, commits, signs and stages the complete file. The capture's transaction
// commits inside WriteFleetEvidenceBody, so its connection is back in the pool before the
// signer's short lock transaction starts.
func (s *Service) stage(ctx context.Context, tenant, token string) (_ *spoolFile, err error) {
	if s.opts.Signer == nil || s.opts.Spool == nil {
		return nil, model.ErrFleetEvidenceUnavailable
	}
	issuer, err := s.opts.Signer.Issuer(ctx)
	if err != nil {
		return nil, err
	}
	file, err := s.opts.Spool.create()
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			file.discard()
		}
	}()
	body, err := s.opts.Source.WriteFleetEvidenceBody(ctx, token, issuer, file)
	if err != nil {
		return nil, err
	}
	if err := s.checkTenant(ctx, tenant); err != nil {
		return nil, err
	}
	trailer, err := s.opts.Signer.Sign(ctx, body)
	if err != nil {
		return nil, err
	}
	if _, err := file.Write(trailer); err != nil {
		return nil, err
	}
	return file, nil
}
