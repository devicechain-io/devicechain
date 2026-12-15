// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-processing/connectorwire"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth/permtest"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/devicechain-io/dc-microservice/usagereceipt"
	"github.com/stretchr/testify/require"
)

type dispatchCredentials struct {
	secrets.SecretStore
	reads atomic.Int32
}

func (s *dispatchCredentials) Resolve(_ context.Context, ref secrets.SecretRef) ([]byte, error) {
	s.reads.Add(1)
	return []byte(ref.Tenant + "-credential"), nil
}

func TestProductionDispatchWiringRefusesDeletedTenant(t *testing.T) {
	var live atomic.Bool
	infra := testUserManagement(t, func(w http.ResponseWriter, _ *http.Request) {
		state := "deleted"
		if live.Load() {
			state = "active"
		}
		fmt.Fprintf(w, `{"data":{"tenantGovernance":{"purgeState":%q}}}`, state)
	})
	oldStore, oldReceipts := SecretStore, Receipts
	t.Cleanup(func() { SecretStore, Receipts = oldStore, oldReceipts })
	store := &dispatchCredentials{}
	SecretStore = store
	var written atomic.Int32
	Receipts = usagereceipt.NewBatcher(usagereceipt.StoreFunc(func(ctx context.Context, keys []string) error {
		written.Add(int32(len(keys)))
		return nil
	}), nil, "dispatch test")

	var probes, hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/probe" {
			probes.Add(1)
			return
		}
		hits.Add(1)
		if r.Header.Get("Authorization") != "Bearer live-credential" {
			t.Error("unexpected tenant credential")
		}
	}))
	t.Cleanup(srv.Close)
	broker := startUnderCatalog(t, `{}`, func(ms *core.Microservice) {
		cfg := &ms.InstanceConfiguration.Infrastructure
		cfg.ServiceAuth, cfg.UserManagement = infra.ServiceAuth, infra.UserManagement
		cfg.Egress.AllowedDestinations = []string{"127.0.0.1/32"}
	}, permtest.WithOpenUser())
	js, err := broker.ConnectOpen(t).JetStream()
	require.NoError(t, err)
	instance := Microservice.InstanceId
	dispatch := func(tenant, path, handle, key string) {
		t.Helper()
		body, err := connectorwire.MarshalConnectorDispatchRequest(&connectorwire.ConnectorDispatchRequest{
			Kind: connectorwire.ConnectorKindHTTPCall, Tenant: tenant, IdempotencyKey: key,
			HTTPCall: &connectorwire.HTTPCallDispatch{URL: srv.URL + path, SecretRef: handle},
		})
		require.NoError(t, err)
		pub, err := js.Publish(messaging.ScopedSubject(instance, tenant, streams.ConnectorDispatch), body)
		require.NoError(t, err)
		name := <-js.ConsumerNames(pub.Stream)
		require.NotEmpty(t, name)
		require.Eventually(t, func() bool {
			info, err := js.ConsumerInfo(pub.Stream, name)
			return err == nil && info.AckFloor.Stream == pub.Sequence && info.NumAckPending == 0
		}, 5*time.Second, 10*time.Millisecond, "dispatch was not acknowledged")
	}

	// A cold lifecycle lookup admits while it refreshes. Prime only with
	// uncredentialed, unmetered probes and wait for an acknowledged refusal.
	for i := 0; i < 10; i++ {
		before := probes.Load()
		dispatch("gone", "/probe", "", "")
		if probes.Load() == before {
			break
		}
	}
	dispatch("gone", "/send", "hooks/auth", "deleted-key")
	Receipts.Flush(context.Background())
	require.Zero(t, store.reads.Load(), "deleted tenant reached credential resolution")
	require.Zero(t, hits.Load())
	require.Zero(t, written.Load())

	live.Store(true)
	dispatch("live", "/send", "hooks/auth", "live-key")
	Receipts.Flush(context.Background())
	require.Equal(t, int32(1), store.reads.Load())
	require.Equal(t, int32(1), hits.Load())
	require.Equal(t, int32(1), written.Load())
	for _, subject := range []string{
		messaging.ScopedSubject(instance, "gone", streams.ConnectorDispatchDead),
		messaging.ScopedSubject(instance, "gone", streams.DeadLetters),
	} {
		name, err := js.StreamNameBySubject(subject)
		require.NoError(t, err)
		info, err := js.StreamInfo(name)
		require.NoError(t, err)
		require.Zero(t, info.State.Msgs)
	}
	broker.RequireNoViolations(t)
}
