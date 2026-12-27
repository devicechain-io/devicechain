// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/devicechain-io/dc-dashboard-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	core "github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

// person is a member of the whole tenant with a sign-in name.
func (f *shareFixture) person(email string, authorities ...auth.Authority) context.Context {
	ctx := f.as("acme-tenant", nil, append(authorities, auth.DashboardRead)...)
	claims, _ := auth.ClaimsFromContext(ctx)
	claims.Email = email
	return auth.WithClaims(ctx, claims)
}

// note writes a note as an operator, about device unless it is "".
func (f *shareFixture) note(t *testing.T, dashboard, text, device string) string {
	t.Helper()
	req := &model.DashboardNoteCreateRequest{DashboardToken: dashboard, StartsAt: "2027-01-01T00:00:00Z", Text: text}
	n, err := f.api.CreateDashboardNote(f.person("op@acme.invalid", auth.AlarmWrite), req)
	require.NoError(t, err)
	if device != "" {
		require.NoError(t, f.api.RDB.DB(f.author("acme-tenant")).Model(n).Updates(map[string]any{"device_token": device, "device_id": 7}).Error)
	}
	return n.ID
}

type noteRow struct {
	Id, Text, StartsAt string
	EndsAt             *string
	Author             *string
	CanDelete          bool
}

type notesAnswer struct {
	Results    []noteRow
	CanCreate  bool
	Pagination struct{ TotalRecords int }
}

func readNotes(t *testing.T, ctx context.Context, args string) *notesAnswer {
	t.Helper()
	res := exec(ctx, `{ dashboardNotes(criteria: {pageNumber: 1, pageSize: 50, `+args+`}) { canCreate pagination { totalRecords } results {
		id text startsAt endsAt author canDelete } } }`, nil)
	require.Empty(t, res.Errors)
	var out struct{ DashboardNotes *notesAnswer }
	require.NoError(t, json.Unmarshal(res.Data, &out))
	return out.DashboardNotes
}

func texts(a *notesAnswer) []string {
	out := []string{}
	for _, r := range a.Results {
		out = append(out, r.Text)
	}
	return out
}

// Who may write: an operator or a dashboard manager of the whole tenant. Not a viewer, not an
// assistant's token, and not a service.
func TestWhoMayWriteNotes(t *testing.T) {
	f := newShareFixture(t)
	f.dashboard(t, "acme-tenant", "d1", true, "acme")
	const create = `mutation { createDashboardNote(request: {dashboardToken: "d1", startsAt: "2027-01-01T00:00:00Z", text: "x"}) { canDelete } }`
	agent := f.person("op@acme.invalid", auth.AlarmWrite)
	claims, _ := auth.ClaimsFromContext(agent)
	claims.ClientId = "assistant"
	service := f.person("op@acme.invalid", auth.AlarmWrite)
	sc, _ := auth.ClaimsFromContext(service)
	sc.TokenType = auth.TokenTypeService
	for name, tc := range map[string]struct {
		ctx context.Context
		may bool
	}{
		"operator":  {f.person("op@acme.invalid", auth.AlarmWrite), true},
		"manager":   {f.person("boss@acme.invalid", auth.DashboardWrite), true},
		"viewer":    {f.person("eve@acme.invalid", viewerBaseline...), false},
		"assistant": {agent, false},
		"service":   {service, false},
		"nameless":  {f.person("", auth.AlarmWrite), false},
	} {
		res := exec(tc.ctx, create, nil)
		require.Equal(t, tc.may, readNotes(t, tc.ctx, `dashboardToken: "d1"`).CanCreate, "%s: canCreate", name)
		if tc.may {
			require.Empty(t, res.Errors, name)
			continue
		}
		require.NotEmpty(t, res.Errors, "%s wrote a note", name)
		require.True(t, errors.Is(res.Errors[0].ResolverError, auth.ErrForbidden), "%s: %v", name, res.Errors[0])
	}
}

// A person deletes only their own note, and a manager anybody's.
func TestNotesAreDeletedByTheirAuthorOrAManager(t *testing.T) {
	f := newShareFixture(t)
	f.dashboard(t, "acme-tenant", "d1", true, "acme")
	id := f.note(t, "d1", "pump replaced", "")
	author, other := f.person("op@acme.invalid", auth.AlarmWrite), f.person("op2@acme.invalid", auth.AlarmWrite)
	manager := f.person("boss@acme.invalid", auth.DashboardWrite)
	may := func(ctx context.Context) bool { return readNotes(t, ctx, `dashboardToken: "d1"`).Results[0].CanDelete }
	remove := func(ctx context.Context, id string) (bool, error) {
		res := exec(ctx, `mutation($id: ID!) { deleteDashboardNote(id: $id) }`, map[string]any{"id": id})
		if len(res.Errors) > 0 {
			return false, res.Errors[0].ResolverError
		}
		var out struct{ DeleteDashboardNote bool }
		require.NoError(t, json.Unmarshal(res.Data, &out))
		return out.DeleteDashboardNote, nil
	}
	require.True(t, may(author))
	require.False(t, may(other))
	require.True(t, may(manager))

	_, err := remove(other, id)
	require.ErrorIs(t, err, auth.ErrForbidden)
	require.Len(t, readNotes(t, author, `dashboardToken: "d1"`).Results, 1)
	for _, ctx := range []context.Context{manager, author} {
		deleted, err := remove(ctx, id)
		require.NoError(t, err)
		require.True(t, deleted)
		deleted, err = remove(ctx, id)
		require.NoError(t, err)
		require.False(t, deleted, "there is no such note any more")
		id = f.note(t, "d1", "pump replaced", "")
	}
}

// A member limited to a customer reads the notes about a whole dashboard shared with it, without
// the author's name, and never one that names a device. A
// dashboard outside its scope, and one that was never published, answer null.
func TestALimitedMemberReadsOnlyNotesAboutTheWholeDashboard(t *testing.T) {
	f := newShareFixture(t)
	f.dashboard(t, "acme-tenant", "d1", true, "acme", "globex")
	f.dashboard(t, "acme-tenant", "d-globex", true, "globex")
	f.dashboard(t, "acme-tenant", "d-draft", false, "acme")
	f.note(t, "d1", "heat wave", "")
	f.note(t, "d1", "globex pump replaced", "pump-2")
	f.note(t, "d-globex", "secret", "")
	f.note(t, "d-draft", "unpublished", "")

	operator := f.person("op@acme.invalid", auth.AlarmWrite)
	require.ElementsMatch(t, []string{"heat wave", "globex pump replaced"}, texts(readNotes(t, operator, `dashboardToken: "d1"`)))
	require.Equal(t, "op@acme.invalid", *readNotes(t, operator, `dashboardToken: "d1"`).Results[0].Author)

	member := f.member("customer:acme")
	got := readNotes(t, member, `dashboardToken: "d1"`)
	require.Equal(t, []string{"heat wave"}, texts(got))
	require.Equal(t, 1, got.Pagination.TotalRecords, "the count must not tell of a hidden note")
	require.Nil(t, got.Results[0].Author)
	require.False(t, got.CanCreate || got.Results[0].CanDelete)
	require.Nil(t, readNotes(t, member, `dashboardToken: "d-globex"`))
	require.Nil(t, readNotes(t, member, `dashboardToken: "d-draft"`))
	require.Nil(t, readNotes(t, member, `dashboardToken: "nothing"`))
}

// Another tenant's person neither reads nor deletes a note, by its id or its dashboard.
func TestNotesStayInTheirTenant(t *testing.T) {
	f := newShareFixture(t)
	f.dashboard(t, "acme-tenant", "d1", true)
	id := f.note(t, "d1", "pump replaced", "")
	stranger := core.WithTenant(f.person("op@acme.invalid", auth.DashboardWrite), "other-tenant")
	require.Nil(t, readNotes(t, stranger, `dashboardToken: "d1"`))
	deleted, err := f.api.DeleteDashboardNote(stranger, id)
	require.NoError(t, err)
	require.False(t, deleted)
	require.Len(t, readNotes(t, f.person("op@acme.invalid", auth.AlarmWrite), `dashboardToken: "d1"`).Results, 1)
}
