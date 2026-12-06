// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package evidenceexport

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/bulkevidence"
	"github.com/devicechain-io/dc-microservice/core"
	"gorm.io/gorm"
)

const (
	DownloadPath = "/bulk-change-evidence"
	TrustPath    = "/bulk-change-evidence/trust"
	apiPrefix    = "/api/device-management"
	requestLimit = 2 * time.Minute
	captureLimit = 30 * time.Second
)

var (
	errBusy         = errors.New("EVIDENCE_BUSY")
	errInvalidToken = errors.New("invalid bulk change token")
)

type Source interface {
	FleetEvidenceStatus(context.Context, string) (string, error)
	WriteFleetEvidenceBody(context.Context, string, string, io.Writer) (bulkevidence.BodySummary, error)
}

type Keys interface {
	Issuer(context.Context) (string, error)
	Sign(context.Context, bulkevidence.BodySummary) ([]byte, error)
	TrustBundle(context.Context) ([]byte, error)
}

type Service struct {
	source       Source
	keys         Keys
	tenantActive func(context.Context, string) bool
	standing     model.PrincipalStandingChecker

	mu      sync.Mutex
	exports map[string]struct{}
}

func New(source Source, keys Keys, tenantActive func(context.Context, string) bool, standing model.PrincipalStandingChecker) *Service {
	return &Service{source: source, keys: keys, tenantActive: tenantActive, standing: standing, exports: make(map[string]struct{})}
}

func (s *Service) authorize(ctx context.Context) (string, error) {
	c, ok := auth.ClaimsFromContext(ctx)
	if !ok || c == nil {
		return "", auth.ErrUnauthenticated
	}
	tenant, _ := core.TenantFromContext(ctx)
	if c.TokenType != auth.TokenTypeAccess || tenant == "" || c.Tenant != tenant || core.IsSystemContext(ctx) ||
		auth.IsAgentOrigin(c) || strings.HasPrefix(c.Subject, auth.ServiceAccountSubjectPrefix) {
		return "", auth.ErrForbidden
	}
	if _, scoped := auth.ScopeFromContext(ctx); scoped {
		return "", auth.ErrScopeUnsupported
	}
	if err := auth.Authorize(ctx, auth.DeviceRead); err != nil {
		return "", err
	}
	if err := auth.Authorize(ctx, auth.FleetExportEvidence); err != nil {
		return "", err
	}
	if err := s.checkTenant(ctx, tenant); err != nil {
		return "", err
	}
	if s.standing == nil {
		return "", model.ErrFleetEvidenceUnavailable
	}
	principal := c.Email
	if principal == "" {
		principal = c.Username
	}
	answer, err := s.standing.PrincipalStanding(ctx, []string{principal}, []string{string(auth.DeviceRead), string(auth.FleetExportEvidence)})
	if err != nil {
		return "", model.ErrFleetEvidenceUnavailable
	}
	if !answer[principal] {
		return "", auth.ErrForbidden
	}
	return tenant, nil
}

func (s *Service) checkTenant(ctx context.Context, tenant string) error {
	if s == nil || s.tenantActive == nil || ctx.Err() != nil || !s.tenantActive(ctx, tenant) {
		return model.ErrFleetEvidenceUnavailable
	}
	return nil
}

type Metadata struct {
	EvidenceState string
	DownloadRoute *string
	Code          *string
}

func (s *Service) lookup(ctx context.Context, token string) (string, error) {
	if core.ValidateToken(token) != nil {
		return "", errInvalidToken
	}
	state, err := s.source.FleetEvidenceStatus(ctx, token)
	if err == nil && state == "" {
		return "", gorm.ErrRecordNotFound
	}
	return state, err
}

// Metadata is an advisory lookup. It does not provision signing keys.
func (s *Service) Metadata(ctx context.Context, token string) (*Metadata, error) {
	if _, err := s.authorize(ctx); err != nil {
		return nil, err
	}
	state, err := s.lookup(ctx, token)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	meta := &Metadata{EvidenceState: state}
	if err != nil {
		code, _ := refusal(err)
		meta.Code = &code
	} else {
		route := apiPrefix + DownloadPath + "?token=" + url.QueryEscape(token)
		meta.DownloadRoute = &route
	}
	return meta, nil
}

func (s *Service) admit(tenant string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, busy := s.exports[tenant]; busy || len(s.exports) >= 2 {
		return false
	}
	s.exports[tenant] = struct{}{}
	return true
}

func (s *Service) release(tenant string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.exports, tenant)
}

func refusal(err error) (string, int) {
	switch {
	case errors.Is(err, auth.ErrForbidden), errors.Is(err, auth.ErrScopeUnsupported):
		return "forbidden", http.StatusForbidden
	case errors.Is(err, gorm.ErrRecordNotFound):
		return "EVIDENCE_NOT_FOUND", http.StatusNotFound
	case errors.Is(err, model.ErrFleetEvidenceNotReady):
		return model.ErrFleetEvidenceNotReady.Error(), http.StatusConflict
	case errors.Is(err, model.ErrFleetEvidencePurged):
		return model.ErrFleetEvidencePurged.Error(), http.StatusGone
	case errors.Is(err, model.ErrFleetEvidenceTooLarge), errors.Is(err, bulkevidence.ErrLimit):
		return model.ErrFleetEvidenceTooLarge.Error(), http.StatusRequestEntityTooLarge
	case errors.Is(err, errBusy):
		return errBusy.Error(), http.StatusTooManyRequests
	case errors.Is(err, errInvalidToken):
		return errInvalidToken.Error(), http.StatusBadRequest
	default:
		return model.ErrFleetEvidenceUnavailable.Error(), http.StatusServiceUnavailable
	}
}

func refuse(w http.ResponseWriter, err error) {
	code, status := refusal(err)
	http.Error(w, code, status)
}

// Handler serves both evidence and public trust on the authenticated data plane.
func (s *Service) Handler(bearer auth.BearerAuth) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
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
		tenant, err := s.authorize(ctx)
		if err != nil {
			refuse(w, err)
			return
		}

		rc := http.NewResponseController(w)
		deadline, _ := ctx.Deadline()
		if err := rc.SetWriteDeadline(deadline); err != nil && !errors.Is(err, http.ErrNotSupported) {
			refuse(w, err)
			return
		}
		defer rc.SetWriteDeadline(time.Time{})
		if r.URL.Path == TrustPath {
			raw, err := s.keys.TrustBundle(ctx)
			if err != nil {
				refuse(w, err)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
			_, _ = w.Write(raw)
			return
		}
		s.download(ctx, w, tenant, r.URL.Query().Get("token"))
	})
}

func (s *Service) download(ctx context.Context, w http.ResponseWriter, tenant, token string) {
	if !s.admit(tenant) {
		refuse(w, errBusy)
		return
	}
	defer s.release(tenant)
	captureCtx, cancel := context.WithTimeout(ctx, captureLimit)
	defer cancel()
	if _, err := s.lookup(captureCtx, token); err != nil {
		refuse(w, err)
		return
	}
	file, err := s.stage(captureCtx, tenant, token)
	if err != nil {
		refuse(w, err)
		return
	}
	defer closeSpool(file)
	cancel()

	info, err := file.Stat()
	if err == nil {
		_, err = file.Seek(0, io.SeekStart)
	}
	if err != nil {
		refuse(w, err)
		return
	}
	if err := s.checkTenant(ctx, tenant); err != nil {
		refuse(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", "attachment; filename=bulk-change.dcevidence")
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	_, _ = io.Copy(w, file)
}

func closeSpool(file *os.File) {
	_ = file.Close()
	if runtime.GOOS == "windows" {
		_ = os.Remove(file.Name())
	}
}

func (s *Service) stage(ctx context.Context, tenant, token string) (_ *os.File, err error) {
	issuer, err := s.keys.Issuer(ctx)
	if err != nil {
		return nil, err
	}
	file, err := os.CreateTemp("", "dc-bulk-evidence-*")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			closeSpool(file)
		}
	}()
	// Unlink on Linux so the kernel releases the spool if the process exits.
	if runtime.GOOS != "windows" {
		if err := os.Remove(file.Name()); err != nil {
			_ = file.Close()
			_ = os.Remove(file.Name())
			return nil, err
		}
	}
	body, err := s.source.WriteFleetEvidenceBody(ctx, token, issuer, file)
	if err != nil {
		return nil, err
	}
	if err := s.checkTenant(ctx, tenant); err != nil {
		return nil, err
	}
	trailer, err := s.keys.Sign(ctx, body)
	if err != nil {
		return nil, err
	}
	if _, err := file.Write(trailer); err != nil {
		return nil, err
	}
	return file, nil
}
