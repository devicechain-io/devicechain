// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package grouphistory

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	dmgql "github.com/devicechain-io/dc-device-management/graphql"
	dm "github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

func viewer(t *testing.T) context.Context {
	t.Helper()
	ctx := core.WithTenant(t.Context(), "sample")
	claims := &auth.Claims{
		Tenant: "sample", Username: "viewer", TokenType: auth.TokenTypeAccess, SessionID: "sample-session",
		Authorities: []string{string(auth.DeviceRead), string(auth.EventRead)},
	}
	claims.Subject = claims.Username
	return auth.WithBearer(auth.WithClaims(ctx, claims), "pretend")
}

// Exercise the served resolver so the draft, frozen selector and membership
// edges have the same semantics as they do in device-management.
func registry(t *testing.T) (*dm.Api, *Reader) {
	t.Helper()
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&rdb.PurgedTenant{}, &dm.Device{}, &dm.EntityGroup{}, &dm.EntityGroupVersion{},
		&dm.EntityRelationship{}, &dm.EntityRelationshipType{}, &dm.EntityAttribute{}))
	api := dm.NewApi(&rdb.RdbManager{Database: db})
	schema := gqlcore.MustParseSchema(dmgql.SchemaContent, &dmgql.SchemaResolver{})
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer pretend" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		var request struct {
			Query     string
			Variables map[string]any
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		ctx := context.WithValue(viewer(t), gqlcore.ContextApiKey, api)
		reply := schema.Exec(ctx, request.Query, "", request.Variables)
		if err := json.NewEncoder(w).Encode(reply); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(peer.Close)
	return api, newReader(peer.URL)
}

func TestStaticGroup(t *testing.T) {
	api, reader := registry(t)
	ctx := viewer(t)
	db := api.RDB.DB(core.WithTenant(t.Context(), "sample"))
	group := dm.EntityGroup{MemberType: "device", MembershipMode: "static"}
	group.Token = "room"
	require.NoError(t, db.Create(&group).Error)
	var kind dm.EntityRelationshipType
	kind.Token = dm.MembershipRelationshipType
	require.NoError(t, db.Create(&kind).Error)
	for _, token := range []string{"meter", "outside"} {
		var device dm.Device
		device.Token = token
		require.NoError(t, db.Create(&device).Error)
		if token == "meter" {
			edge := dm.EntityRelationship{SourceType: "group", SourceId: group.ID, TargetType: "device",
				TargetId: device.ID, RelationshipTypeId: kind.ID}
			edge.Token = "included"
			require.NoError(t, db.Create(&edge).Error)
			require.Equal(t, uint(1), device.ID)
		}
	}
	got, err := reader.Members(ctx, "room")
	require.NoError(t, err)
	require.Equal(t, map[string]uint64{"meter": 1}, got.Members)
}

func TestPublishedDynamicGroup(t *testing.T) {
	api, reader := registry(t)
	db := api.RDB.DB(core.WithTenant(t.Context(), "sample"))
	group := dm.EntityGroup{MemberType: "device", MembershipMode: "dynamic",
		Selector:      sql.NullString{String: `attr["zone"] == "draft"`, Valid: true},
		ActiveVersion: sql.NullInt32{Int32: 2, Valid: true}}
	group.Token = "room"
	require.NoError(t, db.Create(&group).Error)
	require.NoError(t, db.Create(&dm.EntityGroupVersion{EntityGroupId: group.ID, Version: 2,
		MemberType: "device", Selector: `attr["zone"] == "published"`}).Error)
	for _, zone := range []string{"published", "draft"} {
		var device dm.Device
		device.Token = zone
		require.NoError(t, db.Create(&device).Error)
		require.NoError(t, db.Create(&dm.EntityAttribute{
			EntityType: "device", EntityId: device.ID, Scope: string(dm.AttributeScopeShared), AttrKey: "zone",
			ValueType: string(dm.AttributeValueString), Value: sql.NullString{String: zone, Valid: true},
		}).Error)
	}

	got, err := reader.Members(viewer(t), "room")
	require.NoError(t, err)
	require.Equal(t, map[string]uint64{"published": 1}, got.Members)

	require.NoError(t, db.Model(&group).Update("active_version", nil).Error)
	got, err = reader.Members(viewer(t), "room")
	require.Error(t, err)
	require.Nil(t, got)
}

func TestRosterLimit(t *testing.T) {
	for _, size := range []int{1000, 1001} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			rows := make([]map[string]string, size)
			want := make(map[string]uint64, size)
			for i := range rows {
				token := fmt.Sprintf("meter-%d", i)
				rows[i] = map[string]string{"token": token, "id": strconv.Itoa(i + 1)}
				want[token] = uint64(i + 1)
			}
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Variables struct {
						Cap        int
						GroupToken string
					}
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				vars := body.Variables
				if vars.Cap != 1000 || vars.GroupToken != "room" {
					t.Error("expected only the group and a cap of 1000")
				}
				// Even a peer that ignores the requested cap must fail closed.
				json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"fleetMeasurementRoster": map[string]any{"groupId": "1", "epoch": "first", "version": 0, "members": rows}}})
			}))
			defer peer.Close()
			got, err := newReader(peer.URL).Members(viewer(t), "room")
			if size == 1001 {
				require.ErrorIs(t, err, ErrTooLarge)
				require.Nil(t, got)
				return
			}
			require.NoError(t, err)
			require.Equal(t, want, got.Members)
		})
	}
}

func TestMembershipChangesBetweenPages(t *testing.T) {
	// Each request sees a different two-device roster. A page walk could
	// return the first device of one and the second of the next.
	var calls atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			fmt.Fprint(w, `{"data":{"fleetMeasurementRoster":{"groupId":"1","epoch":"first","version":0,"members":[{"token":"a","id":"1"},{"token":"b","id":"2"}]}}}`)
		case 2:
			fmt.Fprint(w, `{"data":{"fleetMeasurementRoster":{"groupId":"1","epoch":"first","version":0,"members":[{"token":"b","id":"3"},{"token":"c","id":"4"}]}}}`)
		default:
			t.Error("unexpected page")
		}
	}))
	defer peer.Close()
	reader := newReader(peer.URL)
	for i, want := range []map[string]uint64{{"a": 1, "b": 2}, {"b": 3, "c": 4}} {
		got, err := reader.Members(viewer(t), "room")
		require.NoError(t, err)
		require.Equal(t, want, got.Members)
		require.Equal(t, int32(i+1), calls.Load())
	}
}

func TestRosterRefusesCallerBeforeForwarding(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("unexpected request")
	}))
	defer peer.Close()
	reader := newReader(peer.URL)
	for name, change := range map[string]func(*auth.Claims){
		"customer":     func(c *auth.Claims) { c.ScopeAnchors = []string{"customer:sample"} },
		"device only":  func(c *auth.Claims) { c.Authorities = []string{string(auth.DeviceRead)} },
		"event only":   func(c *auth.Claims) { c.Authorities = []string{string(auth.EventRead)} },
		"service":      func(c *auth.Claims) { c.TokenType = auth.TokenTypeService },
		"account":      func(c *auth.Claims) { c.Username = auth.ServiceAccountSubjectPrefix + "sample" },
		"agent":        func(c *auth.Claims) { c.ClientId = "example" },
		"other tenant": func(c *auth.Claims) { c.Tenant = "other" },
	} {
		ctx := viewer(t)
		c, _ := auth.ClaimsFromContext(ctx)
		change(c)
		got, err := reader.Members(ctx, "room")
		require.ErrorIs(t, err, auth.ErrForbidden, name)
		require.Nil(t, got)
	}
	_, err := reader.Members(auth.WithBearer(viewer(t), ""), "room")
	require.ErrorIs(t, err, auth.ErrUnauthenticated)
}

func TestRosterRefusesUnverifiedResponse(t *testing.T) {
	for _, tc := range []struct {
		body string
		want error
	}{
		{`{"errors":[{"extensions":{"code":"FLEET_LIMIT_1000"}}]}`, ErrTooLarge},
		{`{"errors":[{"message":"Bearer pretend","extensions":{"code":"FORBIDDEN"}}]}`, auth.ErrForbidden},
		{`{"data":{"fleetMeasurementRoster":{"groupId":"1","epoch":"first","version":0,"members":[]}},"errors":[{"message":"Bearer pretend"}]}`, ErrUnverified},
		{`{"data":{}}`, ErrUnverified},
		{`{"data":{"fleetMeasurementRoster":{"groupId":"1","epoch":"first","version":0,"members":null}}}`, ErrUnverified},
		{`{"data":{"fleetMeasurementRoster":{"groupId":"1","epoch":"first","version":0,"members":[null]}}}`, ErrUnverified},
		{`{"data":{"fleetMeasurementRoster":{"groupId":"1","epoch":"first","version":0,"members":[{"token":"a","id":"0"}]}}}`, ErrUnverified},
		{`{"data":{"fleetMeasurementRoster":{"groupId":"1","epoch":"first","version":0,"members":[{"token":"a","id":"1"},{"token":"a","id":"2"}]}}}`, ErrUnverified},
		{`{"data":{"fleetMeasurementRoster":{"groupId":"1","epoch":"first","version":0,"members":[{"token":"a","id":"1"},{"token":"b","id":"1"}]}}}`, ErrUnverified},
	} {
		peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, tc.body)
		}))
		got, err := newReader(peer.URL).Members(viewer(t), "room")
		peer.Close()
		require.ErrorIs(t, err, tc.want)
		require.Nil(t, got)
		require.NotContains(t, err.Error(), "pretend")
	}
}

func TestRosterRedirect(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/elsewhere" {
			t.Error("followed redirect")
			return
		}
		http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
	}))
	defer peer.Close()
	got, err := newReader(peer.URL).Members(viewer(t), "room")
	require.ErrorIs(t, err, ErrUnverified)
	require.Nil(t, got)
}

func TestRosterHangingServer(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer peer.Close()
	ctx, cancel := context.WithTimeout(viewer(t), 10*time.Second)
	defer cancel()
	got, err := newReader(peer.URL).Members(ctx, "room")
	require.NoError(t, ctx.Err(), "reader must enforce its own deadline")
	require.ErrorIs(t, err, ErrUnverified)
	require.Nil(t, got)
}

func TestRosterNeedsConfiguredPeer(t *testing.T) {
	_, err := NewReader(config.DeviceManagementConfiguration{})
	require.Error(t, err)
}
