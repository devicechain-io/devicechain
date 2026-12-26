// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package profilecheck

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/stretchr/testify/require"
)

type fakeQuerier struct {
	respond func(variables map[string]any) (string, error)
	tenant  string
	url     string
}

func (f *fakeQuerier) Query(_ context.Context, baseURL, tenant, _ string, variables map[string]any, out any) error {
	f.url, f.tenant = baseURL, tenant
	data, err := f.respond(variables)
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(data), out)
}

func TestMissingReportsOnlyTheTokensDeviceManagementDidNotReturn(t *testing.T) {
	q := &fakeQuerier{respond: func(map[string]any) (string, error) {
		return `{"deviceProfilesByToken":[{"token":"gateway"}]}`, nil
	}}
	missing, err := New(q, "http://dm/graphql").Missing(context.Background(), "acme", []string{"gateway", "ghost"})
	require.NoError(t, err)
	require.Equal(t, []string{"ghost"}, missing)
	require.Equal(t, "acme", q.tenant, "the lookup is made in the caller's tenant")
	require.Equal(t, "http://dm/graphql", q.url)
}

func TestAnErrorIsNeverReportedAsNothingMissing(t *testing.T) {
	q := &fakeQuerier{respond: func(map[string]any) (string, error) { return "", errors.New("connection refused") }}
	missing, err := New(q, "http://dm/graphql").Missing(context.Background(), "acme", []string{"gateway"})
	require.Error(t, err)
	require.Nil(t, missing)
}

// An answer that carries no profiles at all (an empty list) means every requested token is missing.
func TestAnEmptyAnswerMeansEverythingIsMissing(t *testing.T) {
	q := &fakeQuerier{respond: func(map[string]any) (string, error) { return `{"deviceProfilesByToken":[]}`, nil }}
	missing, err := New(q, "u").Missing(context.Background(), "acme", []string{"a", "b"})
	require.NoError(t, err)
	require.Equal(t, []string{"a", "b"}, missing)
}

func TestDeviceOfReadsTheProfileThroughTheDeviceType(t *testing.T) {
	q := &fakeQuerier{respond: func(v map[string]any) (string, error) {
		require.Equal(t, []string{"dev-1"}, v["tokens"])
		return `{"devicesByToken":[{"id":"17","createdAt":"2026-11-15T12:13:14Z","token":"dev-1","enabled":true,"deviceType":{"profile":{"token":"gateway"}}}],"deviceScopeAnchors":[]}`, nil
	}}
	facts, found, err := New(q, "http://dm/graphql").DeviceOf(context.Background(), "acme", "dev-1")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "gateway", facts.Profile)
	require.False(t, facts.Disabled)
	require.Equal(t, "acme", q.tenant)
}

func TestDeviceOfDistinguishesNoDeviceNoProfileAndNoAnswer(t *testing.T) {
	// A device on a type with no profile exists, and has an empty profile.
	q := &fakeQuerier{respond: func(map[string]any) (string, error) {
		return `{"devicesByToken":[{"id":"17","createdAt":"2026-11-15T12:13:14Z","token":"dev-1","enabled":true,"deviceType":{"profile":null}}],"deviceScopeAnchors":[]}`, nil
	}}
	facts, found, err := New(q, "u").DeviceOf(context.Background(), "acme", "dev-1")
	require.NoError(t, err)
	require.True(t, found)
	require.Empty(t, facts.Profile)

	// A device the tenant does not have is absent, not an error.
	q = &fakeQuerier{respond: func(map[string]any) (string, error) { return `{"devicesByToken":[],"deviceScopeAnchors":[]}`, nil }}
	_, found, err = New(q, "u").DeviceOf(context.Background(), "acme", "ghost")
	require.NoError(t, err)
	require.False(t, found)

	// An answer naming some other device is not this device.
	q = &fakeQuerier{respond: func(map[string]any) (string, error) {
		return `{"devicesByToken":[{"token":"other","enabled":true,"deviceType":{"profile":{"token":"gateway"}}}],"deviceScopeAnchors":[]}`, nil
	}}
	_, found, err = New(q, "u").DeviceOf(context.Background(), "acme", "dev-1")
	require.NoError(t, err)
	require.False(t, found)

	// A failed lookup is an error, never "not found".
	q = &fakeQuerier{respond: func(map[string]any) (string, error) { return "", errors.New("connection refused") }}
	_, found, err = New(q, "u").DeviceOf(context.Background(), "acme", "dev-1")
	require.Error(t, err)
	require.False(t, found)
}

// 🔴 `enabled` IS READ, AND ITS ABSENCE IS AN ERROR. A disabled device must read as disabled, and an
// answer that cannot say must never read as enabled: the lookup is what keeps a quarantined device
// out of the update plane.
func TestDeviceOfReadsTheDisabledFlagAndRefusesAnAnswerWithoutIt(t *testing.T) {
	q := &fakeQuerier{respond: func(map[string]any) (string, error) {
		return `{"devicesByToken":[{"id":"17","createdAt":"2026-11-15T12:13:14Z","token":"dev-1","enabled":false,"deviceType":{"profile":{"token":"gateway"}}}],"deviceScopeAnchors":[]}`, nil
	}}
	facts, found, err := New(q, "u").DeviceOf(context.Background(), "acme", "dev-1")
	require.NoError(t, err)
	require.True(t, found)
	require.True(t, facts.Disabled)
	require.Equal(t, "gateway", facts.Profile)

	q = &fakeQuerier{respond: func(map[string]any) (string, error) {
		return `{"devicesByToken":[{"token":"dev-1","deviceType":{"profile":{"token":"gateway"}}}],"deviceScopeAnchors":[]}`, nil
	}}
	_, _, err = New(q, "u").DeviceOf(context.Background(), "acme", "dev-1")
	require.Error(t, err)
}

// The device's scope anchors (ADR-081) are read in the same request and returned with the
// facts: the stamp an assignment is written with. Only this device's are taken; a device
// nothing owns has none; an answer without the list is an error, never "nothing owns it".
func TestDeviceOfReadsTheScopeAnchors(t *testing.T) {
	q := &fakeQuerier{respond: func(v map[string]any) (string, error) {
		return `{"devicesByToken":[{"id":"17","createdAt":"2026-11-15T12:13:14Z","token":"dev-1","enabled":true,"deviceType":{"profile":{"token":"gateway"}}}],
		  "deviceScopeAnchors":[{"deviceToken":"other","anchors":["customer:globex"]},
		                        {"deviceToken":"dev-1","anchors":["customer:acme","area:north"]}]}`, nil
	}}
	facts, found, err := New(q, "u").DeviceOf(context.Background(), "acme", "dev-1")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, []string{"customer:acme", "area:north"}, facts.Anchors)

	q = &fakeQuerier{respond: func(map[string]any) (string, error) {
		return `{"devicesByToken":[{"id":"17","createdAt":"2026-11-15T12:13:14Z","token":"dev-1","enabled":true,"deviceType":{"profile":null}}],"deviceScopeAnchors":[]}`, nil
	}}
	facts, _, err = New(q, "u").DeviceOf(context.Background(), "acme", "dev-1")
	require.NoError(t, err)
	require.Equal(t, []string{}, facts.Anchors)

	q = &fakeQuerier{respond: func(map[string]any) (string, error) {
		return `{"devicesByToken":[{"id":"17","createdAt":"2026-11-15T12:13:14Z","token":"dev-1","enabled":true,"deviceType":{"profile":null}}]}`, nil
	}}
	_, _, err = New(q, "u").DeviceOf(context.Background(), "acme", "dev-1")
	require.Error(t, err)
}

func TestResolveGroupTargetsRelaysAPageAndItsCursor(t *testing.T) {
	q := &fakeQuerier{respond: func(v map[string]any) (string, error) {
		require.Equal(t, "fleet", v["groupToken"])
		require.Nil(t, v["afterId"], "the first page carries no cursor, as an explicit null")
		require.Nil(t, v["version"])
		return `{"resolveDeviceGroupTargets":{"rejected":false,"deviceTokens":["d1","d2"],"nextCursor":"c2","resolvedVersion":3}}`, nil
	}}
	page, err := New(q, "u").ResolveGroupTargets(core.WithTenant(context.Background(), "acme"), "fleet", nil, "", 1000)
	require.NoError(t, err)
	require.Equal(t, "acme", q.tenant)
	require.False(t, page.Rejected)
	require.Equal(t, []string{"d1", "d2"}, page.DeviceTokens)
	require.Equal(t, "c2", page.NextCursor)
	require.Equal(t, int32(3), *page.ResolvedVersion)
}

func TestResolveGroupTargetsKeepsARejectionApartFromAnError(t *testing.T) {
	q := &fakeQuerier{respond: func(map[string]any) (string, error) {
		return `{"resolveDeviceGroupTargets":{"rejected":true,"code":"NOT_A_DEVICE_GROUP","reason":"collects assets","deviceTokens":[]}}`, nil
	}}
	page, err := New(q, "u").ResolveGroupTargets(core.WithTenant(context.Background(), "acme"), "g", nil, "", 10)
	require.NoError(t, err)
	require.True(t, page.Rejected)
	require.Equal(t, "NOT_A_DEVICE_GROUP", page.Code)

	// An answer with no verdict is a broken response, never an empty group.
	q = &fakeQuerier{respond: func(map[string]any) (string, error) {
		return `{"resolveDeviceGroupTargets":{"deviceTokens":[]}}`, nil
	}}
	_, err = New(q, "u").ResolveGroupTargets(core.WithTenant(context.Background(), "acme"), "g", nil, "", 10)
	require.Error(t, err)

	_, err = New(q, "u").ResolveGroupTargets(context.Background(), "g", nil, "", 10)
	require.Error(t, err, "no tenant, no lookup")
}

func TestDeviceOfParsesIdentityAndCreationTimeAndRejectsInvalidIdentity(t *testing.T) {
	for _, tc := range []struct {
		id, created string
		bad         bool
	}{
		{"17", "2026-11-15T12:13:14.123Z", false},
		{"23", "", true},
		{"17", "0001-01-01T00:00:00Z", true},
		{"", "", true}, {"garbage", "", true}, {"0", "", true}, {"-1", "", true},
		{"17", "bad-date", true},
	} {
		t.Run(tc.id+"/"+tc.created, func(t *testing.T) {
			q := &fakeQuerier{respond: func(map[string]any) (string, error) {
				b, err := json.Marshal(map[string]any{"devicesByToken": []map[string]any{{
					"id": tc.id, "createdAt": tc.created, "token": "dev-1", "enabled": true,
				}}, "deviceScopeAnchors": []any{}})
				return string(b), err
			}}
			facts, found, err := New(q, "u").DeviceOf(context.Background(), "acme", "dev-1")
			if tc.bad {
				require.Error(t, err)
				require.False(t, found)
				require.Zero(t, facts.Incarnation)
				return
			}
			require.NoError(t, err)
			require.True(t, found)
			if tc.created == "" {
				require.True(t, facts.CreatedAt.IsZero())
				require.Equal(t, uint64(23), facts.Incarnation)
			} else {
				require.Equal(t, uint64(17), facts.Incarnation)
				require.Equal(t, time.Date(2026, 11, 15, 12, 13, 14, 123000000, time.UTC), facts.CreatedAt)
			}
		})
	}
	require.Contains(t, deviceFacts, "{ id createdAt token enabled")
}

func TestDeviceOfRejectsAnAnswerWithNoId(t *testing.T) {
	q := &fakeQuerier{respond: func(map[string]any) (string, error) {
		return `{"devicesByToken":[{"token":"dev-1","enabled":true}],"deviceScopeAnchors":[]}`, nil
	}}
	facts, found, err := New(q, "u").DeviceOf(context.Background(), "acme", "dev-1")
	require.Error(t, err)
	require.False(t, found)
	require.Zero(t, facts.Incarnation)
}

func TestDeviceIncarnationsBatchesAndValidatesIdentity(t *testing.T) {
	var tokens []string
	for i := range 205 {
		tokens = append(tokens, fmt.Sprintf("dev-%d", i))
	}
	calls := 0
	q := &fakeQuerier{respond: func(v map[string]any) (string, error) {
		calls++
		chunk := v["tokens"].([]string)
		require.LessOrEqual(t, len(chunk), 100)
		var rows []map[string]string
		for _, token := range chunk {
			if token == "dev-1" {
				continue
			} // confirmed absent
			rows = append(rows, map[string]string{"token": token, "id": "17"})
		}
		b, err := json.Marshal(map[string]any{"devicesByToken": rows})
		return string(b), err
	}}
	ids, err := New(q, "http://dm/graphql").DeviceIncarnations(context.Background(), "acme", tokens)
	require.NoError(t, err)
	require.Equal(t, 3, calls, "one devicesByToken query per chunk, never one query per token")
	require.Len(t, ids, 204)
	require.NotContains(t, ids, "dev-1")
	require.Equal(t, uint64(17), ids["dev-204"])
	require.Equal(t, "acme", q.tenant)
	require.Equal(t, "http://dm/graphql", q.url)
	require.Contains(t, deviceIncarnations, "devicesByToken(tokens: $tokens) { id token }")
}

func TestDeviceUnitsOfBatchesAndRefusesAnUnclearAnswer(t *testing.T) {
	unit := func(token string) string {
		return fmt.Sprintf(`{"deviceToken":%q,"anchors":["customer:a"],"unit":{"tenant":"acme","deviceId":"17","generation":"0"}}`, token)
	}
	tokens := make([]string, 205)
	for i := range tokens {
		tokens[i] = fmt.Sprintf("dev-%d", i)
	}
	calls := 0
	q := &fakeQuerier{respond: func(v map[string]any) (string, error) {
		calls++
		var rows []string
		for _, token := range v["tokens"].([]string) {
			if token != "dev-1" { // absent
				rows = append(rows, unit(token))
			}
		}
		return `{"deviceScopeAnchors":[` + strings.Join(rows, ",") + `]}`, nil
	}}
	units, err := New(q, "u").DeviceUnitsOf(context.Background(), "acme", tokens)
	require.NoError(t, err)
	require.Equal(t, 3, calls, "one query per chunk")
	require.Len(t, units, 204)
	require.NotContains(t, units, "dev-1")
	require.Equal(t, unitswap.ResolvedUnit{Tenant: "acme", DeviceID: 17, Anchors: []string{"customer:a"}}, units["dev-204"])
	for _, rows := range []string{`null`, `[` + unit("other") + `]`, `[` + unit("d") + `,` + unit("d") + `]`,
		`[{"deviceToken":"d","anchors":[],"unit":null}]`, `[` + strings.Replace(unit("d"), "acme", "globex", 1) + `]`} {
		q := &fakeQuerier{respond: func(map[string]any) (string, error) { return `{"deviceScopeAnchors":` + rows + `}`, nil }}
		units, err := New(q, "u").DeviceUnitsOf(context.Background(), "acme", []string{"d"})
		require.Error(t, err, rows)
		require.Nil(t, units)
	}
}

func TestDeviceIncarnationsRefusesInvalidAnswersAndPartialFailure(t *testing.T) {
	for _, id := range []string{"", "0", "bad", "-1", "9223372036854775808"} {
		t.Run("id="+id, func(t *testing.T) {
			q := &fakeQuerier{respond: func(map[string]any) (string, error) {
				b, err := json.Marshal(map[string]any{"devicesByToken": []map[string]string{{"token": "d", "id": id}}})
				return string(b), err
			}}
			ids, err := New(q, "u").DeviceIncarnations(context.Background(), "acme", []string{"d"})
			require.Error(t, err)
			require.Nil(t, ids, "an invalid returned id must never become an absent token")
		})
	}
	for _, answer := range []string{`{}`, `{"devicesByToken":null}`, `{"devicesByToken":[{"token":"other","id":"17"}]}`,
		`{"devicesByToken":[{"token":"d","id":"17"},{"token":"d","id":"23"}]}`} {
		t.Run(answer, func(t *testing.T) {
			q := &fakeQuerier{respond: func(map[string]any) (string, error) { return answer, nil }}
			ids, err := New(q, "u").DeviceIncarnations(context.Background(), "acme", []string{"d"})
			require.Error(t, err)
			require.Nil(t, ids)
		})
	}
	calls := 0
	q := &fakeQuerier{respond: func(v map[string]any) (string, error) {
		calls++
		if calls == 2 {
			return "", errors.New("second chunk unavailable")
		}
		var rows []map[string]string
		for _, token := range v["tokens"].([]string) {
			rows = append(rows, map[string]string{"token": token, "id": "17"})
		}
		b, err := json.Marshal(map[string]any{"devicesByToken": rows})
		return string(b), err
	}}
	var tokens []string
	for i := range 101 {
		tokens = append(tokens, fmt.Sprint(i))
	}
	ids, err := New(q, "u").DeviceIncarnations(context.Background(), "acme", tokens)
	require.ErrorContains(t, err, "second chunk unavailable")
	require.Nil(t, ids)
	require.Equal(t, 2, calls)
	_, err = New(q, "u").DeviceIncarnations(context.Background(), "acme", strings.Fields(strings.Repeat("d ", 10001)))
	require.ErrorContains(t, err, "bound")
	require.Equal(t, 2, calls, "over-bound requests do no network I/O")
}

func TestTokenIncarnationOpenedReadsTheDevicesOpening(t *testing.T) {
	answers := map[string]string{
		"reused": `{"devicesByToken":[{"id":"7","token":"dev","tokenIncarnationOpenedAt":"2026-12-04T10:00:00.123456789Z"}]}`,
		"own":    `{"devicesByToken":[{"id":"7","token":"dev","tokenIncarnationOpenedAt":null}]}`,
		"gone":   `{"devicesByToken":[]}`,
		"bad":    `{"devicesByToken":[{"id":"7","token":"dev","tokenIncarnationOpenedAt":"yesterday"}]}`,
		"absent": `{"devicesByToken":[{"id":"7","token":"dev"}]}`,
	}
	for name, body := range answers {
		c := New(&fakeQuerier{respond: func(map[string]any) (string, error) { return body, nil }}, "dm")
		id, opened, found, err := c.TokenIncarnationOpened(context.Background(), "acme", "dev")
		switch name {
		case "reused":
			require.NoError(t, err)
			require.True(t, found)
			require.EqualValues(t, 7, id)
			require.Equal(t, time.Date(2026, 12, 4, 10, 0, 0, 123456789, time.UTC), opened.UTC())
		case "own":
			require.NoError(t, err)
			require.True(t, found)
			require.Nil(t, opened)
		case "gone":
			require.NoError(t, err)
			require.False(t, found)
		case "bad", "absent":
			require.Error(t, err, "an unreadable opening is an error, never no opening")
		}
	}
}
