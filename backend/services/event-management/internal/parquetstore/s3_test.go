// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package parquetstore

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/egress"
)

const key = "export/day=1/part"

func local(t *testing.T, serve http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewUnstartedServer(serve)
	srv.EnableHTTP2 = true
	srv.TLS = &tls.Config{NextProtos: []string{"h2", "http/1.1"}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	g := egress.NewGuard([]netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")})
	c, err := New(g, srv.URL, "us-east-1", "bucket", "export/", "explicit", "secret")
	require.NoError(t, err)
	if c.tr.TLSClientConfig == nil {
		c.tr.TLSClientConfig = &tls.Config{}
	}
	c.tr.TLSClientConfig.RootCAs = srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	t.Cleanup(c.tr.CloseIdleConnections)
	return c
}

func TestStoreHTTP1Only(t *testing.T) {
	c := local(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Proto != "HTTP/1.1" || r.TLS.NegotiatedProtocol != "http/1.1" {
			t.Errorf("received %s with ALPN %q", r.Proto, r.TLS.NegotiatedProtocol)
		}
	})
	_, err := c.PutNew(t.Context(), key, nil, sha256.Sum256(nil))
	require.NoError(t, err)
}

func TestConditionalPut(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "ambient")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "ambient-secret")
	t.Setenv("AWS_ENDPOINT_URL_S3", "https://ignored.invalid")
	data := []byte("part")
	sum := sha256.Sum256(data)
	var calls atomic.Int32
	c := local(t, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != string(data) || r.Method != "PUT" || r.URL.Path != "/bucket/"+key ||
			r.Header.Get("If-None-Match") != "*" || r.Header.Get("X-Amz-Checksum-Sha256") != base64.StdEncoding.EncodeToString(sum[:]) {
			t.Error("wrong conditional upload")
		}
		if calls.Add(1) > 1 {
			w.WriteHeader(412)
		}
	})
	out, err := c.PutNew(t.Context(), key, data, sum)
	require.NoError(t, err)
	require.Equal(t, Stored, out)
	out, err = c.PutNew(t.Context(), key, data, sum)
	require.ErrorIs(t, err, ErrExists)
	require.Equal(t, Exists, out)
}

func TestNoRedirect(t *testing.T) {
	var hits atomic.Int32
	c := local(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
	})
	_, err := c.Get(t.Context(), key, 8)
	require.Error(t, err)
	require.Equal(t, int32(1), hits.Load())
}

func TestOnePutAttempt(t *testing.T) {
	var hits atomic.Int32
	c := local(t, func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			w.WriteHeader(503)
		}
	})
	_, err := c.PutNew(t.Context(), key, nil, sha256.Sum256(nil))
	require.Equal(t, int32(1), hits.Load())
	require.ErrorIs(t, err, ErrThrottled)
}

func TestLostPutReply(t *testing.T) {
	var received atomic.Bool
	c := local(t, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		received.Store(err == nil && string(body) == "part")
		panic(http.ErrAbortHandler)
	})
	data := []byte("part")
	out, err := c.PutNew(t.Context(), key, data, sha256.Sum256(data))
	require.True(t, received.Load())
	require.Equal(t, Uncertain, out)
	require.ErrorIs(t, err, ErrUnreachable)
}

func TestOutsidePrefix(t *testing.T) {
	c := local(t, func(http.ResponseWriter, *http.Request) { t.Error("sent out-of-scope key") })
	for _, k := range []string{"export2/part", "export/../part", "export/%2e%2e/part", ""} {
		_, err := c.PutNew(t.Context(), k, nil, sha256.Sum256(nil))
		require.Error(t, err)
		_, err = c.Get(t.Context(), k, 8)
		require.Error(t, err)
		_, _, err = c.List(t.Context(), k, "", 1)
		require.Error(t, err)
	}
}

func TestBoundedGet(t *testing.T) {
	c := local(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/bucket/export/missing":
			http.Error(w, "<Error><Code>NoSuchKey</Code><Message>secret</Message></Error>", 404)
		case "/bucket/export/nobucket":
			http.Error(w, "<Error><Code>NoSuchBucket</Code><Message>secret</Message></Error>", 404)
		case "/bucket/export/nowhere":
			http.Error(w, "secret", 404)
		case "/bucket/export/denied":
			http.Error(w, "secret", 403)
		case "/bucket/export/chunked":
			w.(http.Flusher).Flush()
		}
		io.WriteString(w, "data")
	})
	b, err := c.Get(t.Context(), key, 4)
	require.NoError(t, err)
	require.Equal(t, "data", string(b))
	for k, want := range map[string]error{"missing": ErrNotFound, "nobucket": ErrOther, "nowhere": ErrOther, "denied": ErrAccess, "chunked": ErrTooLarge, "big": ErrTooLarge} {
		b, err = c.Get(t.Context(), "export/"+k, 3)
		require.Equal(t, want, err)
		require.Nil(t, b)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = c.Get(ctx, key, 4)
	require.Equal(t, ErrUnreachable, err)
}

func TestListPage(t *testing.T) {
	c := local(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("max-keys") != "1" || q.Get("prefix") != "export/day" {
			t.Error("wrong page")
		}
		if q.Get("continuation-token") == "next" {
			io.WriteString(w, "<ListBucketResult><Contents><Key>export/other</Key></Contents><IsTruncated>false</IsTruncated></ListBucketResult>")
			return
		}
		io.WriteString(w, "<ListBucketResult><Contents><Key>"+key+"</Key></Contents>"+
			"<IsTruncated>true</IsTruncated><NextContinuationToken>next</NextContinuationToken></ListBucketResult>")
	})
	keys, token, err := c.List(t.Context(), "export/day", "", 1)
	require.NoError(t, err)
	require.Equal(t, []string{key}, keys)
	require.Equal(t, "next", token)
	keys, _, err = c.List(t.Context(), "export/day", token, 1)
	require.Error(t, err)
	require.Empty(t, keys)
}

func TestBlockedDestination(t *testing.T) {
	c, err := New(egress.NewGuard(nil), "https://127.0.0.1", "region", "bucket", "export/", "explicit", "secret")
	require.NoError(t, err)
	_, err = c.Get(t.Context(), key, 8)
	require.Equal(t, ErrBlocked, err)
}

func TestFixedDestination(t *testing.T) {
	for _, endpoint := range []string{"", "http://host", "https://user@host", "https://host/path", "https://host?q"} {
		_, err := New(egress.NewGuard(nil), endpoint, "region", "bucket", "export/", "explicit", "secret")
		require.Equal(t, ErrOther, err)
	}
}
