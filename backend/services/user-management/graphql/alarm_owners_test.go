// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/stretchr/testify/require"
)

const ownerPicker = `{alarmOwnerCandidates(pageNumber:1,pageSize:10){members{reference locationRead} hasMore}}`
const ownerLookup = `{alarmOwnerMembers(references:["acme:2"]){reference available displayName locationRead}}`

func ownerWire(t *testing.T) (*wireEnv, *auth.Claims) {
	t.Helper()
	w := newWireEnv(t)
	w.schema = gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{AlarmOwnersPreview: true})
	c := bossClaims()
	c.SessionID = "11111111-1111-4111-8111-111111111111"
	id, err := w.store.IdentityByEmail(context.Background(), c.Username)
	require.NoError(t, err)
	record := fmt.Sprintf(`{"epoch":%q,"email":%q,"method":"password","anchor":%q}`,
		id.SessionEpoch, id.Email, time.Now().UTC().Format(time.RFC3339Nano))
	w.mgr.SetSessionStore(recordKV{records: map[string][]byte{"sid." + string(c.SessionID): []byte(record)}})
	return w, c
}

func ownerMember(t *testing.T, w *wireEnv, email, tenant string, scope []string, grants ...string) *iam.Membership {
	t.Helper()
	ctx := context.Background()
	role := iam.Role{Scope: iam.ScopeTenant, Token: strings.Split(email, "@")[0], Authorities: grants}
	require.NoError(t, w.store.CreateRole(ctx, &role))
	id := iam.Identity{Email: email, Enabled: true, PasswordHash: "x"}
	require.NoError(t, w.store.CreateIdentity(ctx, &id))
	mem, err := w.store.AddScopedMembership(ctx, id.ID, tenant, []iam.Role{role}, scope, true)
	require.NoError(t, err)
	return mem
}

func TestAlarmOwnerPreviewOff(t *testing.T) {
	schema := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{})
	for _, doc := range []string{ownerLookup, ownerPicker, `{alarmOwnerSession{reference}}`, `{alarmOwnerTarget(reference:"acme:2"){available}}`} {
		res := schema.Exec(context.Background(), doc, "", nil)
		require.Len(t, res.Errors, 1)
		require.Contains(t, res.Errors[0].Message, "switched off", doc)
	}
}

func TestAlarmOwnerSession(t *testing.T) {
	w, c := ownerWire(t)
	const doc = `{alarmOwnerSession{reference canWrite canReadMembers locationRead}}`
	data, err := w.exec(t, c, doc, nil)
	require.Nil(t, err)
	require.Equal(t, map[string]any{"reference": "acme:1", "canWrite": true, "canReadMembers": true, "locationRead": true}, data["alarmOwnerSession"])
	c.Authorities = []string{"alarm:read"}
	data, err = w.exec(t, c, doc, nil)
	require.Nil(t, err)
	require.Equal(t, false, data["alarmOwnerSession"].(map[string]any)["canWrite"])
	for _, query := range []string{ownerPicker, ownerLookup, `{alarmOwnerTarget(reference:"acme:1"){available}}`} {
		_, err = w.exec(t, c, query, nil)
		require.NotNil(t, err)
	}
	for _, change := range []func(*auth.Claims){
		func(c *auth.Claims) { c.ScopeAnchors = []string{"customer:one"} },
		func(c *auth.Claims) { c.TokenType = auth.TokenTypeService },
		func(c *auth.Claims) { c.SessionID = "" },
		func(c *auth.Claims) { c.SessionID = "22222222-2222-4222-8222-222222222222" },
	} {
		copy := *c
		change(&copy)
		_, err = w.exec(t, &copy, doc, nil)
		require.NotNil(t, err)
	}
	mem, loadErr := w.store.MembershipByID(context.Background(), 1)
	require.NoError(t, loadErr)
	require.NoError(t, w.store.SetMembershipScope(context.Background(), mem, []string{"customer:one"}))
	_, err = w.exec(t, c, doc, nil)
	require.NotNil(t, err)
}

func TestAlarmOwnerPicker(t *testing.T) {
	w, c := ownerWire(t)
	ownerMember(t, w, "limited@example.invalid", "acme", []string{"customer:one"}, "*")
	ownerMember(t, w, "reader@example.invalid", "acme", nil, "alarm:read")
	ownerMember(t, w, "writer@example.invalid", "acme", nil, "alarm:write", "alarm:read")
	ownerMember(t, w, "foreign@example.invalid", "other", nil, "*")
	data, err := w.exec(t, c, ownerPicker, nil)
	require.Nil(t, err)
	require.Equal(t, []any{
		map[string]any{"reference": "acme:1", "locationRead": true},
		map[string]any{"reference": "acme:4", "locationRead": false},
	}, data["alarmOwnerCandidates"].(map[string]any)["members"])
	data, err = w.exec(t, c, `{alarmOwnerCandidates(pageNumber:1,pageSize:1){hasMore members{reference}}}`, nil)
	require.Nil(t, err)
	require.Equal(t, true, data["alarmOwnerCandidates"].(map[string]any)["hasMore"])
}

func TestAlarmOwnerDisabled(t *testing.T) {
	w, c := ownerWire(t)
	mem := ownerMember(t, w, "target@example.invalid", "acme", nil, "*")
	const check = `{alarmOwnerTarget(reference:"acme:2"){available locationRead}}`
	data, err := w.exec(t, c, check, nil)
	require.Nil(t, err)
	require.Equal(t, map[string]any{"available": true, "locationRead": true}, data["alarmOwnerTarget"])
	require.NoError(t, w.store.SetMembershipEnabled(context.Background(), mem, false))
	data, err = w.exec(t, c, ownerLookup, nil)
	require.Nil(t, err)
	require.Equal(t, []any{map[string]any{"reference": "acme:2", "available": false, "displayName": nil, "locationRead": false}}, data["alarmOwnerMembers"])
	data, err = w.exec(t, c, check, nil)
	require.Nil(t, err)
	require.Equal(t, false, data["alarmOwnerTarget"].(map[string]any)["available"])
	refs := repeatedStandingInput(rdb.MaxLookupKeys, "acme:2")
	const query = `query($refs:[String!]!){alarmOwnerMembers(references:$refs){available}}`
	data, err = w.exec(t, c, query, map[string]any{"refs": standingVars(refs)})
	require.Nil(t, err)
	require.Len(t, data["alarmOwnerMembers"], rdb.MaxLookupKeys)
	_, err = w.exec(t, c, query, map[string]any{"refs": standingVars(append(refs, "other:2"))})
	require.NotNil(t, err)
}
