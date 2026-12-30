// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
)

type PlacementStore interface {
	placement(context.Context, string, string) (Placement, error)
	listPlacements(context.Context, string, string, int) ([]Placement, error)
	registerPlacement(context.Context, string, Actor, string, Placement, time.Duration) error
	retirePlacement(context.Context, string, Actor, string, bool) (Placement, error)
	placementRecords(context.Context, string, []Placement) ([]InventoryRecord, error)
}

func (s *PostgresStore) Placements() PlacementStore { return s }

func (h *handler) getPlacement(w http.ResponseWriter, r *http.Request, project string, _ Actor) {
	p, err := h.store.Placements().placement(r.Context(), project, r.PathValue("id"))
	if err != nil {
		storeError(w, err)
		return
	}
	views, err := h.placementViews(r.Context(), project, []Placement{p})
	if err != nil {
		storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, views[0])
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
	var page struct {
		Items     []placementView `json:"items"`
		NextAfter string          `json:"nextAfter,omitempty"`
	}
	if len(items) > limit {
		items, page.NextAfter = items[:limit], items[limit-1].ID
	}
	if page.Items, err = h.placementViews(r.Context(), project, items); err != nil {
		storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (h *handler) registerPlacement(w http.ResponseWriter, r *http.Request, project string, actor Actor) {
	var p Placement
	if !decodeBody(w, r, &p) {
		return
	}
	instance := p.InstanceID
	reserve := strings.HasSuffix(r.Pattern, "/reserve")
	confirm := strings.HasSuffix(r.Pattern, "/confirm")
	if reserve || confirm {
		if !validRequestID(p.RequestID) || core.ValidateToken(p.Tier) != nil || p.Name == "" || strings.TrimSpace(p.Name) != p.Name {
			fail(w, http.StatusBadRequest, "InvalidRequest")
			return
		}
	} else if p.RequestID != "" || p.Tier != "" || p.Name != "" {
		fail(w, http.StatusBadRequest, "InvalidRequest")
		return
	} else {
		p.InstanceID = "" // Preserve existing registration replay semantics.
	}
	b := p.Binding
	if instance == "" || core.ValidateToken(p.ID) != nil || core.ValidateToken(p.Token) != nil ||
		p.Pending || p.RetiredAt != nil || p.HTTPS == "" || p.MQTT == "" ||
		b.ClusterID == "" || b.EnrollmentUID == "" || b.InstanceName == "" || b.InstanceUID == "" {
		fail(w, http.StatusBadRequest, "InvalidRequest")
		return
	}
	// Reconcile before consulting live inventory. A lost reply can outlive
	// the observation, the Instance and even the active placement.
	ctx, directory := r.Context(), h.store.Placements()
	// A winner may commit before we check the cell, even if the cell has
	// since changed or disappeared. Only the stored identity can settle that race.
	reconcile := func(cause error) (Placement, error) {
		if cause != nil && !errors.Is(cause, ErrPlacementConflict) && !errors.Is(cause, ErrStaleBinding) && !errors.Is(cause, ErrNotFound) {
			return Placement{}, cause
		}
		saved, err := directory.placement(ctx, project, p.ID)
		if errors.Is(err, ErrNotFound) && cause != nil {
			// A different project or unique key can win without a visible row.
			return Placement{}, cause
		}
		return saved, err
	}
	saved, err := directory.placement(ctx, project, p.ID)
	if errors.Is(err, ErrNotFound) && !confirm {
		p.Pending = reserve
		err = directory.registerPlacement(ctx, project, actor, instance, p, h.maxAge)
		if err == nil {
			if reserve {
				p = p.held()
			}
			writeJSON(w, http.StatusOK, p)
			return
		}
		p.Pending = false // As sent. The saved one may be confirmed already.
		saved, err = reconcile(err)
	}
	if errors.Is(err, ErrPlacementConflict) {
		fail(w, http.StatusConflict, "PlacementConflict")
		return
	}
	if err != nil {
		storeError(w, err)
		return
	}
	expected := p
	if saved.Pending {
		expected = p.held()
	} else {
		expected.PinnedHTTPS, expected.PinnedMQTT = saved.PinnedHTTPS, saved.PinnedMQTT
	}
	expected.RetiredAt = saved.RetiredAt
	if saved != expected || (confirm && saved.Pending && saved.RetiredAt != nil) {
		fail(w, http.StatusConflict, "PlacementConflict")
		return
	}
	if confirm && saved.Pending {
		err = directory.registerPlacement(ctx, project, actor, instance, p, h.maxAge)
		cause := err
		saved, err = reconcile(cause)
		if err == nil && saved.Pending && saved.RetiredAt == nil && (errors.Is(cause, ErrStaleBinding) || errors.Is(cause, ErrNotFound)) {
			err = cause // Still held: the instance cannot be checked now, and nothing contradicts the reservation.
		}
		if err != nil {
			storeError(w, err)
			return
		}
		if saved.Pending {
			fail(w, http.StatusConflict, "PlacementConflict")
			return
		}
	}
	writeJSON(w, http.StatusOK, saved)
}

func (h *handler) retirePlacement(w http.ResponseWriter, r *http.Request, project string, actor Actor) {
	abandon := strings.HasSuffix(r.Pattern, "/abandon")
	p, err := h.store.Placements().retirePlacement(r.Context(), project, actor, r.PathValue("id"), abandon)
	if err != nil {
		storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}
