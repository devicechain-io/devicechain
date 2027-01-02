// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-update-management/model"
	"github.com/devicechain-io/dc-update-management/sbom"
)

const FeedPath = "PUT /updates/advisories/{request}"

func RegisterFeed(mux *http.ServeMux, api *model.Api, validator ValidatorSource, policy PolicySource) {
	if api.SBOMPreview.Enabled {
		h := New(api, validator, policy, 2)
		mux.HandleFunc(FeedPath, h.feed)
		mux.HandleFunc("PUT /updates/artifacts/{token}/sbom", h.putParts)
		mux.HandleFunc("GET /updates/sboms/{revision}", h.getParts)
	}
}

func (h *Handler) feed(w http.ResponseWriter, r *http.Request) {
	ctx, ok := h.partsContext(w, r, model.SBOMImport)
	if !ok {
		return
	}
	id := r.PathValue("request")
	if core.ValidateToken(id) != nil {
		refuse(w, r, http.StatusBadRequest, "invalid request ID")
		return
	}
	if !h.reserveImport(w, r, sbom.MaxFeedBytes) {
		return
	}
	defer func() { <-h.slots }()
	lease, err := h.api.BeginFeed(ctx, id)
	if errors.Is(err, model.ErrImportBusy) || errors.Is(err, model.ErrImportConflict) {
		refuse(w, r, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		refuse(w, r, http.StatusServiceUnavailable, "could not reserve import")
		return
	}

	stream := h.importStream(w, r.WithContext(ctx), lease, sbom.MaxFeedBytes)
	// Drain a rejected document through the same cap to bind its entire digest.
	var feed *sbom.Feed
	var parseErr error
	if !lease.Replay() {
		feed, parseErr = sbom.ParseFeed(stream)
	}
	_, readErr := io.Copy(io.Discard, stream)
	var digest, rejection string
	switch {
	case errors.Is(readErr, errBodyTooLong):
		rejection = "feed exceeds 20 MiB"
	case readErr != nil || (r.ContentLength >= 0 && stream.n != r.ContentLength):
		rejection = "incomplete feed upload"
	default:
		digest = model.DigestPrefix + hex.EncodeToString(stream.hash.Sum(nil))
		if parseErr != nil {
			rejection = "invalid advisory snapshot"
		}
	}
	rejection, err = lease.Finish(ctx, digest, rejection, feed)
	switch {
	case errors.Is(err, model.ErrImportConflict), errors.Is(err, model.ErrImportLost):
		refuse(w, r, http.StatusConflict, err.Error())
	case err != nil:
		refuse(w, r, http.StatusServiceUnavailable, "could not record import")
	case errors.Is(readErr, errBodyTooLong):
		refuse(w, r, http.StatusRequestEntityTooLarge, rejection)
	case rejection != "":
		refuse(w, r, http.StatusBadRequest, rejection)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (h *Handler) importStream(w http.ResponseWriter, r *http.Request, lease *model.FeedLease, limit int64) *streamReader {
	ctx := r.Context()
	start := time.Now()
	return &streamReader{
		ctx: ctx, src: r.Body, rc: http.NewResponseController(w), hash: sha256.New(),
		max: limit, idle: h.idle, deadline: start.Add(h.window(limit)),
		nextBeat: start.Add(model.FeedRenewal), renew: func() error { return lease.Renew(ctx) },
	}
}

func (h *Handler) partsContext(w http.ResponseWriter, r *http.Request, op model.SBOMOperation) (context.Context, bool) {
	claims, ok := h.authenticate(w, r)
	if !ok {
		return nil, false
	}
	ctx := core.WithTenant(auth.WithClaims(r.Context(), claims), claims.Tenant)
	if err := h.api.AuthorizeSBOM(ctx, op); err != nil {
		refuse(w, r, http.StatusForbidden, "import forbidden")
		return nil, false
	}
	return ctx, true
}

func (h *Handler) reserveImport(w http.ResponseWriter, r *http.Request, limit int64) bool {
	if r.ContentLength > limit {
		refuse(w, r, http.StatusRequestEntityTooLarge, "import exceeds size limit")
		return false
	}
	select {
	case h.slots <- struct{}{}:
		return true
	default:
		refuse(w, r, http.StatusTooManyRequests, "both import slots busy")
		return false
	}
}
