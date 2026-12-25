// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	restfake "k8s.io/client-go/rest/fake"
	k8stesting "k8s.io/client-go/testing"
)

const readinessLimit = 8 << 20

func TestReadinessMetricsReadIsBounded(t *testing.T) {
	// Even probing for EOF after the extra byte would keep reading a slow stream.
	limit := readinessLimit + 1
	r := strings.NewReader(strings.Repeat("x", limit))
	raw, err := readMetricsLimited(io.MultiReader(r, iotest.ErrReader(errors.New("read past limit"))))
	if !errors.Is(err, errMetricsTooLarge) || raw != nil || r.Len() != 0 {
		t.Errorf("oversize: read %d, returned %d bytes, error %v", limit-r.Len(), len(raw), err)
	}
	broken := errors.New("stream interrupted")
	raw, err = readMetricsLimited(io.MultiReader(strings.NewReader(positiveBody), iotest.ErrReader(broken)))
	if !errors.Is(err, broken) || raw != nil {
		t.Errorf("interrupted stream returned %q, %v", raw, err)
	}
}

type readinessBody struct {
	io.Reader
	closed bool
}

func (b *readinessBody) Close() error {
	b.closed = true
	return nil
}

func TestReadinessMetricsProxy(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   io.Reader
	}{
		{"positive", http.StatusOK, strings.NewReader(positiveBody)},
		{"denied", http.StatusForbidden, strings.NewReader(positiveBody)},
		{"oversize", http.StatusOK, strings.NewReader(positiveBody + "#" + strings.Repeat("x", readinessLimit) + "\n")},
		{"interrupted", http.StatusOK, io.MultiReader(strings.NewReader(positiveBody), iotest.ErrReader(io.ErrUnexpectedEOF))},
		{"cancel", http.StatusOK, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				body := &readinessBody{Reader: tc.body}
				calls := 0
				pods := "/api/v1/namespaces/" + InstanceNamespace("i") + "/pods"
				httpClient := restfake.CreateHTTPClient(func(req *http.Request) (*http.Response, error) {
					if req.URL.Path == pods {
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": {"application/json"}},
							Body:       io.NopCloser(strings.NewReader(`{"kind":"PodList","apiVersion":"v1","items":[{"metadata":{"name":"um-7"},"status":{"phase":"Running"}}]}`)),
						}, nil
					}
					calls++
					if req.Method != http.MethodGet || req.URL.RequestURI() != pods+"/http:um-7:8083/proxy/metrics" {
						t.Errorf("unexpected metrics request: %s %s", req.Method, req.URL)
					}
					if tc.name == "cancel" {
						cancel()
						select {
						case <-req.Context().Done():
							return nil, req.Context().Err()
						case <-time.After(time.Second):
							t.Error("proxy did not observe caller cancellation")
							return nil, context.DeadlineExceeded
						}
					}
					return &http.Response{StatusCode: tc.status, Body: body, Header: make(http.Header)}, nil
				})
				client, err := kubernetes.NewForConfigAndClient(&rest.Config{Host: "https://cluster.test"}, httpClient)
				if err != nil {
					t.Fatal(err)
				}
				start := time.Now()
				hit, complete := unscopedClientCredentials(ctx, client, "i")
				want := tc.name == "positive"
				if calls != 1 || hit != want || complete != want || (tc.body != nil && !body.closed) || time.Since(start) != 0 {
					t.Errorf("requests=%d result=(%v,%v) closed=%v elapsed=%v", calls, hit, complete, body.closed, time.Since(start))
				}
			})
		})
	}
}

func TestReadinessScansAllSeries(t *testing.T) {
	old := userManagementMetrics
	t.Cleanup(func() { userManagementMetrics = old })
	const (
		hit      = oauthCounter + `{verdict="would_reject",client="b"} 1` + "\n"
		rejected = oauthCounter + `{verdict="rejected"} 2` + "\n"
		broken   = "broken{\n"
	)
	for _, tc := range []struct {
		body              string
		positive, checked bool
	}{
		{zeroBody + rejected + hit, true, true},
		{hit + rejected + zeroBody, true, true},
		{zeroBody + rejected + hit + broken, true, false},
		{hit + rejected + zeroBody + broken, true, false},
		{oauthCounter + `{other="would_reject"} 1` + "\n", false, true},
		{oauthCounter + `{other="would_reject",verdict="rejected"} 1` + "\n", false, true},
		{zeroBody + broken, false, false},
		{rejected + broken, false, false},
		{"up 1\n" + broken, false, false},
	} {
		got, ok := unscopedSample([]byte(tc.body))
		if got != tc.positive || ok != tc.checked {
			t.Errorf("%q: got (%v,%v), want (%v,%v)", tc.body, got, ok, tc.positive, tc.checked)
		}
		if !tc.positive && !tc.checked {
			userManagementMetrics = func(context.Context, kubernetes.Interface, string, string) ([]byte, error) {
				return []byte(tc.body), nil
			}
			checkReadinessWarnings(t, readinessPrefix+incompleteWarning+"\n", readinessPod("a"))
		}
	}
}

func TestReadinessAllReplicas(t *testing.T) {
	old := userManagementMetrics
	t.Cleanup(func() { userManagementMetrics = old })
	pods := []runtime.Object{readinessPod("a"), readinessPod("b"), readinessPod("c"), readinessPod("d"), readinessPod("e"), readinessPod("f")}
	for _, pair := range [][2]string{{"e", "f"}, {"f", "e"}, {"a", "d"}, {"c", "b"}} {
		var mu sync.Mutex
		calls := map[string]int{}
		userManagementMetrics = func(_ context.Context, _ kubernetes.Interface, _, pod string) ([]byte, error) {
			mu.Lock()
			calls[pod]++
			mu.Unlock()
			switch pod {
			case pair[0]:
				return []byte(positiveBody), nil
			case pair[1]:
				return nil, errors.New("proxy denied")
			default:
				return []byte(zeroBody), nil
			}
		}
		checkReadinessWarnings(t, readinessPrefix+oauthWarning+"\n"+readinessPrefix+incompleteWarning+"\n", pods...)
		if !reflect.DeepEqual(calls, map[string]int{"a": 1, "b": 1, "c": 1, "d": 1, "e": 1, "f": 1}) {
			t.Errorf("hit/failure %v: scrapes = %v", pair, calls)
		}
	}
}

func TestReadinessSharedDeadline(t *testing.T) {
	old := userManagementMetrics
	t.Cleanup(func() { userManagementMetrics = old })
	for _, tc := range []struct {
		name             string
		discovery, limit time.Duration
	}{
		{"queued", 0, 5 * time.Second},
		{"slow discovery", 3 * time.Second, 5 * time.Second},
		{"short parent", 0, time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				typed := bridgeTestTyped(testClaimNS, readinessPod("a"), readinessPod("b"), readinessPod("c"),
					readinessPod("d"), readinessPod("e"), readinessPod("f"))
				typed.PrependReactor("list", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
					time.Sleep(tc.discovery)
					return false, nil, nil
				})
				var mu sync.Mutex
				var active, peak int
				userManagementMetrics = func(ctx context.Context, _ kubernetes.Interface, _, _ string) ([]byte, error) {
					mu.Lock()
					active++
					peak = max(peak, active)
					mu.Unlock()
					select {
					case <-ctx.Done():
					case <-time.After(10 * time.Second):
						t.Error("scrape has no deadline")
					}
					mu.Lock()
					active--
					mu.Unlock()
					// Every started scrape succeeded. Only queued work is incomplete.
					return []byte(zeroBody), nil
				}
				parent := 20 * time.Second
				if tc.name == "short parent" {
					parent = tc.limit
				}
				ctx, cancel := context.WithTimeout(t.Context(), parent)
				defer cancel()
				start := time.Now()
				hit, complete := unscopedClientCredentials(ctx, typed, "i")
				if hit || complete || peak != 4 || time.Since(start) != tc.limit {
					t.Errorf("result=(%v,%v) peak=%d elapsed=%v, want (false,false), 4, %v", hit, complete, peak, time.Since(start), tc.limit)
				}
			})
		})
	}
}
