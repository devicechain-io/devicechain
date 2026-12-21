// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/credential/credentialtest"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

// askPolicy asks the tenant's mode the number of times given, each within the bound the listener
// itself gives a question (messaging.MQTT5DownlinkPolicyLease), and returns how many went
// unanswered.
func askPolicy(t *testing.T, rig *previewDoorRig, times int) int {
	t.Helper()
	unanswered := 0
	for range times {
		ctx, cancel := context.WithTimeout(t.Context(), messaging.MQTT5DownlinkPolicyLease)
		mode, err := rig.authorizer.DownlinkMode(ctx, "acme")
		cancel()
		if err != nil {
			unanswered++
			continue
		}
		require.Equal(t, control.ModeShadow, mode)
	}
	return unanswered
}

// stampedRig serves both CONNECT door generations, as a current device-management pod does.
func stampedRig(t *testing.T, lookup frontendIncarnationLookup, configure ...func(*CalloutResponder, *nats.Conn)) *previewDoorRig {
	t.Helper()
	if lookup == nil {
		lookup = func(context.Context, string) (time.Time, error) { return time.Unix(0, 1).UTC(), nil }
	}
	return previewDoorRigWithLookup(t, lookup, configure...)
}

// 🔴 A DEVICE-MANAGEMENT POD THAT PREDATES THE POLICY QUESTION MUST NEVER RECEIVE ONE. A v1.18
// responder subscribes to the CONNECT doors in the responders' queue group, decodes a door request
// with unknown fields refused, and drops a question unanswered: on a CONNECT door, about every
// other question would reach it during a rolling upgrade, and the listener would close the
// session at its next downlink that needs a fresh answer. Here a current responder serves both
// door generations and the predecessor is planted exactly as it subscribes (both doors, the same
// queue group, nothing answered). Every question has to be answered, and none may reach the
// predecessor, through either door generation.
func TestMQTT5PolicyQuestionsNeverReachAPredecessorResponder(t *testing.T) {
	rig := stampedRig(t, nil)
	var predecessor atomic.Int64
	doors := []string{messaging.MQTT5AuthorizeSubject(previewInstance), natsauth.MQTT5StampedAuthorizeSubject(previewInstance)}
	for _, subject := range doors {
		sub, err := rig.service.QueueSubscribe(subject, frontendAuthQueue, func(*nats.Msg) { predecessor.Add(1) })
		require.NoError(t, err)
		t.Cleanup(func() { _ = sub.Unsubscribe() })
	}
	require.NoError(t, messaging.ConfirmSubscribed(rig.service))

	for _, stamped := range []bool{false, true} {
		rig.authorizer.Stamped = stamped
		require.Zero(t, askPolicy(t, rig, 16), "stamped=%v: a policy question went unanswered", stamped)
	}
	require.Zero(t, predecessor.Load(), "a policy question reached a responder that cannot answer it")

	// Premise: the predecessor does share each CONNECT door with the current responder, so it
	// would have taken its share of questions sent there.
	for _, subject := range doors {
		before := predecessor.Load()
		for i := 0; i < 24 && predecessor.Load() == before; i++ {
			sendDoorOn(t, rig, subject, 300*time.Millisecond, nil)
		}
		require.Greater(t, predecessor.Load(), before, "premise: the predecessor serves %s", subject)
	}
}

// A request on the wrong route is dropped as malformed and answered by nothing: a policy question
// on a CONNECT door would spend a CONNECT slot, and a CONNECT on the policy route a policy slot.
func TestMQTT5PolicyAndConnectRoutesRefuseEachOthersRequests(t *testing.T) {
	drops := dropCounter()
	rig := stampedRig(t, nil, func(r *CalloutResponder, _ *nats.Conn) { r.WithFrontendDropCounter(drops) })
	malformed := func() float64 { return testutil.ToFloat64(drops.WithLabelValues(frontendDropMalformed)) }
	asPolicy := func(r *messaging.MQTT5DoorRequest) { r.Username, r.ClientID, r.PolicyTenant = "", "", "acme" }

	for _, door := range []string{messaging.MQTT5AuthorizeSubject(previewInstance), natsauth.MQTT5StampedAuthorizeSubject(previewInstance)} {
		before := malformed()
		require.Nil(t, sendDoorOn(t, rig, door, time.Second, asPolicy), "%s answered a policy question", door)
		require.Eventually(t, func() bool { return malformed() == before+1 }, time.Second, 10*time.Millisecond)
	}
	before := malformed()
	require.Nil(t, sendDoorOn(t, rig, messaging.MQTT5PolicySubject(previewInstance), time.Second, nil),
		"the policy route answered a CONNECT")
	require.Eventually(t, func() bool { return malformed() == before+1 }, time.Second, 10*time.Millisecond)

	// The control: each request is answered on its own route.
	reply := sendDoorOn(t, rig, messaging.MQTT5PolicySubject(previewInstance), 2*time.Second, asPolicy)
	require.NotNil(t, reply)
	require.Empty(t, reply.Error)
	reply = sendDoor(t, rig, 2*time.Second, nil)
	require.NotNil(t, reply)
	require.NotEmpty(t, reply.JWT)
}

// 🔴 A CONNECT BURST MUST NOT STARVE THE POLICY QUESTIONS. Every CONNECT slot of the stamped door
// is held by a device whose authorization is waiting on user-management, and a further CONNECT,
// sent with the listener's whole window, is dropped as busy. The listener's question about a
// tenant it already serves must still be answered: it has slots of its own.
func TestMQTT5PolicyQuestionsHaveTheirOwnCapacity(t *testing.T) {
	release := make(chan struct{})
	var held atomic.Int32
	drops := dropCounter()
	rig := stampedRig(t, func(context.Context, string) (time.Time, error) {
		held.Add(1)
		<-release
		return time.Time{}, context.DeadlineExceeded
	}, func(r *CalloutResponder, _ *nats.Conn) { r.WithFrontendDropCounter(drops) })
	// Registered after the rig, so it runs before the responder waits for its work to end.
	t.Cleanup(func() { close(release) })
	rig.authorizer.Stamped = true

	for i := range frontendAuthMaxInFlight {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), messaging.MQTT5DoorWindow)
			defer cancel()
			_, _ = rig.authorizer.Authorize(ctx, "acme:"+previewBearer, nil, fmt.Sprintf("%s-%d", previewClientID, i))
		}()
	}
	require.Eventually(t, func() bool { return held.Load() == frontendAuthMaxInFlight }, 3*time.Second, 10*time.Millisecond,
		"premise: every CONNECT slot is held")
	busy := func() float64 { return testutil.ToFloat64(drops.WithLabelValues(frontendDropBusy)) }
	require.Nil(t, sendDoorOn(t, rig, natsauth.MQTT5StampedAuthorizeSubject(previewInstance), time.Second, nil),
		"premise: a CONNECT beyond the slots is not answered")
	require.Eventually(t, func() bool { return busy() == 1 }, time.Second, 10*time.Millisecond,
		"premise: the extra CONNECT was dropped because the slots were taken")

	require.Zero(t, askPolicy(t, rig, 4), "a policy question waited behind the CONNECT door")
	require.Equal(t, int32(frontendAuthMaxInFlight), held.Load(), "premise: the CONNECTs still hold their slots")
	require.Zero(t, testutil.ToFloat64(drops.WithLabelValues(frontendDropPolicyBusy)))
}

// heldPolicyApi holds every policy read until released, as a slow policy store would.
type heldPolicyApi struct {
	*model.CachedApi
	held    *atomic.Int32
	release <-chan struct{}
}

func (a heldPolicyApi) DownlinkMode(ctx context.Context) (control.Mode, error) {
	a.held.Add(1)
	select {
	case <-a.release:
	case <-ctx.Done():
	}
	return a.CachedApi.DownlinkMode(ctx)
}

// The reverse direction: questions that hold every policy slot cost no CONNECT, and a further
// question is counted as a policy drop, not a CONNECT one. Sizing the slots for a fleet's worth
// of tenants is owed before enforcement; this pins only the separation.
func TestMQTT5PolicyOverloadIsCountedAndSparesConnects(t *testing.T) {
	release := make(chan struct{})
	var held atomic.Int32
	drops := dropCounter()
	rig := stampedRig(t, nil, func(r *CalloutResponder, _ *nats.Conn) {
		r.WithFrontendDropCounter(drops)
		r.api = heldPolicyApi{CachedApi: r.api.(*model.CachedApi), held: &held, release: release}
	})
	var wg sync.WaitGroup
	t.Cleanup(func() { close(release); wg.Wait() })
	for range frontendPolicyMaxInFlight {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), messaging.MQTT5DownlinkPolicyLease)
			defer cancel()
			_, _ = rig.authorizer.DownlinkMode(ctx, "acme")
		}()
	}
	require.Eventually(t, func() bool { return held.Load() == frontendPolicyMaxInFlight }, 2*time.Second, 5*time.Millisecond,
		"premise: every policy slot is held")
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	_, err := rig.authorizer.DownlinkMode(ctx, "acme")
	require.Error(t, err, "a question beyond the policy slots was answered")
	require.Eventually(t, func() bool { return testutil.ToFloat64(drops.WithLabelValues(frontendDropPolicyBusy)) == 1 },
		time.Second, 10*time.Millisecond)
	require.Zero(t, testutil.ToFloat64(drops.WithLabelValues(frontendDropBusy)), "a policy drop was counted as a CONNECT one")

	for _, stamped := range []bool{false, true} {
		rig.authorizer.Stamped = stamped
		grant, err := rig.authorizer.Authorize(t.Context(), "acme:"+previewBearer, nil, fmt.Sprintf("%s:%v", previewClientID, stamped))
		require.NoError(t, err, "stamped=%v: a CONNECT waited behind the policy route", stamped)
		require.Equal(t, "acme", grant.Tenant)
	}
}

// In a build that cannot enforce, the policy route is no condition of serving CONNECTs: a broker
// that will not confirm it leaves the doors up. In one that can, the start fails.
func TestMQTT5PolicyRouteFailureSparesConnectsWhileDormant(t *testing.T) {
	refused := errors.New("the broker did not confirm the policy route")
	policyRouteFault = func() error { return refused }
	required := policyRouteRequired
	t.Cleanup(func() { policyRouteFault, policyRouteRequired = nil, required })

	policyRouteRequired = false
	rig := stampedRig(t, nil)
	grant, err := rig.authorizer.Authorize(t.Context(), "acme:"+previewBearer, nil, previewClientID)
	require.NoError(t, err, "a CONNECT failed because the dormant policy route did")
	require.Equal(t, "acme", grant.Tenant)
	require.Equal(t, 4, askPolicy(t, rig, 4), "premise: the policy route is not served")

	policyRouteRequired = true
	creds, err := natsauth.GenerateCredentials()
	require.NoError(t, err)
	other := mustResponder(t, rig.service, rig.resolver.capi, testChecker(t, credentialtest.NewStore()), creds.IssuerSeed, nil)
	t.Cleanup(func() { _ = other.Stop() })
	seed, _, err := natsauth.GenerateXKey()
	require.NoError(t, err)
	_, listener, err := natsauth.GenerateXKey()
	require.NoError(t, err)
	require.ErrorIs(t, other.ServeFrontend(seed, listener), refused, "a build that can enforce started without the policy route")
}
