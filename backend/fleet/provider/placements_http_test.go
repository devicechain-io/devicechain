// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

type directoryFixture struct {
	oneInstanceStore
	placements
	readOnly       bool
	beforeRegister func()
	others         []InventoryRecord
	lookups        int
}

func (s *directoryFixture) Placements() PlacementStore { return s }

func (s *directoryFixture) Authorized(_ context.Context, project string, _ Actor, permission string) (bool, error) {
	return (project == "project-a" || project == "project-b") &&
		(permission == "inventory:read" || (!s.readOnly && permission == "placements:write")), nil
}

func (s *directoryFixture) placement(_ context.Context, project, id string) (Placement, error) {
	s.lookups++
	d := s.placements
	d.project = project
	return d.get(id)
}

func (s *directoryFixture) readPlacements(_ context.Context, project string, find func(placements) ([]Placement, error)) ([]Placement, []InventoryRecord, error) {
	d := s.placements
	d.project = project
	page, err := find(d)
	return page, append([]InventoryRecord{s.record}, s.others...), err
}

func (s *directoryFixture) registerPlacement(_ context.Context, project string, actor Actor, instance string, p Placement, age time.Duration) error {
	d := placements{s.tx, project, actor}
	if s.beforeRegister != nil {
		s.beforeRegister()
	}
	if instance != s.record.ID {
		return ErrNotFound
	}
	if err := p.check(project, s.record, time.Now(), age); err != nil {
		return err
	}
	return d.save(p)
}

// savedPlacement is a read without its home, which only reads answer.
func savedPlacement(t *testing.T, raw []byte) string {
	t.Helper()
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &fields))
	require.Contains(t, fields, "home")
	delete(fields, "home")
	raw, err := json.Marshal(fields)
	require.NoError(t, err)
	return string(raw)
}

func (s *directoryFixture) retirePlacement(_ context.Context, project string, actor Actor, id string, pending bool) (Placement, error) {
	return (placements{s.tx, project, actor}).retire(id, pending)
}

func placementAPI(t *testing.T) (http.Handler, *directoryFixture, Placement) {
	t.Helper()
	d, p := placementFixture(t)
	r, _ := readyCell(time.Now())
	s := &directoryFixture{oneInstanceStore: oneInstanceStore{r}, placements: d}
	h, err := NewHandler(s, previewActor, BuildCatalog("v1.14.0"), time.Minute)
	require.NoError(t, err)
	return h, s, p
}

func placementBody(p Placement) map[string]any {
	return map[string]any{"instanceId": "instance-1", "id": p.ID, "token": p.Token,
		"binding": p.Binding, "https": p.HTTPS, "mqtt": p.MQTT}
}

func TestPlacementHTTPProjectScope(t *testing.T) {
	h, _, p := placementAPI(t)
	projectRequest(t, h, "GET", "project-b", "/placements/"+p.ID, nil, 404)
	require.JSONEq(t, `{"items":[]}`, string(projectRequest(t, h, "GET", "project-b", "/placements", nil, 200)))
	projectRequest(t, h, "POST", "project-b", "/placements/"+p.ID+"/retire", nil, 404)
	previewRequest(t, h, "GET", "/placements/"+p.ID, nil, 200)
}

func TestPlacementHTTPReadOnly(t *testing.T) {
	h, s, p := placementAPI(t)
	s.readOnly = true
	previewRequest(t, h, "POST", "/placements", placementBody(p), 404)
	previewRequest(t, h, "POST", "/placements/"+p.ID+"/retire", nil, 404)
	previewRequest(t, h, "GET", "/placements", nil, 200)
}

func TestPlacementHTTPReplay(t *testing.T) {
	h, s, p := placementAPI(t)
	require.NoError(t, s.tx.Exec("DELETE FROM provider_placements").Error)
	body := placementBody(p)
	first := previewRequest(t, h, "POST", "/placements", body, 200)
	want, err := json.Marshal(p)
	require.NoError(t, err)
	require.JSONEq(t, string(want), string(first))
	s.record.Connected = false
	require.JSONEq(t, string(first), string(previewRequest(t, h, "POST", "/placements", body, 200)))
	require.JSONEq(t, string(first), savedPlacement(t, previewRequest(t, h, "GET", "/placements/"+p.ID, nil, 200)))
	body["id"] = "missing"
	stale := previewRequest(t, h, "POST", "/placements", body, 409)
	require.Contains(t, string(stale), "StaleBinding")
	s.record.Connected = true
	body["id"] = "global-b"
	previewRequest(t, h, "POST", "/placements", body, 409)
	body["id"] = p.ID
	body["token"] = strings.Repeat("x", 8192)
	previewRequest(t, h, "POST", "/placements", body, 400)
}

func TestPlacementConcurrentRegistration(t *testing.T) {
	for _, failure := range []string{"stale", "gone"} {
		t.Run(failure, func(t *testing.T) {
			h, s, p := placementAPI(t)
			require.NoError(t, s.tx.Exec("DELETE FROM provider_placements").Error)
			// The other request commits between lookup and inventory validation.
			s.beforeRegister = func() {
				require.NoError(t, s.insert(p))
				s.record.Connected = false
				if failure == "gone" {
					s.record.ID = "replacement"
				}
			}
			got := previewRequest(t, h, "POST", "/placements", placementBody(p), 200)
			require.JSONEq(t, savedPlacement(t, previewRequest(t, h, "GET", "/placements/"+p.ID, nil, 200)), string(got))
		})
	}
}

func TestPlacementHTTPChangedBinding(t *testing.T) {
	h, _, p := placementAPI(t)
	p.Binding.InstanceUID = "replacement"
	got := previewRequest(t, h, "POST", "/placements", placementBody(p), 409)
	require.JSONEq(t, `{"code":"PlacementConflict"}`, string(got))
}

func TestPlacementHTTPRetired(t *testing.T) {
	h, s, p := placementAPI(t)
	path := "/placements/" + p.ID
	retired := previewRequest(t, h, "POST", path+"/retire", nil, 200)
	require.JSONEq(t, string(retired), string(previewRequest(t, h, "POST", path+"/retire", nil, 200)))
	previewRequest(t, h, "POST", "/placements/unknown/retire", nil, 404)
	previewRequest(t, h, "POST", path+"/abandon", nil, 404)
	require.Zero(t, s.lookups, "retirement must return the result of the write transaction")
	got := previewRequest(t, h, "GET", path, nil, 200)
	require.JSONEq(t, string(retired), savedPlacement(t, got))
	require.Contains(t, string(got), `"retiredAt":"`)
	require.JSONEq(t, string(retired), string(previewRequest(t, h, "POST", "/placements", placementBody(p), 200)))
	p.ID, p.Token = "global-b", "other"
	require.NoError(t, s.insert(p))
	var page struct {
		Items     []json.RawMessage
		NextAfter string
	}
	require.NoError(t, json.Unmarshal(previewRequest(t, h, "GET", "/placements?limit=1", nil, 200), &page))
	require.Len(t, page.Items, 1)
	require.JSONEq(t, string(retired), savedPlacement(t, page.Items[0]))
	require.Equal(t, "global-a", page.NextAfter)
	next := previewRequest(t, h, "GET", "/placements?after="+page.NextAfter, nil, 200)
	require.Contains(t, string(next), "global-b")
	require.NotContains(t, string(next), "global-a")
}

func reservationBody(p Placement) map[string]any {
	body := placementBody(p)
	body["name"], body["tier"], body["requestId"] = "Acme", "silver", "request-1"
	return body
}

func TestPlacementReuseAfterRetirement(t *testing.T) {
	h, _, p := placementAPI(t)
	old := placementBody(p)
	retired := previewRequest(t, h, "POST", "/placements/"+p.ID+"/retire", nil, 200)
	p.ID = "global-b"
	active := previewRequest(t, h, "POST", "/placements", placementBody(p), 200)
	require.JSONEq(t, string(retired), string(previewRequest(t, h, "POST", "/placements", old, 200)))
	require.JSONEq(t, string(active), savedPlacement(t, previewRequest(t, h, "GET", "/placements/"+p.ID, nil, 200)))
}

func TestPendingReservationHoldsLocalToken(t *testing.T) {
	h, _, p := placementAPI(t)
	p.ID, p.Token = "first-id", "new-token"
	previewRequest(t, h, "POST", "/placements/reserve", reservationBody(p), 200)
	p.ID = "second-id"
	conflict := previewRequest(t, h, "POST", "/placements", placementBody(p), 409)
	require.JSONEq(t, `{"code":"PlacementConflict"}`, string(conflict))
	next := reservationBody(p)
	next["requestId"] = "request-2"
	previewRequest(t, h, "POST", "/placements/reserve", next, 409)
}

func TestRetiredRequestReplay(t *testing.T) {
	h, s, p := placementAPI(t)
	p.ID, p.Token = "first-id", "new-token"
	old := reservationBody(p)
	previewRequest(t, h, "POST", "/placements/reserve", old, 200)
	previewRequest(t, h, "POST", "/placements/confirm", old, 200)
	retired := previewRequest(t, h, "POST", "/placements/"+p.ID+"/retire", nil, 200)

	// Replay while the local token is free. A fresh insert could succeed here.
	s.beforeRegister = func() { t.Fatal("replay attempted a new write") }
	for _, path := range []string{"/placements/reserve", "/placements/confirm"} {
		require.JSONEq(t, string(retired), string(previewRequest(t, h, "POST", path, old, 200)))
	}
	s.beforeRegister = nil
	next := reservationBody(p)
	next["requestId"] = "request-2"
	previewRequest(t, h, "POST", "/placements/reserve", next, 409)
	next["id"], next["requestId"] = "second-id", "request-1"
	previewRequest(t, h, "POST", "/placements/reserve", next, 409)
	next["requestId"] = "request-2"
	previewRequest(t, h, "POST", "/placements/reserve", next, 200)
	require.JSONEq(t, string(retired), string(previewRequest(t, h, "POST", "/placements/reserve", old, 200)))
}

func TestAbandonedReservationReleasesLocalToken(t *testing.T) {
	h, _, p := placementAPI(t)
	p.ID, p.Token = "first-id", "new-token"
	old := reservationBody(p)
	previewRequest(t, h, "POST", "/placements/reserve", old, 200)
	abandoned := previewRequest(t, h, "POST", "/placements/"+p.ID+"/abandon", nil, 200)
	p.ID = "second-id"
	next := reservationBody(p)
	previewRequest(t, h, "POST", "/placements/reserve", next, 409)
	next["requestId"] = "request-2"
	previewRequest(t, h, "POST", "/placements/reserve", next, 200)
	previewRequest(t, h, "POST", "/placements/confirm", old, 409)
	require.JSONEq(t, string(abandoned), string(previewRequest(t, h, "POST", "/placements/reserve", old, 200)))
	previewRequest(t, h, "POST", "/placements/confirm", next, 200)
}

func TestReservationPendingLinks(t *testing.T) {
	h, s, p := placementAPI(t)
	p.ID, p.Token = "new-id", "new-token"
	body := reservationBody(p)
	s.readOnly = true
	previewRequest(t, h, "POST", "/placements/reserve", body, 404)
	s.readOnly = false
	body["name"] = strings.Repeat("x", 8192)
	previewRequest(t, h, "POST", "/placements/reserve", body, 400)
	body = reservationBody(p)
	first := previewRequest(t, h, "POST", "/placements/reserve", body, 200)
	for _, raw := range [][]byte{first, previewRequest(t, h, "GET", "/placements/"+p.ID, nil, 200),
		previewRequest(t, h, "GET", "/placements?after=global-a", nil, 200)} {
		require.Contains(t, string(raw), `"pending":true`)
		require.NotContains(t, string(raw), "example.org")
	}
	previewRequest(t, h, "POST", "/placements", placementBody(p), 409)
	s.record.Connected = false
	require.JSONEq(t, string(first), string(previewRequest(t, h, "POST", "/placements/reserve", body, 200)))
	require.Contains(t, string(previewRequest(t, h, "POST", "/placements/confirm", body, 409)), "StaleBinding")
}

func TestReservationLostReply(t *testing.T) {
	h, s, p := placementAPI(t)
	p.ID, p.Token = "new-id", "new-token"
	body := reservationBody(p)
	previewRequest(t, h, "POST", "/placements/reserve", body, 200)
	original := s.record.Binding
	s.record.Binding.ClusterID = "other"
	body["binding"] = s.record.Binding
	previewRequest(t, h, "POST", "/placements/reserve", body, 409)
	s.record.Binding = original
	s.record.Binding.InstanceUID = "replacement"
	previewRequest(t, h, "POST", "/placements/confirm", reservationBody(p), 409)
	body["binding"] = s.record.Binding
	previewRequest(t, h, "POST", "/placements/reserve", body, 409)
	body["id"] = "other-id"
	previewRequest(t, h, "POST", "/placements/reserve", body, 409)
}

func TestReservationConfirmation(t *testing.T) {
	h, s, p := placementAPI(t)
	p.ID, p.Token = "new-id", "new-token"
	body := reservationBody(p)
	previewRequest(t, h, "POST", "/placements/confirm", body, 404)
	previewRequest(t, h, "POST", "/placements/reserve", body, 200)
	for _, field := range []string{"tier", "name", "token", "requestId", "instanceId"} {
		wrong := reservationBody(p)
		wrong[field] = "different"
		previewRequest(t, h, "POST", "/placements/confirm", wrong, 409)
	}
	active := previewRequest(t, h, "POST", "/placements/confirm", body, 200)
	require.Contains(t, string(active), `"pending":false`)
	require.Contains(t, string(active), p.HTTPS)
	require.Contains(t, string(active), p.MQTT)
	s.record.Connected = false
	for _, path := range []string{"/placements/confirm", "/placements/reserve"} {
		require.JSONEq(t, string(active), string(previewRequest(t, h, "POST", path, body, 200)))
	}
}

func TestReservationInsertLoser(t *testing.T) {
	d, p := placementFixture(t)
	p.ID, p.Token = "new-id", "new-token"
	p.RequestID, p.Name, p.Tier, p.Pending = "request-1", "Acme", "silver", true
	require.NoError(t, d.insert(p))
	p.Binding.ClusterID, p.RequestID = "other", "request-2"
	require.ErrorIs(t, d.insert(p), ErrPlacementConflict)
}

func TestReservationAbandon(t *testing.T) {
	h, s, p := placementAPI(t)
	previewRequest(t, h, "POST", "/placements/"+p.ID+"/abandon", nil, 404)
	p.ID, p.Token = "new-id", "new-token"
	body := reservationBody(p)
	previewRequest(t, h, "POST", "/placements/reserve", body, 200)
	previewRequest(t, h, "POST", "/placements/"+p.ID+"/retire", nil, 404)
	raw := previewRequest(t, h, "POST", "/placements/"+p.ID+"/abandon", nil, 200)
	require.Contains(t, string(raw), "retiredAt")
	require.JSONEq(t, string(raw), string(previewRequest(t, h, "POST", "/placements/"+p.ID+"/abandon", nil, 200)))
	s.record.Connected = false
	require.Contains(t, string(previewRequest(t, h, "POST", "/placements/confirm", body, 409)), "PlacementConflict")
	// A confirmation that already passed admission must also lose at the write.
	q, err := s.get(p.ID)
	require.NoError(t, err)
	q.Pending, q.RetiredAt, q.HTTPS, q.MQTT = false, nil, p.HTTPS, p.MQTT
	require.ErrorIs(t, s.save(q), ErrPlacementConflict)
	require.JSONEq(t, string(raw), string(previewRequest(t, h, "POST", "/placements/reserve", body, 200)))
}

// The same request can be reserved and confirmed elsewhere between our lookup and our insert.
func TestReservationLosesToItsOwnConfirmation(t *testing.T) {
	h, s, p := placementAPI(t)
	p.ID, p.Token = "new-id", "new-token"
	won := p
	won.InstanceID, won.RequestID, won.Name, won.Tier = "instance-1", "request-1", "Acme", "silver"
	body := reservationBody(p)
	body["requestId"], body["name"], body["tier"] = won.RequestID, won.Name, won.Tier
	s.beforeRegister = func() { require.NoError(t, s.insert(won)) }
	got := previewRequest(t, h, "POST", "/placements/reserve", body, 200)
	require.Contains(t, string(got), `"pending":false`)
}

// An abandonment that was asked for while the entry was pending must not end it once it is active.
func TestAbandonNeverEndsAnActiveEntry(t *testing.T) {
	h, _, p := placementAPI(t)
	p.ID, p.Token = "new-id", "new-token"
	body := reservationBody(p)
	previewRequest(t, h, "POST", "/placements/reserve", body, 200)
	active := previewRequest(t, h, "POST", "/placements/confirm", body, 200)
	previewRequest(t, h, "POST", "/placements/"+p.ID+"/abandon", nil, 404)
	require.JSONEq(t, string(active), savedPlacement(t, previewRequest(t, h, "GET", "/placements/"+p.ID, nil, 200)))
}

func TestPlacementAuditPerTransition(t *testing.T) {
	h, s, p := placementAPI(t)
	require.NoError(t, s.tx.Exec("DELETE FROM audit_events").Error)
	first, second := p, p
	first.ID, first.Token, second.ID, second.Token = "first-id", "new-token", "second-id", "other-token"
	for _, step := range []struct {
		path string
		body map[string]any
	}{
		{"/placements/reserve", reservationBody(first)},
		{"/placements/confirm", reservationBody(first)},
		{"/placements/first-id/retire", nil},
		{"/placements", placementBody(second)},
	} {
		for range 2 { // The second is a replay.
			previewRequest(t, h, "POST", step.path, step.body, 200)
		}
	}
	third := reservationBody(p)
	third["id"], third["token"], third["requestId"] = "third-id", "third-token", "request-3"
	previewRequest(t, h, "POST", "/placements/reserve", third, 200)
	previewRequest(t, h, "POST", "/placements/third-id/retire", nil, 404)
	for range 2 {
		previewRequest(t, h, "POST", "/placements/third-id/abandon", nil, 200)
	}
	var got []rdb.AuditEvent
	require.NoError(t, s.tx.Order("id").Find(&got).Error)
	var actions []string
	for _, e := range got {
		actions = append(actions, e.Operation+" "+e.EntityPK)
		require.Equal(t, "project-a", e.EntityLabel)
		require.Equal(t, "provider_placements", e.TableName)
		require.NotEmpty(t, e.Actor)
	}
	require.Equal(t, []string{"placement.reserved first-id", "placement.confirmed first-id", "placement.retired first-id",
		"placement.registered second-id", "placement.reserved third-id", "placement.abandoned third-id"}, actions)
}
