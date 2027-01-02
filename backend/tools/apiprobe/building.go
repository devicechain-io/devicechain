// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/devicechain-io/dc-apiprobe/internal/buildingwriter"
	"github.com/devicechain-io/dc-microservice/userclient"
)

const (
	frameQuery = `query($token:String!){localFramesByToken(tokens:[$token]){id token revision latitude longitude elevationMeters yawDegrees}}`
	draftQuery = `query($token:String!){buildingDraft(token:$token){document updatedAt}}`
	saveDraft  = `mutation($token:String!,$revision:String!,$doc:String!){saveBuildingDraft(token:$token,expectedUpdatedAt:$revision,document:$doc){updatedAt placementEpoch}}`
	placeProbe = `mutation($req:PlaceDeviceRequest!){placeDevice(request:$req)}`
	historyDoc = `query($token:String!){first:buildingVersion(token:$token,version:1)
		second:buildingVersion(token:$token,version:2)
		buildingDraft(token:$token){document}
		publishedBuilding(token:$token){building{publishedVersion} floor{picture{token}} placements{deviceToken roomKey point{x y z}}}}`
)

// The versions list carries metadata only. Keep each compact document as a
// string: canonical would normalize embedded JSON and hide a byte-level rewrite.
type buildingEvidence struct {
	First, Second, Draft string
	Picture              string
	PNG                  []byte
	Device               string
}

func buildingSwitchOff(err error) bool {
	return userclient.AllHaveCode(err, "FEATURE_SWITCHED_OFF")
}

// Poll the create itself while the baseline's writer census settles. Reuse
// the same token and document. A lost response ends the seed immediately.
func seedBuilding(ctx context.Context, q querier, url string, e entity, vars map[string]any, st *state, out io.Writer) ([]Recorded, error) {
	const window = 90 * time.Second
	ctx, cancel := context.WithTimeout(ctx, window)
	defer cancel()
	for {
		rows, err := seedOne(ctx, q, url, e, vars, st, nil, out)
		if !buildingwriter.InventoryPending(err) {
			return rows, err
		}
		fmt.Fprintln(out, "  retry   createBuilding: "+buildingwriter.Pending)
		if err := sleepCtx(ctx, settleInterval); err != nil {
			return nil, failWith(exitRefused, "building writes did not settle within %s: %w", window, err)
		}
	}
}

func loadBuildingFrame(ctx context.Context, q querier, endpoint string, st *state) error {
	var data struct{ LocalFramesByToken []json.RawMessage }
	if err := q.Query(ctx, endpoint, frameQuery, map[string]any{"token": st.tok("local-frame")}, &data); err != nil {
		return err
	}
	if len(data.LocalFramesByToken) != 1 || isJSONNull(data.LocalFramesByToken[0]) {
		return failWith(exitMissing, "expected the seeded local frame")
	}
	st.frameJSON = string(data.LocalFramesByToken[0])
	return nil
}

func buildingDocument(frame, picture, name string, equipment bool) string {
	version, extra := 1, ""
	if equipment {
		version = 3
		extra = `,"equipment":[{"key":"pump","label":"Feed","kind":"pump","floorKey":"g","roomKey":"a",
			"base":[1,2,0],"yawDegrees":90,"size":[1,1,1],
			"binding":{"metricKey":"","onAt":1,"thresholds":[],"staleAfterSeconds":60}}],"pipes":[]`
	}
	return fmt.Sprintf(`{"schemaVersion":%d,"frame":%s,
		"floors":[{"key":"g","name":%q,"short":"G","order":0,"z":0,"height":3,
		"backdrop":{"pictureToken":%q,"widthPx":8,"heightPx":8,"origin":[0,8],"metresPerPixel":1,"turnDegrees":0},
		"rooms":[{"key":"a","name":"Lab","kind":"ROOM","polygon":[[0,0],[4,0],[4,4],[0,4]]}]}]%s}`,
		version, frame, name, picture, extra)
}

func pictureURL(endpoint, token string) string {
	return strings.TrimSuffix(endpoint, "/graphql") + "/buildings/" + url.PathEscape(token) + "/pictures/"
}

func uploadBuildingPicture(ctx context.Context, client *http.Client, path string) (string, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 8, 8))); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, fmt.Sprintf("%s%x", path, sha256.Sum256(buf.Bytes())), &buf)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "image/png")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var pic struct{ Token string }
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&pic) != nil || pic.Token == "" {
		return "", failWith(exitRefused, "building picture upload failed (HTTP %d)", resp.StatusCode)
	}
	return pic.Token, nil
}

func readBuildingPicture(ctx context.Context, client *http.Client, path, picture string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, path+url.PathEscape(picture), nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/png" {
		return nil, failWith(exitMissing, "building picture %q unavailable (HTTP %d)", picture, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
	if err != nil || len(body) == 0 || len(body) > 4096 {
		return nil, failWith(exitShape, "invalid building picture %q: %v", picture, err)
	}
	return body, nil
}

func seedBuildingHistory(ctx context.Context, q querier, client *http.Client, endpoint string, e entity,
	st *state, base *baseline, out io.Writer) ([]Recorded, error) {
	token := st.tokens["building"]
	path := pictureURL(endpoint, token)
	picture, err := uploadBuildingPicture(ctx, client, path)
	if err != nil {
		return nil, err
	}
	// A pre-v3 schema has no writer capability field.
	query := draftQuery
	if base == nil || base.typeDeclaresField(e.Area, "BuildingDraft", "equipmentWrites") {
		query = `query($token:String!){buildingDraft(token:$token){updatedAt equipmentWrites}}`
	}
	var rows []Recorded
	var plans [3]string
	var v3 bool
	key := map[string]any{"token": token}
	for i, name := range []string{"Ground", "Workshop", "Next draft"} {
		var draft struct {
			BuildingDraft struct {
				UpdatedAt       string
				EquipmentWrites bool
			}
		}
		if err := q.Query(ctx, endpoint, query, key, &draft); err != nil {
			return nil, err
		}
		if i == 1 {
			v3 = draft.BuildingDraft.EquipmentWrites
			if !v3 {
				fmt.Fprintln(out, "  building v3 not seeded: switch off or unavailable on baseline")
			}
		}
		doc := buildingDocument(st.frameJSON, picture, name, v3)
		var saved struct {
			SaveBuildingDraft struct{ UpdatedAt, PlacementEpoch string }
		}
		edit := map[string]any{"token": token, "revision": draft.BuildingDraft.UpdatedAt, "doc": doc}
		if err := q.Query(ctx, endpoint, saveDraft, edit, &saved); err != nil {
			return nil, failWith(exitRefused, "save building draft %d: %w", i+1, err)
		}
		// Record the server's compact rendering after checking the complete input.
		var stored struct {
			BuildingDraft struct{ Document, UpdatedAt string }
		}
		if err := q.Query(ctx, endpoint, draftQuery, key, &stored); err != nil {
			return nil, err
		}
		plans[i] = stored.BuildingDraft.Document
		want, err := canonical(json.RawMessage(doc))
		if err != nil {
			return nil, err
		}
		got, err := canonical(json.RawMessage(plans[i]))
		if err != nil || want != got || saved.SaveBuildingDraft.UpdatedAt != stored.BuildingDraft.UpdatedAt {
			return nil, failWith(exitMismatch, "saved draft %d differs from submitted plan or revision", i+1)
		}
		if i == 2 {
			break
		}
		st.draftRevision = stored.BuildingDraft.UpdatedAt
		st.placementEpoch = saved.SaveBuildingDraft.PlacementEpoch
		vars := e.Vars(st)
		rows, err = seedOne(ctx, q, endpoint, e, vars, st, nil, out)
		if err != nil {
			return nil, err
		}
		var published struct{ Version int }
		if len(rows) != 1 || json.Unmarshal(rows[0].Object, &published) != nil || published.Version != i+1 {
			return nil, failWith(exitShape, "expected publication %d for building %s", i+1, token)
		}
	}
	req := map[string]any{"building": token, "version": 2, "expectedEpoch": st.placementEpoch, "deviceToken": st.tokens["device"],
		"roomKey": "a", "point": map[string]any{"x": 2, "y": 2, "z": 1}}
	var placed struct{ PlaceDevice string }
	if err := q.Query(ctx, endpoint, placeProbe, map[string]any{"req": req}, &placed); err != nil {
		return nil, failWith(exitRefused, "place device: %w", err)
	}
	if placed.PlaceDevice == "" {
		return nil, failWith(exitMissing, "placeDevice returned no placement epoch")
	}
	// The service re-encodes the PNG. Preserve the actual download across releases.
	body, err := readBuildingPicture(ctx, client, path, picture)
	if err != nil {
		return nil, err
	}
	rows[0].Building = &buildingEvidence{plans[0], plans[1], plans[2], picture, body, st.tokens["device"]}
	if err := verifyBuilding(ctx, q, client, endpoint, rows[0]); err != nil {
		return nil, err
	}
	return rows, nil
}

func verifyBuilding(ctx context.Context, q querier, client *http.Client, endpoint string, row Recorded) error {
	want := row.Building
	if want == nil || want.Picture == "" || len(want.PNG) == 0 || want.First == "" || want.Second == "" || want.Draft == "" || want.Device == "" {
		return failWith(exitSetup, "incomplete building history on receipt")
	}
	var got struct {
		First, Second     string
		BuildingDraft     struct{ Document string }
		PublishedBuilding struct {
			Building   struct{ PublishedVersion int }
			Floor      struct{ Picture struct{ Token string } }
			Placements []struct {
				DeviceToken, RoomKey string
				Point                *struct{ X, Y, Z float64 }
			}
		}
	}
	if err := q.Query(ctx, endpoint, historyDoc, map[string]any{"token": row.Token}, &got); err != nil {
		return failWith(exitShape, "read building history: %w", err)
	}
	for _, check := range []struct{ name, before, after string }{
		{"version 1", want.First, got.First},
		{"version 2", want.Second, got.Second},
		{"draft", want.Draft, got.BuildingDraft.Document},
	} {
		if check.before != check.after {
			return failWith(exitMismatch, "building %s document changed", check.name)
		}
	}
	live := got.PublishedBuilding
	if live.Building.PublishedVersion != 2 || live.Floor.Picture.Token != want.Picture || len(live.Placements) != 1 ||
		live.Placements[0].DeviceToken != want.Device || live.Placements[0].RoomKey != "a" {
		return failWith(exitMismatch, "published building version, picture or placement changed")
	}
	point := live.Placements[0].Point
	if point == nil || point.X != 2 || point.Y != 2 || point.Z != 1 {
		return failWith(exitMismatch, "expected building placement at (2, 2, 1), got %+v", point)
	}
	body, err := readBuildingPicture(ctx, client, pictureURL(endpoint, row.Token), want.Picture)
	if err != nil {
		return err
	}
	if !bytes.Equal(want.PNG, body) {
		return failWith(exitMismatch, "building picture %q bytes changed", want.Picture)
	}
	return nil
}
