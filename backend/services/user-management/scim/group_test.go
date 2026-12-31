// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package scim

import (
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	team     = `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:Group"],"displayName":"Lab"`
	add      = `{"op":"Add","path":"Members","value":[{"value":"u2","display":"Min","$ref":"../Users/u2","type":"User"}]}`
	remove   = `{"op":"Remove","path":"members","value":[{"value":"u1"}]}`
	filtered = `{"op":"remove","path":"members[value eq \"u1\"]"}`
	clearAll = `{"op":"remove","path":"members"}`
)

func TestGroupReplacement(t *testing.T) {
	for _, tc := range []struct {
		fields, id string
		want       []string
		err        error
	}{
		{"", "", nil, nil},
		{"", "g1", nil, ErrValue},
		{`,"members":null`, "g1", nil, ErrValue},
		{`,"members":null`, "", nil, ErrValue},
		{`,"members":[]`, "g1", []string{}, nil},
		{`,"members":[{"value":"u1","type":"Group"}]`, "", nil, ErrValue},
		{`,"members":[{"value":"u1","type":"Device"}]`, "", nil, ErrValue},
		{`,"members":[{"value":"u1","$ref":"https://dc.example/scim/v2/Users/u1"}]`, "", []string{"u1"}, nil},
		{`,"members":[{"value":"u1","$ref":"/Groups/g2"}]`, "", []string{"u1"}, nil},
		{`,"members":[{"value":"u1","$ref":"/Groups/g2","type":"Group"}]`, "", nil, ErrValue},
		{`,"members":[{"value":"u1","$ref":7}]`, "", nil, ErrValue},
		{`,"members":[],"MEMBERS":[]`, "", nil, ErrSyntax},
		{`,"members":[],"id":"g2"`, "g1", nil, ErrMutability},
		{`,"members":[{"value":"u1","display":"Jo","$ref":null,"type":"User"}],"id":"g1"`, "g1", []string{"u1"}, nil},
	} {
		g, err := ReadGroup([]byte(team+tc.fields+"}"), tc.id)
		require.Equal(t, tc.err, err, tc.fields)
		require.Equal(t, tc.want, g.Members)
	}
}

func TestGroupMemberLimit(t *testing.T) {
	member := `{"value":"u1","display":"` + strings.Repeat("\u754c", 256) + `"}`
	hundred := strings.Repeat(member+",", 99) + member
	g, err := ReadGroup([]byte(team+`,"members":[`+hundred+`]}`), "")
	require.NoError(t, err)
	require.Equal(t, []string{"u1"}, g.Members)
	_, err = ReadGroup([]byte(team+`,"members":[`+hundred+","+member+`]}`), "")
	require.ErrorIs(t, err, ErrTooLarge)
	_, err = ReadGroupPatch([]byte(patch(`{"op":"replace","path":"members","value":[`+hundred+`]},`+filtered)), "g1")
	require.ErrorIs(t, err, ErrTooLarge)
	_, err = ReadGroup([]byte(strings.Repeat(" ", (1<<20)+1)), "")
	require.ErrorIs(t, err, ErrTooLarge)
}

func TestGroupPatch(t *testing.T) {
	for name, tc := range map[string]struct {
		ops  string
		want []GroupChange
	}{
		"EntraRemoveList": {remove, []GroupChange{{Op: "remove", Members: []string{"u1"}}}},
		"EntraFiltered":   {filtered, []GroupChange{{Op: "remove", Members: []string{"u1"}, Filtered: true}}},
		"EntraRename":     {`{"op":"Replace","path":"displayName","value":"Lab"}`, []GroupChange{{Op: "rename", DisplayName: "Lab"}}},
		"OktaDelta": {remove + "," + add, []GroupChange{
			{Op: "remove", Members: []string{"u1"}}, {Op: "add", Members: []string{"u2"}},
		}},
		"OktaReplace": {`{"op":"replace","value":{"id":"g1","members":[{"value":"u3"}],"displayName":"Lab"}}`, []GroupChange{
			{Op: "rename", DisplayName: "Lab"}, {Op: "replace", Members: []string{"u3"}},
		}},
		"Clear": {clearAll + `,{"op":"replace","path":"members","value":[]}`, []GroupChange{
			{Op: "clear"}, {Op: "replace", Members: []string{}},
		}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := ReadGroupPatch([]byte(patch(tc.ops)), "g1")
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestGroupPatchAtomic(t *testing.T) {
	for _, bad := range []string{
		`{"op":"replace","value":{"members":null}}`,
		`{"op":"remove","path":"members[value eq \"u1\"]","value":[{"value":"u2"}]}`,
		`{"op":"remove","path":"members","value":null}`,
		`{"op":"replace","value":{"id":"other","displayName":"Lab"}}`,
		`{"op":"remove","path":"members[value ne \"u1\"]"}`,
		`{"op":"remove","path":"members","value":[]}`,
		`{"op":"add","path":"members","value":[{"value":"g2","type":"Group"}]}`,
		`{"op":"replace","path":"members","value":[null]}`,
		`{"op":"remove","path":"members","Path":"displayName"}`,
		`{"op":"delete","path":"members"}`,
	} {
		got, err := ReadGroupPatch([]byte(patch(add+","+bad+","+clearAll)), "g1")
		require.Error(t, err, bad)
		require.Nil(t, got, bad)
	}
	_, err := ReadGroupPatch([]byte(patch(strings.Repeat(clearAll+",", 100)+clearAll)), "g1")
	require.ErrorIs(t, err, ErrTooLarge)
}

func TestGroupResponse(t *testing.T) {
	g := GroupResource{Resource: sample, Members: []string{"u1"}}
	g.ID, g.Location, g.DisplayName = "g1", "https://example.org/Groups/g1", "Lab"
	const want = `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:Group"],"id":"g1","displayName":"Lab",
		"externalId":"7","members":[{"value":"u1"}],"meta":{"resourceType":"Group","version":"W/\"3\"",
		"created":"2026-01-02T02:04:05Z","lastModified":"2026-01-03T00:00:00Z","location":"https://example.org/Groups/g1"}}`
	group, err := ReadGroup(golden(t, WriteGroup(g), want), "g1")
	require.NoError(t, err)
	require.Equal(t, Group{DisplayName: "Lab", ExternalID: "7", ExternalIDSet: true, Members: []string{"u1"}}, group)
	golden(t, WriteGroupList(3, 2, []GroupResource{g}), `{"schemas":["urn:ietf:params:scim:api:messages:2.0:ListResponse"],
		"totalResults":3,"startIndex":2,"itemsPerPage":1,"Resources":[`+want+`]}`)
	g.Members = nil
	require.Equal(t, []object{}, WriteGroup(g)["members"])
}

func TestProjection(t *testing.T) {
	for _, tc := range []struct {
		query   string
		members bool
	}{
		{"", true}, {"attributes=Members,displayName", true}, {"attributes=externalId", false},
		{"excludedAttributes=members,id,schemas", false},
	} {
		q, _ := url.ParseQuery(tc.query)
		p, err := ReadProjection("Group", q)
		require.NoError(t, err)
		require.Equal(t, tc.members, p.Includes("members"))
		doc := p.Apply(WriteGroup(GroupResource{Resource: sample}))
		require.Contains(t, doc, "schemas")
		require.Contains(t, doc, "id")
		require.Equal(t, tc.members, doc["members"] != nil)
	}
	for _, q := range []string{"attributes=id&excludedAttributes=meta", "attributes=members.value", "attributes=userName", "attributes=id&attributes=meta"} {
		values, _ := url.ParseQuery(q)
		_, err := ReadProjection("Group", values)
		require.ErrorIs(t, err, ErrValue)
	}
	p, err := ReadProjection("User", url.Values{"attributes": {"USERname"}})
	require.NoError(t, err)
	golden(t, p.Apply(WriteUser(sample)), `{"schemas":["`+core+`"],"id":"u1","userName":"jo@example.org"}`)
}

func TestFilterAnd(t *testing.T) {
	got, err := ReadFilter("Group", `displayName EQ "A and \"B\"" AND externalId eq "X"`)
	require.NoError(t, err)
	require.Equal(t, []Predicate{{"displayname", `A and "B"`}, {"externalid", "X"}}, got)
	got, err = ReadFilter("User", `ID eq "X" and id eq "Y"`)
	require.NoError(t, err)
	require.Equal(t, []Predicate{{"id", "X"}, {"id", "Y"}}, got)
}

func TestFilterPrivacy(t *testing.T) {
	for _, s := range []string{`id ne "secret"`, `userName eq "secret"`, `id eq "secret" or id eq "x"`, `id eq "secret" and id eq "y" and id eq "z"`, strings.Repeat("secret", 1000)} {
		got, err := ReadFilter("Group", s)
		require.Nil(t, got)
		require.EqualError(t, err, "invalidFilter")
		require.NotContains(t, WriteError(ErrFilter)["detail"], "secret")
	}
}

func FuzzFilterGroupPatch(f *testing.F) {
	f.Add(`id eq "u1" and displayName eq "Lab"`, patch(filtered))
	f.Add(`id eq "x`, patch(add+","+remove))
	f.Fuzz(func(t *testing.T, filter, body string) {
		p, err := ReadFilter("Group", filter)
		if len(p) > 2 || err != nil && p != nil {
			t.Fatal("filter")
		}
		ops, err := ReadGroupPatch([]byte(body), "g1")
		if err != nil && ops != nil || len(ops) > 200 {
			t.Fatal("partial or oversized patch")
		}
	})
}
