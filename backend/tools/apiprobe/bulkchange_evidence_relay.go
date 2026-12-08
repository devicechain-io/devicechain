// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The upgrade rig uses a TLS listener on loopback so dcctl can be routed to
// one known pod and interrupted after the real download has started.
func bcEvidenceRelay(ctx context.Context, argv []string, stdout io.Writer) error {
	fs := flagSetFor("bulkchange evidence-relay")
	authOrigin := fs.String("auth", "", "local HTTP ingress for sign-in")
	candidateOrigin := fs.String("candidate", "", "candidate pod forward")
	baselineOrigin := fs.String("baseline", "", "baseline pod forward")
	cert := fs.String("cert", "", "loopback TLS certificate")
	key := fs.String("key", "", "loopback TLS key")
	dir := fs.String("control", "", "directory for transfer controls and observations")
	if err := fs.Parse(argv); err != nil {
		return failWith(exitSetup, "%w", err)
	}
	if *dir == "" {
		return failWith(exitSetup, "--control is required")
	}
	const dmPrefix = "/api/device-management"
	auth, err := evidenceUpstream(*authOrigin)
	if err != nil {
		return err
	}
	candidate, err := evidenceUpstream(*candidateOrigin)
	if err != nil {
		return err
	}
	baseline, err := evidenceUpstream(*baselineOrigin)
	if err != nil {
		return err
	}
	// Each write reaches the client at once, headers included, so a held body never
	// keeps the headers back.
	candidate.FlushInterval = -1
	candidate.Transport = evidenceCandidateTransport()
	candidateRewrite := candidate.Rewrite
	candidate.Rewrite = func(r *httputil.ProxyRequest) {
		candidateRewrite(r)
		r.Out = withUpstreamConn(r.Out)
	}
	candidate.ModifyResponse = func(resp *http.Response) error {
		if resp.Request.URL.Path != "/bulk-change-evidence" || resp.StatusCode != http.StatusOK {
			return nil
		}
		return observeEvidenceTransfer(resp, *dir)
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/user-management/"):
			auth.ServeHTTP(w, r)
		case strings.HasPrefix(r.URL.Path, dmPrefix+"/"):
			r.URL.Path = strings.TrimPrefix(r.URL.Path, dmPrefix)
			if _, err := os.Stat(filepath.Join(*dir, "baseline")); err == nil {
				baseline.ServeHTTP(w, r)
				return
			}
			if r.URL.Path == "/bulk-change-evidence" {
				if err := recordEvidenceTransfer(*dir, "request", time.Now().UnixMilli()); err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
			}
			candidate.ServeHTTP(w, r)
		default:
			http.NotFound(w, r)
		}
	})
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	stop := context.AfterFunc(ctx, func() { _ = server.Close() })
	defer stop()
	if _, err := fmt.Fprintln(stdout, listener.Addr()); err != nil {
		return err
	}
	err = server.ServeTLS(listener, *cert, *key)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func evidenceUpstream(origin string) (*httputil.ReverseProxy, error) {
	target, err := url.Parse(origin)
	if err != nil || target.Scheme != "http" || (target.Hostname() != "127.0.0.1" && target.Hostname() != "localhost") {
		return nil, fmt.Errorf("evidence relay upstream must be local HTTP, got %q", origin)
	}
	return &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(target)
	}}, nil
}

// evidenceCandidateTransport dials the candidate's forward with a small receive buffer,
// so a held body back-pressures device-management instead of filling a large local buffer.
func evidenceCandidateTransport() *http.Transport {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	return &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			conn, err := dialer.DialContext(ctx, network, address)
			if err != nil {
				return nil, err
			}
			if tcp, ok := conn.(*net.TCPConn); ok {
				if err := tcp.SetReadBuffer(evidenceUpstreamReadBuffer); err != nil {
					_ = conn.Close()
					return nil, err
				}
			}
			return conn, nil
		},
		DisableCompression: true,
		ReadBufferSize:     4 << 10,
	}
}

func recordEvidenceTransfer(dir, name string, values ...any) error {
	tmp := filepath.Join(dir, name+".tmp")
	if err := os.WriteFile(tmp, []byte(fmt.Sprintln(values...)), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, name))
}

func observeEvidenceTransfer(resp *http.Response, dir string) error {
	if err := recordEvidenceTransfer(dir, "headers", time.Now().UnixMilli(), resp.ContentLength); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(dir, "cut")); err == nil {
		const prefixBytes = 64 << 10
		if resp.ContentLength <= prefixBytes {
			return fmt.Errorf("cannot interrupt a %d-byte response with a %d-byte prefix", resp.ContentLength, prefixBytes)
		}
		prefix := make([]byte, prefixBytes)
		if _, err := io.ReadFull(resp.Body, prefix); err != nil {
			return err
		}
		_ = resp.Body.Close()
		// Keep the original Content-Length. The client receives a real prefix and
		// the downstream HTTP stream ends before its declared length.
		resp.Body = io.NopCloser(bytes.NewReader(prefix))
		return recordEvidenceTransfer(dir, "cut-bytes", prefixBytes)
	}
	if _, err := os.Stat(filepath.Join(dir, "hold")); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	// The headers go to the client now and the body is held after a prefix. Holding the
	// headers instead would run into dcctl's response-header timeout, and the client would
	// give up for a reason that has nothing to do with what the rig is measuring.
	resp.Body = &heldEvidenceBody{body: resp.Body, ctx: resp.Request.Context(), dir: dir, limit: evidenceHoldLimit,
		conn: upstreamConnOf(resp.Request)}
	return nil
}

type upstreamConnKey struct{}

// withUpstreamConn records which connection carries the request, so a released hold can
// give that connection back its normal receive buffer.
func withUpstreamConn(r *http.Request) *http.Request {
	holder := new(net.Conn)
	ctx := context.WithValue(r.Context(), upstreamConnKey{}, holder)
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
		*holder = info.Conn
	}})
	return r.WithContext(ctx)
}

func upstreamConnOf(r *http.Request) net.Conn {
	if holder, ok := r.Context().Value(upstreamConnKey{}).(*net.Conn); ok {
		return *holder
	}
	return nil
}

// evidenceHoldPrefix is what reaches the client before the body is held, so the
// client is reading the body, not waiting on headers, for the whole hold.
const evidenceHoldPrefix = 64 << 10

// evidenceHoldLimit bounds a hold the rig never releases. It is well inside dcctl's
// download budget and device-management's request limit, so an expired hold is reported
// by the relay (released: expired) rather than as a client or server timeout.
var evidenceHoldLimit = 25 * time.Second

// evidenceUpstreamReadBuffer is the receive buffer of the relay's connection to the
// candidate pod. While the body is held the relay reads nothing, and a small buffer
// leaves device-management's copy from its spool blocked rather than absorbed here.
// A released hold raises it to evidenceReleasedReadBuffer: a buffer this small also
// slows an unheld transfer to a crawl.
const (
	evidenceUpstreamReadBuffer = 16 << 10
	evidenceReleasedReadBuffer = 4 << 20
)

// heldEvidenceBody forwards the first evidenceHoldPrefix bytes, records "held", and then
// reads nothing more from the upstream until the hold file is removed, the request is
// canceled or the limit passes. "released" records which.
type heldEvidenceBody struct {
	body      io.ReadCloser
	ctx       context.Context
	dir       string
	limit     time.Duration
	conn      net.Conn
	forwarded int64
	holdDone  bool
}

func (b *heldEvidenceBody) Read(p []byte) (int, error) {
	if !b.holdDone && b.forwarded >= evidenceHoldPrefix {
		if err := b.hold(); err != nil {
			return 0, err
		}
	}
	if !b.holdDone && int64(len(p)) > evidenceHoldPrefix-b.forwarded {
		p = p[:evidenceHoldPrefix-b.forwarded]
	}
	n, err := b.body.Read(p)
	b.forwarded += int64(n)
	return n, err
}

func (b *heldEvidenceBody) Close() error { return b.body.Close() }

func (b *heldEvidenceBody) hold() error {
	b.holdDone = true
	defer func() {
		if tcp, ok := b.conn.(*net.TCPConn); ok {
			_ = tcp.SetReadBuffer(evidenceReleasedReadBuffer)
		}
	}()
	if err := recordEvidenceTransfer(b.dir, "held", time.Now().UnixMilli(), b.forwarded); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(b.ctx, b.limit)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		_, err := os.Stat(filepath.Join(b.dir, "hold"))
		if errors.Is(err, os.ErrNotExist) {
			return recordEvidenceTransfer(b.dir, "released", time.Now().UnixMilli(), "released")
		}
		if err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			if b.ctx.Err() != nil {
				_ = recordEvidenceTransfer(b.dir, "released", time.Now().UnixMilli(), "canceled")
				return b.ctx.Err()
			}
			return recordEvidenceTransfer(b.dir, "released", time.Now().UnixMilli(), "expired")
		case <-tick.C:
		}
	}
}
