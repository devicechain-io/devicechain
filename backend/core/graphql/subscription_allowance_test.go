// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"net"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/kv"
	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/devicechain-io/dc-microservice/occupancy"
	"github.com/devicechain-io/dc-microservice/occupancy/occupancytest"
)

// allowanceRig is one or more subscription handlers ("replicas") whose sockets
// authenticate as real tenants, so the tenant allowance has a tenant to count.
type allowanceRig struct {
	t      *testing.T
	gate   *core.ReadinessGate
	issuer *auth.Issuer
	jti    int
}

func newAllowanceRig(t *testing.T) *allowanceRig {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	gate := core.NewReadinessGate()
	require.True(t, gate.MarkReady(auth.NewValidator(&priv.PublicKey)))
	return &allowanceRig{t: t, gate: gate, issuer: auth.NewIssuer(priv, "test", time.Hour, time.Hour)}
}

// replica serves a handler over limitsSchema that counts tenants in ledger.
func (r *allowanceRig) replica(ledger *occupancy.Ledger) (*SubscriptionHandler, *limitsResolver, string) {
	r.t.Helper()
	h, res, url := serveLimits(r.t, r.gate)
	h.Occupancy = ledger
	return h, res, url
}

// dial opens an authenticated socket for tenant.
func (r *allowanceRig) dial(url, tenant string) *websocket.Conn {
	r.t.Helper()
	r.jti++
	tok, err := r.issuer.IssueAccess(tenant, "alice", []string{"admin"}, nil, fmt.Sprintf("jti-%d", r.jti))
	require.NoError(r.t, err)
	return dialInit(r.t, url, map[string]string{"Authorization": "Bearer " + tok.Token})
}

// localLedger is a process-local ledger with a small allowance.
func localLedger(max int) *occupancy.Ledger { return NewSubscriptionLedger(nil, max) }

// requireTenantRefusal reads the next frame and requires it to be the tenant-allowance
// refusal for id: an `error` frame with the limit's wire code and the two numbers.
func requireTenantRefusal(t *testing.T, conn *websocket.Conn, id string, got, max int) {
	t.Helper()
	msg := readMsg(t, conn)
	require.Equal(t, msgError, msg.Type, "got %s %s", msg.Type, msg.Payload)
	require.Equal(t, id, msg.ID)
	var errs []struct {
		Message    string            `json:"message"`
		Extensions map[string]string `json:"extensions"`
	}
	require.NoError(t, json.Unmarshal(msg.Payload, &errs))
	require.Len(t, errs, 1)
	assert.Equal(t, fmt.Sprintf("limit exceeded for subscriptions per tenant: %d requested, at most %d allowed", got, max),
		errs[0].Message)
	assert.Equal(t, "LIMIT_EXCEEDED", errs[0].Extensions["code"])
}

// requireAlive proves the socket is still open and in step: a ping is answered, and
// nothing queued ahead of the pong.
func requireAlive(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	writeMsg(t, conn, wsMessage{Type: msgPing})
	require.Equal(t, msgPong, readMsg(t, conn).Type)
}

// waitHeld waits for the ledger to count want for tenant on this replica.
func waitHeld(t *testing.T, l *occupancy.Ledger, tenant string, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for l.Held(tenant) != want {
		if time.Now().After(deadline) {
			t.Fatalf("the ledger holds %d for %s, want %d", l.Held(tenant), tenant, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// 🔴 THE BOUND THIS FILE EXISTS FOR. The per-connection ceiling counts one socket's
// operations, so a tenant that wanted more subscriptions opened another socket and got
// another full ceiling. The tenant's allowance is counted across its sockets: three
// sockets share it, the operation past it is refused on whichever socket asks, the
// refusal starts no stream, and the socket that was refused stays open.
func TestTenantAllowanceSpansSockets(t *testing.T) {
	rig := newAllowanceRig(t)
	ledger := localLedger(3)
	_, res, url := rig.replica(ledger)

	a, b, c := rig.dial(url, "acme"), rig.dial(url, "acme"), rig.dial(url, "acme")
	writeMsg(t, a, subscribeMsg("a1", "subscription { held }", nil))
	waitCapacityEntry(t, res, 1)
	writeMsg(t, a, subscribeMsg("a2", "subscription { held }", nil))
	waitCapacityEntry(t, res, 2)
	writeMsg(t, b, subscribeMsg("b1", "subscription { held }", nil))
	waitCapacityEntry(t, res, 3)

	for _, conn := range []*websocket.Conn{c, b, a} {
		writeMsg(t, conn, subscribeMsg("over", "subscription { held }", nil))
		requireTenantRefusal(t, conn, "over", 4, 3)
		requireAlive(t, conn)
	}
	assert.Equal(t, int64(3), res.entries.Load(), "a refused subscription reached its resolver")
	assert.Equal(t, 3, ledger.Held("acme"))
}

// One tenant at its allowance takes nothing from another, on the same replica.
func TestTenantAllowanceIsPerTenant(t *testing.T) {
	rig := newAllowanceRig(t)
	ledger := localLedger(2)
	_, res, url := rig.replica(ledger)

	acme, globex := rig.dial(url, "acme"), rig.dial(url, "globex")
	for i := 1; i <= 2; i++ {
		writeMsg(t, acme, subscribeMsg(fmt.Sprint(i), "subscription { held }", nil))
		waitCapacityEntry(t, res, int64(i))
	}
	writeMsg(t, acme, subscribeMsg("over", "subscription { held }", nil))
	requireTenantRefusal(t, acme, "over", 3, 2)

	for i := 1; i <= 2; i++ {
		writeMsg(t, globex, subscribeMsg(fmt.Sprint(i), "subscription { held }", nil))
		waitCapacityEntry(t, res, int64(2+i))
	}
	writeMsg(t, globex, subscribeMsg("over", "subscription { held }", nil))
	requireTenantRefusal(t, globex, "over", 3, 2)
	assert.Equal(t, 2, ledger.Held("acme"))
	assert.Equal(t, 2, ledger.Held("globex"))
}

// A connection with no tenant is not counted against anybody: it has no tenant to count
// it against, and it stays bounded by the per-connection ceiling.
func TestAnonymousSubscriptionsAreNotCountedAgainstATenant(t *testing.T) {
	rig := newAllowanceRig(t)
	ledger := localLedger(1)
	h, res, url := rig.replica(ledger)
	h.maxOps = 3
	conn := dialInit(t, url, nil)
	for i := 1; i <= 3; i++ {
		writeMsg(t, conn, subscribeMsg(fmt.Sprint(i), "subscription { held }", nil))
		waitCapacityEntry(t, res, int64(i))
	}
	assert.Equal(t, 0, ledger.Held(""))
}

// A place comes back however the subscription ends: the client completing it, and the
// stream ending by itself.
func TestTenantAllowanceIsReleasedOnCompletion(t *testing.T) {
	rig := newAllowanceRig(t)
	ledger := localLedger(2)
	h, res, url := rig.replica(ledger)
	exited := make(chan string, 16)
	h.pumpExited = func(id string) { exited <- id }
	conn := rig.dial(url, "acme")

	writeMsg(t, conn, subscribeMsg("h1", "subscription { held }", nil))
	waitCapacityEntry(t, res, 1)
	writeMsg(t, conn, subscribeMsg("h2", "subscription { held }", nil))
	waitCapacityEntry(t, res, 2)
	writeMsg(t, conn, subscribeMsg("over", "subscription { held }", nil))
	requireTenantRefusal(t, conn, "over", 3, 2)

	// The client completes one: its place is back, for another socket of the tenant too.
	writeMsg(t, conn, wsMessage{ID: "h1", Type: msgComplete})
	waitCapacityPump(t, exited, "h1")
	require.Equal(t, 1, ledger.Held("acme"))
	other := rig.dial(url, "acme")
	writeMsg(t, other, subscribeMsg("h3", "subscription { held }", nil))
	waitCapacityEntry(t, res, 3)

	// Streams that end by themselves, more of them than the allowance: each gives its
	// place back, so none is refused and nothing is left counted.
	writeMsg(t, conn, wsMessage{ID: "h2", Type: msgComplete})
	waitCapacityPump(t, exited, "h2")
	for i := 0; i < 6; i++ {
		id := fmt.Sprintf("f%d", i)
		writeMsg(t, conn, subscribeMsg(id, "subscription { finished }", nil))
		got := readMsg(t, conn)
		require.Equal(t, msgComplete, got.Type, "got %s %s", got.Type, got.Payload)
		require.Equal(t, id, got.ID)
		waitCapacityPump(t, exited, id)
	}
	assert.Equal(t, 1, ledger.Held("acme"), "only the held subscription on the other socket is open")
}

// A subscription that fails to start gives its place back. Two ways to fail: the
// document does not validate against the schema, which graphql-go answers as a result
// carrying errors; and Subscribe itself refusing, which it does for a schema with no
// Subscription root.
func TestTenantAllowanceIsReleasedWhenASubscriptionFailsToStart(t *testing.T) {
	t.Run("the document does not validate", func(t *testing.T) {
		rig := newAllowanceRig(t)
		ledger := localLedger(2)
		h, res, url := rig.replica(ledger)
		exited := make(chan string, 16)
		h.pumpExited = func(id string) { exited <- id }
		conn := rig.dial(url, "acme")
		for i := 0; i < 6; i++ {
			id := fmt.Sprintf("bad%d", i)
			writeMsg(t, conn, subscribeMsg(id, "subscription { unknownField }", nil))
			got := readMsg(t, conn)
			require.Equal(t, msgNext, got.Type, "got %s %s", got.Type, got.Payload)
			require.Equal(t, msgComplete, readMsg(t, conn).Type)
			waitCapacityPump(t, exited, id)
		}
		require.Equal(t, 0, ledger.Held("acme"))
		for i := 1; i <= 2; i++ {
			writeMsg(t, conn, subscribeMsg(fmt.Sprint(i), "subscription { held }", nil))
			waitCapacityEntry(t, res, int64(i))
		}
	})

	t.Run("Subscribe refuses", func(t *testing.T) {
		rig := newAllowanceRig(t)
		ledger := localLedger(2)
		schema := MustParseSchema(`schema { query: Query } type Query { hello: String! }`, &testSubResolver{})
		h := NewSubscriptionHandler(schema, map[ContextKey]interface{}{}, rig.gate)
		h.Occupancy = ledger
		srv := httptest.NewServer(h)
		t.Cleanup(srv.Close)
		conn := rig.dial("ws"+strings.TrimPrefix(srv.URL, "http"), "acme")
		for i := 0; i < 6; i++ {
			id := fmt.Sprintf("s%d", i)
			writeMsg(t, conn, subscribeMsg(id, "subscription { ticks }", nil))
			got := readMsg(t, conn)
			require.Equal(t, msgError, got.Type, "got %s %s", got.Type, got.Payload)
			require.Equal(t, id, got.ID)
			// The reason is the schema's, not the allowance's: a leaked place would turn
			// the third of these into a tenant refusal.
			for _, m := range errorMessages(t, got) {
				assert.NotContains(t, m, subscriptionsPerTenant)
			}
			require.Equal(t, 0, ledger.Held("acme"), "after %d refused starts", i+1)
		}
	})
}

// A socket that is torn away with no close frame gives back everything it held.
func TestTenantAllowanceIsReleasedOnAbruptDisconnect(t *testing.T) {
	rig := newAllowanceRig(t)
	ledger := localLedger(3)
	h, res, url := rig.replica(ledger)
	conn := rig.dial(url, "acme")
	for i := 1; i <= 3; i++ {
		writeMsg(t, conn, subscribeMsg(fmt.Sprint(i), "subscription { held }", nil))
		waitCapacityEntry(t, res, int64(i))
	}
	other := rig.dial(url, "acme")
	writeMsg(t, other, subscribeMsg("over", "subscription { held }", nil))
	requireTenantRefusal(t, other, "over", 4, 3)

	// No close frame, no `complete`: the TCP connection just ends.
	tcp, ok := conn.UnderlyingConn().(*net.TCPConn)
	require.True(t, ok)
	require.NoError(t, tcp.SetLinger(0))
	require.NoError(t, tcp.Close())

	waitHeld(t, ledger, "acme", 0)
	deadline := time.Now().Add(5 * time.Second)
	for h.liveConnections() != 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	for i := 1; i <= 3; i++ {
		writeMsg(t, other, subscribeMsg(fmt.Sprint(i), "subscription { held }", nil))
		waitCapacityEntry(t, res, int64(3+i))
	}
	writeMsg(t, other, subscribeMsg("over2", "subscription { held }", nil))
	requireTenantRefusal(t, other, "over2", 4, 3)
}

// Subscribes racing on many sockets admit exactly the allowance between them.
func TestConcurrentSubscribesAcrossSocketsStopAtTheAllowance(t *testing.T) {
	rig := newAllowanceRig(t)
	const allowance, sockets, perSocket = 20, 8, 10
	ledger := localLedger(allowance)
	_, res, url := rig.replica(ledger)

	conns := make([]*websocket.Conn, sockets)
	for i := range conns {
		conns[i] = rig.dial(url, "acme")
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	refusals := make([]int, sockets)
	for i, conn := range conns {
		wg.Add(1)
		go func(i int, conn *websocket.Conn) {
			defer wg.Done()
			<-start
			for j := 0; j < perSocket; j++ {
				if err := conn.WriteJSON(subscribeMsg(fmt.Sprint(j), "subscription { held }", nil)); err != nil {
					return
				}
			}
			// A ping after the last subscribe: its pong arrives after every refusal
			// this socket is going to get, because the read loop answers in order.
			_ = conn.WriteJSON(wsMessage{Type: msgPing})
			for {
				var msg wsMessage
				if err := conn.ReadJSON(&msg); err != nil || msg.Type == msgPong {
					return
				}
				if msg.Type == msgError {
					refusals[i]++
				}
			}
		}(i, conn)
	}
	close(start)
	wg.Wait()

	refused := 0
	for _, n := range refusals {
		refused += n
	}
	assert.Equal(t, sockets*perSocket-allowance, refused)
	assert.Equal(t, allowance, ledger.Held("acme"))
	deadline := time.Now().Add(5 * time.Second)
	for res.entries.Load() != allowance && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	assert.Equal(t, int64(allowance), res.entries.Load(), "resolvers started")
}

// Two replicas over one store share a tenant's allowance: what one admits the other
// counts, a release on one frees a place on the other, and a replica that is killed
// stops counting within the ledger's recovery bound.
func TestTenantAllowanceSpansReplicas(t *testing.T) {
	rig := newAllowanceRig(t)
	clock := occupancytest.NewClock()
	store := occupancytest.NewStore(clock, kv.SubscriptionOccupancyTTL)
	newReplica := func() *occupancy.Ledger {
		return occupancy.New(occupancy.Config{
			What:     subscriptionsPerTenant,
			Limit:    func(string) int { return 3 },
			Store:    store,
			LeaseTTL: kv.SubscriptionOccupancyTTL,
			Now:      clock.Now,
		})
	}
	ledger1, ledger2 := newReplica(), newReplica()
	h1, res1, url1 := rig.replica(ledger1)
	_, res2, url2 := rig.replica(ledger2)
	exited := make(chan string, 8)
	h1.pumpExited = func(id string) { exited <- id }

	on1, on2 := rig.dial(url1, "acme"), rig.dial(url2, "acme")
	writeMsg(t, on1, subscribeMsg("a", "subscription { held }", nil))
	waitCapacityEntry(t, res1, 1)
	writeMsg(t, on1, subscribeMsg("b", "subscription { held }", nil))
	waitCapacityEntry(t, res1, 2)
	writeMsg(t, on2, subscribeMsg("c", "subscription { held }", nil))
	waitCapacityEntry(t, res2, 1)

	writeMsg(t, on2, subscribeMsg("over", "subscription { held }", nil))
	requireTenantRefusal(t, on2, "over", 4, 3)
	writeMsg(t, on1, subscribeMsg("over", "subscription { held }", nil))
	requireTenantRefusal(t, on1, "over", 4, 3)

	// A completion on replica 1 frees a place on replica 2 once it has been written.
	writeMsg(t, on1, wsMessage{ID: "a", Type: msgComplete})
	waitCapacityPump(t, exited, "a")
	ledger1.Reconcile(context.Background(), false)
	writeMsg(t, on2, subscribeMsg("d", "subscription { held }", nil))
	waitCapacityEntry(t, res2, 2)
	writeMsg(t, on2, subscribeMsg("over2", "subscription { held }", nil))
	requireTenantRefusal(t, on2, "over2", 4, 3)

	// Replica 1 is killed: it never releases, reconciles or beats again. Replica 2
	// keeps running. Just inside the lease the place still counts; past the recovery
	// bound it does not.
	for i := 0; i < 2; i++ {
		clock.Advance(kv.SubscriptionOccupancyTTL / 3)
		ledger2.Reconcile(context.Background(), true)
	}
	writeMsg(t, on2, subscribeMsg("early", "subscription { held }", nil))
	requireTenantRefusal(t, on2, "early", 4, 3)
	clock.Advance(ledger2.RecoveryBound() - 2*(kv.SubscriptionOccupancyTTL/3))
	ledger2.Reconcile(context.Background(), true)
	writeMsg(t, on2, subscribeMsg("e", "subscription { held }", nil))
	waitCapacityEntry(t, res2, 3)
	writeMsg(t, on2, subscribeMsg("over3", "subscription { held }", nil))
	requireTenantRefusal(t, on2, "over3", 4, 3)
}

// A handler nobody gave a ledger still has one, at the platform default: the zero
// value is the value a mistake produces, so it is a bound and not the absence of one.
func TestAHandlerWithNoLedgerCountsAtThePlatformDefault(t *testing.T) {
	h := &SubscriptionHandler{}
	ledger := h.ledger()
	require.NotNil(t, ledger)
	require.Same(t, ledger, h.ledger(), "a second ledger would count the tenant in two places")
	for i := 0; i < config.DefaultGraphQLMaxSubscriptionsPerTenant; i++ {
		_, err := ledger.Admit(context.Background(), "acme")
		require.NoError(t, err, "admission %d", i+1)
	}
	_, err := ledger.Admit(context.Background(), "acme")
	require.Error(t, err, "the platform default did not bound a hand-built handler")
}

// The manager builds the handler's ledger from the instance document's allowance, and a
// document that carries none means the platform default rather than zero.
func TestManagerWiresTheTenantAllowance(t *testing.T) {
	build := func(t *testing.T, max int, resolve func(string) int) *GraphQLManager {
		ms := &core.Microservice{InstanceId: "test", FunctionalArea: "allowance"}
		ms.UseMetricsRegistry(prometheus.NewRegistry())
		ms.InstanceConfiguration.Infrastructure.GraphQL.MaxSubscriptionsPerTenant = max
		gate := core.NewReadinessGate()
		gate.MarkReadyWithoutAuthSurface()
		gql := &GraphQLManager{
			Microservice:          ms,
			Schema:                MustParseSchema(limitsSchema, &limitsResolver{entered: make(chan int64, 8)}),
			Gate:                  gate,
			Port:                  ephemeralPort,
			SubscriptionAllowance: resolve,
		}
		require.NoError(t, gql.ExecuteInitialize(context.Background()))
		require.NoError(t, gql.ExecuteStart(context.Background()))
		t.Cleanup(func() { _ = gql.ExecuteStop(context.Background()) })
		require.NotNil(t, gql.subscriptions)
		require.NotNil(t, gql.subscriptions.Occupancy)
		return gql
	}

	t.Run("configured", func(t *testing.T) {
		ledger := build(t, 2, nil).subscriptions.Occupancy
		for i := 0; i < 2; i++ {
			_, err := ledger.Admit(context.Background(), "acme")
			require.NoError(t, err)
		}
		_, err := ledger.Admit(context.Background(), "acme")
		require.Error(t, err)
	})
	t.Run("tier", func(t *testing.T) {
		gql := build(t, 2, func(tenant string) int {
			require.Equal(t, "acme", tenant)
			return 1
		})
		ledger := gql.subscriptions.Occupancy
		release, err := ledger.Admit(context.Background(), "acme")
		require.NoError(t, err)
		defer release()
		_, err = ledger.Admit(context.Background(), "acme")
		require.ErrorContains(t, err, "subscriptions per tenant")
	})
	t.Run("absent", func(t *testing.T) {
		ledger := build(t, 0, nil).subscriptions.Occupancy
		_, err := ledger.Admit(context.Background(), "acme")
		require.NoError(t, err, "an instance document with no allowance refused the first subscription")
	})
}

// Every result series exists before anything has been decided, so a replica that has
// refused nothing exports zeros and an alert on a rate has a series to read.
func TestSubscriptionAllowanceMetricsArePreRegistered(t *testing.T) {
	families, err := prometheus.DefaultGatherer.Gather()
	require.NoError(t, err)
	want := map[string][]string{
		"devicechain_graphql_subscription_admissions_total":     {"admitted", "refused", "admitted_unshared"},
		"devicechain_graphql_subscription_occupancy_sync_total": {"ok", "failed"},
		"devicechain_graphql_subscriptions_held":                nil,
	}
	seen := map[string]map[string]bool{}
	for _, f := range families {
		if _, ok := want[f.GetName()]; !ok {
			continue
		}
		seen[f.GetName()] = map[string]bool{}
		for _, m := range f.GetMetric() {
			for _, l := range m.GetLabel() {
				if l.GetName() == "result" {
					seen[f.GetName()][l.GetValue()] = true
				}
			}
		}
	}
	for name, results := range want {
		require.Contains(t, seen, name, "%s is not registered", name)
		for _, r := range results {
			assert.True(t, seen[name][r], "%s has no result=%q series before first use", name, r)
		}
	}
}

// The ledger's lease is the bucket's entry lifetime: they are one number, and a ledger
// that believed in a longer lease than the bucket keeps would trust places that had
// already expired.
func TestTheLedgerLeaseIsTheBucketLifetime(t *testing.T) {
	assert.Equal(t, occupancy.DefaultLeaseTTL, kv.SubscriptionOccupancyTTL)
	b, ok := kv.Lookup(kv.BucketSubscriptionOccupancy)
	require.True(t, ok)
	assert.Equal(t, kv.SubscriptionOccupancyTTL, b.TTL)
}

// 🔴 A CLIENT MAY REUSE AN OPERATION ID THE MOMENT IT HAS COMPLETED THE OPERATION, while
// that operation's pump is still unwinding. The old pump used to unregister by id alone,
// so finishing late it took the NEW operation's registration with it: the replacement
// was told `complete` while its stream ran on, a later client complete could not reach
// it, and its place in the allowance was given back only when its stream happened to end.
//
// Deterministic, not a race to win: the old pump is held at the point where it
// unregisters, the replacement is subscribed under the same id, and only then is the old
// pump let go. The allowance is ONE, so the replacement is admitted only because the
// client's complete gave the old operation's place back at once rather than when its
// pump unwound.
func TestAReusedOperationIDIsNotUnregisteredByTheOldPump(t *testing.T) {
	rig := newAllowanceRig(t)
	ledger := localLedger(1)
	h, _, url := rig.replica(ledger)
	exited := make(chan string, 8)
	h.pumpExited = func(id string) { exited <- id }
	draining, letGo := make(chan string, 1), make(chan struct{})
	// Only the first pump parks. Not a sync.Once: its Do makes every later caller wait
	// for the first to return, which here is the parked one.
	var armed atomic.Bool
	armed.Store(true)
	h.pumpDraining = func(id string) {
		if armed.CompareAndSwap(true, false) {
			draining <- id
			<-letGo
		}
	}
	conn := rig.dial(url, "acme")

	// readTick reads the next frame and requires it to be a tick for id.
	readTick := func(id string) {
		t.Helper()
		msg := readMsg(t, conn)
		require.Equal(t, msgNext, msg.Type, "got %s %s for %s", msg.Type, msg.Payload, msg.ID)
		require.Equal(t, id, msg.ID)
	}

	writeMsg(t, conn, subscribeMsg("s", "subscription { ticks }", nil))
	readTick("s")
	writeMsg(t, conn, wsMessage{ID: "s", Type: msgComplete})
	select {
	case id := <-draining:
		require.Equal(t, "s", id)
	case <-time.After(5 * time.Second):
		t.Fatal("the completed operation's pump never reached its teardown")
	}

	// The old pump is parked holding its own release; the replacement takes the id.
	writeMsg(t, conn, subscribeMsg("s", "subscription { ticks }", nil))
	readTick("s")
	close(letGo)
	waitCapacityPump(t, exited, "s")

	// The replacement still delivers: no `complete` for it, and more ticks.
	for i := 0; i < 3; i++ {
		readTick("s")
	}
	require.Equal(t, 1, ledger.Held("acme"))

	// A client complete still reaches it, and its place comes back exactly once.
	writeMsg(t, conn, wsMessage{ID: "s", Type: msgComplete})
	waitCapacityPump(t, exited, "s")
	require.Equal(t, 0, ledger.Held("acme"))
	// Exactly once: a second release would read -1 here, and admit two at an allowance
	// of one below.
	writeMsg(t, conn, subscribeMsg("x1", "subscription { held }", nil))
	waitHeld(t, ledger, "acme", 1)
	writeMsg(t, conn, subscribeMsg("x2", "subscription { held }", nil))
	// A tick the replacement wrote before its complete was handled may still be queued.
	for {
		msg := readMsg(t, conn)
		if msg.Type == msgNext && msg.ID == "s" {
			continue
		}
		require.Equal(t, msgError, msg.Type, "got %s %s for %s", msg.Type, msg.Payload, msg.ID)
		require.Equal(t, "x2", msg.ID)
		break
	}
	require.Equal(t, 1, ledger.Held("acme"))
	requireAlive(t, conn)
}

// countingStore is the in-memory store, counting the writes that keep a replica's count
// alive: rewrites of liveness keys, and writes of tenant documents.
type countingStore struct {
	*occupancytest.Store
	beats, docWrites atomic.Int64
}

func (s *countingStore) Put(ctx context.Context, key string, value []byte) error {
	if strings.HasPrefix(key, "r.") {
		s.beats.Add(1)
	}
	return s.Store.Put(ctx, key, value)
}

func (s *countingStore) Create(ctx context.Context, key string, value []byte) (uint64, error) {
	if strings.HasPrefix(key, "t.") {
		s.docWrites.Add(1)
	}
	return s.Store.Create(ctx, key, value)
}

func (s *countingStore) Update(ctx context.Context, key string, value []byte, rev uint64) (uint64, error) {
	if strings.HasPrefix(key, "t.") {
		s.docWrites.Add(1)
	}
	return s.Store.Update(ctx, key, value, rev)
}

// 🔴 THE MANAGER, NOT THE TEST, KEEPS A REPLICA'S PLACES ALIVE. Every other test of the
// shared count calls Reconcile itself, so a manager that never started the background
// reconcile passed them all, while in production its subscriptions' lines went unwritten,
// expired with the lease, and let every other replica admit past the allowance.
//
// Driven through the real ExecuteInitialize/Start/Stop over a shared store that expires
// entries on the wall clock, with a lease short enough to outlive several times in a few
// seconds. Nothing here calls Reconcile.
func TestTheManagerKeepsItsSharedPlacesAliveAndGivesThemBackOnStop(t *testing.T) {
	const lease = 2400 * time.Millisecond
	rig := newAllowanceRig(t)
	store := &countingStore{Store: occupancytest.NewStore(occupancytest.WallClock(), lease)}

	ms := &core.Microservice{InstanceId: "test", FunctionalArea: "allowance"}
	ms.UseMetricsRegistry(prometheus.NewRegistry())
	ms.InstanceConfiguration.Infrastructure.GraphQL.MaxSubscriptionsPerTenant = 2
	res := &limitsResolver{entered: make(chan int64, 8)}
	gql := &GraphQLManager{
		Microservice:          ms,
		Schema:                MustParseSchema(limitsSchema, res),
		Gate:                  rig.gate,
		Port:                  ephemeralPort,
		SubscriptionOccupancy: store,
		subscriptionLease:     lease,
	}
	require.NoError(t, gql.ExecuteInitialize(context.Background()))
	require.NoError(t, gql.ExecuteStart(context.Background()))
	stopped := false
	t.Cleanup(func() {
		if !stopped {
			_ = gql.ExecuteStop(context.Background())
		}
	})
	require.True(t, gql.subscriptions.Occupancy.Shared(), "the manager did not build its ledger over the store")

	// Another replica of the instance, over the same store and lease.
	other := occupancy.New(occupancy.Config{
		What:     subscriptionsPerTenant,
		Limit:    func(string) int { return 2 },
		Store:    store,
		LeaseTTL: lease,
	})

	url := "ws://" + gql.Server.Addr() + "/graphql"
	conn := rig.dial(url, "acme")
	writeMsg(t, conn, subscribeMsg("a", "subscription { held }", nil))
	waitCapacityEntry(t, res, 1)
	writeMsg(t, conn, subscribeMsg("b", "subscription { held }", nil))
	waitCapacityEntry(t, res, 2)
	beats, docs := store.beats.Load(), store.docWrites.Load()

	// Three leases with nothing but the manager's own loop writing. Unrefreshed, the
	// liveness key and both lines would be gone after the first.
	time.Sleep(3 * lease)
	assert.GreaterOrEqual(t, store.beats.Load()-beats, int64(2),
		"the liveness key was not rewritten in the background")
	assert.GreaterOrEqual(t, store.docWrites.Load()-docs, int64(2),
		"the tenant's lines were not rewritten in the background")
	_, err := other.Admit(context.Background(), "acme")
	require.Error(t, err, "another replica admitted past the allowance while both subscriptions were open")
	_, isLimit := limit.As(err)
	require.True(t, isLimit, "want a limit refusal, got %v", err)
	requireAlive(t, conn)

	// An orderly stop gives both places back at once, well inside a lease.
	require.NoError(t, gql.ExecuteStop(context.Background()))
	stopped = true
	for i := 0; i < 2; i++ {
		_, err := other.Admit(context.Background(), "acme")
		require.NoError(t, err, "place %d was not given back by the stop", i+1)
	}
}

func TestSubscriptionLedgerAppliesTierAllowanceWithPlatformFallback(t *testing.T) {
	ceilings := map[string]int{"small": 1, "large": 3, "invalid": -1}
	ledger := newSubscriptionLedger(nil, 2, 0, func(tenant string) int { return ceilings[tenant] })
	ctx := context.Background()
	check := func(tenant string, cap int) {
		t.Helper()
		for i := 0; i < cap; i++ {
			release, err := ledger.Admit(ctx, tenant)
			require.NoError(t, err)
			t.Cleanup(release)
		}
		_, err := ledger.Admit(ctx, tenant)
		require.ErrorContains(t, err, "subscriptions per tenant")
	}
	check("small", 1)
	check("large", 3)
	check("existing", 2)
	check("invalid", 2)
	ceilings["large"] = 1
	_, err := ledger.Admit(ctx, "large")
	require.ErrorContains(t, err, "subscriptions per tenant")
}
