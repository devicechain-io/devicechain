// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package downlink

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-lwm2m-ingest/session"
	"github.com/devicechain-io/dc-microservice/cmddownlink"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/test/handoffqual"
	"github.com/plgd-dev/go-coap/v3/message"
	"github.com/plgd-dev/go-coap/v3/message/codes"
	"github.com/plgd-dev/go-coap/v3/message/pool"
	"github.com/plgd-dev/go-coap/v3/mux"
	coapnet "github.com/plgd-dev/go-coap/v3/net"
	"github.com/plgd-dev/go-coap/v3/options"
	"github.com/plgd-dev/go-coap/v3/udp"
	"github.com/plgd-dev/go-coap/v3/udp/client"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// One CD row shared across terms. The adapter uses the real GraphQL clients.
// afterMark pauses a successful UPDATE's reply, when the nonce exists at CD
// but the caller has yet to see it. Only the receiving peer races the caller.
type routeCD struct {
	t         *testing.T
	fenced    atomic.Bool
	nonce     string
	status    string
	name      string
	payload   string
	calls     []string
	afterMark func()
	onConfirm func()
	onRotate  func(string)
	confirm   string
	ordinary  bool // the tenant does not enforce, on a build that does
}

func (cd *routeCD) Query(_ context.Context, target, tenant, query string, vars map[string]any, out any) error {
	assert.Equal(cd.t, "cd", target)
	assert.Equal(cd.t, "t", tenant)
	if query == drainQuery {
		cd.calls = append(cd.calls, "pending")
		assert.Equal(cd.t, "device", vars["deviceToken"])
		if cd.status == statusHeld || cd.status == statusParked {
			out.(*drainResponse).DrainableCommands = []drainRow{{Token: "cmd", Name: cd.name, Payload: &cd.payload, Status: cd.status}}
		}
		return nil
	}
	assert.Equal(cd.t, "cmd", vars["token"])
	previous, _ := vars["dispatchNonce"].(string)
	switch query {
	case parkMutation:
		cd.calls = append(cd.calls, "park "+previous)
		if cd.status == "SENT" && cd.nonce == previous {
			cd.status = statusParked
			out.(*parkResponse).Parked = true
		}
		return nil
	case claimMutation:
		cd.calls = append(cd.calls, "mark")
	case confirmDispatchMutation:
		cd.calls = append(cd.calls, "confirm "+previous)
	default:
		return fmt.Errorf("unexpected request %s", query)
	}
	if cd.fenced.Load() {
		return errors.New("command route excluded")
	}
	next := fmt.Sprintf("n%d", len(cd.calls))
	if query == claimMutation {
		if cd.status != statusHeld && cd.status != statusParked {
			return nil
		}
		cd.status, cd.nonce = "SENT", next
		out.(*claimResponse).DispatchNonce = &next
		if cd.afterMark != nil {
			cd.afterMark()
		}
	} else if cd.status == "SENT" && previous == cd.nonce && previous != "" {
		if cd.ordinary {
			next = cmddownlink.ShadowDispatchPrefix + next
		}
		switch cd.confirm {
		case "shadow":
			next = cmddownlink.ShadowDispatchPrefix + next
		case "enforce":
			next = "ENFORCE:" + next
		case "echo":
			out.(*confirmDispatchResponse).DispatchNonce = &previous
			return nil
		case "lost":
			cd.nonce = next
			return errors.New("confirmation reply lost")
		case "stale":
			return nil
		}
		cd.nonce = next
		out.(*confirmDispatchResponse).DispatchNonce = &next
		if cd.onRotate != nil {
			cd.onRotate(previous)
		}
		if cd.onConfirm != nil {
			cd.onConfirm()
		}
	}
	return nil
}

type routeDevice struct {
	peer   *handoffqual.Peer
	addr   string
	silent atomic.Bool

	mu    sync.Mutex
	types []message.Type
}

// Capture at a separate UDP endpoint, before answering, including every GET.
// Closing between a GET and its reply needs no timing assumption.
func newRouteDevice(t *testing.T, site handoffqual.Site, received func(string)) *routeDevice {
	t.Helper()
	peer, err := handoffqual.NewPeer(site)
	require.NoError(t, err)
	l, err := coapnet.NewListenUDP("udp4", "127.0.0.1:0")
	require.NoError(t, err)
	device := &routeDevice{peer: peer, addr: l.LocalAddr().String()}
	router := mux.NewRouter()
	router.DefaultHandleFunc(func(w mux.ResponseWriter, r *mux.Message) {
		device.mu.Lock()
		device.types = append(device.types, r.Type())
		device.mu.Unlock()
		path, err := r.Path()
		if err != nil {
			t.Error(err)
			return
		}
		if err := peer.ReceiveCoAP(r.Code().String(), path, r.Body()); err != nil {
			t.Error(err)
			return
		}
		if received != nil {
			received(path)
		}
		if device.silent.Load() {
			return
		}
		if err := w.SetResponse(codes.Content, message.TextPlain, strings.NewReader("42")); err != nil {
			t.Error(err)
		}
	})
	server := udp.NewServer(options.WithMux(router))
	done := make(chan error, 1)
	go func() { done <- server.Serve(l) }()
	t.Cleanup(func() {
		server.Stop()
		_ = l.Close()
		require.NoError(t, <-done)
	})
	return device
}

func (dev *routeDevice) pod(cd *routeCD) *Dispatcher {
	cd.t.Helper()
	return dev.newPod(cd, true)
}

func (dev *routeDevice) newPod(cd *routeCD, fenced bool) *Dispatcher {
	cd.t.Helper()
	// An enforcing build has no unfenced pod: the pod a test asks for without fencing is an
	// ordinary tenant's, and command-delivery tags its confirmations SHADOW.
	cd.ordinary = control.Enforced && !fenced
	fenced = fenced || control.Enforced
	var opts []udp.Option
	if fenced {
		opts = append(opts, options.WithProcessReceivedMessageFunc(session.RouteReplies))
	}
	if cd.confirm == "shadow" {
		var lost atomic.Bool
		opts = append(opts, options.WithTransmission(1, 100*time.Millisecond, 3),
			options.WithRequestMonitor(func(_ *client.Conn, m *pool.Message) (bool, error) {
				return m.Code() == codes.Content && lost.CompareAndSwap(false, true), nil
			}))
	}
	conn, err := udp.Dial(dev.addr, opts...)
	require.NoError(cd.t, err)
	cd.t.Cleanup(func() { _ = conn.Close() })
	table := NewConnTable()
	table.Bind("t", "device", "id", 1, conn)
	d := NewDispatcher(&scriptReader{}, &fakePublisher{}, table, NewOps(), NewCommandFetcher(cd, "cd"),
		NewCommandClaimer(cd, "cd"), Metrics{}, Options{Parker: NewCommandParker(cd, "cd"),
			Workers: 1, ReadPacer: core.NewReadPacer(nil, "device commands").UseClock(core.VirtualClock())})
	table.SetOnLive(d.OnLive)
	require.Equal(cd.t, control.Enforced, d.fenceCommands, "startup follows the build constant")
	if fenced {
		d.fenceCommands = true
	}
	return d
}

func (dev *routeDevice) check(t *testing.T, want ...handoffqual.Frame) {
	t.Helper()
	window, err := dev.peer.Read()
	require.NoError(t, err)
	require.True(t, window.Complete)
	require.Len(t, window.Frames, len(want), "CoAP peer received %v", window.Frames)
	require.Equal(t, want, window.Frames)
}

func (cd *routeCD) live(nonce string) work {
	return liveWorkNonce("t", "device", "cmd", cd.name, cd.payload, nonce, newAck())
}

func TestWakeFenceAfterMark(t *testing.T) {
	cd := &routeCD{t: t, status: "SENT", nonce: "old", name: CommandReboot}
	dev := newRouteDevice(t, handoffqual.LwM2MWake, nil)
	d := dev.pod(cd)
	table := d.conns.(*ConnTable)
	conn, _ := table.Lookup("t", "device")
	table.reap("id", 1, conn)
	d.dispatch(t.Context(), cd.live("old"))
	require.Equal(t, statusParked, cd.status)
	table.Refresh("id", conn)
	cd.afterMark = func() { cd.fenced.Store(true) }
	d.drain(t.Context(), drainJob{"t", "device"})
	dev.check(t)
	require.Equal(t, []string{"park old", "pending", "mark", "confirm n3"}, cd.calls)
	require.Empty(t, d.responses.(*fakePublisher).responses())
}

func TestUnknownOutcomeFence(t *testing.T) {
	cd := &routeCD{t: t, status: "SENT", nonce: "broker", name: CommandWrite, payload: `{"path":"/5/0/1","value":7}`}
	dev := newRouteDevice(t, handoffqual.LwM2MWake, nil)
	d := dev.pod(cd)
	cd.confirm = "enforce"
	dev.silent.Store(true)
	d.opTimeout = time.Second
	d.dispatch(t.Context(), cd.live("broker"))
	put := handoffqual.Fingerprint("PUT /5/0/1", 0, []byte("7"))
	dev.check(t, put)
	answers := d.responses.(*fakePublisher).responses()
	require.Len(t, answers, 1)
	require.Equal(t, reachUnanswered, answers[0].Reach)
	dev.mu.Lock()
	types := append([]message.Type(nil), dev.types...)
	dev.mu.Unlock()
	require.Equal(t, []message.Type{message.NonConfirmable}, types, "go-coap must not retransmit the unanswered write")
	// If the outcome never reached CD, its stranded pass can re-arm the row.
	dev.silent.Store(false)
	cd.status = statusParked
	cd.afterMark = func() { cd.fenced.Store(true) }
	d.drain(t.Context(), drainJob{"t", "device"})
	d.dispatch(t.Context(), cd.live("broker"))
	dev.check(t, put)
	require.Equal(t, []string{"confirm broker", "pending", "mark", "confirm n3", "confirm broker"}, cd.calls)
}

func TestTakeoverFence(t *testing.T) {
	cd := &routeCD{t: t, status: statusHeld, name: CommandRead, payload: `{"path":"/3/0/9"}`}
	dev := newRouteDevice(t, handoffqual.LwM2MWake, nil)
	first, standby := dev.pod(cd), dev.pod(cd)
	standby.Drain("t", "device")
	require.Empty(t, cd.calls)
	// The old process has not observed eviction when it resumes. The new
	// one sees the re-armed row and a redelivery of the original envelope.
	cd.afterMark = func() {
		cd.afterMark = nil
		cd.status = statusParked
		cd.fenced.Store(true)
		blocked := prometheus.NewCounter(prometheus.CounterOpts{Name: "blocked"})
		standby.metrics.DrainClaimErrors = blocked
		stop := runDispatcher(t, standby)
		defer stop()
		table := standby.conns.(*ConnTable)
		conn, _ := table.Lookup("t", "device")
		table.Bind("t", "device", "id", 2, conn)
		require.Eventually(t, func() bool { return testutil.ToFloat64(blocked) == 1 }, 2*time.Second, time.Millisecond)
		standby.dispatch(t.Context(), cd.live("old"))
	}
	first.drain(t.Context(), drainJob{"t", "device"})
	dev.check(t)
	require.Equal(t, []string{"pending", "mark", "pending", "mark", "confirm old", "confirm n2"}, cd.calls)
}

func TestFenceBetweenDeviceInfoGETs(t *testing.T) {
	cd := &routeCD{t: t, status: "SENT", nonce: "broker", name: CommandReadDeviceInfo}
	dev := newRouteDevice(t, handoffqual.LwM2MLive, func(path string) {
		if path == "/3/0/0" {
			cd.fenced.Store(true)
		}
	})
	d := dev.pod(cd)
	d.dispatch(t.Context(), cd.live("broker"))
	dev.check(t, handoffqual.Fingerprint("GET /3/0/0", 0, nil))
	require.Equal(t, []string{"confirm broker", "confirm n1"}, cd.calls)
}

// Refusal is per operation. On an open route all five GETs must reach
// the peer, in order, and only the last nonce can settle the command.
func TestCommandSendConformance(t *testing.T) {
	type observation struct {
		rpc     string
		answers []responseEnvelope
	}
	var gets []handoffqual.Frame
	for _, path := range []string{"/3/0/0", "/3/0/1", "/3/0/2", "/3/0/3", "/3/0/9"} {
		gets = append(gets, handoffqual.Fingerprint("GET "+path, 0, nil))
	}
	answer := func(nonce string) []responseEnvelope {
		return []responseEnvelope{{CommandToken: "cmd", Success: true, DispatchNonce: nonce,
			Payload: strptr(`{"batteryLevel":42,"firmwareVersion":"42","manufacturer":"42","missing":[],"modelNumber":"42","serialNumber":"42"}`)}}
	}
	// Off-path expectations pinned at 04967d92a. This adapter does no local SQL.
	// A build that enforces confirms every command before it is sent; for a
	// tenant that did not ask for enforcement the answer is a shadow nonce, and
	// a drain makes that one confirmation on top of the mark.
	wakeOff := observation{"pending,mark", answer("n2")}
	if control.Enforced {
		wakeOff = observation{"pending,mark,confirm n2", answer("SHADOW:n3")}
	}
	for _, row := range []struct {
		site  handoffqual.Site
		cases []handoffqual.BoundaryCase[observation]
	}{
		{handoffqual.LwM2MLive, []handoffqual.BoundaryCase[observation]{
			{Name: "off", Wire: gets, Want: observation{"confirm broker", answer(confirmation("n1"))}},
			{Name: "open", Wire: gets, Want: observation{"confirm broker,confirm n1,confirm n2,confirm n3,confirm n4", answer("n5")}},
			{Name: "stale", Want: observation{rpc: "confirm broker"}},
			{Name: "echo", Want: observation{rpc: "confirm broker"}},
			{Name: "lost", Want: observation{rpc: "confirm broker,confirm broker"}},
			{Name: "recording-fails", Wire: gets, Want: observation{rpc: "confirm broker,confirm n1,confirm n2,confirm n3,confirm n4,confirm broker"}},
			{Name: "replacement", Want: observation{rpc: "confirm broker"}},
			{Name: "close-between-gets", Wire: gets[:1], Want: observation{rpc: "confirm broker,confirm n1"}},
		}},
		{handoffqual.LwM2MWake, []handoffqual.BoundaryCase[observation]{
			{Name: "off", Wire: gets, Want: wakeOff},
			{Name: "open", Wire: gets, Want: observation{"pending,mark,confirm n2,confirm n3,confirm n4,confirm n5,confirm n6", answer("n7")}},
			{Name: "stale", Want: observation{rpc: "pending,mark,confirm n2"}},
			{Name: "echo", Want: observation{rpc: "pending,mark,confirm n2"}},
			{Name: "lost", Want: observation{rpc: "pending,mark,confirm n2,pending"}},
			{Name: "recording-fails", Wire: gets, Want: observation{rpc: "pending,mark,confirm n2,confirm n3,confirm n4,confirm n5,confirm n6,pending"}},
			{Name: "replacement", Want: observation{rpc: "pending,mark,confirm n2"}},
		}},
	} {
		t.Run(string(row.site), func(t *testing.T) {
			handoffqual.RunBoundary(t, row.site, row.cases, func(t *testing.T, mode string) (handoffqual.WireWindow, observation) {
				cd := &routeCD{t: t, status: "SENT", nonce: "broker", name: CommandReadDeviceInfo, confirm: mode}
				if row.site == handoffqual.LwM2MWake {
					cd.status = statusParked
				}
				dev := newRouteDevice(t, row.site, func(string) { cd.fenced.Store(mode == "close-between-gets") })
				d := dev.newPod(cd, mode != "off")
				publisher := d.responses.(*fakePublisher)
				publisher.fail = mode == "recording-fails"
				if mode == "replacement" {
					cd.onConfirm = func() {
						conn, _ := dev.pod(cd).conns.Lookup("t", "device")
						d.conns.(*ConnTable).Bind("t", "device", "id", 2, conn)
					}
				}
				run := func(d *Dispatcher) {
					if row.site == handoffqual.LwM2MWake {
						result := d.drain(t.Context(), drainJob{"t", "device"})
						if mode == "off" || mode == "open" {
							require.False(t, result.failed, "wake drain should succeed")
						}
					} else {
						d.dispatch(t.Context(), cd.live("broker"))
					}
				}
				run(d)
				answers := append([]responseEnvelope(nil), publisher.responses()...)
				if mode == "recording-fails" {
					nonce := "n5"
					if row.site == handoffqual.LwM2MWake {
						nonce = "n7"
					}
					require.Equal(t, []string{nonce, nonce, nonce}, publisher.attemptNonces)
				}
				if mode == "lost" || mode == "recording-fails" {
					cd.confirm = ""
					restarted := dev.pod(cd)
					run(restarted)
					require.Empty(t, restarted.responses.(*fakePublisher).attemptNonces)
				}
				wire, err := dev.peer.Read()
				require.NoError(t, err)
				wantType := message.NonConfirmable
				if mode == "off" {
					wantType = message.Confirmable
				}
				dev.mu.Lock()
				defer dev.mu.Unlock()
				require.Len(t, dev.types, len(wire.Frames))
				for i, typ := range dev.types {
					require.Equal(t, wantType, typ, "%s (datagram %d)", wire.Frames[i].Route, i+1)
				}
				return wire, observation{strings.Join(cd.calls, ","), answers}
			})
		})
	}
}

func TestLiveFenceAcrossRestart(t *testing.T) {
	cd := &routeCD{t: t, status: "SENT", nonce: "broker", name: CommandExecute, payload: `{"path":"/5/0/2","args":"0"}`}
	dev := newRouteDevice(t, handoffqual.LwM2MLive, nil)
	before := dev.pod(cd)
	before.dispatch(t.Context(), cd.live("broker"))
	post := handoffqual.Fingerprint("POST /5/0/2", 0, []byte("0"))
	dev.check(t, post)
	conn, _ := before.conns.Lookup("t", "device")
	require.NoError(t, conn.Close())

	after := dev.pod(cd)
	// Delayed original, then a current dispatch while closed. The old
	// broker nonce must lose even if CD has since reopened SHADOW.
	after.dispatch(t.Context(), cd.live("broker"))
	dev.check(t, post)
	cd.nonce = "new"
	cd.fenced.Store(true)
	after.dispatch(t.Context(), cd.live("new"))
	dev.check(t, post)
	cd.fenced.Store(false)
	after.dispatch(t.Context(), cd.live("broker"))
	dev.check(t, post)
	after.dispatch(t.Context(), cd.live("new"))
	dev.check(t, post, post)
	require.Equal(t, []string{"confirm broker", "confirm broker", "confirm new", "confirm broker", "confirm new"}, cd.calls)
}

func TestWakeFenceOnReplayedNonce(t *testing.T) {
	cd := &routeCD{t: t, status: statusParked, nonce: "old", name: CommandReboot}
	dev := newRouteDevice(t, handoffqual.LwM2MWake, nil)
	d := dev.pod(cd)
	// A literal echo, a lost response after rotation, and a stale
	// dispatch refused by CD all mean no grant.
	for _, mode := range []string{"echo", "lost", "stale"} {
		cd.status = statusParked
		cd.confirm = mode
		d.drain(t.Context(), drainJob{"t", "device"})
		dev.check(t)
	}
	cd.confirm = ""
	cd.status = statusParked
	d.drain(t.Context(), drainJob{"t", "device"})
	dev.check(t, handoffqual.Fingerprint("POST /3/0/4", 0, nil))
	answers := d.responses.(*fakePublisher).responses()
	require.Len(t, answers, 1)
	require.Equal(t, cd.nonce, answers[0].DispatchNonce)
}

func TestFenceDoesNotAcceptOldReservation(t *testing.T) {
	h := newReservationHarness(t, CommandRead)
	h.d.fenceCommands = true
	h.d.fetcher = &reservationFetcher{rows: []DrainCommand{{Token: "parked", Name: h.name, Status: statusParked}}}
	h.d.drain(t.Context(), drainJob{"t", "device"})
	h.live(t.Context())
	require.Empty(t, h.sent)
	require.Empty(t, h.reserveRequests)
}
