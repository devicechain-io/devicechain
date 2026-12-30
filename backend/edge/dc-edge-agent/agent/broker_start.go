// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"fmt"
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
	blog := &brokerLog{Logger: srv.Logger(), starting: true}
	srv.SetLoggerV2(blog, false, false, false)

	opened := make(chan struct{})
	go func() {
		defer close(opened)
		startBroker(srv)
	}()
	if err := a.waitForBroker(ctx, opened); err != nil {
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
