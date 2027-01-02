// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package parquetstore

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func probeStore(t *testing.T, mode string, calls *atomic.Int32) *Client {
	t.Helper()
	var mu sync.Mutex
	var object []byte
	var objectKey string
	var collided bool
	return local(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		calls.Add(1)
		switch r.Method {
		case "PUT":
			if mode == "denied" {
				http.Error(w, "private", 403)
				return
			}
			if object != nil {
				collided = true
				if r.URL.Path != "/bucket/"+objectKey {
					t.Error("different collision key")
				}
				if mode != "overwrite" {
					if mode == "silent overwrite" {
						object, _ = io.ReadAll(r.Body)
					}
					w.WriteHeader(412)
					return
				}
			}
			objectKey = strings.TrimPrefix(r.URL.Path, "/bucket/")
			object, _ = io.ReadAll(r.Body)
		case "GET":
			if r.URL.Query().Get("list-type") == "" {
				if mode == "delayed" && !collided {
					w.WriteHeader(404)
					return
				}
				w.Write(object)
				return
			}
			io.WriteString(w, "<ListBucketResult><IsTruncated>false</IsTruncated>")
			if mode != "missing" {
				io.WriteString(w, "<Contents><Key>"+objectKey+"</Key></Contents>")
			}
			io.WriteString(w, "</ListBucketResult>")
		default:
			t.Error("unexpected method")
		}
	})
}

func TestProbe(t *testing.T) {
	for _, tc := range []struct {
		mode string
		want ProbeResult
	}{
		{"conditional", ProbeOK},
		{"overwrite", ProbeOverwrite},
		{"silent overwrite", ProbeMismatch},
		{"missing", ProbeMissing},
		{"denied", ProbeFailed},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			c := probeStore(t, tc.mode, new(atomic.Int32))
			require.Equal(t, tc.want, Probe(c, "export/", func(_, _ int64, send func(context.Context) error) error {
				return send(t.Context())
			}))
		})
	}
}

func TestProbeImmediateVisibility(t *testing.T) {
	var calls atomic.Int32
	c := probeStore(t, "delayed", &calls)
	got := Probe(c, "export/", func(_, _ int64, send func(context.Context) error) error {
		return send(t.Context())
	})
	require.Equal(t, ProbeFailed, got)
	require.EqualValues(t, 2, calls.Load(), "must stop before the collision")
}

func TestProbeRefusal(t *testing.T) {
	require.Equal(t, ProbeFailed, Probe(nil, "export/", nil))
	for refuse := 1; refuse <= 5; refuse++ {
		var calls atomic.Int32
		c := probeStore(t, "conditional", &calls)
		admissions := 0
		got := Probe(c, "export/", func(_, _ int64, send func(context.Context) error) error {
			admissions++
			if admissions == refuse {
				return errors.New("generation changed")
			}
			return send(t.Context())
		})
		require.Equal(t, ProbeFailed, got, "refusal %d", refuse)
		require.Equal(t, refuse, admissions)
		require.EqualValues(t, refuse-1, calls.Load(), "sent after refusal %d", refuse)
	}
}

func TestProbePerRequestAdmission(t *testing.T) {
	var calls atomic.Int32
	c := probeStore(t, "conditional", &calls)
	var bounds [][2]int64
	got := Probe(c, "export/", func(sendBytes, receiveBytes int64, send func(context.Context) error) error {
		before := calls.Load()
		bounds = append(bounds, [2]int64{sendBytes, receiveBytes})
		err := send(t.Context())
		require.Equal(t, before+1, calls.Load(), "each admission covers exactly one request")
		return err
	})
	require.Equal(t, ProbeOK, got)
	require.Equal(t, [][2]int64{{5, 0}, {0, 5}, {5, 0}, {0, 5}, {0, MaxBytes}}, bounds)
}
