// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-microservice/graphql/schemaplane"
	"github.com/devicechain-io/dc-microservice/userclient"
	"github.com/stretchr/testify/require"
)

func TestBuildingPreviewSwitch(t *testing.T) {
	for _, tc := range []struct {
		codes []string
		skip  bool
	}{
		{[]string{"FEATURE_SWITCHED_OFF"}, true},
		{[]string{"FEATURE_SWITCHED_OFF", "FORBIDDEN"}, false},
		{[]string{"FORBIDDEN"}, false},
	} {
		err := failWith(exitRefused, "create: %w", &userclient.GraphQLError{Codes: tc.codes})
		require.Equal(t, tc.skip, buildingSwitchOff(err))
	}
}

func TestBuildingWritePoll(t *testing.T) {
	const pending = "building writes require a confirmed single-release pod inventory"
	busy := &userclient.GraphQLError{Messages: []string{pending}, Codes: []string{""}}
	e, ok := seededEntityNamed("building")
	require.True(t, ok)
	create := func(ctx context.Context, q querier) error {
		st := newState("probe")
		_, err := seedBuilding(ctx, q, "endpoint", e, e.Vars(st), st, io.Discard)
		return err
	}
	synctest.Test(t, func(t *testing.T) {
		q := &stubQuerier{errs: []error{busy, busy}, responses: []string{"", "", `{"createBuilding":{"token":"apiprobe-building"}}`}}
		start := time.Now()
		require.NoError(t, create(t.Context(), q))
		require.Equal(t, 3, q.calls)
		require.Equal(t, 2*settleInterval, time.Since(start))
	})
	for _, refusal := range []error{
		&userclient.GraphQLError{Messages: []string{pending}, Codes: []string{"FORBIDDEN"}},
		&userclient.GraphQLError{Messages: []string{pending, "other"}, Codes: []string{"", ""}},
		errPlain(pending),
	} {
		q := &stubQuerier{errs: []error{refusal}}
		require.ErrorIs(t, create(t.Context(), q), refusal)
		require.Equal(t, 1, q.calls)
	}
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		err := create(t.Context(), queryFunc(func(string) error { return busy }))
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Equal(t, 90*time.Second, time.Since(start))
	})
}

func TestBuildingHistory(t *testing.T) {
	st := newState("probe")
	path := "/buildings/" + st.tok("building") + "/pictures/"
	var picture atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPut:
			body, err := io.ReadAll(r.Body)
			if err != nil || r.URL.Path != fmt.Sprintf("%s%x", path, sha256.Sum256(body)) {
				t.Errorf("invalid upload: %s, %v", r.URL, err)
			}
			if _, err := png.Decode(bytes.NewReader(body)); err != nil {
				t.Error(err)
			}
			picture.Store(body)
			fmt.Fprint(w, `{"token":"pic"}`)
		case http.MethodGet:
			if r.URL.Path != path+"pic" {
				t.Errorf("wrong picture: %s", r.URL)
			}
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(picture.Load().([]byte))
		}
	}))
	defer server.Close()

	st.tokens["building"], st.tokens["device"] = st.tok("building"), st.tok("device")
	st.frameJSON = `{"id":"1","token":"site","revision":1,"latitude":0,"longitude":0,"elevationMeters":0,"yawDegrees":0}`
	op, ok := seededEntityNamed("building-version")
	require.True(t, ok)
	key := map[string]any{"token": st.tokens["building"]}
	schema := servedSchema(t, op.Area, schemaplane.MountTenant)
	require.Empty(t, schema.ValidateWithVariables(frameQuery, key))
	require.Empty(t, schema.ValidateWithVariables(historyDoc, key))
	q := &lifecycleQuerier{t: t, schema: schema}
	var plans []string
	for i, name := range []string{"Ground", "Workshop", "Next draft"} {
		doc := buildingDocument(st.frameJSON, "pic", name, i > 0)
		plans = append(plans, doc)
		q.calls = append(q.calls,
			lifecycleCall{"buildingDraft", key, `{"buildingDraft":{"updatedAt":"edit","equipmentWrites":true}}`},
			lifecycleCall{"saveBuildingDraft", map[string]any{"token": st.tokens["building"], "revision": "edit", "doc": doc},
				`{"saveBuildingDraft":{"updatedAt":"saved","placementEpoch":"0"}}`},
			lifecycleCall{"buildingDraft", key, fmt.Sprintf(`{"buildingDraft":{"document":%q,"updatedAt":"saved"}}`, doc)})
		if i < 2 {
			q.calls = append(q.calls, lifecycleCall{"publishBuilding", map[string]any{"token": st.tokens["building"],
				"expectedUpdatedAt": "saved", "expectedEpoch": "0"}, fmt.Sprintf(`{"publishBuilding":{"version":%d,"publishedBy":"probe"}}`, i+1)})
		}
	}
	req := map[string]any{"building": st.tokens["building"], "deviceToken": st.tokens["device"], "version": 2, "expectedEpoch": "0",
		"roomKey": "a", "point": map[string]any{"x": 2, "y": 2, "z": 1}}
	const point = `{"x":2,"y":2,"z":1}`
	history := fmt.Sprintf(`{"first":%q,"second":%q,"buildingDraft":{"document":%q},
		"publishedBuilding":{"building":{"publishedVersion":2},"floor":{"picture":{"token":"pic"}},
		"placements":[{"deviceToken":%q,"roomKey":"a","point":%s}]}}`, plans[0], plans[1], plans[2], st.tokens["device"], point)
	q.calls = append(q.calls, lifecycleCall{"placeDevice", map[string]any{"req": req}, `{"placeDevice":"1"}`},
		lifecycleCall{"first:buildingVersion", key, history})
	endpoint := server.URL + "/graphql"
	rows, err := seedBuildingHistory(t.Context(), q, server.Client(), endpoint, op, st, nil, io.Discard)
	require.NoError(t, err)
	require.Equal(t, len(q.calls), q.next)
	require.NotEmpty(t, picture.Load())
	require.Equal(t, picture.Load(), rows[0].Building.PNG)
	require.Contains(t, rows[0].Building.Second, `"schemaVersion":3`)
	require.Contains(t, rows[0].Building.Second, `"pictureToken":"pic"`)

	var row Recorded
	raw, err := json.Marshal(rows[0])
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &row))
	verify := func(reply string) error {
		return verifyBuilding(context.Background(), &stubQuerier{responses: []string{reply}}, server.Client(), endpoint, row)
	}
	require.NoError(t, verify(history))
	for _, tc := range []struct{ name, point string }{
		{"changed height", `{"x":2,"y":2,"z":0}`},
		{"changed x", `{"x":3,"y":2,"z":1}`},
		{"missing point", `null`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := strings.Replace(history, point, tc.point, 1)
			require.Equal(t, exitMismatch, codeOf(verify(bad)))
		})
	}
	t.Run("old writer", func(t *testing.T) {
		rewritten := buildingDocument(st.frameJSON, "pic", "Workshop", false)
		bad := strings.Replace(history, fmt.Sprintf("%q", plans[1]), fmt.Sprintf("%q", rewritten), 1)
		require.Equal(t, exitMismatch, codeOf(verify(bad)))
	})
	t.Run("missing picture", func(t *testing.T) {
		bad := strings.Replace(history, `"picture":{"token":"pic"}`, `"picture":null`, 1)
		require.Equal(t, exitMismatch, codeOf(verify(bad)))
	})
	t.Run("picture bytes", func(t *testing.T) {
		picture.Store([]byte("different"))
		require.Equal(t, exitMismatch, codeOf(verify(history)))
	})
}
