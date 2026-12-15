// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-event-processing/connectorwire"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/secrets"
)

// deadlineStore records the deadline each Resolve call carried.
type deadlineStore struct {
	secrets.SecretStore
	mu        sync.Mutex
	deadlines map[string]time.Time
}

func (s *deadlineStore) Resolve(ctx context.Context, ref secrets.SecretRef) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, _ := ctx.Deadline()
	s.deadlines[ref.Name] = d
	if ref.Name == connectorwire.HTTPCredentialSecretName("bearer") {
		return []byte("token"), nil
	}
	return nil, secrets.ErrSecretNotFound
}

// An httpCall that names both a bearer credential and a signing key resolves two secrets, but the
// dispatch budget (rateWaitDeadline) reserves ONE resolution. Both lookups must therefore end at the
// same point, sendMargin before the message's AckDeadline, rather than each starting its own
// secretResolveTimeout and together overrunning what the egress wait was sized against.
func TestBearerAndSigningLookupsShareTheAckBoundResolveDeadline(t *testing.T) {
	msg := capacityMessage(t, 8*time.Second)
	store := &deadlineStore{deadlines: map[string]time.Time{}}
	e := NewExecutor(NewSecretResolver(store), nil, loopbackGuard(), 5*time.Second)
	ctx := messaging.WithAckDeadline(core.WithTenant(context.Background(), "acme"), msg)

	res := e.Execute(ctx, &connectorwire.ConnectorDispatchRequest{
		Kind: connectorwire.ConnectorKindHTTPCall, Tenant: "acme",
		HTTPCall: &connectorwire.HTTPCallDispatch{URL: "http://127.0.0.1:1/", SecretRef: "bearer", SigningSecretRef: "sign"},
	})
	require.Error(t, res.err, "the signing key does not exist, so nothing is sent")
	require.False(t, res.retryable)

	store.mu.Lock()
	defer store.mu.Unlock()
	want := msg.AckDeadline().Add(-sendMargin)
	require.Len(t, store.deadlines, 2, "the bearer and the first signing key were both looked up")
	for name, got := range store.deadlines {
		require.Equal(t, want, got, "lookup of %q must end sendMargin before the AckDeadline", name)
	}
}
