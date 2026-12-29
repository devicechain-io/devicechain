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

	"github.com/stretchr/testify/require"
)

type directoryFixture struct {
	oneInstanceStore
	placements
	readOnly bool
}

func (s *directoryFixture) Placements() PlacementStore { return s }

func (s *directoryFixture) Authorized(_ context.Context, project string, _ Actor, permission string) (bool, error) {
	return (project == "project-a" || project == "project-b") &&
		(permission == "inventory:read" || (!s.readOnly && permission == "placements:write")), nil
}

func (s *directoryFixture) placement(_ context.Context, project, id string) (Placement, error) {
	d := s.placements
	d.project = project
	return d.get(id)
}

func (s *directoryFixture) listPlacements(_ context.Context, project, after string, limit int) ([]Placement, error) {
	d := s.placements
	d.project = project
	return d.list(after, limit)
}

func (s *directoryFixture) registerPlacement(_ context.Context, project string, actor Actor, instance string, p Placement, age time.Duration) error {
	d := placements{s.tx, project, actor}
	if instance != s.record.ID {
		return ErrNotFound
	}
	if err := p.check(project, s.record, time.Now(), age); err != nil {
		return err
	}
	return d.insert(p)
}

func (s *directoryFixture) retirePlacement(_ context.Context, project string, actor Actor, id string) error {
	return (placements{s.tx, project, actor}).retire(id)
}

func placementAPI(t *testing.T) (http.Handler, *directoryFixture, Placement) {
	t.Helper()
	d, p := placementFixture(t)
	r, _ := readyCell(time.Now())
	s := &directoryFixture{oneInstanceStore{r}, d, false}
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
	require.JSONEq(t, string(first), string(previewRequest(t, h, "GET", "/placements/"+p.ID, nil, 200)))
	s.record.Connected = true
	body["id"] = "global-b"
	previewRequest(t, h, "POST", "/placements", body, 409)
	body["id"] = p.ID
	body["token"] = strings.Repeat("x", 8192)
	previewRequest(t, h, "POST", "/placements", body, 400)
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
	got := previewRequest(t, h, "GET", path, nil, 200)
	require.JSONEq(t, string(retired), string(got))
	require.Contains(t, string(got), `"retiredAt":"`)
	require.JSONEq(t, string(got), string(previewRequest(t, h, "POST", "/placements", placementBody(p), 200)))
	p.ID, p.Token = "global-b", "other"
	require.NoError(t, s.insert(p))
	var page struct {
		Items     []json.RawMessage
		NextAfter string
	}
	require.NoError(t, json.Unmarshal(previewRequest(t, h, "GET", "/placements?limit=1", nil, 200), &page))
	require.Len(t, page.Items, 1)
	require.JSONEq(t, string(got), string(page.Items[0]))
	require.Equal(t, "global-a", page.NextAfter)
	next := previewRequest(t, h, "GET", "/placements?after="+page.NextAfter, nil, 200)
	require.Contains(t, string(next), "global-b")
	require.NotContains(t, string(next), "global-a")
}
