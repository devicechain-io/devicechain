// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

// proxyChildEnv marks the re-executed test binary that runs the client with a proxy in
// its environment. net/http reads the proxy environment ONCE per process and caches it,
// so setting HTTP_PROXY with t.Setenv after any other test has used the default
// transport would test nothing; a fresh process reads it on first use.
const proxyChildEnv = "DC_MCP_PROXY_CHILD_TARGET"

// The caller's bearer token never reaches a proxy named in the environment.
func TestGraphQLClient_IgnoresEnvironmentProxy(t *testing.T) {
	if target := os.Getenv(proxyChildEnv); target != "" {
		c := NewGraphQLClient()
		c.baseURL = func(string) string { return target }
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		// The target does not resolve, so a client that ignores the proxy fails here;
		// only a client that used the proxy could succeed.
		if err := c.Query(ctx, document{area: "device-management", text: "query { ping }"}, "proxy-canary-token", nil, nil); err == nil {
			t.Fatal("query to an unresolvable in-cluster name succeeded, so it was routed somewhere else")
		}
		return
	}

	var mu sync.Mutex
	var seen []string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.String()+" auth="+r.Header.Get("Authorization"))
		mu.Unlock()
		_, _ = w.Write([]byte(`{"data":{}}`))
	}))
	defer proxy.Close()

	cmd := exec.Command(os.Args[0], "-test.run=^TestGraphQLClient_IgnoresEnvironmentProxy$", "-test.count=1")
	// A non-loopback name: net/http never proxies localhost, so a loopback target
	// would pass whatever transport the client used.
	cmd.Env = append(os.Environ(),
		proxyChildEnv+"=http://device-management.invalid:8080/graphql",
		"HTTP_PROXY="+proxy.URL, "http_proxy="+proxy.URL,
		"HTTPS_PROXY="+proxy.URL, "https_proxy="+proxy.URL,
		"NO_PROXY=", "no_proxy=",
	)
	out, err := cmd.CombinedOutput()

	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 0 {
		t.Fatalf("the environment proxy received %d request(s): %v", len(seen), seen)
	}
	if err != nil {
		t.Fatalf("child: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "PASS") {
		t.Fatalf("child did not run the test:\n%s", out)
	}
}

// A redirect is reported as the non-2xx status it is, never followed with the token.
func TestGraphQLClient_DoesNotFollowRedirect(t *testing.T) {
	var mu sync.Mutex
	var followedAuth []string
	mux := http.NewServeMux()
	mux.HandleFunc("/graphql", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/elsewhere", http.StatusFound)
	})
	mux.HandleFunc("/elsewhere", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		followedAuth = append(followedAuth, r.Header.Get("Authorization"))
		mu.Unlock()
		_, _ = w.Write([]byte(`{"data":{}}`))
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()

	err := testClient(ts.URL+"/graphql").Query(context.Background(),
		document{area: "device-management", text: "query { ping }"}, "the-token", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "HTTP 302") {
		t.Fatalf("Query error = %v, want the 302 reported as a failed status", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(followedAuth) != 0 {
		t.Fatalf("the redirect was followed %d time(s), carrying %v", len(followedAuth), followedAuth)
	}
}
