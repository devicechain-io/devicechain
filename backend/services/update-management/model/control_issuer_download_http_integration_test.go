// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model_test

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/blob"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/devicechain-io/dc-update-management/download"
	"github.com/devicechain-io/dc-update-management/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type pausedBlob struct {
	blob.Store
	resume  <-chan struct{}
	reading chan struct{}
}

func (b pausedBlob) OpenRange(ctx context.Context, ref blob.Ref, off, size int64) (io.ReadCloser, blob.Info, error) {
	r, info, err := b.Store.OpenRange(ctx, ref, off, size)
	if err != nil {
		return nil, info, err
	}
	return pausedBody{r, ctx, b.resume, b.reading}, info, nil
}

type pausedBody struct {
	io.ReadCloser
	ctx     context.Context
	resume  <-chan struct{}
	reading chan struct{}
}

func (b pausedBody) Read(p []byte) (int, error) {
	if b.reading != nil {
		close(b.reading)
	}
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

func TestClaimsV20OTAKilledDownloadPostgres(t *testing.T) {
	const child, marker = "DC_OTA_DOWNLOAD_CHILD", "OTA_BODY_OPEN "
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if os.Getenv(child) == "1" {
		f := model.NewDownloadIssuerFixture(t)
		reading := make(chan struct{})
		f.API.Blobs = pausedBlob{Store: f.API.Blobs, reading: reading}
		mux := http.NewServeMux()
		download.Register(mux, f.API, 2, nil)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mux.ServeHTTP(flushingHeaders{w, &deadlines{}}, r)
		}))
		res, err := server.Client().Get(server.URL + f.URL.RequestURI())
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, res.StatusCode)
		<-reading
		fmt.Println(marker + f.Tenant)
		<-ctx.Done()
		t.Fatal("child was not killed during the download")
	}
	cmd := dctest.Subprocess(ctx, t)
	cmd.Env = append(cmd.Environ(), child+"=1")
	out, err := cmd.StdoutPipe()
	require.NoError(t, err)
	cmd.Stderr = cmd.Stdout
	require.NoError(t, cmd.Start())
	var tenant string
	scanner := bufio.NewScanner(out)
	for scanner.Scan() {
		value, ok := strings.CutPrefix(scanner.Text(), marker)
		if ok {
			tenant = value
			break
		}
		t.Log(scanner.Text())
	}
	killed := cmd.Process.Kill()
	exited := cmd.Wait()
	require.NoError(t, killed)
	require.Error(t, exited)
	require.NotEmpty(t, tenant)
	f := model.RecoverKilledDownload(t, tenant)
	count, err := f.OpenCount()
	require.NoError(t, err)
	require.EqualValues(t, 1, count, "the killed HTTP process left a durable ticket")
	db := f.API.RDB.Database
	sweep, epoch := plantDownloadPurge(t, db, tenant)
	require.ErrorAs(t, sweep(), new(*tenantpurge.SweepHold))
	const ageFence = `UPDATE "update-management".purged_tenants
		SET planted_at = clock_timestamp() - (? * interval '1 second') WHERE token = ? AND epoch = ?`
	require.NoError(t, db.Exec(ageFence, int64(cj.IssuerDownloadWindow/time.Second), tenant, epoch).Error)
	require.ErrorAs(t, sweep(), new(*tenantpurge.SweepHold), "the clock allowance also has to elapse")
	require.NoError(t, db.Exec(ageFence, int64(cj.IssuerDownloadDrainWindow/time.Second), tenant, epoch).Error)
	require.NoError(t, sweep())
	count, err = f.OpenCount()
	require.NoError(t, err)
	require.Zero(t, count)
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
			f.API.Blobs = pausedBlob{Store: f.API.Blobs, resume: resume}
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

func plantDownloadPurge(t *testing.T, db *gorm.DB, tenant string) (func() error, time.Time) {
	t.Helper()
	ctx := core.WithSystemContext(t.Context())
	plan, err := tenantpurge.Classify(ctx, db)
	require.NoError(t, err)
	plan.WitnessDownloadFence = true
	// A years-old lifecycle epoch cannot shorten the window.
	epoch := time.Now().UTC().AddDate(-2, 0, 0).Truncate(time.Microsecond)
	_, err = tenantpurge.PlantFence(ctx, db, plan, tenant, epoch, epoch, nil)
	require.NoError(t, err)
	return func() error {
		_, err := tenantpurge.Sweep(ctx, db, plan, tenant, epoch, nil)
		return err
	}, epoch
}

func TestClaimsV20OTAPausedDownloadHoldsPurgePostgres(t *testing.T) {
	f := model.NewDownloadIssuerFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	resume := make(chan struct{})
	f.API.Blobs = pausedBlob{Store: f.API.Blobs, resume: resume}
	mux := http.NewServeMux()
	download.Register(mux, f.API, 2, nil)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(flushingHeaders{w, &deadlines{}}, r)
	}))
	defer server.Close()
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+f.URL.RequestURI(), nil)
	require.NoError(t, err)
	res, err := server.Client().Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	require.Equal(t, http.StatusOK, res.StatusCode)

	sweep, _ := plantDownloadPurge(t, f.API.RDB.Database, f.Tenant)
	require.ErrorAs(t, sweep(), new(*tenantpurge.SweepHold))
	count, err := f.OpenCount()
	require.NoError(t, err)
	require.EqualValues(t, 1, count)

	close(resume)
	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	require.Equal(t, "firmware two", string(body))
	require.Eventually(t, func() bool {
		count, err := f.OpenCount()
		return err == nil && count == 0
	}, 2*time.Second, 20*time.Millisecond, "finish can settle its exact ticket behind the erasure fence")
	require.NoError(t, sweep())
}

// Only a download holds a purge: any other uncertain ticket is an ordinary row of the sweep.
func TestClaimsV20OTAOtherTicketDoesNotHoldPurgePostgres(t *testing.T) {
	f := model.NewDownloadIssuerFixture(t)
	require.NoError(t, f.OtherTicket())
	sweep, _ := plantDownloadPurge(t, f.API.RDB.Database, f.Tenant)
	require.NoError(t, sweep())
}
