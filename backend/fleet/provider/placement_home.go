// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// linkState says whether a customer may be given the placement's saved address now, and if not, why.
type linkState string

const (
	linkAvailable      linkState = "available"
	linkInactive       linkState = "inactive"       // Not confirmed, or ended.
	linkUnknown        linkState = "unknown"        // No report of this exact instance, or its readiness is unknown.
	linkRebuilt        linkState = "rebuilt"        // Another instance now has its name on its cluster.
	linkRemoved        linkState = "removed"        // The cluster reports it as gone or being deleted.
	linkReenrolled     linkState = "reenrolled"     // The cluster has another enrollment now.
	linkDisconnected   linkState = "disconnected"   // The cluster does not answer.
	linkStale          linkState = "stale"          // The last report is too old or unverified.
	linkNotAdopted     linkState = "notAdopted"     // Never accepted for observation.
	linkNotReady       linkState = "notReady"       // It reports itself as not ready.
	linkAddressChanged linkState = "addressChanged" // Either saved address differs from the reported one.
)

// placementHome is the exact instance a placement is bound to, as last observed.
type placementHome struct {
	Link linkState `json:"link"`
	// Confirmable says that a reservation could be confirmed now, at the addresses saved with it.
	Confirmable bool `json:"confirmable,omitempty"`
	// Instance omits the specification and status, and is absent if it was never observed.
	Instance *Instance `json:"instance,omitempty"`
}

type placementView struct {
	Placement
	Home placementHome `json:"home"`
}

// home is the only verdict on a placement's link. records are the observations of every instance
// that ever had the placement's instance name on its cluster; others are ignored.
func (p Placement) home(project string, records []InventoryRecord, now time.Time, maxAge time.Duration) placementHome {
	var exact InventoryRecord
	var out placementHome
	for _, r := range records {
		if r.Binding != p.Binding {
			continue
		}
		if view, err := inventoryFor(project, r, now, maxAge); err == nil {
			view.Spec, view.Status = nil, nil
			exact, out.Instance = r, &view
		}
	}
	if p.Pending {
		saved := p
		saved.HTTPS, saved.MQTT = p.PinnedHTTPS, p.PinnedMQTT
		out.Confirmable = saved.check(project, exact, now, maxAge) == nil
	}
	out.Link = p.link(project, exact, records, now, maxAge)
	return out
}

func (p Placement) link(project string, exact InventoryRecord, records []InventoryRecord, now time.Time, maxAge time.Duration) linkState {
	if p.Pending || p.RetiredAt != nil {
		return linkInactive
	}
	// The same check that confirmed the placement. Everything below only explains its refusal.
	if p.check(project, exact, now, maxAge) == nil {
		return linkAvailable
	}
	for _, r := range records {
		b := r.Binding
		if r.belongsTo(project) && b.ClusterID == p.Binding.ClusterID && b.InstanceName == p.Binding.InstanceName &&
			b.InstanceUID != "" && b.InstanceUID != p.Binding.InstanceUID && !r.Deleting && r.ObservedAt.After(exact.ObservedAt) {
			return linkRebuilt
		}
	}
	ready := currentReady(exact.Status, exact.Generation)
	switch {
	case exact.ID == "":
		return linkUnknown
	case exact.Deleting:
		return linkRemoved
	case exact.CurrentEnrollmentUID != "" && exact.CurrentEnrollmentUID != p.Binding.EnrollmentUID:
		return linkReenrolled
	case !exact.Connected:
		return linkDisconnected
	case !exact.current(now, maxAge):
		return linkStale
	case !exact.Adopted:
		return linkNotAdopted
	case ready == metav1.ConditionFalse:
		return linkNotReady
	case ready != metav1.ConditionTrue:
		return linkUnknown
	}
	return linkAddressChanged
}

// placementRecords reads every observation that home needs for one page of placements.
func (s *PostgresStore) placementRecords(ctx context.Context, project string, page []Placement) ([]InventoryRecord, error) {
	if len(page) == 0 {
		return nil, nil
	}
	clusters, names := make([]string, len(page)), make([]string, len(page))
	for i, p := range page {
		clusters[i], names[i] = p.Binding.ClusterID, p.Binding.InstanceName
	}
	return records(s.inventory(ctx, project).
		Where("provider_instances.cluster_id IN ? AND provider_instances.instance_name IN ?", clusters, names))
}

// placementViews serves both the list and a single placement, so that they cannot disagree.
func (h *handler) placementViews(ctx context.Context, project string, find func(placements) ([]Placement, error)) ([]placementView, error) {
	page, records, err := h.store.Placements().readPlacements(ctx, project, find)
	if err != nil {
		return nil, err
	}
	now := h.now() // After the read: an observation from the future is stale.
	views := make([]placementView, len(page))
	for i, p := range page {
		views[i] = placementView{p, p.home(project, records, now, h.maxAge)}
	}
	return views, nil
}
