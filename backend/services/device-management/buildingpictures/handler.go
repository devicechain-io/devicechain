// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package buildingpictures

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"sync"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

const Path = "PUT /buildings/{token}/pictures/{sha256}"

// maxUploads bounds the picture bytes one pod holds in memory, about 80 MB.
const maxUploads = 4

var (
	uploads   = admission{tenants: make(map[string]bool)}
	checkSlot = make(chan struct{}, 1) // one decoder at a time, never held over the network
	checkWait = 10 * time.Second
	readSlots = make(chan struct{}, 16) // downloads at a time in one pod
	digest    = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// admission lets maxUploads tenants in, each with one upload, so a slow sender
// costs only its own tenant's place.
type admission struct {
	mu      sync.Mutex
	tenants map[string]bool
}

func (a *admission) enter(tenant string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.tenants[tenant] || len(a.tenants) >= maxUploads {
		return false
	}
	a.tenants[tenant] = true
	return true
}

func (a *admission) leave(tenant string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.tenants, tenant)
}

type Handler struct {
	api     *model.Api
	bearer  auth.BearerAuth
	preview bool
	storage model.PictureStorage
	confirm func(context.Context) bool
	check   func(io.Reader) (Picture, error)
}

func New(api *model.Api, validator func() *auth.Validator, policy func() *auth.PlanePolicy,
	preview bool, storage model.PictureStorage, confirm func(context.Context) bool) *Handler {
	bearer := auth.BearerAuth{Plane: auth.PlaneUpload, Verify: auth.AccessVerifier(validator), Policy: policy}
	return &Handler{api, bearer, preview, storage, confirm, CheckPNG}
}

func (h *Handler) login(w http.ResponseWriter, r *http.Request, right auth.Authority) (context.Context, *auth.Claims) {
	if !h.preview {
		http.NotFound(w, r)
		return nil, nil
	}
	user, err := h.bearer.Authenticate(r)
	if err != nil || user.Tenant == "" {
		http.Error(w, "tenant login required", 401)
		return nil, nil
	}
	ctx := core.WithTenant(auth.WithClaims(r.Context(), user.Claims), user.Tenant)
	if auth.Authorize(ctx, right) != nil || core.IsSystemContext(ctx) {
		http.Error(w, "forbidden", 403)
		return nil, nil
	}
	return ctx, user.Claims
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Close early refusals without draining the pending body.
	if r.ContentLength != 0 {
		w.Header().Set("Connection", "close")
	}
	ctx, c := h.login(w, r, auth.DeviceWrite)
	if ctx == nil {
		return
	}
	if control.FromClaims(c, false) != control.ClassManual || c.Username == "" {
		http.Error(w, "forbidden", 403)
		return
	}
	if h.storage.Store == nil || h.confirm == nil || !h.confirm(ctx) {
		http.Error(w, "picture uploads unavailable", 503)
		return
	}
	token, sum := r.PathValue("token"), r.PathValue("sha256")
	if core.ValidateToken(token) != nil || !digest.MatchString(sum) {
		http.Error(w, "invalid building token or SHA-256", 400)
		return
	}
	dst, err := h.api.PictureUploadTarget(ctx, token, h.storage)
	if err != nil {
		fail(w, err)
		return
	}
	if r.ContentLength > MaxBytes {
		http.Error(w, ErrTooLarge.Error(), 413)
		return
	}
	if r.ContentLength == 0 {
		http.Error(w, "empty body", 400)
		return
	}
	if !uploads.enter(c.Tenant) {
		busy(w)
		return
	}
	defer uploads.leave(c.Tenant)
	body := uploadBody{r.Body, http.NewResponseController(w), time.Now().Add(5 * time.Minute)}
	data, err := io.ReadAll(io.LimitReader(&body, MaxBytes+1))
	_ = body.rc.SetReadDeadline(time.Time{})
	switch {
	case len(data) > MaxBytes:
		http.Error(w, ErrTooLarge.Error(), 413)
		return
	case errors.Is(err, os.ErrDeadlineExceeded):
		http.Error(w, "upload timed out", 408)
		return
	case err != nil || r.ContentLength >= 0 && int64(len(data)) != r.ContentLength:
		http.Error(w, "incomplete body", 400)
		return
	case fmt.Sprintf("%x", sha256.Sum256(data)) != sum:
		http.Error(w, "SHA-256 mismatch", 422)
		return
	}
	w.Header().Del("Connection")
	p, ok, err := h.checked(ctx, data)
	if !ok {
		busy(w)
		return
	}
	if err != nil {
		http.Error(w, "send one still, non-interlaced PNG at up to 8 bits per sample and 20 million pixels", 422)
		return
	}
	row, err := dst.Save(model.BuildingPicture{SHA256: p.SHA256, WidthPx: int32(p.Width), HeightPx: int32(p.Height), CreatedBy: c.Username}, p.Bytes)
	if err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"token": row.Token, "sha256": row.SHA256, "widthPx": row.WidthPx, "heightPx": row.HeightPx,
	})
}

// checked decodes the buffered picture alone. ok is false when the decoder stayed busy.
func (h *Handler) checked(ctx context.Context, data []byte) (p Picture, ok bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, checkWait)
	defer cancel()
	select {
	case checkSlot <- struct{}{}:
		defer func() { <-checkSlot }()
	case <-ctx.Done():
		return Picture{}, false, nil
	}
	p, err = h.check(bytes.NewReader(data))
	return p, true, err
}

func busy(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "5")
	http.Error(w, "too many pictures in transfer, retry shortly", 503)
}

type uploadBody struct {
	io.Reader
	rc       *http.ResponseController
	deadline time.Time
}

func (b *uploadBody) Read(buf []byte) (int, error) {
	now := time.Now()
	if !now.Before(b.deadline) {
		return 0, os.ErrDeadlineExceeded
	}
	end := now.Add(30 * time.Second)
	if end.After(b.deadline) {
		end = b.deadline
	}
	if err := b.rc.SetReadDeadline(end); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return 0, err
	}
	return b.Reader.Read(buf)
}

func fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		http.Error(w, "building not found", 404)
	case errors.Is(err, auth.ErrForbidden):
		http.Error(w, "forbidden", 403)
	case errors.Is(err, rdb.ErrTenantPurged):
		http.Error(w, "tenant unavailable", 403)
	case errors.Is(err, model.ErrPictureQuota):
		http.Error(w, model.ErrPictureQuota.Error(), http.StatusInsufficientStorage)
	case errors.Is(err, model.ErrPictureBusy):
		w.Header().Set("Retry-After", "5")
		http.Error(w, "picture lease unavailable, retry shortly", 409)
	default:
		http.Error(w, "picture storage unavailable", 503)
	}
}
