// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/auth"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/occupancy"
)

// subscriptionResolver serves a schema with a Subscription root.
type subscriptionResolver struct{ okResolver }

func (*subscriptionResolver) Ticks(ctx context.Context) <-chan bool {
	ch := make(chan bool)
	go func() {
		<-ctx.Done()
		close(ch)
	}()
	return ch
}

const subscriptionSchema = `
	schema { query: Query subscription: Subscription }
	type Query { ok: Boolean }
	type Subscription { ticks: Boolean! }
`

// The tenant's subscription allowance is counted across replicas only if the GraphQL
// manager is handed the broker's store, and that is wired here, in the assembly, so no
// service can leave it out. Without it every replica would count alone and a tenant could
// hold the allowance once per replica, with nothing failing.
//
// The store handed over must be the broker's: it is driven until the bucket opens and a
// write lands, rather than only checked for being non-nil.
func TestTheServiceHandsTheBrokersOccupancyStoreToASubscriptionSchema(t *testing.T) {
	build := func(t *testing.T, schema string, withNats bool) *Service {
		t.Helper()
		ephemeralProbes(t)
		ms := testMicroservice(t)
		spec := Spec{GraphQL: &GraphQLSpec{
			Schema:   schema,
			Resolver: func() interface{} { return &subscriptionResolver{} },
		}}
		if withNats {
			host, port := startEmbeddedNats(t)
			ms.InstanceConfiguration.Infrastructure.Nats = mscfg.NatsConfiguration{Hostname: host, Port: port}
			spec.Nats = &NatsSpec{OnCreate: func(*messaging.NatsManager) error { return nil }}
		}
		svc := New(ms, spec)
		require.NoError(t, svc.Initialize(context.Background()))
		t.Cleanup(func() {
			if svc.Nats != nil {
				if c := svc.Nats.Conn(); c != nil && !c.IsClosed() {
					c.Close()
				}
			}
		})
		return svc
	}

	t.Run("a subscription schema with a broker", func(t *testing.T) {
		store := build(t, subscriptionSchema, true).GraphQL.SubscriptionOccupancy
		require.NotNil(t, store, "the service did not hand the GraphQL manager the broker's occupancy store")
		// The bucket opens in the background; until then every call answers at once.
		deadline := time.Now().Add(15 * time.Second)
		for {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			err := store.Put(ctx, "r.probe", []byte("1"))
			cancel()
			if err == nil {
				break
			}
			require.True(t, time.Now().Before(deadline), "the store never reached the broker's bucket: %v", err)
			time.Sleep(50 * time.Millisecond)
		}
		_, _, err := store.Get(context.Background(), "r.probe")
		require.NoError(t, err)
		_, _, err = store.Get(context.Background(), "r.absent")
		require.ErrorIs(t, err, occupancy.ErrNotFound)
	})
	t.Run("a schema with no subscriptions", func(t *testing.T) {
		require.Nil(t, build(t, "type Query { ok: Boolean }", true).GraphQL.SubscriptionOccupancy,
			"a schema that serves no subscriptions was given a store it never reads")
	})
	t.Run("no broker", func(t *testing.T) {
		require.Nil(t, build(t, subscriptionSchema, false).GraphQL.SubscriptionOccupancy)
	})
}

func TestTheServiceReadsTheSubscriptionAllowanceFromUserManagement(t *testing.T) {
	ephemeralProbes(t)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "reading request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == auth.ServiceTokenPath && strings.Contains(string(body), "tenant:read"):
			_, _ = io.WriteString(w, `{"token":"fixture-token","access_token":"fixture-token","expiresIn":3600,"expires_in":3600}`)
		case r.URL.Path == "/graphql" && r.Header.Get("Authorization") == "Bearer fixture-token" &&
			r.Header.Get("X-DC-Tenant") == "acme" && strings.Contains(string(body), "tenantGovernance { subscriptionsPerTenant }"):
			_, _ = io.WriteString(w, `{"data":{"tenantGovernance":{"subscriptionsPerTenant":17}}}`)
		default:
			http.Error(w, "unexpected governance request", http.StatusBadRequest)
		}
	}))
	t.Cleanup(peer.Close)
	host, rawPort, err := net.SplitHostPort(strings.TrimPrefix(peer.URL, "http://"))
	require.NoError(t, err)
	port, err := strconv.Atoi(rawPort)
	require.NoError(t, err)
	ms := testMicroservice(t)
	ms.InstanceConfiguration.Infrastructure.UserManagement = mscfg.UserManagementConfiguration{
		Hostname:     host,
		Port:         uint32(port),
		InternalPort: uint32(port),
	}
	ms.InstanceConfiguration.Infrastructure.ServiceAuth.Secret = "fixture-secret"
	svc := New(ms, Spec{GraphQL: &GraphQLSpec{
		Schema:   subscriptionSchema,
		Resolver: func() interface{} { return &subscriptionResolver{} },
	}})
	require.NoError(t, svc.Initialize(context.Background()))
	resolve := svc.GraphQL.SubscriptionAllowance
	require.NotNil(t, resolve)
	require.Eventually(t, func() bool { return resolve("acme") == 17 }, 3*time.Second, 10*time.Millisecond)
}
