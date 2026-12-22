// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package messaging connects DeviceChain services to the broker.
//
// Pattern: track the socket that may have sent a device publish
// Use: WriteTracked
// Replaces: taking a publish barrier before the device turn and connection wait
// Example: backend/services/device-management/processor/desired_publisher.go messaging.WriteTracked returns the first possible sending socket
// Not for: pushes whose outcome nothing settles, or reserved command handoffs
// Tags: NATS, desired configuration, SHADOW, settlement
package messaging

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"
	"golang.org/x/sync/semaphore"
)

// ErrDevicePublishUnavailable marks a device publish refused before transmission.
// A lost PubAck or disconnect after transmission cannot prove this.
var ErrDevicePublishUnavailable = errors.New("messaging: message not sent while device publisher disconnected")

type deviceLink struct {
	// ready publishes nc and js together after the first successful dial.
	ready      chan struct{}
	stop       chan struct{}
	dialFailed atomic.Bool
	desiredMu  sync.Mutex
	desired    map[string]*desiredTurn
	nc         *nats.Conn
	js         nats.JetStreamContext
	requested  atomic.Bool
	// reportWait is when a store report first waited for a link that has never connected.
	reportWait atomic.Pointer[time.Time]
}

func (l *deviceLink) connectedOnce() bool {
	if l.ready == nil { // already connected in a hand-built writer
		return true
	}
	select {
	case <-l.ready:
		return true
	default:
		return false
	}
}

// checkReportWait gives a link that has never connected the outage limit of an
// established one, from the first report that waited for it. Redelivery must not
// restart the clock. Only the report forwarder calls this: its reader stops
// behind the report, while the other publishers fail or retry each message.
func (nmgr *NatsManager) checkReportWait(link *deviceLink) {
	if link.connectedOnce() || link.requested.Load() {
		return
	}
	now := time.Now()
	link.reportWait.CompareAndSwap(nil, &now)
	if nmgr.outage.remaining(*link.reportWait.Load()) <= 0 {
		nmgr.Microservice.MarkNotLive(errors.New("NATS outage limit reached: the device connection was never established, so device reports cannot be forwarded"))
	}
}

// devicePublisher starts one background dial at the first writer that needs it. A deadline
// stops waiting for a PubAck but cannot retract a reconnect-buffered message
// after another connection has purged the tenant. Keep that buffer available
// for telemetry, acknowledgements and all other users of the main connection.
func (nmgr *NatsManager) devicePublisher() (*deviceLink, error) {
	nmgr.deviceMu.Lock()
	defer nmgr.deviceMu.Unlock()
	ctx := nmgr.opContext()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if nmgr.device != nil {
		return nmgr.device, nil
	}
	opts, _, err := nmgr.appOptions()
	if err != nil {
		return nil, err
	}
	link := &deviceLink{ready: make(chan struct{}), stop: make(chan struct{}), desired: make(map[string]*desiredTurn)}
	nmgr.device = link
	area := nmgr.area()
	opts = append(opts, BrokerLivenessOptions(area+"-device", nil)...)
	// Retry the initial dial here so an unavailable second slot never
	// puts pod startup or main-link readers on a broker wait or watchdog.
	opts = append(opts, nats.RetryOnFailedConnect(false), nats.ReconnectBufSize(-1),
		nats.DisconnectErrHandler(func(_ *nats.Conn, err error) {
			if !link.requested.Load() {
				log.Warn().Str("area", area).Err(redactNatsParseError(err)).Msg("NATS device publisher disconnected. Reconnecting")
			}
		}),
		nats.ReconnectHandler(func(nc *nats.Conn) {
			log.Info().Str("area", area).Str("server", redactedNatsURL(nc.ConnectedUrl())).Msg("NATS device publisher reconnected")
		}),
		// A transient outage leaves the service able to ingest, queue and
		// reconcile. Only a permanent close requires a process restart.
		nats.ClosedHandler(func(nc *nats.Conn) {
			if !link.requested.Load() {
				nmgr.Microservice.MarkNotLive(fmt.Errorf("NATS device publisher closed permanently: %v", redactNatsParseError(nc.LastError())))
			}
		}))
	go nmgr.dialDevicePublisher(link, nmgr.NatsUrl(), opts)
	return link, nil
}

func (nmgr *NatsManager) dialDevicePublisher(link *deviceLink, urls string, opts []nats.Option) {
	for !link.requested.Load() {
		watch := nmgr.publisherWatch("device", &link.requested)
		nc, err := nats.Connect(urls, append(opts, watch.option)...)
		if err == nil {
			watch.attach(nc)
			js, jsErr := nc.JetStream()
			// Shutdown never waits for a handshake. If it won the race,
			// this goroutine still owns the connection and must close it.
			nmgr.deviceMu.Lock()
			if jsErr == nil && !link.requested.Load() {
				link.nc, link.js = nc, js
				close(link.ready)
				nmgr.deviceMu.Unlock()
				return
			}
			nmgr.deviceMu.Unlock()
			closeConn(nc, &link.requested)
			if jsErr != nil {
				nmgr.Microservice.MarkNotLive(jsErr)
			}
			return
		}
		link.dialFailed.Store(true)
		log.Warn().Err(redactNatsParseError(err)).Msg("NATS device publisher dial failed. Retrying")
		select {
		case <-link.stop:
			return
		case <-time.After(nats.DefaultReconnectWait):
		}
	}
}

// Drain after the main subscriptions have finished their callbacks. Terminate
// also closes a link created during initialization when Start never completed.
func (nmgr *NatsManager) closeDevicePublisher(ctx context.Context) {
	nmgr.deviceMu.Lock()
	defer nmgr.deviceMu.Unlock()
	link := nmgr.device
	if link == nil || link.requested.Swap(true) {
		return
	}
	close(link.stop)
	if !link.connectedOnce() {
		return
	}
	if ctx != nil {
		drainAndWait(ctx, link.nc, &link.requested)
	} else {
		closeConn(link.nc, &link.requested)
	}
}

// A subject includes the tenant and device. Count waiters as well as the
// holder so a timeout cannot split a queue or leave idle devices in memory.
type desiredTurn struct {
	sem   *semaphore.Weighted
	users int
}

func (l *deviceLink) takeDesiredTurn(ctx context.Context, subject string) (func(), error) {
	until := time.Now().Add(publishWait)
	l.desiredMu.Lock()
	turn := l.desired[subject]
	if turn == nil {
		turn = &desiredTurn{sem: semaphore.NewWeighted(1)}
		l.desired[subject] = turn
	}
	turn.users++
	l.desiredMu.Unlock()
	leave := func() {
		l.desiredMu.Lock()
		defer l.desiredMu.Unlock()
		turn.users--
		if turn.users == 0 {
			delete(l.desired, subject)
		}
	}
	// Uncontended post-commit writes retain publishContext's cancellation
	// rule. Only an actual queue wait is interruptible by the caller.
	if !turn.sem.TryAcquire(1) {
		wait, cancel := context.WithDeadline(ctx, until)
		defer cancel()
		if err := turn.sem.Acquire(wait, 1); err != nil {
			leave()
			// Ordering is best effort. If only our queue budget expired,
			// send normally without owning (or releasing) anyone's turn.
			return nil, ctx.Err()
		}
	}
	return func() {
		turn.sem.Release(1)
		leave()
	}, nil
}

// DeviceConnForTesting returns the actual publisher socket once dialled.
func DeviceConnForTesting(t interface{ Helper() }, writer MessageWriter) *nats.Conn {
	t.Helper()
	return DevicePublishBarrier(writer).conn
}

// WriteTracked returns the first socket that may have carried this message.
// Only the real writer can prove that it never reached the request boundary.
func WriteTracked(ctx context.Context, writer MessageWriter, token string, msg Message) (barrier PublishBarrier, notSent bool, err error) {
	w, ok := writer.(*natsWriter)
	if !ok || w.device == nil {
		return PublishBarrier{}, false, writer.WriteToDevice(ctx, token, msg)
	}
	err = w.writeToDevice(ctx, token, &barrier, msg)
	return barrier, barrier.conn == nil, err
}
