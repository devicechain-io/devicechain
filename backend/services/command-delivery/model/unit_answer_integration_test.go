// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestAnswerUnitPostgres(t *testing.T) {
	api := newPostgresApi(t)
	tenant := fmt.Sprintf("answerunit%d", time.Now().UnixNano())
	b := unitswap.Binding{Tenant: tenant, Incarnation: rdb.TenantIncarnation{Known: true}, DeviceID: 4, Next: 7, Operation: uuid.NewString()}
	answer := func(step string, change func(*unitswap.Request)) (unitswap.Receipt, error) {
		in := unitswap.Request{Binding: b, Target: "cd-pod", Deadline: time.Now().Add(time.Second)}
		if step == "release" {
			in.Generation = b.Next
		}
		if change != nil {
			change(&in)
		}
		raw, err := json.Marshal(in)
		require.NoError(t, err)
		var out unitswap.Receipt
		// The listener's context carries no tenant: the signed request names it.
		reply, err := api.AnswerUnit(context.Background(), step, "cd-pod", raw)
		if err == nil {
			require.NoError(t, json.Unmarshal(reply, &out))
			require.NoError(t, unitswap.VerifyReceipt(core.WithTenant(t.Context(), tenant), out, b, unitswap.Commands, in.Generation))
		}
		return out, err
	}
	for name, change := range map[string]func(*unitswap.Request){
		"another pod": func(r *unitswap.Request) { r.Target = "other" },
		"expired":     func(r *unitswap.Request) { r.Deadline = time.Now().Add(-time.Second) },
		"far ahead":   func(r *unitswap.Request) { r.Deadline = time.Now().Add(time.Hour) },
	} {
		_, err := answer("close", change)
		require.ErrorIs(t, err, unitswap.ErrBlocked, name)
	}
	_, err := answer("close", func(r *unitswap.Request) { r.Generation = r.Next })
	require.ErrorIs(t, err, controljournal.ErrUnitRequest)
	_, err = api.AnswerUnit(context.Background(), "close", "cd-pod", []byte(`{"Surprise":1}`))
	require.ErrorIs(t, err, controljournal.ErrUnitRequest)
	_, err = answer("release", nil)
	require.ErrorIs(t, err, unitswap.ErrBlocked, "release before close")

	closed, err := answer("close", nil)
	require.NoError(t, err)
	again, err := answer("close", nil)
	require.NoError(t, err, "a lost answer is asked again")
	require.Equal(t, closed, again)
	_, err = answer("release", func(r *unitswap.Request) { r.Operation = uuid.NewString() })
	require.ErrorIs(t, err, unitswap.ErrBlocked, "another operation's release")
	_, err = answer("release", nil)
	require.NoError(t, err)
	_, err = answer("release", nil)
	require.NoError(t, err)
	_, err = answer("close", nil)
	require.ErrorIs(t, err, unitswap.ErrBlocked, "a close replayed after release")
}
