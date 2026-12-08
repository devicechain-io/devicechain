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
	// The database and spool are measured while a completed capture is
	// waiting for its recipient. A rig failure cannot hold the request forever.
	ctx, cancel := context.WithTimeout(resp.Request.Context(), 45*time.Second)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		_, err := os.Stat(filepath.Join(dir, "hold"))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}
