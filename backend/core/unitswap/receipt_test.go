// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package unitswap

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestVerifyCloseReceipt(t *testing.T) {
	b := Binding{Tenant: "tenant", Incarnation: rdb.TenantIncarnation{Known: true},
		DeviceID: 7, Expected: 12, Next: 23, Operation: uuid.NewString()}
	ctx := core.WithTenant(t.Context(), b.Tenant)
	require.NoError(t, VerifyReceipt(ctx, NewReceipt(b, Commands, 0), b, Commands, 0))
	for _, tc := range []struct {
		name   string
		change func(*Receipt, *Binding)
	}{
		{"stale_generation", func(r *Receipt, _ *Binding) { r.Expected-- }},
		{"different_incoming_generation", func(r *Receipt, _ *Binding) { r.Next++ }},
		{"wrong_tenant", func(r *Receipt, _ *Binding) { r.Tenant = "other" }},
		{"new_incarnation", func(_ *Receipt, b *Binding) { b.Incarnation.Epoch = time.Unix(100, 0) }},
		{"missing_route", func(r *Receipt, _ *Binding) { r.Routes = r.Routes[:len(r.Routes)-1] }},
		{"unknown_route", func(r *Receipt, _ *Binding) { r.Routes[0] = "UNKNOWN" }},
		{"duplicate_route", func(r *Receipt, _ *Binding) { r.Routes[0] = r.Routes[1] }},
		{"replay", func(_ *Receipt, b *Binding) { b.Operation = uuid.NewString() }},
		{"close_as_release", func(r *Receipt, _ *Binding) { r.Generation = b.Next }},
		{"wrong_owner", func(r *Receipt, _ *Binding) { r.Owner = Updates }},
		{"wrong_device", func(r *Receipt, _ *Binding) { r.DeviceID++ }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ack, expected := NewReceipt(b, Commands, 0), b
			tc.change(&ack, &expected)
			require.ErrorIs(t, VerifyReceipt(ctx, ack, expected, Commands, 0), ErrBlocked)
		})
	}
}
