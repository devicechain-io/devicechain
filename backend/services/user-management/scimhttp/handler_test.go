// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package scimhttp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/sourcelimit"
	"github.com/devicechain-io/dc-user-management/scim"
	"github.com/stretchr/testify/require"
)

const (
	base   = "https://public.example/api/user-management"
	root   = "/scim/v2/7"
	bearer = "Bearer 7.test"
	media  = "application/scim+json"
)

type directory struct{ calls int }

func (d *directory) Authenticate(ctx context.Context, raw string) (uint, error) {
	d.calls++
	if raw == "7.test" {
		return 7, nil
	}
	if raw == "7.other" {
		return 8, nil
	}
	if raw == "7.down" {
		return 0, fmt.Errorf("private: %w", new(net.OpError))
	}
	return 0, fmt.Errorf("private: %w", ErrDenied)
}

func request(method, path, body string) *http.Request {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", bearer)
	r.Header.Set("Content-Type", media)
	return r
}

func serve(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func hidden(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	require.Equal(t, 404, w.Code)
	require.Empty(t, w.Body.String())
	require.Equal(t, http.Header{"Cache-Control": {"no-store"}}, w.Header())
}

func TestConcealedAdmission(t *testing.T) {
	d := new(directory)
	h := New(d, base, nil)
	for _, header := range []string{"", "Basic 7.test", "Bearer 8.test", bearer + ", " + bearer, bearer + " another", "Bearer 7."} {
		r := request("POST", root+"/Users", "secret")
		r.Header.Set("Authorization", header)
		hidden(t, serve(h, r))
	}
	r := request("POST", root+"/Users", "secret")
	r.Header.Add("Authorization", bearer)
	hidden(t, serve(h, r))
	for _, path := range []string{"/scim/v2", "/scim/v2/0", "/scim/v2/+7", "/scim/v2/07", "/scim/v2/%37", root + "//", root + "/Users//", root + "/Users/a%2fb", root + "/Groups/.."} {
		hidden(t, serve(h, request("OPTIONS", path, "")))
	}
	require.Zero(t, d.calls)
	hidden(t, serve(New(nil, base, nil), request("GET", root, "")))
	for _, token := range []string{"Bearer 7.bad", "Bearer 7.other"} {
		r := request("OPTIONS", root+"/Schemas", "")
		r.Header.Set("Authorization", token)
		hidden(t, serve(h, r))
	}
	require.Equal(t, 2, d.calls)
}

func TestAdmissionBeforeBody(t *testing.T) {
	r := request("POST", root+"/Users", "secret")
	r.Header.Set("Authorization", "Bearer 7.bad")
	r.Header.Set("Expect", "100-continue")
	body := bytes.NewBufferString("secret")
	r.Body = io.NopCloser(body)
	hidden(t, serve(New(new(directory), base, nil), r))
	require.Equal(t, "secret", body.String())
}

func TestUnknownPathConcealed(t *testing.T) {
	d := new(directory)
	h := New(d, base, nil)
	for _, path := range []string{"/Bogus", "/Users/a/b", "/ServiceProviderConfig/x"} {
		hidden(t, serve(h, request("OPTIONS", root+path, "")))
	}
	require.Zero(t, d.calls)
}

func fixedClock() time.Time { return time.Unix(1, 0) }

func TestLimitsBeforeAdmission(t *testing.T) {
	d := new(directory)
	h := newHandler(d, base, nil, sourcelimit.WithClock(fixedClock))
	for i := 0; i <= 200; i++ {
		r := request("GET", root+"/Schemas", "")
		r.RemoteAddr = fmt.Sprintf("192.0.2.%d:%d", i/40+1, i)
		r.Header.Set("X-Forwarded-For", strconv.Itoa(i))
		if i == 40 {
			r.RemoteAddr = "192.0.2.1:100"
			hidden(t, serve(h, r))
			require.Equal(t, 40, d.calls)
			r.RemoteAddr = "192.0.2.2:100"
		}
		if i == 200 {
			hidden(t, serve(h, r))
		} else {
			serve(h, r)
		}
	}
	require.Equal(t, 200, d.calls)
}

func TestDirectoryLimits(t *testing.T) {
	h := newHandler(new(directory), base, nil, sourcelimit.WithClock(fixedClock))
	for method, burst := range map[string]int{"GET": 60, "POST": 20} {
		for i := 0; i <= burst; i++ {
			r := request(method, root+"/Users", `{"userName":"u","externalId":"x"}`)
			r.RemoteAddr = fmt.Sprintf("192.0.2.%d:12", i)
			w := serve(h, r)
			if i == burst {
				require.Equal(t, 429, w.Code)
				require.Equal(t, "1", w.Header().Get("Retry-After"))
			} else {
				require.Equal(t, 501, w.Code)
			}
		}
	}
}

func TestDiscovery(t *testing.T) {
	h := New(new(directory), base+"/", nil)
	const urn = "urn:ietf:params:scim:schemas:core:2.0:"
	for _, path := range []string{"/ServiceProviderConfig", "/ResourceTypes", "/schemas", "/Schemas", "/ResourceTypes/Group", "/ResourceTypes/User", "/schemas/" + urn + "User", "/Schemas/" + urn + "Group"} {
		w := serve(h, request("GET", root+path+"/", ""))
		require.Equal(t, 200, w.Code, path)
		require.NotEmpty(t, w.Header().Get("ETag"))
		require.Equal(t, media, w.Header().Get("Content-Type"))
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		require.Contains(t, w.Body.String(), `"schemas"`)
		if path == "/Schemas" || path == "/schemas" || path == "/ResourceTypes" {
			require.Contains(t, w.Body.String(), `"totalResults":2`)
		} else if strings.Contains(path, "Group") {
			require.Contains(t, w.Body.String(), `"name":"Group"`)
		}
	}
}

func TestPublicLocation(t *testing.T) {
	r := request("GET", root+"/ResourceTypes/User?filter=secret", "")
	r.Host = "attacker.example"
	r.Header.Set("X-Forwarded-Host", r.Host)
	w := serve(New(new(directory), base, nil), r)
	require.Equal(t, base+root+"/ResourceTypes/User", w.Header().Get("Location"))
	require.Contains(t, w.Body.String(), w.Header().Get("Location"))
	require.NotContains(t, w.Body.String(), r.Host)
}

func TestRoutes(t *testing.T) {
	h := New(new(directory), base, nil)
	for _, path := range []string{"", "/", "/Me", "/Users", "/Groups/id/"} {
		require.Equal(t, 501, serve(h, request("GET", root+path, "")).Code)
	}
	for _, path := range []string{"/Bulk", "/.search", "/Users/.search", "/Groups/.search"} {
		require.Equal(t, 501, serve(h, request("POST", root+path, "")).Code)
	}
	w := serve(h, request("PATCH", root+"/Users", ""))
	require.Equal(t, 405, w.Code)
	require.Equal(t, "GET, POST", w.Header().Get("Allow"))
	require.Contains(t, w.Body.String(), `"status":"405"`)
	require.Equal(t, 404, serve(h, request("GET", root+"/Schemas/missing", "")).Code)
}

func TestInput(t *testing.T) {
	h := New(new(directory), base, nil)
	for _, tc := range []struct {
		path, typ, encoding, body string
		code                      int
	}{
		{"/Users", "text/plain", "", "{}", 415},
		{"/Users", media, "gzip", "{}", 415},
		{"/Groups", "application/json;charset=latin1", "", "{}", 415},
		{"/Users", media, "", "{", 400},
		{"/Groups", media, "", "{}", 400},
		{"/Groups", "application/json; charset=UTF-8", "", `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:Group"],"displayName":"g"}`, 501},
	} {
		r := request("POST", root+tc.path, tc.body)
		r.Header.Set("Content-Type", tc.typ)
		if tc.encoding != "" {
			r.Header.Set("Content-Encoding", tc.encoding)
		}
		require.Equal(t, tc.code, serve(h, r).Code, tc)
	}
	r := request("DELETE", root+"/Users/id", "")
	r.Header.Set("If-Match", "")
	require.Equal(t, 400, serve(h, r).Code)
}

func TestStreamLimit(t *testing.T) {
	h := New(new(directory), base, nil)
	for path, limit := range map[string]int{"/Users": 65536, "/Groups": 1048576} {
		for _, length := range []int64{-1, int64(limit + 1)} {
			r := request("POST", root+path, "{}"+strings.Repeat(" ", limit))
			r.ContentLength = length
			w := serve(h, r)
			require.Equal(t, 413, w.Code, path)
			require.Contains(t, w.Body.String(), `"status":"413"`)
		}
	}
}

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	logs, old := new(bytes.Buffer), slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return logs
}

// A provider may take "not found" for "the person is gone", so an outage never looks like it.
func TestAnOutageIsNotARefusal(t *testing.T) {
	logs := captureLogs(t)
	r := request("GET", root+"/Users", "")
	r.Header.Set("Authorization", "Bearer 7.down")
	w := serve(New(new(directory), base, nil), r)
	require.Equal(t, 503, w.Code)
	require.Empty(t, w.Body.String())
	require.NotEmpty(t, w.Header().Get("Retry-After"))
	id := w.Header().Get("X-Request-Id")
	require.NotEmpty(t, id)
	require.Contains(t, logs.String(), "request_id="+id)
	require.Contains(t, logs.String(), "*net.OpError")
	require.NotContains(t, logs.String(), "private")
}

func TestInternalErrorPrivacy(t *testing.T) {
	logs := captureLogs(t)
	w := httptest.NewRecorder()
	writeError(w, errors.New("SQL secret@example.test"), false)
	require.Equal(t, 500, w.Code)
	require.JSONEq(t, `{"schemas":["urn:ietf:params:scim:api:messages:2.0:Error"],"status":"500","detail":"Internal server error."}`, w.Body.String())
	require.NotContains(t, logs.String(), "secret")
	require.NotEmpty(t, w.Header().Get("X-Request-Id"))
	require.Contains(t, logs.String(), "request_id="+w.Header().Get("X-Request-Id"))
	require.Contains(t, logs.String(), "*errors.errorString")
}

func TestErrorMapping(t *testing.T) {
	for err, status := range map[error]int{scim.ErrUniqueness: 409, scim.ErrNoTarget: 400, scim.ErrUnavailable: 503, ErrVersion: 409, ErrDenied: 404} {
		w := httptest.NewRecorder()
		writeError(w, fmt.Errorf("private: %w", err), false)
		require.Equal(t, status, w.Code)
		require.NotContains(t, w.Body.String(), "private")
	}
	w := httptest.NewRecorder()
	writeError(w, ErrVersion, true)
	require.Equal(t, 412, w.Code)
}
