// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-update-management/model"
	"github.com/devicechain-io/dc-update-management/sbom"
	"gorm.io/gorm"
)

func (h *Handler) putParts(w http.ResponseWriter, r *http.Request) {
	ctx, ok := h.partsContext(w, r, model.SBOMAttach)
	if !ok {
		return
	}
	token := r.PathValue("token")
	expected := r.URL.Query()["expectedRevision"]
	if core.ValidateToken(token) != nil || len(expected) != 1 || (expected[0] != "" && core.ValidateToken(expected[0]) != nil) {
		refuse(w, r, 400, "supply an artifact token and expectedRevision (empty for first upload)")
		return
	}
	if h.api.Blobs == nil {
		refuse(w, r, 503, "object store unavailable")
		return
	}
	if !h.reserveImport(w, r, sbom.MaxPartsBytes) {
		return
	}
	defer func() { <-h.slots }()
	lease, err := h.api.BeginParts(ctx, token)
	if err != nil {
		partsError(w, r, err)
		return
	}
	stream := h.importStream(w, r.WithContext(ctx), lease, sbom.MaxPartsBytes)
	body, err := io.ReadAll(stream)
	var revision string
	if err == nil && (r.ContentLength < 0 || stream.n == r.ContentLength) {
		revision, err = lease.AttachParts(ctx, expected[0], body)
	} else if !errors.Is(err, errBodyTooLong) && !errors.Is(err, model.ErrImportLost) {
		err = model.ErrInvalidParts
	}
	if err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupBudget)
		defer cancel()
		_, _ = lease.Finish(cleanup, "", "attachment failed", nil)
		partsError(w, r, err)
		return
	}
	w.Header().Set("Location", "/updates/sboms/"+revision)
	w.Header().Set("ETag", `"`+revision+`"`)
	w.WriteHeader(http.StatusCreated)
}

func (h *Handler) getParts(w http.ResponseWriter, r *http.Request) {
	ctx, ok := h.partsContext(w, r, model.SBOMRead)
	if !ok {
		return
	}
	id := r.PathValue("revision")
	if h.api.Blobs == nil {
		refuse(w, r, 503, "object store unavailable")
		return
	}
	body, err := h.api.PartsContent(ctx, id)
	if err != nil {
		partsError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(body)
}

func partsError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		refuse(w, r, 404, "artifact or revision not found")
	case errors.Is(err, model.ErrImportBusy), errors.Is(err, model.ErrImportLost), errors.Is(err, model.ErrPartsConflict):
		refuse(w, r, 409, err.Error())
	case errors.Is(err, errBodyTooLong):
		refuse(w, r, 413, "parts list exceeds 5 MiB")
	case errors.Is(err, model.ErrInvalidParts):
		refuse(w, r, 400, err.Error())
	default:
		refuse(w, r, 503, "parts list unavailable")
	}
}
