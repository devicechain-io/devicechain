// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	api "github.com/devicechain-io/dc-k8s/api/v1beta1"

	"github.com/devicechain-io/dc-fleet/commitpoint"
	"github.com/devicechain-io/dc-fleet/opjournal"
)

const (
	PermissionRequest = "operations:request"
	PermissionApprove = "operations:approve" // stepapproval.AuthorityApprove, which the commit counts
)

// maxEnableAreas is what an InstanceOperation holds.
const maxEnableAreas = 32

// operating serves next only where operations are on: with the provider console's own sign-in,
// the only one that proves a second factor and can be asked whether it still stands.
func (h *handler) operating(next projectHandler) projectHandler {
	if h.ops == nil {
		return unavailable
	}
	return next
}

// acting serves next only to a person at the console's own sign-in, whose standing was asked for
// this request. A bearer token is checked for its signature alone and outlives a sign-out, and an
// external sign-in cannot be asked about, so neither may change what is managed or in progress.
func (h *handler) acting(next projectHandler) projectHandler {
	return h.operating(func(w http.ResponseWriter, r *http.Request, project string, actor Actor) {
		if !actor.console {
			fail(w, http.StatusForbidden, "BuiltinSignInRequired")
			return
		}
		next(w, r, project, actor)
	})
}

func decodeBody(w http.ResponseWriter, r *http.Request, into any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	decoder.DisallowUnknownFields()
	if decoder.Decode(into) != nil || decoder.Decode(new(any)) != io.EOF {
		fail(w, http.StatusBadRequest, "InvalidRequest")
		return false
	}
	return true
}

func operationError(w http.ResponseWriter, err error) {
	var refused refusal
	switch {
	case errors.As(err, &refused) && refused.problems != nil:
		writeJSON(w, refused.status, map[string]any{"code": refused.code, "problems": refused.problems})
	case errors.As(err, &refused):
		fail(w, refused.status, refused.code)
	case errors.Is(err, opjournal.ErrNotFound):
		fail(w, http.StatusNotFound, CodeNotFound)
	case errors.Is(err, opjournal.ErrStale), errors.Is(err, opjournal.ErrInstanceDeleting):
		fail(w, http.StatusConflict, "OperationMoved")
	case errors.Is(err, opjournal.ErrActiveOperation):
		fail(w, http.StatusConflict, "OperationActive")
	case errors.Is(err, opjournal.ErrRequestReused):
		fail(w, http.StatusConflict, "RequestReused")
	case errors.Is(err, opjournal.ErrInvalid), errors.Is(err, commitpoint.ErrInvalid):
		fail(w, http.StatusBadRequest, "InvalidRequest")
	default:
		storeError(w, err)
	}
}

func (h *handler) preflightOperation(w http.ResponseWriter, r *http.Request, project string, _ Actor) {
	q := r.URL.Query()
	change := changeRequest{Action: q.Get("action"), Release: q.Get("release")}
	if len(q["enable"]) != 0 || q.Get("disable") != "" {
		if len(q["enable"]) > maxEnableAreas {
			fail(w, http.StatusBadRequest, "InvalidRequest")
			return
		}
		change.AreaChange = &api.AreaChangeInput{Disable: api.AreaName(q.Get("disable"))}
		for _, area := range q["enable"] {
			change.AreaChange.Enable = append(change.AreaChange.Enable, api.AreaName(area))
		}
	}
	out, _, err := h.ops.preflight(r.Context(), project, r.PathValue("id"), change)
	if err != nil {
		operationError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) listOperations(w http.ResponseWriter, r *http.Request, project string, _ Actor) {
	items, err := h.ops.list(r.Context(), project, r.PathValue("id"))
	if err != nil {
		operationError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *handler) getOperation(w http.ResponseWriter, r *http.Request, project string, _ Actor) {
	op, err := h.ops.find(r.Context(), project, r.PathValue("id"), r.PathValue("operation"))
	if err != nil {
		operationError(w, err)
		return
	}
	view, err := h.ops.view(r.Context(), op, true)
	if err != nil {
		operationError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (h *handler) requestOperation(w http.ResponseWriter, r *http.Request, project string, actor Actor) {
	var body struct {
		RequestID string `json:"requestId"`
		changeRequest
	}
	if !decodeBody(w, r, &body) {
		return
	}
	if !validRequestID(body.RequestID) {
		fail(w, http.StatusBadRequest, "InvalidRequest")
		return
	}
	op, err := h.ops.request(r.Context(), project, r.PathValue("id"), body.RequestID, actor, body.changeRequest)
	if err != nil {
		operationError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, op)
}

func (h *handler) approveOperation(w http.ResponseWriter, r *http.Request, project string, actor Actor) {
	var body struct {
		Digest string `json:"digest"`
		Phrase string `json:"phrase"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	op, decision, err := h.ops.approve(r.Context(), project, r.PathValue("id"), r.PathValue("operation"), actor, body.Digest, body.Phrase)
	if err != nil {
		operationError(w, err)
		return
	}
	// The approval may be recorded and still not be enough: the decision says why.
	writeJSON(w, http.StatusOK, map[string]any{"operation": op,
		"decision": map[string]string{"outcome": string(decision.Outcome), "code": string(decision.Code), "detail": decision.Detail}})
}

func (h *handler) endOperation(closing bool) projectHandler {
	return func(w http.ResponseWriter, r *http.Request, project string, actor Actor) {
		op, err := h.ops.end(r.Context(), project, r.PathValue("id"), r.PathValue("operation"), actor, closing)
		if err != nil {
			operationError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, op)
	}
}
