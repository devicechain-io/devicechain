// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	natsserver "github.com/nats-io/nats-server/v2/server"
)

const (
	// brokerStartLimit is how long the embedded broker may take to open its store. A full default
	// spool of small readings takes about 15 seconds on a cold cloud disk and longer on a slower one,
	// and giving up then starts the same work again from nothing: the agent would never come up.
	brokerStartLimit = 10 * time.Minute
	// brokerProgressEvery is how often the wait is written to the log.
	brokerProgressEvery = 15 * time.Second
)

// startBroker opens the store and brings the broker up; it returns when that is done or has failed.
// A variable so a test can make the opening slow.
var startBroker = func(srv *natsserver.Server) { srv.Start() }

// startAndWait starts srv and returns once it is ready. An error of the broker itself (a port in use,
// a store that cannot be opened) and the end of ctx both end the wait at once.
func (a *Agent) startAndWait(ctx context.Context, srv *natsserver.Server) error {
	srv.ConfigureLogger()
	blog := &brokerLog{Logger: srv.Logger(), starting: true, agent: a, srv: srv, stop: a.stopBroker, previous: a.writeFault.Load()}
	srv.SetLoggerV2(blog, false, false, false)

	opened := make(chan struct{})
	go func() {
		defer close(opened)
		startBroker(srv)
	}()
	if err := a.waitForBroker(ctx, opened); err != nil {
		// On an internal retry the next open MUST wait for the previous
		// one to finish. Only a process exit may abandon an opening.
		if ctx.Err() == nil && a.writeFault.Load() != nil {
			select {
			case <-opened:
				srv.Shutdown()
				srv.WaitForShutdown()
				return err
			case <-ctx.Done():
			}
		}
		// A store cannot be closed while it is being opened, and nobody waits for it: the process is
		// about to end, which an opening store survives like any other stop.
		go func() {
			<-opened
			srv.Shutdown()
		}()
		return err
	}
	err := blog.started()
	if err == nil && !srv.ReadyForConnections(time.Second) {
		err = fmt.Errorf("it stopped while starting; see the log above")
	}
	if err != nil {
		srv.Shutdown()
		srv.WaitForShutdown()
	}
	return err
}

func (a *Agent) waitForBroker(ctx context.Context, opened <-chan struct{}) error {
	began := time.Now()
	limit := time.NewTimer(brokerStartLimit)
	defer limit.Stop()
	progress := time.NewTicker(brokerProgressEvery)
	defer progress.Stop()
	for {
		select {
		case <-opened:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		case <-limit.C:
			return fmt.Errorf("the store was not open after %s", brokerStartLimit)
		case <-progress.C:
			a.log.Info("still opening the local store; a full one on a slow disk takes a while",
				"storeDir", a.cfg.Local.StoreDir, "waited", time.Since(began).Round(time.Second).String())
		}
	}
}

// brokerLog is the broker's own log. The broker reports a failed start as a fatal log line, which
// would end the process here; while it starts, the line becomes the error startAndWait returns.
type brokerLog struct {
	natsserver.Logger

	mu       sync.Mutex
	starting bool
	failure  error

	agent    *Agent
	srv      *natsserver.Server
	stop     context.CancelFunc
	previous *error
}

// nats-server 2.15.3 fileStore.setWriteErr logs once per store, under the
// store lock, before latching the error for both StoreMsg and RemoveMsg.
// Any store counts: the MQTT session and message stores, the command streams
// and the capture stream each latch alone and only reopening clears them.
// Match the format, never a client-controlled string or a translated errno.
func (l *brokerLog) Errorf(format string, v ...any) {
	if l.stop != nil && strings.HasPrefix(format, "Filestore [") && strings.HasSuffix(format, "] Critical write error: %v") {
		err := fmt.Errorf(format, v...)
		l.agent.writeFault.Store(&err)
		l.stop()
		return
	}
	l.Logger.Errorf(format, v...)
}

func (l *brokerLog) Noticef(format string, v ...any) {
	// Server.Shutdown has closed clients and joined MQTT readers. At this
	// point the stream subscription and store counters still exist and
	// shutdownJetStream holds neither the server nor JetStream lock.
	if format == "Initiating JetStream Shutdown..." && l.stop != nil {
		if err := l.agent.writeFault.Load(); err != l.previous && err != nil {
			l.countFailed(*err)
		}
	}
	l.Logger.Noticef(format, v...)
}

// Count even a burst already queued for the asynchronous capture writer.
// The subscription counts every input, LastSeq advances only on storage,
// and neither acknowledgements nor evictions change LastSeq.
func (l *brokerLog) countFailed(err error) {
	a := l.agent
	subject := a.captureSubject()
	subs, _ := l.srv.Subsz(&natsserver.SubszOptions{
		Account: natsserver.DEFAULT_GLOBAL_ACCOUNT, Subscriptions: true,
		Test: strings.Replace(subject, "*", "_", 1),
	})
	account, _ := l.srv.JszAccount(&natsserver.JSzOptions{Account: natsserver.DEFAULT_GLOBAL_ACCOUNT, Streams: true})
	var received, stored int64
	if subs != nil {
		for _, sub := range subs.Subs {
			if sub.Subject == subject {
				received = sub.Msgs
			}
		}
	}
	if account != nil {
		for _, stream := range account.Streams {
			if stream.Name == captureStream {
				stored = int64(stream.State.LastSeq) - int64(a.baseSeq)
				a.baseSeq = stream.State.LastSeq
			}
		}
	}
	failed := max(0, received-stored)
	a.captureFailed.Add(failed)
	a.log.Error("store write failed; closing local MQTT until the store reopens", "events_not_stored", failed, "err", err)
}

func (l *brokerLog) Fatalf(format string, v ...any) {
	l.mu.Lock()
	if !l.starting {
		l.mu.Unlock()
		l.Logger.Fatalf(format, v...)
		return
	}
	defer l.mu.Unlock()
	if l.failure == nil {
		l.failure = fmt.Errorf(format, v...)
	}
	l.Logger.Errorf(format, v...)
}

// started ends the start and returns what the broker reported as fatal during it.
func (l *brokerLog) started() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.starting = false
	return l.failure
}
