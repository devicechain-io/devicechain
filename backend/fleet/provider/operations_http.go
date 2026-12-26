// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"net/http"

	api "github.com/devicechain-io/dc-k8s/api/v1beta1"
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
		storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
