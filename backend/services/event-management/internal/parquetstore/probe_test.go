// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package parquetstore

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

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
			var object []byte
			var objectKey string
			c := local(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.Method {
				case "PUT":
					if tc.mode == "denied" {
						http.Error(w, "private", 403)
						return
					}
					if object != nil {
						if r.URL.Path != "/bucket/"+objectKey {
							t.Error("different collision key")
						}
						if tc.mode != "overwrite" {
							if tc.mode == "silent overwrite" {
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
						w.Write(object)
						return
					}
					io.WriteString(w, "<ListBucketResult><IsTruncated>false</IsTruncated>")
					if tc.mode != "missing" {
						io.WriteString(w, "<Contents><Key>"+objectKey+"</Key></Contents>")
					}
					io.WriteString(w, "</ListBucketResult>")
				default:
					t.Error("unexpected method")
				}
			})
			require.Equal(t, tc.want, Probe(t.Context(), c, "export/"))
		})
	}
}
