// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package alarmowners

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	graphql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
)

const session = `{"data":{"alarmOwnerSession":{"reference":"acme:2","canWrite":true,"canReadMembers":true,"locationRead":false}}}`
const member = `{"reference":"acme:3","available":true,"displayName":"Lee","locationRead":false}`
const gone = `{"reference":"acme:3","available":false,"displayName":null,"locationRead":false}`
const emptyPage = `{"data":{"alarmOwnerCandidates":{"members":[],"hasMore":true}}}`

func caller() context.Context {
	ctx := core.WithTenant(context.Background(), "acme")
	return auth.WithClaims(ctx, &auth.Claims{Tenant: "acme", TokenType: auth.TokenTypeAccess, Username: "reader", SessionID: "login", Authorities: []string{"*"}})
}

func directory(t *testing.T, reply string) (*Client, context.Context) {
	t.Helper()
	raw, err := os.ReadFile("../../user-management/graphql/schema.graphql")
	require.NoError(t, err)
	schema, err := graphql.ParseSchema(string(raw), nil)
	require.NoError(t, err)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer original" || r.Header.Get(auth.ServiceTenantHeader) != "" {
			t.Error("expected only the caller's credential")
		}
		var req struct {
			Query     string
			Variables map[string]any
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || len(schema.ValidateWithVariables(req.Query, req.Variables)) != 0 {
			t.Errorf("invalid query %s with %v", req.Query, req.Variables)
		}
		fmt.Fprint(w, reply)
	}))
	t.Cleanup(s.Close)
	return New(s.URL), auth.WithBearer(caller(), "original")
}

func TestOriginalBearer(t *testing.T) {
	c, ctx := directory(t, session)
	got, err := c.Session(ctx)
	require.NoError(t, err)
	require.Equal(t, Session{"acme:2", true, true, false}, got)
	_, err = c.Session(caller())
	require.ErrorIs(t, err, auth.ErrForbidden)
	_, err = c.Session(auth.WithClaims(ctx, &auth.Claims{Tenant: "acme", TokenType: auth.TokenTypeService, Authorities: []string{"*"}}))
	require.ErrorIs(t, err, auth.ErrForbidden)
	claims, _ := auth.ClaimsFromContext(ctx)
	claims.ClientId = "agent"
	_, err = c.Session(ctx)
	require.ErrorIs(t, err, auth.ErrForbidden)
}

func TestDirectoryMemberRefusal(t *testing.T) {
	const denied = `{"data":null,"errors":[{"message":"alarmOwnerTarget","extensions":{"code":"FORBIDDEN"}}]}`
	for _, live := range []bool{false, true} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct{ Query string }
			if json.NewDecoder(r.Body).Decode(&req) != nil {
				t.Error("invalid request")
			}
			if live && !strings.Contains(req.Query, "alarmOwnerMembers") {
				fmt.Fprint(w, session)
				return
			}
			fmt.Fprint(w, denied)
		}))
		t.Cleanup(server.Close)
		ctx := auth.WithBearer(caller(), "original")
		s, members, err := New(server.URL).Directory(ctx, []string{"acme:3"})
		require.Nil(t, members)
		if live {
			require.NoError(t, err)
			require.Equal(t, "acme:2", s.Reference)
			require.False(t, s.CanReadMembers)
		} else {
			require.ErrorIs(t, err, auth.ErrForbidden)
		}
	}
}

func TestTenantBinding(t *testing.T) {
	c, ctx := directory(t, strings.Replace(session, "acme:", "other:", 1))
	_, err := c.Session(ctx)
	require.ErrorIs(t, err, ErrUnknown)
	c, ctx = directory(t, `{"data":{"alarmOwnerCandidates":{"members":[`+strings.Replace(member, "acme:", "other:", 1)+`],"hasMore":false}}}`)
	_, err = c.Candidates(ctx, 1, 5)
	require.ErrorIs(t, err, ErrUnknown)
}

func TestPartialAnswer(t *testing.T) {
	for _, reply := range []string{
		strings.Replace(session, `,"locationRead":false`, "", 1),
		strings.Replace(session, `"data"`, `"errors":[{"message":"failed"}],"data"`, 1),
		session + strings.Repeat(" ", 2<<20),
		`{"data":{"alarmOwnerSession":null}}`,
	} {
		c, ctx := directory(t, reply)
		_, err := c.Session(ctx)
		require.ErrorIs(t, err, ErrUnknown)
	}
}

func TestOldSchema(t *testing.T) {
	c, ctx := directory(t, `{"errors":[{"message":"Cannot query field \"alarmOwnerCandidates\" on type \"Query\"."}]}`)
	_, err := c.Candidates(ctx, 1, 10)
	require.ErrorIs(t, err, ErrUnknown)
	c, ctx = directory(t, emptyPage)
	page, err := c.Candidates(ctx, 2, 10)
	require.NoError(t, err)
	require.Empty(t, page.Members)
	require.True(t, page.HasMore)
}

func TestTargetStanding(t *testing.T) {
	for _, tc := range []struct {
		data string
		want error
	}{
		{member, nil},
		{gone, ErrIneligible},
		{strings.Replace(member, "acme:3", "acme:4", 1), ErrUnknown},
		{strings.Replace(member, `"displayName":"Lee",`, "", 1), ErrUnknown},
	} {
		c, ctx := directory(t, `{"data":{"alarmOwnerTarget":`+tc.data+`}}`)
		got, err := c.Target(ctx, "acme:3")
		require.ErrorIs(t, err, tc.want)
		if err == nil {
			require.False(t, got.LocationRead)
			require.Equal(t, "Lee", got.DisplayName)
		}
	}
	c, ctx := directory(t, `{"data":null,"errors":[{"message":"alarmOwnerTarget","extensions":{"code":"FORBIDDEN"}}]}`)
	_, err := c.Target(ctx, "acme:3")
	require.ErrorIs(t, err, auth.ErrForbidden)
}

func TestMembersComplete(t *testing.T) {
	refs := []string{"acme:3", "acme:4"}
	for _, rows := range []string{member, member + "," + member, member + ",null", strings.Replace(gone, "acme:3", "other:4", 1) + "," + member} {
		c, ctx := directory(t, `{"data":{"alarmOwnerMembers":[`+rows+`]}}`)
		got, err := c.Members(ctx, refs)
		require.ErrorIs(t, err, ErrUnknown)
		require.Nil(t, got)
	}
	c, ctx := directory(t, `{"data":{"alarmOwnerMembers":[`+member+`,`+strings.Replace(gone, "acme:3", "acme:4", 1)+`]}}`)
	got, err := c.Members(ctx, refs)
	require.NoError(t, err)
	require.Equal(t, "Lee", got[0].DisplayName)
	require.False(t, got[1].Available)
	_, err = c.Members(ctx, make([]string, rdb.MaxLookupKeys+1))
	require.Error(t, err)
}

func TestBatchesAreAtomic(t *testing.T) {
	const rows = `{"data":{"alarmOwnerMembers":[` + member
	reply := rows + strings.Repeat(","+member, rdb.DefaultPageSize-1) + "]}}"
	refs := make([]string, rdb.MaxLookupKeys)
	for i := range refs {
		refs[i] = "acme:3"
	}
	c, ctx := directory(t, reply)
	got, err := c.Members(ctx, refs)
	require.NoError(t, err)
	require.Len(t, got, len(refs))
	got, err = c.Members(ctx, refs[:rdb.DefaultPageSize+1])
	require.ErrorIs(t, err, ErrUnknown)
	require.Nil(t, got)
}

func TestDirectoryDeadline(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(100 * time.Millisecond)
		fmt.Fprint(w, session)
	}))
	defer s.Close()
	c := New(s.URL)
	require.Positive(t, c.http.Timeout)
	c.http.Timeout = 15 * time.Millisecond
	_, err := c.Session(auth.WithBearer(caller(), "original"))
	require.ErrorIs(t, err, ErrUnknown)
}

func TestPreviewSwitch(t *testing.T) {
	for _, value := range []string{"", "false", "true", "1", "TRUE"} {
		t.Setenv("DC_ALARM_OWNERS_PREVIEW", value)
		on, err := config.AlarmOwnersPreviewEnabled(os.Getenv)
		require.Equal(t, value == "true", on)
		require.Equal(t, value == "1" || value == "TRUE", err != nil)
	}
}
