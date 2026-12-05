// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package readingquota

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPublisherLoadsMountedIdentityAndFundsOnlyItsSource(t *testing.T) {
	const endpointEnv = "DC_READING_QUOTA_ENDPOINT"
	const capabilitiesEnv = "DC_READING_QUOTA_CAPABILITIES_DIR"
	t.Setenv(endpointEnv, "")
	t.Setenv(capabilitiesEnv, "")
	publisher, err := LoadPublisher("dc")
	require.NoError(t, err)
	require.Nil(t, publisher)

	dir := t.TempDir()
	t.Setenv(capabilitiesEnv, dir)
	_, err = LoadPublisher("dc")
	require.Error(t, err)
	identity, sources := quotaTestIdentity(t, "devicechain-reading-quota://dc/acme/capture")
	var probes atomic.Int32
	authority := &testAuthority{probe: func(context.Context) error {
		probes.Add(1)
		return nil
	}}
	server, _ := quotaTestServer(t, Handler("dc", authority, 1), sources)
	t.Setenv(endpointEnv, server.URL)
	put := func(name, kind string, data []byte) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: data}), 0600))
	}
	put("server-ca.crt", "CERTIFICATE", server.Certificate().Raw)
	_, err = LoadPublisher("dc")
	require.Error(t, err)
	key, err := x509.MarshalPKCS8PrivateKey(identity.PrivateKey)
	require.NoError(t, err)
	put("unrelated-filename.crt", "CERTIFICATE", identity.Certificate[0])
	put("unrelated-filename.key", "PRIVATE KEY", key)
	_, err = LoadPublisher("other")
	require.ErrorIs(t, err, ErrPermission)
	publisher, err = LoadPublisher("dc")
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	done := make(chan struct{})
	go func() {
		defer close(done)
		publisher.Run(ctx)
	}()
	require.False(t, publisher.Spend("other", "capture", 1))
	require.False(t, publisher.Spend("acme", "other", 1))
	require.True(t, publisher.Spend("acme", "capture", 1), "the cold publish can wait briefly for the grant")
	require.False(t, publisher.Spend("other", "capture", 1))
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("publisher did not settle its lease")
	}
	authority.mu.Lock()
	defer authority.mu.Unlock()
	require.EqualValues(t, 1, probes.Load())
	require.Len(t, authority.requests, 1)
	require.Equal(t, "acme", authority.issued.Tenant)
	require.Equal(t, "capture", authority.issued.Scope)
	require.EqualValues(t, 2, authority.closed.Generation)
	require.EqualValues(t, 1, authority.closed.Spent)
}

type quotaRoundTrip func(*http.Request) (*http.Response, error)

func (f quotaRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func publisherWithControl(t *testing.T, control quotaRoundTrip) *Publisher {
	t.Helper()
	client := &Client{
		endpoint:    "https://quota",
		source:      Source{Tenant: "acme", Scope: "capture"},
		incarnation: newIncarnation(),
		expires:     time.Now().Add(time.Hour),
		http:        &http.Client{Transport: control},
		admitted:    make(chan struct{}, 1),
		active:      make(chan struct{}, 1),
	}
	return &Publisher{
		sources: map[sourceKey]*publisherCredit{{"acme", "capture"}: newPublisherCredit(client)},
		active:  make(chan struct{}, 1),
	}
}

func startTestPublisher(t *testing.T, p *Publisher) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.Run(ctx)
	}()
	return func() {
		cancel()
		<-done
	}
}

func TestPublisherHasNoRefusalsAcrossLeaseTurnovers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var issues atomic.Int32
		p := publisherWithControl(t, func(r *http.Request) (*http.Response, error) {
			if r.URL.Path != "/issue" {
				return fakeQuotaPolicy(r, MaxGrant), nil
			}
			var req Issue
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				return nil, err
			}
			delay := 20 * time.Millisecond
			if issues.Add(1) > 1 {
				delay = 300 * time.Millisecond
			}
			timer := time.NewTimer(delay)
			defer timer.Stop()
			select {
			case <-r.Context().Done():
				return nil, r.Context().Err()
			case <-timer.C:
			}
			grant, _ := json.Marshal(Grant{ID: "grant", RequestID: req.RequestID, Generation: 2, Tokens: req.Tokens, Burst: MaxGrant, Open: true})
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(grant)))}, nil
		})
		defer startTestPublisher(t, p)()
		for i := range 360 {
			require.True(t, p.Spend("acme", "capture", 1), "refused at sample %d with ample authority credit", i)
			time.Sleep(100 * time.Millisecond)
		}
		require.GreaterOrEqual(t, issues.Load(), int32(7))
	})
}

func TestPublisherBacksOffControlAfterRefusal(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusConflict, http.StatusForbidden, http.StatusBadGateway} {
		synctest.Test(t, func(t *testing.T) {
			var issues atomic.Int32
			p := publisherWithControl(t, func(r *http.Request) (*http.Response, error) {
				if r.URL.Path != "/issue" {
					return fakeQuotaPolicy(r, MaxGrant), nil
				}
				issues.Add(1)
				return &http.Response{StatusCode: status}, nil
			})
			defer startTestPublisher(t, p)()
			var requests sync.WaitGroup
			for range 18 {
				requests.Go(func() { p.Spend("acme", "capture", 1) })
				time.Sleep(5 * time.Millisecond)
			}
			require.LessOrEqual(t, issues.Load(), int32(2), "control calls spun after status %d", status)
			requests.Wait()
		})
	}
}

func fakeQuotaPolicy(r *http.Request, burst int) *http.Response {
	if r.URL.Path != "/probe" {
		return &http.Response{StatusCode: http.StatusNoContent}
	}
	body, _ := json.Marshal(Policy{Generation: 2, Burst: burst})
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(body)))}
}

func TestPublisherRejectsOversizeWithoutRequestingAGrant(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var issues atomic.Int32
		p := publisherWithControl(t, func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/issue" {
				issues.Add(1)
			}
			return fakeQuotaPolicy(r, 5), nil
		})
		defer startTestPublisher(t, p)()
		require.ErrorIs(t, p.Debit("acme", "capture", 6), ErrOversize)
		require.Zero(t, issues.Load())
	})
}
