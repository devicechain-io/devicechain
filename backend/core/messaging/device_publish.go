// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"
)

// ErrDevicePublishUnavailable marks a device publish refused before transmission.
// A lost PubAck or disconnect after transmission cannot prove this.
var ErrDevicePublishUnavailable = errors.New("messaging: message not sent while device publisher disconnected")

type deviceLink struct {
	// ready publishes nc and js together after the first successful dial.
	ready      chan struct{}
	stop       chan struct{}
	dialFailed atomic.Bool
	nc         *nats.Conn
	js         nats.JetStreamContext
	requested  atomic.Bool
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
	link := &deviceLink{ready: make(chan struct{}), stop: make(chan struct{})}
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
