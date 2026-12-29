// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package buildingpictures

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
)

const ReadPath = "GET /buildings/{token}/pictures/{pictureToken}"

// Read authorizes even conditional requests. A token can belong to an
// earlier publication, so look up the immutable picture under its building.
func (h *Handler) Read(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	ctx, _ := h.login(w, r, auth.DeviceRead)
	if ctx == nil {
		return
	}
	if !auth.CanReadInstalledPosition(ctx) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	building, token := r.PathValue("token"), r.PathValue("pictureToken")
	if core.ValidateToken(building) != nil || core.ValidateToken(token) != nil {
		http.NotFound(w, r)
		return
	}
	select {
	case readSlots <- struct{}{}:
		defer func() { <-readSlots }() // on an aborted transfer too
	default:
		busy(w)
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	deadline, _ := ctx.Deadline()
	rc := http.NewResponseController(w)
	if err := rc.SetWriteDeadline(deadline); err != nil && !errors.Is(err, http.ErrNotSupported) {
		http.Error(w, "cannot set picture deadline", 503)
		return
	}
	target, err := h.api.PictureTarget(ctx, building, h.storage)
	if err != nil {
		fail(w, err)
		return
	}
	p, ref, err := target.ReadyPicture(token)
	if err != nil {
		fail(w, err)
		return
	}
	size := int64(p.SizeBytes)
	if size <= 0 || size > MaxBytes || !digest.MatchString(p.SHA256) {
		http.Error(w, "invalid picture metadata", 503)
		return
	}
	body, info, err := target.Open(ctx, ref)
	if err != nil {
		http.Error(w, "picture unavailable", 503)
		return
	}
	defer body.Close()
	if info.Size != size || info.Key != ref.Key {
		http.Error(w, "unexpected picture metadata", 503)
		return
	}
	etag := `"` + p.SHA256 + `"`
	w.Header().Set("ETag", etag)
	for _, line := range r.Header.Values("If-None-Match") {
		for part := range strings.SplitSeq(line, ",") {
			tag := strings.TrimSpace(part)
			if tag == "*" || strings.TrimPrefix(tag, "W/") == etag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}

	// Withhold the last byte until length, EOF and digest agree. Even a
	// client that stops at Content-Length must see an incomplete transfer
	// if storage returns a different object after the headers go out.
	sum := sha256.New()
	src := io.TeeReader(body, sum)
	if _, err := io.CopyN(w, src, size-1); err != nil {
		panic(http.ErrAbortHandler)
	}
	last, err := io.ReadAll(io.LimitReader(src, 2))
	if err != nil || len(last) != 1 || hex.EncodeToString(sum.Sum(nil)) != p.SHA256 || ctx.Err() != nil {
		panic(http.ErrAbortHandler)
	}
	if _, err := w.Write(last); err != nil {
		panic(http.ErrAbortHandler)
	}
}
