// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type linkTestPeers struct {
	generation int64
	verifyErr  error
	disabled   bool
	customerID string
	deviceErr  error
}

func (p *linkTestPeers) VerifyMembershipGrant(_ context.Context, _ string, grant auth.MembershipGrant) (bool, error) {
	return !p.disabled && p.generation == grant.Generation, p.verifyErr
}

func (p *linkTestPeers) CustomerID(context.Context, string, string) (string, error) {
	return p.customerID, nil
}

func (p *linkTestPeers) EligibleDevice(_ context.Context, _, _, _, device string, measurements []string) (string, error) {
	if device != "pump" || len(measurements) != 1 || measurements[0] != "flow" {
		return "", errors.New("not an eligible numeric measurement")
	}
	return "21", p.deviceErr
}

func (*linkTestPeers) Missing(context.Context, string, string, []string) ([]string, error) {
	return nil, nil
}

const shareTestBoard = `{
	"schemaVersion": 3, "title": "Acme",
	"canvas": {"grid": {"columns": 6}, "breakpoints":{"base":0}},
	"slots": {"meter":{"type":"device","defaultBinding":{"kind":"device","deviceToken":"pump"}}},
	"widgets":[{"id":"chart","type":"timeseries-chart",
		"widget":{"version":"1.13.0","optionsVersion":2,"sdkApiVersion":1},
		"options":{"title":"Flow","markAlarmsScope":"series"},
		"layout":{"base":{"mode":"grid","col":0,"row":0,"cols":3,"rows":2}},
		"datasource":{"kind":"slot","slot":"meter","measurements":["flow"]}}]
}`

func shareTestContext(tenant string, granted ...auth.Authority) context.Context {
	authorities := make([]string, 0, len(granted))
	for _, authority := range granted {
		authorities = append(authorities, string(authority))
	}
	return auth.WithClaims(core.WithTenant(context.Background(), tenant), &auth.Claims{
		Tenant:          tenant,
		TokenType:       auth.TokenTypeAccess,
		Email:           "admin@example.com",
		MembershipGrant: &auth.MembershipGrant{ID: 23, Generation: 4},
		Authorities:     authorities,
	})
}

func shareLinkAdminContext(tenant string) context.Context {
	return shareTestContext(tenant, auth.DashboardShareLink, auth.MemberWrite, auth.DashboardWrite)
}

func newShareLinkTestAPI(t *testing.T) (*Api, *linkTestPeers) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&Dashboard{}, &DashboardVersion{}, &DashboardShare{},
		&DashboardShareLink{}, &DashboardShareLinkAudit{}))
	api := NewApi(&rdb.RdbManager{Database: db})
	peers := &linkTestPeers{generation: 4, customerID: "11"}
	api.ShareTargets = peers
	api.ShareLinkPolicy = &ShareLinkPolicy{
		AllowedTenants: map[string]bool{"acme": true, "globex": true},
		Key:            bytes.Repeat([]byte{1}, 32),
		Issuers:        peers,
		Targets:        peers,
	}
	return api, peers
}

func plantSharedBoard(t *testing.T, api *Api, ctx context.Context) {
	t.Helper()
	_, err := api.CreateDashboard(ctx, &DashboardCreateRequest{Token: "board", Definition: shareTestBoard})
	require.NoError(t, err)
	_, _, err = api.PublishDashboard(ctx, "board", nil, nil, "owner", nil)
	require.NoError(t, err)
	_, err = api.ShareDashboard(ctx, "board", []string{"customer:works"})
	require.NoError(t, err)
}

func TestDashboardShareLinkLifecycle(t *testing.T) {
	api, peers := newShareLinkTestAPI(t)
	ctx := shareLinkAdminContext("acme")
	plantSharedBoard(t, api, ctx)

	_, _, err := api.CreateDashboardShareLink(ctx, "board", "works", 2, nil)
	require.Error(t, err, "stale confirmation")
	_, _, err = api.CreateDashboardShareLink(ctx, "board", "another", 1, nil)
	require.Error(t, err, "unshared customer")
	tooLong := int32(7*24*60*60 + 1)
	_, _, err = api.CreateDashboardShareLink(ctx, "board", "works", 1, &tooLong)
	require.Error(t, err, "overlong expiry")
	peers.deviceErr = errors.New("device has been reassigned")
	_, _, err = api.CreateDashboardShareLink(ctx, "board", "works", 1, nil)
	require.Error(t, err)
	peers.deviceErr = nil

	link, url, err := api.CreateDashboardShareLink(ctx, "board", "works", 1, nil)
	require.NoError(t, err)
	require.Equal(t, 24*time.Hour, link.ExpiresAt.Sub(link.CreatedAt))
	credential, ok := strings.CutPrefix(url, "/dash#share=")
	require.True(t, ok)
	secret, err := base64.RawURLEncoding.DecodeString(credential)
	require.NoError(t, err)
	require.Len(t, secret, 32)
	require.NotEqual(t, secret, link.Digest)
	require.NotContains(t, string(link.Payload), "pump")
	require.NotContains(t, string(link.Payload), "flow")
	var manifest []shareSeries
	require.NoError(t, json.Unmarshal(link.Manifest, &manifest))
	require.Len(t, manifest, 1)
	require.Equal(t, "21", manifest[0].DeviceID)
	require.Contains(t, string(link.Payload), manifest[0].ID)

	read, err := api.ValidateDashboardShareLink(context.Background(), credential)
	require.NoError(t, err)
	require.Equal(t, link.ID, read.ID)
	key := api.ShareLinkPolicy.Key
	api.ShareLinkPolicy.Key = bytes.Repeat([]byte{2}, 32)
	_, err = api.ValidateDashboardShareLink(context.Background(), credential)
	require.ErrorIs(t, err, ErrShareLinkUnavailable)
	api.ShareLinkPolicy.Key = key
	_, _, err = api.PublishDashboard(ctx, "board", nil, nil, "owner", nil)
	require.NoError(t, err)
	_, _, err = api.CreateDashboardShareLink(ctx, "board", "works", 1, nil)
	require.Error(t, err, "an existing but inactive version is not issuable")
	read, err = api.ValidateDashboardShareLink(context.Background(), credential)
	require.NoError(t, err)
	require.Equal(t, link.VersionID, read.VersionID)
	require.EqualValues(t, 1, read.Version)

	peers.verifyErr = errors.New("user-management unreachable")
	_, err = api.ValidateDashboardShareLink(context.Background(), credential)
	require.ErrorIs(t, err, ErrShareLinkUnavailable)
	peers.verifyErr = nil
	peers.disabled = true
	_, err = api.ValidateDashboardShareLink(context.Background(), credential)
	require.ErrorIs(t, err, ErrShareLinkUnavailable)
	peers.disabled = false
	peers.generation = 6
	_, err = api.ValidateDashboardShareLink(context.Background(), credential)
	require.ErrorIs(t, err, ErrShareLinkUnavailable)
	peers.generation = 4
	peers.customerID = "12"
	_, err = api.ValidateDashboardShareLink(context.Background(), credential)
	require.ErrorIs(t, err, ErrShareLinkUnavailable)
	peers.customerID = "11"

	db := api.RDB.DB(ctx)
	require.NoError(t, db.Model(link).Update("expires_at", time.Now().UTC().Add(-time.Hour)).Error)
	_, err = api.ValidateDashboardShareLink(context.Background(), credential)
	require.ErrorIs(t, err, ErrShareLinkUnavailable)
	require.NoError(t, db.Model(link).Update("expires_at", time.Now().UTC().Add(time.Hour)).Error)

	other := shareLinkAdminContext("globex")
	plantSharedBoard(t, api, other)
	list, err := api.DashboardShareLinks(other, "board", 0)
	require.NoError(t, err)
	require.Empty(t, list)
	_, err = api.RevokeDashboardShareLink(other, link.ID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	list, err = api.DashboardShareLinks(ctx, "board", 0)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Empty(t, list[0].Digest)
	require.Empty(t, list[0].Manifest)

	revoked, err := api.RevokeDashboardShareLink(ctx, link.ID)
	require.NoError(t, err)
	require.NotNil(t, revoked.RevokedAt)
	_, err = api.RevokeDashboardShareLink(ctx, link.ID)
	require.NoError(t, err)
	_, err = api.ValidateDashboardShareLink(context.Background(), credential)
	require.ErrorIs(t, err, ErrShareLinkUnavailable)
	var audit []DashboardShareLinkAudit
	require.NoError(t, db.Where("link_id = ?", link.ID).Order("id").Find(&audit).Error)
	require.Len(t, audit, 2)
	require.Equal(t, "admin@example.com", audit[0].Actor)
	require.Equal(t, "created", audit[0].Action)
	require.Equal(t, "revoked", audit[1].Action)
}

func TestShareLinkUnshare(t *testing.T) {
	api, _ := newShareLinkTestAPI(t)
	ctx := shareLinkAdminContext("acme")
	plantSharedBoard(t, api, ctx)
	_, url, err := api.CreateDashboardShareLink(ctx, "board", "works", 1, nil)
	require.NoError(t, err)
	secret := strings.TrimPrefix(url, "/dash#share=")
	_, err = api.ShareDashboard(ctx, "board", nil)
	require.NoError(t, err)
	_, err = api.ValidateDashboardShareLink(context.Background(), secret)
	require.ErrorIs(t, err, ErrShareLinkUnavailable)
}

func TestShareLinkRequiresPolicyAndExplicitAuthority(t *testing.T) {
	api, _ := newShareLinkTestAPI(t)
	ctx := shareTestContext("acme", auth.DashboardWrite, auth.MemberWrite)
	_, _, err := api.CreateDashboardShareLink(ctx, "board", "works", 1, nil)
	require.ErrorIs(t, err, auth.ErrForbidden)

	ctx = shareLinkAdminContext("acme")
	plantSharedBoard(t, api, ctx)
	wildcard := shareTestContext("acme", auth.AuthorityAll)
	_, _, err = api.CreateDashboardShareLink(wildcard, "board", "works", 1, nil)
	require.ErrorIs(t, err, auth.ErrForbidden)

	claims, _ := auth.ClaimsFromContext(ctx)
	scoped := *claims
	scoped.ScopeAnchors = []string{"customer:works"}
	_, _, err = api.shareLinkAdmin(auth.WithClaims(ctx, &scoped))
	require.ErrorIs(t, err, auth.ErrScopeUnsupported)

	delete(api.ShareLinkPolicy.AllowedTenants, "acme")
	_, _, err = api.CreateDashboardShareLink(ctx, "board", "works", 1, nil)
	require.ErrorIs(t, err, auth.ErrForbidden)
}

func TestCreateDashboardShareLinkRefusesDeletedTenant(t *testing.T) {
	api, _ := newShareLinkTestAPI(t)
	ctx := shareLinkAdminContext("acme")
	plantSharedBoard(t, api, ctx)
	api.TenantDeleted = func(tenant string) bool { return tenant == "acme" }

	_, _, err := api.CreateDashboardShareLink(ctx, "board", "works", 1, nil)
	var deleted *TenantDeletedError
	require.ErrorAs(t, err, &deleted)
	require.Equal(t, "acme", deleted.Tenant)
}

func TestSharePayloadRefusesDynamicAndRemoteContent(t *testing.T) {
	peers := &linkTestPeers{}
	for _, definition := range []string{
		strings.Replace(shareTestBoard, "timeseries-chart", "entity-selector", 1),
		strings.Replace(shareTestBoard, `"kind":"slot"`, `"kind":"anchor"`, 1),
		strings.Replace(shareTestBoard, `"type":"device"`, `"type":"device","candidates":{"deviceType":"pump"}`, 1),
		strings.Replace(shareTestBoard, `"canvas": {`, `"canvas": {"background":{"imageUrl":"https://example.invalid/image"},`, 1),
		strings.Replace(shareTestBoard, `"markAlarmsScope":"series"`, `"customCode":"script"`, 1),
		strings.Replace(shareTestBoard, `"markAlarmsScope":"series"`, `"markAlarms":true`, 1),
		strings.Replace(shareTestBoard, `"flow"`, `"private"`, 1),
		strings.Replace(shareTestBoard, `"base":0`, `"base":0,"phone":{"minWidth":300,"columns":4,"asset":"remote"}`, 1),
		strings.Replace(shareTestBoard, `"base":0`, `"base":0,"phone":{"minWidth":300,"columns":0}`, 1),
		strings.Replace(shareTestBoard, `"base":0`, `"base":0,"phone":{"columns":4}`, 1),
	} {
		_, _, err := compileSharePayload(context.Background(), peers, "acme", "works", "11", []byte(definition))
		require.Error(t, err)
	}
}

func TestSharePayloadPreservesResponsiveBreakpoints(t *testing.T) {
	definition := strings.Replace(shareTestBoard, `"breakpoints":{"base":0}`,
		`"breakpoints":{"base":0,"phone":{"minWidth":300,"columns":4},"wide":900}`, 1)
	payload, _, err := compileSharePayload(context.Background(), &linkTestPeers{}, "acme", "works", "11", []byte(definition))
	require.NoError(t, err)
	var render struct {
		Breakpoints json.RawMessage
	}
	require.NoError(t, json.Unmarshal(payload, &render))
	require.JSONEq(t, `{"base":0,"phone":{"minWidth":300,"columns":4},"wide":900}`, string(render.Breakpoints))
}
