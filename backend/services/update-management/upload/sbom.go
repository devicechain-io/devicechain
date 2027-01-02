// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package upload

import (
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
		mux.HandleFunc(FeedPath, New(api, validator, policy, 2).feed)
	}
}

func (h *Handler) feed(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.authenticate(w, r)
	if !ok {
		return
	}
	ctx := core.WithTenant(auth.WithClaims(r.Context(), claims), claims.Tenant)
	if err := h.api.AuthorizeSBOM(ctx, model.SBOMImport); err != nil {
		refuse(w, r, http.StatusForbidden, "feed import forbidden")
		return
	}
	id := r.PathValue("request")
	if core.ValidateToken(id) != nil {
		refuse(w, r, http.StatusBadRequest, "invalid request ID")
		return
	}
	if r.ContentLength > sbom.MaxFeedBytes {
		refuse(w, r, http.StatusRequestEntityTooLarge, "feed exceeds 20 MiB")
		return
	}
	select {
	case h.slots <- struct{}{}:
		defer func() { <-h.slots }()
	default:
		refuse(w, r, http.StatusTooManyRequests, "both import slots busy")
		return
	}
	lease, err := h.api.BeginFeed(ctx, id)
	if errors.Is(err, model.ErrImportBusy) || errors.Is(err, model.ErrImportConflict) {
		refuse(w, r, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		refuse(w, r, http.StatusServiceUnavailable, "could not reserve import")
		return
	}

	start := time.Now()
	stream := &streamReader{
		ctx: ctx, src: r.Body, rc: http.NewResponseController(w), hash: sha256.New(),
		max: sbom.MaxFeedBytes, idle: h.idle, deadline: start.Add(h.window(sbom.MaxFeedBytes)),
		nextBeat: start.Add(model.FeedRenewal), renew: func() error { return lease.Renew(ctx) },
	}
	// Drain a rejected document through the same cap to bind its entire digest.
	var parseErr error
	if !lease.Replay() {
		_, parseErr = sbom.ParseFeed(stream)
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
	rejection, err = lease.Finish(ctx, digest, rejection)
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
