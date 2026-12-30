// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"encoding/json"
	"testing"
	"time"

	dcv1 "github.com/devicechain-io/dc-k8s/api/v1"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// rebuiltAs is the instance that took r's name and addresses on the same cluster.
func rebuiltAs(r InventoryRecord, uid string) InventoryRecord {
	r.ID, r.Binding.InstanceUID, r.ObservedAt = "instance-"+uid, uid, r.ObservedAt.Add(time.Second)
	return r
}

// The list and the tenant's page must answer the same, and only the exact, current home may be linked.
func TestPlacementLinkVerdict(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*InventoryRecord, *[]InventoryRecord)
		link linkState
	}{
		{"healthy", func(*InventoryRecord, *[]InventoryRecord) {}, "available"},
		{"healthy beside an older instance of the same name", func(r *InventoryRecord, o *[]InventoryRecord) {
			old := rebuiltAs(*r, "older")
			old.ObservedAt = r.ObservedAt.Add(-time.Hour)
			*o = append(*o, old)
		}, "available"},
		{"rebuilt under the same name and addresses", func(r *InventoryRecord, o *[]InventoryRecord) {
			*o = append(*o, rebuiltAs(*r, "uid-new"))
			r.Deleting = true
		}, "rebuilt"},
		{"rebuilt with its cluster", func(r *InventoryRecord, o *[]InventoryRecord) {
			next := rebuiltAs(*r, "uid-new")
			next.Binding.EnrollmentUID, next.CurrentEnrollmentUID = "enrollment-new", "enrollment-new"
			*o = append(*o, next)
			r.CurrentEnrollmentUID = "enrollment-new"
		}, "rebuilt"},
		{"rebuilt before it was ever reported", func(r *InventoryRecord, _ *[]InventoryRecord) { *r = rebuiltAs(*r, "uid-new") }, "rebuilt"},
		{"removed", func(r *InventoryRecord, _ *[]InventoryRecord) { r.Deleting = true }, "removed"},
		{"rebuilt and removed again", func(r *InventoryRecord, o *[]InventoryRecord) {
			r.Deleting = true
			*o = append(*o, rebuiltAs(*r, "uid-new"))
		}, "removed"},
		{"another name was rebuilt", func(r *InventoryRecord, o *[]InventoryRecord) {
			next := rebuiltAs(*r, "uid-new")
			next.Binding.InstanceName = "other"
			*o = append(*o, next)
			r.Deleting = true
		}, "removed"},
		{"another cluster has the name", func(r *InventoryRecord, o *[]InventoryRecord) {
			next := rebuiltAs(*r, "uid-new")
			next.Binding.ClusterID = "other"
			*o = append(*o, next)
			r.Deleting = true
		}, "removed"},
		{"same instance under a new enrollment", func(r *InventoryRecord, o *[]InventoryRecord) {
			next := *r
			next.ID, next.Binding.EnrollmentUID, next.CurrentEnrollmentUID = "instance-2", "enrollment-new", "enrollment-new"
			*o = append(*o, next)
			r.CurrentEnrollmentUID = "enrollment-new"
		}, "reenrolled"},
		{"disconnected", func(r *InventoryRecord, _ *[]InventoryRecord) { r.Connected = false }, "disconnected"},
		{"stale report", func(r *InventoryRecord, _ *[]InventoryRecord) { r.ObservedAt = r.ObservedAt.Add(-time.Hour) }, "stale"},
		{"report from the future", func(r *InventoryRecord, _ *[]InventoryRecord) { r.ObservedAt = r.ObservedAt.Add(time.Hour) }, "stale"},
		{"unverified enrollment", func(r *InventoryRecord, _ *[]InventoryRecord) { r.EnrollmentVerified = false }, "stale"},
		{"not adopted", func(r *InventoryRecord, _ *[]InventoryRecord) { r.Adopted = false }, "notAdopted"},
		{"not ready", func(r *InventoryRecord, _ *[]InventoryRecord) {
			r.Status.Conditions[0].Status, r.Status.Conditions[0].Reason = metav1.ConditionFalse, dcv1.ReasonAreaUnavailable
		}, "notReady"},
		{"readiness unknown", func(r *InventoryRecord, _ *[]InventoryRecord) { r.Status.Conditions = nil }, "unknown"},
		{"never reported", func(r *InventoryRecord, _ *[]InventoryRecord) { r.Binding.InstanceName = "other" }, "unknown"},
		{"console address changed", func(r *InventoryRecord, _ *[]InventoryRecord) { r.Spec.Host = "moved.example.org" }, "addressChanged"},
		{"device address changed", func(r *InventoryRecord, _ *[]InventoryRecord) { r.Spec.MQTTHost = "moved.example.org" }, "addressChanged"},
		{"no TLS", func(r *InventoryRecord, _ *[]InventoryRecord) { r.Spec.TLS = false }, "addressChanged"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, s, p := placementAPI(t)
			tc.edit(&s.record, &s.others)
			detail := previewRequest(t, h, "GET", "/placements/"+p.ID, nil, 200)
			var list struct{ Items []json.RawMessage }
			require.NoError(t, json.Unmarshal(previewRequest(t, h, "GET", "/placements", nil, 200), &list))
			require.Len(t, list.Items, 1)
			require.JSONEq(t, string(detail), string(list.Items[0]), "the list and the tenant's page disagree")
			var view placementView
			require.NoError(t, json.Unmarshal(detail, &view))
			require.Equal(t, tc.link, view.Home.Link)
			if s.record.Binding != p.Binding {
				require.Nil(t, view.Home.Instance, "another instance was shown as the tenant's home")
				return
			}
			require.Equal(t, s.record.ID, view.Home.Instance.ID)
			require.Nil(t, view.Home.Instance.Spec)
			require.Nil(t, view.Home.Instance.Status)
			if tc.link != linkAvailable && tc.link != linkAddressChanged && tc.link != linkNotAdopted {
				require.NotEqual(t, metav1.ConditionTrue, view.Home.Instance.Ready, "a home that cannot be verified looks healthy")
			}
		})
	}
}

func TestPlacementLinkNeedsAnActiveEntry(t *testing.T) {
	now := time.Now()
	r, p := readyCell(now)
	pending, retired := p, p
	pending.Pending, retired.RetiredAt = true, &now
	for _, q := range []Placement{pending, retired} {
		require.Equal(t, linkInactive, q.home(r.Project, []InventoryRecord{r}, now, time.Minute).Link)
	}
	require.Equal(t, linkUnknown, p.home("project-b", []InventoryRecord{r}, now, time.Minute).Link)
}

// A retired entry and its successor share the tenant ID and the instance. Each answers for itself.
func TestPlacementLinkIsPerEntry(t *testing.T) {
	h, s, p := placementAPI(t)
	previewRequest(t, h, "POST", "/placements/"+p.ID+"/retire", nil, 200)
	next := p
	next.ID = "global-b"
	require.NoError(t, s.insert(next))
	var list struct{ Items []placementView }
	require.NoError(t, json.Unmarshal(previewRequest(t, h, "GET", "/placements", nil, 200), &list))
	require.Len(t, list.Items, 2)
	require.Equal(t, list.Items[0].Token, list.Items[1].Token)
	for i, want := range []linkState{linkInactive, linkAvailable} {
		require.Equal(t, want, list.Items[i].Home.Link)
		var one placementView
		require.NoError(t, json.Unmarshal(previewRequest(t, h, "GET", "/placements/"+list.Items[i].ID, nil, 200), &one))
		require.Equal(t, list.Items[i], one)
	}
}

// The saved addresses stay hidden until confirmation, so only the provider can say that they no longer match.
func TestReservationConfirmableAtItsSavedAddresses(t *testing.T) {
	h, s, p := placementAPI(t)
	p.ID, p.Token = "new-id", "new-token"
	previewRequest(t, h, "POST", "/placements/reserve", reservationBody(p), 200)
	confirmable := func() bool {
		t.Helper()
		raw := previewRequest(t, h, "GET", "/placements/"+p.ID, nil, 200)
		require.NotContains(t, string(raw), "example.org")
		var view placementView
		require.NoError(t, json.Unmarshal(raw, &view))
		require.Equal(t, linkInactive, view.Home.Link)
		return view.Home.Confirmable
	}
	require.True(t, confirmable())
	ready := s.record
	for name, change := range map[string]func(*InventoryRecord){
		"console address": func(r *InventoryRecord) { r.Spec.Host = "moved.example.org" },
		"device address":  func(r *InventoryRecord) { r.Spec.MQTTHost = "moved.example.org" },
		"disconnected":    func(r *InventoryRecord) { r.Connected = false },
		"rebuilt":         func(r *InventoryRecord) { r.Binding.InstanceUID = "uid-new" },
	} {
		s.record = ready
		change(&s.record)
		require.False(t, confirmable(), name)
	}
	s.record = ready
	previewRequest(t, h, "POST", "/placements/"+p.ID+"/abandon", nil, 200)
	require.False(t, confirmable(), "an abandoned entry can never be confirmed")
}
