// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

const myPins = `{myFavourites{kind key}}`

func favouriteWire(t *testing.T) (*wireEnv, *auth.Claims, *auth.Claims, *iam.Membership) {
	t.Helper()
	w := newWireEnv(t)
	w.db = w.db.WithContext(core.WithSystemContext(context.Background()))
	require.NoError(t, w.db.Exec("PRAGMA foreign_keys = ON").Error)
	migration := schema.NewFavouritesMigration()
	require.NoError(t, migration.Migrate(w.db))
	ctx := context.Background()
	w.addWireMember(t, "pat@acme.example", []string{iam.ViewerRoleToken})
	kv := recordKV{records: map[string][]byte{}}
	w.mgr.SetSessionStore(kv)
	a, b := bossClaims(), bossClaims()
	b.Username = "pat@acme.example"
	for _, c := range []*auth.Claims{a, b} {
		id, err := w.store.IdentityByEmail(ctx, c.Username)
		require.NoError(t, err)
		c.Email, c.SessionID = c.Username, auth.SessionID(uuid.NewString())
		kv.records["sid."+string(c.SessionID)] = fmt.Appendf(nil,
			`{"epoch":%q,"email":%q,"method":"password","anchor":%q}`, id.SessionEpoch, id.Email, time.Now().UTC().Format(time.RFC3339Nano))
	}
	id, err := w.store.IdentityByEmail(ctx, a.Email)
	require.NoError(t, err)
	return w, a, b, &id.Memberships[0]
}

func pinDoc(kind, key string, pinned bool) string {
	return fmt.Sprintf(`mutation{setFavourite(target:{kind:%s,key:%q},pinned:%t){kind key}}`, kind, key, pinned)
}

func TestFavouritePrivate(t *testing.T) {
	w, a, b, _ := favouriteWire(t)
	for _, c := range []*auth.Claims{a, b} {
		_, err := w.exec(t, c, pinDoc("DEVICE", "42", true), nil)
		require.Nil(t, err)
		if c == a {
			data, err := w.exec(t, b, myPins, nil)
			require.Nil(t, err)
			require.Empty(t, data["myFavourites"])
		}
	}
	for range 2 {
		_, err := w.exec(t, b, pinDoc("DEVICE", "42", false), nil)
		require.Nil(t, err)
	}
	got, err := w.exec(t, a, myPins, nil)
	require.Nil(t, err)
	require.Equal(t, []any{map[string]any{"kind": "DEVICE", "key": "42"}}, got["myFavourites"])
}

func TestFavouriteTenant(t *testing.T) {
	w, a, _, mem := favouriteWire(t)
	ctx := context.Background()
	tenant, err := w.store.TenantByToken(ctx, a.Tenant)
	require.NoError(t, err)
	require.NoError(t, w.store.CreateTenant(ctx, &iam.Tenant{Token: "other", TierID: tenant.TierID, Enabled: true, PurgeState: iam.PurgeActive}))
	_, err = w.store.AddMembership(ctx, mem.IdentityID, "other", mem.TenantRoles)
	require.NoError(t, err)
	_, ext := w.exec(t, a, pinDoc("PAGE", "home", true), nil)
	require.Nil(t, ext)
	a.Tenant = "other"
	got, ext := w.exec(t, a, myPins, nil)
	require.Nil(t, ext)
	require.Empty(t, got["myFavourites"])
}

func TestFavouriteMembershipCascade(t *testing.T) {
	w, a, _, mem := favouriteWire(t)
	_, ext := w.exec(t, a, pinDoc("PAGE", "home", true), nil)
	require.Nil(t, ext)
	ctx := context.Background()
	require.NoError(t, w.store.RemoveMembership(ctx, mem))
	var count int64
	require.NoError(t, w.db.Table("iam_favourites").Count(&count).Error)
	require.Zero(t, count)
	_, err := w.store.AddMembership(ctx, mem.IdentityID, a.Tenant, mem.TenantRoles)
	require.NoError(t, err)
	data, ext := w.exec(t, a, myPins, nil)
	require.Nil(t, ext)
	require.Empty(t, data["myFavourites"])
}

func TestFavouriteLiveMember(t *testing.T) {
	w, a, b, mem := favouriteWire(t)
	for _, change := range []func(*auth.Claims){
		func(c *auth.Claims) { c.ClientId = "agent" },
		func(c *auth.Claims) { c.TokenType = auth.TokenTypeService },
		func(c *auth.Claims) { c.Email = b.Email },
		func(c *auth.Claims) { c.SessionID = b.SessionID },
		func(c *auth.Claims) { c.SessionID = auth.SessionID(uuid.NewString()) },
		func(c *auth.Claims) {
			require.NoError(t, w.store.SetMembershipEnabled(context.Background(), mem, false))
		},
	} {
		c := *a
		change(&c)
		for _, doc := range []string{myPins, pinDoc("PAGE", "home", true)} {
			_, ext := w.exec(t, &c, doc, nil)
			require.Equal(t, "FORBIDDEN", ext["code"], "%v", ext)
		}
	}
}

// A superuser's token says it acts as one. Its pins are a member's: it needs an
// enabled membership of a live tenant, and sees no one else's.
func TestFavouriteSuperuser(t *testing.T) {
	w, a, b, mem := favouriteWire(t)
	ctx := context.Background()
	require.NoError(t, w.store.CreateRole(ctx, &iam.Role{Scope: iam.ScopeSystem, Token: iam.SuperuserRoleToken, Authorities: []string{"*"}}))
	roles, err := w.store.CatalogueRolesByScopeTokens(ctx, iam.ScopeSystem, []string{iam.SuperuserRoleToken})
	require.NoError(t, err)
	id, err := w.store.IdentityByEmail(ctx, a.Email)
	require.NoError(t, err)
	require.NoError(t, w.store.AssignSystemRoles(ctx, id, roles))
	a.ActingAsSuperuser = true

	_, ext := w.exec(t, b, pinDoc("PAGE", "theirs", true), nil)
	require.Nil(t, ext)
	data, ext := w.exec(t, a, pinDoc("PAGE", "home", true), nil)
	require.Nil(t, ext)
	require.Equal(t, []any{map[string]any{"kind": "PAGE", "key": "home"}}, data["setFavourite"])
	data, ext = w.exec(t, a, myPins, nil)
	require.Nil(t, ext)
	require.Equal(t, []any{map[string]any{"kind": "PAGE", "key": "home"}}, data["myFavourites"])

	refused := func(why string) {
		t.Helper()
		for _, doc := range []string{myPins, pinDoc("PAGE", "home", true)} {
			_, ext := w.exec(t, a, doc, nil)
			require.Equal(t, "FORBIDDEN", ext["code"], "%s: %v", why, ext)
		}
	}
	require.NoError(t, w.store.SetMembershipEnabled(ctx, mem, false))
	refused("disabled membership")
	require.NoError(t, w.store.SetMembershipEnabled(ctx, mem, true))

	tenant, err := w.store.TenantByToken(ctx, a.Tenant)
	require.NoError(t, err)
	require.NoError(t, w.store.SetTenantEnabled(ctx, tenant, false))
	refused("disabled tenant")
	require.NoError(t, w.store.SetTenantEnabled(ctx, tenant, true))
	require.NoError(t, w.db.Model(&iam.Tenant{}).Where("token = ?", a.Tenant).Update("purge_state", iam.PurgePurging).Error)
	refused("purging tenant")
	require.NoError(t, w.db.Model(&iam.Tenant{}).Where("token = ?", a.Tenant).Update("purge_state", iam.PurgeActive).Error)

	require.NoError(t, w.store.RemoveMembership(ctx, mem))
	refused("no membership")
}

func TestFavouriteOrderAndLimit(t *testing.T) {
	w, a, _, _ := favouriteWire(t)
	for _, target := range [][2]string{{"PAGE", "https://example.org"}, {"PAGE", ""}, {"DEVICE", "0"}, {"DASHBOARD", "abc"}} {
		_, ext := w.exec(t, a, pinDoc(target[0], target[1], true), nil)
		require.NotNil(t, ext)
	}
	var last map[string]any
	for i := 1; i <= 10; i++ {
		data, ext := w.exec(t, a, pinDoc("DASHBOARD", fmt.Sprint(i), true), nil)
		require.Nil(t, ext)
		last = data
	}
	again, ext := w.exec(t, a, pinDoc("DASHBOARD", "1", true), nil)
	require.Nil(t, ext)
	require.Equal(t, last, again)
	list := last["setFavourite"].([]any)
	require.Len(t, list, 10)
	for i, item := range list {
		require.Equal(t, fmt.Sprint(10-i), item.(map[string]any)["key"])
	}
	_, ext = w.exec(t, a, pinDoc("PAGE", "home", true), nil)
	require.Equal(t, "LIMIT_EXCEEDED", ext["code"])
	_, ext = w.exec(t, a, pinDoc("DASHBOARD", "1", false), nil)
	require.Nil(t, ext)
	data, ext := w.exec(t, a, pinDoc("PAGE", "home", true), nil)
	require.Nil(t, ext)
	require.Len(t, data["setFavourite"], 10)
}
