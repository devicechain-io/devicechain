// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package controljournal shares admission limits between the private claims listeners.
//
// Pattern: bound connections and requests to a claims listener by source
// Use: LimitOwnerConnections, NewOwnerLimit, OwnerSource
// Replaces: separate per-IP counters and pre-TLS connection wrappers on each listener
// Example: backend/services/user-management/internal/claimreadiness/owner_server.go LimitOwnerConnections
// Not for: tenant quotas or limits shared across replicas
// Tags: claims, admission, listener, rate limit
package controljournal

import (
	"net"
	"sync"
	"time"
)

func NewOwnerLimit(total, perSource int, window time.Duration) *OwnerLimit {
	return &OwnerLimit{total: total, perSource: perSource, window: window}
}
func (l *OwnerLimit) Held() int { l.mu.Lock(); defer l.mu.Unlock(); return l.count }
func LimitOwnerConnections(listener net.Listener) net.Listener {
	return boundedListener{listener, NewOwnerLimit(256, 8, 0)}
}

// OwnerLimit counts what each source holds. With a window the counts start again when
// it ends. Without one a holder gives its place back. Only admitted sources are stored,
// so the map never exceeds the total.
type OwnerLimit struct {
	total, perSource int
	window           time.Duration

	mu    sync.Mutex
	ends  time.Time
	count int
	held  map[string]int
}

func (l *OwnerLimit) Take(source string, now time.Time) bool {
	return l.takeLeaving(source, now, 0, 0)
}

// takeLeaving keeps part of the same global and per-source allowances
// available for priority requests. Both classes share the window boundary.
func (l *OwnerLimit) takeLeaving(source string, now time.Time, reserve, reservePerSource int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.held == nil || (l.window > 0 && !now.Before(l.ends)) {
		l.held, l.count, l.ends = make(map[string]int), 0, now.Add(l.window)
	}
	if l.count >= l.total-reserve || l.held[source] >= l.perSource-reservePerSource {
		return false
	}
	l.count++
	l.held[source]++
	return true
}

func (l *OwnerLimit) Give(source string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.count--
	if l.held[source]--; l.held[source] == 0 {
		delete(l.held, source)
	}
}

func OwnerSource(address string) string {
	if host, _, err := net.SplitHostPort(address); err == nil {
		return host
	}
	return address
}

// boundedListener closes a connection over the limit before any TLS work.
type boundedListener struct {
	net.Listener
	conns *OwnerLimit
}

func (l boundedListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		source := OwnerSource(c.RemoteAddr().String())
		if l.conns.Take(source, time.Now()) {
			return &boundedConn{Conn: c, release: sync.OnceFunc(func() { l.conns.Give(source) })}, nil
		}
		_ = c.Close()
	}
}

type boundedConn struct {
	net.Conn
	release func()
}

func (c *boundedConn) Close() error {
	defer c.release()
	return c.Conn.Close()
}
