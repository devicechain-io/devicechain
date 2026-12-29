// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
)

type PlacementStore interface {
	placement(context.Context, string, string) (Placement, error)
	listPlacements(context.Context, string, string, int) ([]Placement, error)
	registerPlacement(context.Context, string, Actor, string, Placement, time.Duration) error
	retirePlacement(context.Context, string, Actor, string) error
}

func (s *PostgresStore) Placements() PlacementStore { return s }

func (h *handler) getPlacement(w http.ResponseWriter, r *http.Request, project string, _ Actor) {
	p, err := h.store.Placements().placement(r.Context(), project, r.PathValue("id"))
	if err != nil {
		storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (h *handler) listPlacements(w http.ResponseWriter, r *http.Request, project string, _ Actor) {
	query := r.URL.Query()
	limit, ok := pageLimit(w, query)
	if !ok {
		return
	}
	items, err := h.store.Placements().listPlacements(r.Context(), project, query.Get("after"), limit+1)
	if err != nil {
		storeError(w, err)
		return
	}
	page := struct {
		Items     []Placement `json:"items"`
		NextAfter string      `json:"nextAfter,omitempty"`
	}{Items: items}
	if len(items) > limit {
		page.Items, page.NextAfter = items[:limit], items[limit-1].ID
	}
	writeJSON(w, http.StatusOK, page)
}

func (h *handler) registerPlacement(w http.ResponseWriter, r *http.Request, project string, actor Actor) {
	var body struct {
		InstanceID string `json:"instanceId"`
		Placement
	}
	if !decodeBody(w, r, &body) {
		return
	}
	p := body.Placement
	b := p.Binding
	if body.InstanceID == "" || core.ValidateToken(p.ID) != nil || core.ValidateToken(p.Token) != nil ||
		p.RetiredAt != nil || p.HTTPS == "" || p.MQTT == "" ||
		b.ClusterID == "" || b.EnrollmentUID == "" || b.InstanceName == "" || b.InstanceUID == "" {
		fail(w, http.StatusBadRequest, "InvalidRequest")
		return
	}
	// Reconcile before consulting live inventory. A lost reply can outlive
	// the observation, the Instance and even the active placement.
	ctx, directory := r.Context(), h.store.Placements()
	saved, err := directory.placement(ctx, project, p.ID)
	if errors.Is(err, ErrNotFound) {
		err = directory.registerPlacement(ctx, project, actor, body.InstanceID, p, h.maxAge)
		if err == nil {
			writeJSON(w, http.StatusOK, p)
			return
		}
		if !errors.Is(err, ErrPlacementConflict) {
			storeError(w, err)
			return
		}
		// A concurrent insert may have won either unique key, in any project.
		saved, err = directory.placement(ctx, project, p.ID)
	}
	if err != nil && !errors.Is(err, ErrNotFound) {
		storeError(w, err)
		return
	}
	p.RetiredAt = saved.RetiredAt
	if saved != p {
		fail(w, http.StatusConflict, "PlacementConflict")
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (h *handler) retirePlacement(w http.ResponseWriter, r *http.Request, project string, actor Actor) {
	if err := h.store.Placements().retirePlacement(r.Context(), project, actor, r.PathValue("id")); err != nil {
		storeError(w, err)
		return
	}
	h.getPlacement(w, r, project, actor)
}
