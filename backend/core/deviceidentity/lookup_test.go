// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package deviceidentity

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDeviceIDRange(t *testing.T) {
	for raw, want := range map[string]uint64{"1": 1, "017": 17, "9223372036854775807": math.MaxInt64} {
		id, err := ParseID(raw)
		require.NoError(t, err)
		require.Equal(t, want, id)
		require.NoError(t, ValidateID(id))
	}
	for _, raw := range []string{"", "-1", "+1", " 1", "1.5", "0", "9223372036854775808", "18446744073709551616"} {
		id, err := ParseID(raw)
		require.Error(t, err, raw)
		require.Zero(t, id)
	}
	require.Error(t, ValidateID(0))
	require.Error(t, ValidateID(math.MaxInt64+1))
}

func TestLookupRequiresCompleteAnswerUnlessOmissionMeansAbsent(t *testing.T) {
	tokens := []string{"live", "gone"}
	answer := Answer{Rows: []Row{{Token: "live", ID: json.RawMessage(`"17"`)}}}
	fetch := func(ctx context.Context, chunk []string) (Answer, error) {
		require.Equal(t, t.Context(), ctx)
		require.Equal(t, tokens, chunk)
		return answer, nil
	}
	ids, err := Lookup(t.Context(), tokens, fetch, false)
	require.Error(t, err)
	require.Nil(t, ids)

	answer.OmittedAreAbsent = true
	ids, err = Lookup(t.Context(), tokens, fetch, false)
	require.NoError(t, err)
	require.Equal(t, map[string]Identity{"live": {ID: 17}}, ids)

	answer.Rows = []Row{}
	ids, err = Lookup(t.Context(), tokens, fetch, true)
	require.NoError(t, err)
	require.Equal(t, map[string]Identity{}, ids)
}

func TestLookupRejectsInvalidAnswersWithoutPartialResults(t *testing.T) {
	good := Row{Token: "a", ID: json.RawMessage(`"17"`), CreatedAt: "2026-01-02T03:04:05Z"}
	b := func(token, id, created string) Row {
		return Row{Token: token, ID: json.RawMessage(id), CreatedAt: created}
	}
	for name, rows := range map[string][]Row{
		"no list":     nil,
		"duplicate":   {good, good},
		"unsolicited": {good, b("other", `"23"`, good.CreatedAt)},
		"no token":    {good, b("", `"23"`, good.CreatedAt)},
		"numeric id":  {good, b("b", "23", good.CreatedAt)},
		"null id":     {good, b("b", "null", good.CreatedAt)},
		"overflow":    {good, b("b", `"9223372036854775808"`, good.CreatedAt)},
		"no time":     {good, b("b", `"23"`, "")},
		"bad time":    {good, b("b", `"23"`, "bad")},
	} {
		t.Run(name, func(t *testing.T) {
			fetch := func(context.Context, []string) (Answer, error) {
				return Answer{Rows: rows, OmittedAreAbsent: true}, nil
			}
			ids, err := Lookup(t.Context(), []string{"a", "b", ""}, fetch, true)
			require.Error(t, err)
			require.Nil(t, ids)
		})
	}

	queryErr := errors.New("unavailable")
	fetch := func(context.Context, []string) (Answer, error) {
		return Answer{Rows: []Row{good}}, queryErr
	}
	ids, err := Lookup(t.Context(), []string{"a"}, fetch, true)
	require.ErrorIs(t, err, queryErr)
	require.Nil(t, ids)
}

func TestLookupKeepsCreationTime(t *testing.T) {
	fetch := func(context.Context, []string) (Answer, error) {
		return Answer{Rows: []Row{{Token: "a", ID: json.RawMessage(`"17"`), CreatedAt: "2026-01-02T03:04:05Z"}}}, nil
	}
	ids, err := Lookup(t.Context(), []string{"a"}, fetch, true)
	require.NoError(t, err)
	require.Equal(t, Identity{ID: 17, CreatedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}, ids["a"])
}
