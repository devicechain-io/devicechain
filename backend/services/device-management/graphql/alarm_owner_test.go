// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/devicechain-io/dc-device-management/alarmowners"
	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type ownerWire struct {
	ctx            context.Context
	root           *SchemaResolver
	api            *model.Api
	calls, queries atomic.Int32
	refs           atomic.Int32
}

func ownerSetup(t *testing.T, members, online, location bool) *ownerWire {
	ctx, _, api := dispositionWireCtx(t, auth.AlarmRead)
	ctx = auth.WithBearer(auth.WithClaims(ctx, &auth.Claims{Tenant: "acme", TokenType: auth.TokenTypeAccess, Username: "reader", SessionID: "login", Authorities: []string{"*"}}), "reader")
	f := &ownerWire{ctx: ctx, api: api}
	db := api.RDB.DB(ctx)
	require.NoError(t, db.AutoMigrate(&model.AlarmAssignmentChange{}))
	require.NoError(t, db.Exec("CREATE TABLE alarm_cycle_owners (tenant_id TEXT, alarm_id INTEGER, live_alarm_id INTEGER, current_cycle_id TEXT)").Error)
	require.NoError(t, db.Exec("CREATE TABLE alarm_cycles (tenant_id TEXT, cycle_id TEXT, alarm_id INTEGER, alarm_token TEXT, scope_anchors TEXT, position_derived BOOLEAN)").Error)
	require.NoError(t, db.Model(&model.Alarm{}).Where("id > 0").Update("state", model.AlarmStateActive).Error)
	require.NoError(t, db.Exec("INSERT INTO alarm_cycle_owners SELECT tenant_id,id,id,token FROM alarms WHERE id < 3").Error)
	require.NoError(t, db.Exec("INSERT INTO alarm_cycles SELECT tenant_id,token,id,token,NULL,false FROM alarms").Error)
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:assignments", func(q *gorm.DB) {
		if _, ok := q.Statement.Dest.(*[]model.AlarmAssignment); ok {
			f.queries.Add(1)
		}
	}))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		if !online {
			w.WriteHeader(503)
			return
		}
		var req struct {
			Query     string
			Variables struct {
				References []string
				Reference  string
			}
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			t.Error("invalid request")
		}
		f.refs.Add(int32(len(req.Variables.References)))
		if !members && strings.Contains(req.Query, "alarmOwnerMembers") {
			fmt.Fprint(w, `{"data":null,"errors":[{"extensions":{"code":"FORBIDDEN"}}]}`)
			return
		}
		reference := "acme:1"
		if r.Header.Get("Authorization") == "Bearer foreign" {
			reference = "foreign:1"
		}
		data := map[string]any{"alarmOwnerSession": map[string]any{"reference": reference, "canWrite": true, "canReadMembers": members, "locationRead": true}}
		member := func(ref string) any {
			return map[string]any{"reference": ref, "available": true, "displayName": "Lee", "locationRead": location}
		}
		if strings.Contains(req.Query, "alarmOwnerTarget") {
			data["alarmOwnerTarget"] = member(req.Variables.Reference)
		}
		rows := []any{}
		for _, ref := range req.Variables.References {
			rows = append(rows, member(ref))
		}
		data["alarmOwnerMembers"] = rows
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	t.Cleanup(server.Close)
	f.root = &SchemaResolver{AlarmOwners: alarmowners.New(server.URL)}
	return f
}

const ownerList = `{alarms(criteria:{pageNumber:1,pageSize:100}){results{assignment{cycleId revision owner ownerName mine state availability}}}}`
const ownerWrite = `mutation{setAlarmOwner(token:"alarm-01",cycleId:"alarm-01",expectedRevision:"0",target:{self:true}){token assignment{ownerName revision}}}`
const ownerHistory = `{alarmAssignmentHistory(token:"alarm-01",first:1){results{actor actorName previousOwner newOwner newOwnerName revision} hasMore endCursor}}`
const ownerMine = `{alarms(criteria:{pageNumber:1,pageSize:10,owner:{mine:true}}){results{token}}}`

func TestAlarmOwnerPage(t *testing.T) {
	f := ownerSetup(t, true, true, true)
	db := f.api.RDB.DB(f.ctx)
	for i := 4; i <= 100; i++ {
		a := &model.Alarm{State: string(model.AlarmStateActive), AlarmKey: fmt.Sprint(i)}
		a.Token = fmt.Sprint(i)
		require.NoError(t, db.Create(a).Error)
		require.NoError(t, db.Exec("INSERT INTO alarm_cycle_owners VALUES (?, ?, ?, ?)", "acme", a.ID, a.ID, a.Token).Error)
	}
	require.NoError(t, db.Exec("INSERT INTO alarm_assignment_changes (tenant_id,cycle_id,revision,new_membership_id) SELECT tenant_id,current_cycle_id,1,1 FROM alarm_cycle_owners WHERE alarm_id <> 2").Error)
	s := gql.MustParseSchema(SchemaContent, f.root)
	resp := s.Exec(f.ctx, ownerList, "", nil)
	require.Empty(t, resp.Errors)
	data := string(resp.Data)
	require.Equal(t, 100, strings.Count(data, `"assignment":`))
	require.Equal(t, 98, strings.Count(data, `"owner":"acme:1","ownerName":"Lee","mine":true,"state":"ASSIGNED","availability":"AVAILABLE"`))
	require.Contains(t, data, `"state":"PREPARING"`)
	require.Contains(t, data, `"state":"NOBODY"`)
	require.EqualValues(t, 1, f.queries.Load())
	require.EqualValues(t, 1, f.calls.Load())
	require.EqualValues(t, 1, f.refs.Load())
}

func TestAlarmOwnerPreviewOff(t *testing.T) {
	f := ownerSetup(t, true, true, true)
	f.root.AlarmOwners = nil
	s := gql.MustParseSchema(SchemaContent, f.root)
	resp := s.Exec(f.ctx, ownerList, "", nil)
	require.Empty(t, resp.Errors)
	require.Equal(t, 3, strings.Count(string(resp.Data), `"assignment":null`))
	require.Zero(t, f.queries.Load())
	for _, doc := range []string{ownerMine, ownerWrite, ownerHistory} {
		resp := s.Exec(f.ctx, doc, "", nil)
		require.Len(t, resp.Errors, 1)
		require.Equal(t, "FEATURE_SWITCHED_OFF", resp.Errors[0].Extensions["code"])
	}
	require.Zero(t, f.calls.Load())
}

func TestAlarmOwnerDirectoryDown(t *testing.T) {
	f := ownerSetup(t, true, false, false)
	s := gql.MustParseSchema(SchemaContent, f.root)
	require.NotEmpty(t, s.Exec(f.ctx, ownerMine, "", nil).Errors)
	require.NotEmpty(t, s.Exec(f.ctx, ownerWrite, "", nil).Errors)
	require.NoError(t, f.api.RDB.DB(f.ctx).Create(&model.AlarmAssignmentChange{CycleID: "alarm-01", Revision: 1, NewMembershipID: new(int64(1))}).Error)
	resp := s.Exec(f.ctx, ownerList, "", nil)
	require.Empty(t, resp.Errors)
	require.Contains(t, string(resp.Data), `"ownerName":null,"mine":null,"state":"ASSIGNED","availability":"UNKNOWN"`)
}

func TestAlarmOwnerPrivacy(t *testing.T) {
	f := ownerSetup(t, false, true, true)
	s := gql.MustParseSchema(SchemaContent, f.root)
	resp := s.Exec(f.ctx, ownerWrite, "", nil)
	require.Empty(t, resp.Errors)
	resp = s.Exec(f.ctx, ownerList, "", nil)
	require.Empty(t, resp.Errors)
	require.Contains(t, string(resp.Data), `"owner":null,"ownerName":null,"mine":true`)
	history := s.Exec(f.ctx, ownerHistory, "", nil)
	require.Empty(t, history.Errors)
	require.Contains(t, string(history.Data), `"actor":null,"actorName":null,"previousOwner":null,"newOwner":null,"newOwnerName":null,"revision":"1"`)
	require.NotEmpty(t, s.Exec(f.ctx, strings.Replace(ownerMine, "mine:true", `member:"acme:1"`, 1), "", nil).Errors)
	for _, claims := range []*auth.Claims{
		{Tenant: "acme", TokenType: auth.TokenTypeAccess, ScopeAnchors: []string{"customer:c"}},
		{Tenant: "acme", TokenType: auth.TokenTypeService},
	} {
		claims.Authorities = []string{"*"}
		ctx := auth.WithClaims(f.ctx, claims)
		require.NotEmpty(t, s.Exec(ctx, ownerWrite, "", nil).Errors)
		require.NotEmpty(t, s.Exec(ctx, ownerHistory, "", nil).Errors)
		require.NotEmpty(t, s.Exec(ctx, ownerMine, "", nil).Errors)
	}
}

func TestAlarmOwnerTarget(t *testing.T) {
	f := ownerSetup(t, true, true, false)
	s := gql.MustParseSchema(SchemaContent, f.root)
	doc := strings.Replace(ownerWrite, "self:true", `member:"acme:2"`, 1)
	require.NotEmpty(t, s.Exec(f.ctx, doc, "", nil).Errors, "unclassified alarms require location:read")
	require.NoError(t, f.api.RDB.DB(f.ctx).Model(&model.Alarm{}).Where("id = 1").Update("position_derived", false).Error)
	require.Empty(t, s.Exec(f.ctx, doc, "", nil).Errors)
	require.Contains(t, fmt.Sprint(s.Exec(f.ctx, ownerWrite, "", nil).Errors), model.ErrAlarmAssignmentMoved.Error())
	release := strings.Replace(strings.Replace(doc, `"0"`, `"1"`, 1), `member:"acme:2"`, "release:true", 1)
	require.Empty(t, s.Exec(f.ctx, release, "", nil).Errors)
	resp := s.Exec(f.ctx, ownerHistory, "", nil)
	require.Empty(t, resp.Errors)
	require.Contains(t, string(resp.Data), `"previousOwner":"acme:2","newOwner":null,"newOwnerName":null,"revision":"2"`)
	require.Contains(t, string(resp.Data), `"hasMore":true`)
	ctx := core.WithTenant(auth.WithBearer(f.ctx, "foreign"), "foreign")
	ctx = auth.WithClaims(ctx, &auth.Claims{Tenant: "foreign", TokenType: auth.TokenTypeAccess, Username: "reader", SessionID: "login", Authorities: []string{"*"}})
	for _, query := range []string{ownerHistory, ownerWrite, ownerList} {
		hidden := s.Exec(ctx, query, "", nil)
		missing := s.Exec(ctx, strings.ReplaceAll(query, "alarm-01", "absent"), "", nil)
		require.Equal(t, fmt.Sprint(missing.Errors), fmt.Sprint(hidden.Errors))
		require.Equal(t, missing.Data, hidden.Data)
		require.NotContains(t, string(hidden.Data), "acme:")
	}
}

func TestAlarmOwnerScope(t *testing.T) {
	f := ownerSetup(t, true, true, true)
	s := gql.MustParseSchema(SchemaContent, f.root)
	db := f.api.RDB.Database
	suppressionSQLiteOverlap(t, db)
	require.NoError(t, db.WithContext(f.ctx).Model(&model.Alarm{}).Where("id > 0").Update("scope_anchors", `{"customer:c"}`).Error)
	claims, _ := auth.ClaimsFromContext(f.ctx)
	claims.ScopeAnchors = []string{"customer:c"}
	resp := s.Exec(f.ctx, ownerList, "", nil)
	require.Empty(t, resp.Errors)
	require.Equal(t, 3, strings.Count(string(resp.Data), `"assignment":null`))
	require.Zero(t, f.queries.Load())
	require.Zero(t, f.calls.Load())
}

func TestAlarmOwnerFilters(t *testing.T) {
	f := ownerSetup(t, true, true, true)
	s := gql.MustParseSchema(SchemaContent, f.root)
	require.Empty(t, s.Exec(f.ctx, ownerWrite, "", nil).Errors)
	count := s.Exec(f.ctx, `{alarmCountsBySeverity(criteria:{owner:{mine:true}}){count}}`, "", nil)
	require.Empty(t, count.Errors)
	require.JSONEq(t, `{"alarmCountsBySeverity":[{"count":1}]}`, string(count.Data))
	for mode, token := range map[string]string{"mine:true": "alarm-01", `member:"acme:1"`: "alarm-01", "nobody:true": "alarm-02"} {
		doc := strings.Replace(ownerMine, "mine:true", mode, 1)
		resp := s.Exec(f.ctx, doc, "", nil)
		require.Empty(t, resp.Errors)
		require.JSONEq(t, `{"alarms":{"results":[{"token":"`+token+`"}]}}`, string(resp.Data))
	}
	for _, bad := range []string{"", "mine:false", "mine:true,nobody:true", `member:"other:1"`} {
		require.NotEmpty(t, s.Exec(f.ctx, strings.Replace(ownerMine, "mine:true", bad, 1), "", nil).Errors)
	}
	ctx := auth.WithClaims(f.ctx, &auth.Claims{Tenant: "acme", TokenType: auth.TokenTypeAccess, Authorities: []string{string(auth.AlarmRead)}})
	require.NotEmpty(t, s.Exec(ctx, ownerWrite, "", nil).Errors)
}

func TestAlarmHistoryHandoff(t *testing.T) {
	for _, allowed := range []bool{false, true} {
		f := ownerSetup(t, allowed, true, true)
		require.NoError(t, f.api.RDB.DB(f.ctx).Create(&model.AlarmAssignmentChange{
			CycleID: "alarm-01", Revision: 2, ActorMembershipID: 1,
			PreviousMembershipID: new(int64(2)), NewMembershipID: new(int64(1)),
		}).Error)
		s := gql.MustParseSchema(SchemaContent, f.root)
		resp := s.Exec(f.ctx, ownerHistory, "", nil)
		require.Empty(t, resp.Errors)
		if allowed {
			require.Contains(t, string(resp.Data), `"actor":"acme:1","actorName":"Lee","previousOwner":"acme:2","newOwner":"acme:1","newOwnerName":"Lee"`)
			require.EqualValues(t, 2, f.refs.Load())
		} else {
			require.Contains(t, string(resp.Data), `"actor":null,"actorName":null,"previousOwner":null,"newOwner":null,"newOwnerName":null,"revision":"2"`)
			require.Zero(t, f.refs.Load())
		}
	}
}

func TestAlarmAssignmentPersonOnly(t *testing.T) {
	f := ownerSetup(t, true, false, false)
	s := gql.MustParseSchema(SchemaContent, f.root)
	for name, change := range map[string]func(*auth.Claims){
		"account": func(c *auth.Claims) { c.Username = auth.ServiceAccountSubjectPrefix + "sa" },
		"subject": func(c *auth.Claims) { c.Subject = auth.ServiceAccountSubjectPrefix + "sa" },
		"agent":   func(c *auth.Claims) { c.ClientId = "client" },
		"service": func(c *auth.Claims) { c.TokenType = auth.TokenTypeService },
		"admin":   func(c *auth.Claims) { c.ActingAsSuperuser = true },
		"no user": func(c *auth.Claims) { c.Username = "" },
		"no sid":  func(c *auth.Claims) { c.SessionID = "" },
	} {
		t.Run(name, func(t *testing.T) {
			valid, _ := auth.ClaimsFromContext(f.ctx)
			claims := *valid
			change(&claims)
			ctx := auth.WithClaims(f.ctx, &claims)
			resp := s.Exec(ctx, ownerList, "", nil)
			require.Empty(t, resp.Errors)
			require.Equal(t, 3, strings.Count(string(resp.Data), `"assignment":null`))
			require.Zero(t, f.queries.Swap(0))
			require.Zero(t, f.calls.Swap(0))
			_, err := f.root.AlarmOwners.Session(ctx)
			require.ErrorIs(t, err, auth.ErrForbidden)
			require.Zero(t, f.calls.Load())
		})
	}
}

func TestBulkAlarmAssignments(t *testing.T) {
	f := ownerSetup(t, true, true, true)
	db := f.api.RDB.DB(f.ctx)
	alarms := make([]model.Alarm, 1001)
	for i := range alarms {
		a := &alarms[i]
		a.Token = fmt.Sprintf("bulk-%d", i)
		a.AlarmKey = a.Token
		a.State = string(model.AlarmStateActive)
	}
	require.NoError(t, db.CreateInBatches(&alarms, 50).Error)
	require.NoError(t, db.Exec("INSERT INTO alarm_cycle_owners SELECT tenant_id,id,id,token FROM alarms WHERE id > 3").Error)
	require.NoError(t, db.Exec("INSERT INTO alarm_assignment_changes (tenant_id,cycle_id,revision,new_membership_id) SELECT tenant_id,current_cycle_id,1,alarm_id FROM alarm_cycle_owners WHERE alarm_id > 3").Error)
	bulk := BulkAcknowledgeAlarmsResultResolver{M: model.BulkAcknowledgeResult{Acknowledged: alarms}, S: f.root, C: f.ctx}
	for _, alarm := range bulk.Acknowledged() {
		a, err := alarm.Assignment(f.ctx)
		require.NoError(t, err)
		require.NotNil(t, a)
		require.Equal(t, alarm.M.Token, a.CycleID())
		require.Equal(t, new("Lee"), a.OwnerName())
	}
	require.EqualValues(t, 2, f.queries.Load())
	require.EqualValues(t, len(alarms), f.refs.Load())
}

func TestAlarmAssignmentMemberReadRevoked(t *testing.T) {
	f := ownerSetup(t, false, true, true)
	require.NoError(t, f.api.RDB.DB(f.ctx).Create(&model.AlarmAssignmentChange{CycleID: "alarm-01", Revision: 1, NewMembershipID: new(int64(1))}).Error)
	s := gql.MustParseSchema(SchemaContent, f.root)
	resp := s.Exec(f.ctx, ownerList, "", nil)
	require.Empty(t, resp.Errors)
	require.Contains(t, string(resp.Data), `"cycleId":"alarm-01","revision":"1","owner":null,"ownerName":null,"mine":true,"state":"ASSIGNED","availability":"UNKNOWN"`)
	require.EqualValues(t, 2, f.calls.Load())
}
