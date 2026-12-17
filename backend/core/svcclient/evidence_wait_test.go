// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package svcclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
)

// The evidence-wait mark crosses the wire as a header, only when the caller asked for it.
func TestQuerySendsTheEvidenceWaitHeaderOnlyWhenAsked(t *testing.T) {
	var mints int32
	mint := mintServer(t, "shh", &mints)
	defer mint.Close()
	var seen atomic.Value
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Store(r.Header.Get(core.EvidenceWaitHeader))
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{}})
	}))
	defer target.Close()
	c := clientFor(mint, "shh")
	for _, tc := range []struct {
		name string
		ctx  context.Context
		want string
	}{
		{"unmarked", context.Background(), ""},
		{"marked", core.WithEvidenceWait(context.Background()), core.EvidenceWaitEnqueue},
	} {
		var out struct{}
		if err := c.Query(tc.ctx, target.URL, "tenant-a", "query{x}", nil, &out); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := seen.Load(); got != tc.want {
			t.Fatalf("%s: header %q, want %q", tc.name, got, tc.want)
		}
	}
}
