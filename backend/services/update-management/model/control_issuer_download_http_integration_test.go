// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/blob"
	"github.com/devicechain-io/dc-update-management/download"
	"github.com/devicechain-io/dc-update-management/model"
	"github.com/stretchr/testify/require"
)

type pausedBlob struct {
	blob.Store
	resume <-chan struct{}
}

func (b pausedBlob) OpenRange(ctx context.Context, ref blob.Ref, off, size int64) (io.ReadCloser, blob.Info, error) {
	r, info, err := b.Store.OpenRange(ctx, ref, off, size)
	if err != nil {
		return nil, info, err
	}
	return pausedBody{r, ctx, b.resume}, info, nil
}

type pausedBody struct {
	io.ReadCloser
	ctx    context.Context
	resume <-chan struct{}
}

func (b pausedBody) Read(p []byte) (int, error) {
	select {
	case <-b.ctx.Done():
		return 0, b.ctx.Err()
	case <-b.resume:
		return b.ReadCloser.Read(p)
	}
}

// deadlines records the write deadlines a handler sets, in order.
type deadlines struct {
	mu  sync.Mutex
	set []time.Time
}

func (d *deadlines) last() (time.Time, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.set) == 0 {
		return time.Time{}, false
	}
	return d.set[len(d.set)-1], true
}

type flushingHeaders struct {
	http.ResponseWriter
	rec *deadlines
}

func (w flushingHeaders) SetWriteDeadline(t time.Time) error {
	w.rec.mu.Lock()
	w.rec.set = append(w.rec.set, t)
	w.rec.mu.Unlock()
	return http.NewResponseController(w.ResponseWriter).SetWriteDeadline(t)
}

func (w flushingHeaders) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w flushingHeaders) WriteHeader(status int) {
	w.ResponseWriter.WriteHeader(status)
	_ = http.NewResponseController(w).Flush()
}

func TestClaimsV20OTADownloadJoinPostgres(t *testing.T) {
	for _, outcome := range []string{"complete", "disconnect"} {
		t.Run(outcome, func(t *testing.T) {
			f := model.NewDownloadIssuerFixture(t)
			rec := &deadlines{}
			resume := make(chan struct{})
			f.API.Blobs = pausedBlob{f.API.Blobs, resume}
			mux := http.NewServeMux()
			download.Register(mux, f.API, 2, nil)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mux.ServeHTTP(flushingHeaders{w, rec}, r)
			}))
			defer server.Close()
			ctx, disconnect := context.WithTimeout(t.Context(), 10*time.Second)
			defer disconnect()
			target := server.URL + f.URL.RequestURI()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
			require.NoError(t, err)
			res, err := server.Client().Do(req)
			require.NoError(t, err)
			defer res.Body.Close()
			require.Equal(t, http.StatusOK, res.StatusCode)
			count, err := f.OpenCount()
			require.NoError(t, err)
			require.EqualValues(t, 1, count, "successful headers require a committed ticket")
			f.Close()
			probe, stop := context.WithTimeout(t.Context(), 250*time.Millisecond)
			defer stop()
			require.ErrorIs(t, f.Join(probe), context.DeadlineExceeded, "paused body must hold release at quiescence")
			if outcome == "disconnect" {
				disconnect()
			} else {
				close(resume)
				data, err := io.ReadAll(res.Body)
				require.NoError(t, err)
				require.Equal(t, "firmware two", string(data))
				require.Eventually(t, func() bool {
					d, ok := rec.last()
					return ok && d.IsZero()
				}, 2*time.Second, 20*time.Millisecond, "a completed fenced download must not leave its hard deadline on a kept-alive connection")
			}
			require.Eventually(t, func() bool {
				count, err := f.OpenCount()
				return err == nil && count == 0
			}, 2*time.Second, 20*time.Millisecond, "body completion must settle its ticket, even after client cancellation")
			require.NoError(t, f.Join(t.Context()))

			for _, method := range []string{http.MethodHead, http.MethodGet} {
				t.Run(method, func(t *testing.T) {
					req, err := http.NewRequestWithContext(t.Context(), method, target, nil)
					require.NoError(t, err)
					if method == http.MethodGet {
						req.Header.Set("Range", "bytes=0-2")
					}
					res, err := server.Client().Do(req)
					require.NoError(t, err)
					defer res.Body.Close()
					require.Equal(t, http.StatusForbidden, res.StatusCode)
					require.Empty(t, res.Header.Get("ETag"))
					require.Empty(t, res.Header.Get("Content-Range"))
					require.Empty(t, res.Header.Get("Accept-Ranges"))
				})
			}
		})
	}
}
