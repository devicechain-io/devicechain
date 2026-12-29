// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package buildingpictures

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

const Path = "PUT /buildings/{token}/pictures/{sha256}"

var (
	checkSlot = make(chan struct{}, 1)
	digest    = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type Handler struct {
	api     *model.Api
	bearer  auth.BearerAuth
	preview bool
	storage model.PictureStorage
	confirm func(context.Context) bool
}

func New(api *model.Api, validator func() *auth.Validator, policy func() *auth.PlanePolicy,
	preview bool, storage model.PictureStorage, confirm func(context.Context) bool) *Handler {
	bearer := auth.BearerAuth{Plane: auth.PlaneUpload, Verify: auth.AccessVerifier(validator), Policy: policy}
	return &Handler{api, bearer, preview, storage, confirm}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Close early refusals without draining the pending body.
	if r.ContentLength != 0 {
		w.Header().Set("Connection", "close")
	}
	if !h.preview {
		http.NotFound(w, r)
		return
	}
	user, err := h.bearer.Authenticate(r)
	if err != nil || user.Tenant == "" {
		http.Error(w, "tenant login required", 401)
		return
	}
	c := user.Claims
	ctx := core.WithTenant(auth.WithClaims(r.Context(), c), user.Tenant)
	if auth.Authorize(ctx, auth.DeviceWrite) != nil || core.IsSystemContext(ctx) ||
		control.FromClaims(c, false) != control.ClassManual || c.Username == "" {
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
	dst, err := h.api.PictureTarget(ctx, token, h.storage)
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
	select {
	case checkSlot <- struct{}{}:
		defer func() { <-checkSlot }()
	default:
		w.Header().Set("Retry-After", "5")
		http.Error(w, "another picture upload is in progress, retry shortly", 503)
		return
	}
	body := uploadBody{r.Body, http.NewResponseController(w), time.Now().Add(5 * time.Minute), 0}
	hash := sha256.New()
	// CheckPNG caps the stream at MaxBytes plus one EOF probe.
	p, err := CheckPNG(io.TeeReader(&body, hash))
	_ = body.rc.SetReadDeadline(time.Time{})
	switch {
	case errors.Is(err, ErrTooLarge):
		http.Error(w, ErrTooLarge.Error(), 413)
		return
	case errors.Is(err, os.ErrDeadlineExceeded), time.Now().After(body.deadline):
		http.Error(w, "upload timed out", 408)
		return
	case err != nil:
		http.Error(w, "send one still, non-interlaced PNG at up to 8 bits per sample and 20 million pixels", 422)
		return
	case r.ContentLength >= 0 && body.n != r.ContentLength:
		http.Error(w, "body length mismatch", 400)
		return
	case fmt.Sprintf("%x", hash.Sum(nil)) != sum:
		http.Error(w, "SHA-256 mismatch", 422)
		return
	}
	w.Header().Del("Connection")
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

type uploadBody struct {
	io.Reader
	rc       *http.ResponseController
	deadline time.Time
	n        int64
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
	n, err := b.Reader.Read(buf)
	b.n += int64(n)
	return n, err
}

func fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		http.Error(w, "building not found", 404)
	case errors.Is(err, rdb.ErrTenantPurged):
		http.Error(w, "tenant unavailable", 403)
	case errors.Is(err, model.ErrPictureBusy):
		w.Header().Set("Retry-After", "5")
		http.Error(w, "picture lease unavailable, retry shortly", 409)
	default:
		http.Error(w, "picture storage unavailable", 503)
	}
}
