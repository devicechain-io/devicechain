// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package seamclient_test

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-automation/seamclient"
	"github.com/devicechain-io/dc-automation/seamclient/seamtest"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

const tenant = "acme"

// newClient is the production seam client over a real svcclient client, against the fakes.
func newClient(t *testing.T, dm *seamtest.DeviceManagement) *seamclient.Client {
	t.Helper()
	mint := seamtest.MintServer(t)
	return clientWithMint(t, dm, mint)
}

func clientWithMint(t *testing.T, dm *seamtest.DeviceManagement, mint *httptest.Server) *seamclient.Client {
	t.Helper()
	host, portStr, err := net.SplitHostPort(mint.Listener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(portStr)
	require.NoError(t, err)
	c := svcclient.New(config.UserManagementConfiguration{Hostname: host, Port: uint32(port), InternalPort: uint32(port)},
		seamtest.Secret, "seamclient-test", []string{string(auth.DeviceRead)})
	return seamclient.New(svcclient.Seam{Client: c, URL: dm.URL})
}

func tenantCtx(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(core.WithTenant(context.Background(), tenant), time.Minute)
	t.Cleanup(cancel)
	return ctx
}

var (
	self  = model.Target{GroupToken: "quay-lamps", Version: 3}
	other = model.Target{GroupToken: "pier-lamps", Version: 7}
)

func specDoc(group string, version int64, value string) []byte {
	return fmt.Appendf(nil, `{"target":{"groupToken":%q,"groupVersion":%d},"point":{"configKey":"dim"},`+
		`"value":{"valueType":"LONG","value":%q},"class":"SCHEDULE","ceiling":{"maxDevices":2000},`+
		`"reconcile":{"minIntervalSeconds":60,"maxLinesPerReconcile":500,"maxActuationsPerDevicePerDay":4,"manualDwellSeconds":3600}}`,
		group, version, value)
}

// publishRequest asks to publish self's spec as intent 10, with one live competitor on other.
func publishRequest(t *testing.T) model.Request {
	t.Helper()
	draft := specDoc(self.GroupToken, self.Version, "40")
	s, err := intent.Parse(draft)
	require.NoError(t, err)
	d, err := intent.SpecDigest(s)
	require.NoError(t, err)
	return model.Request{
		Intent:              model.Draft{IntentID: 10, Token: "self", Lifecycle: intent.LifecycleDraft, Spec: draft},
		ExpectedDraftDigest: d,
		Candidates: []model.Candidate{{IntentID: 20, Token: "other", Lifecycle: intent.LifecycleShadow, PublishedVersion: 1,
			PublishedSpec: specDoc(other.GroupToken, other.Version, "41")}},
	}
}

// byField answers each document with its own script.
func byField(digest, intersect seamtest.Reply) seamtest.Responder {
	return func(r seamtest.Request) seamtest.Reply {
		if r.Field() == "configurationKeyStateDigest" {
			return digest
		}
		return intersect
	}
}

func counter(op, result string) float64 {
	return testutil.ToFloat64(seamclientCalls().WithLabelValues(op, result))
}

// seamclientCalls finds the client's counter in the default registry, by name.
func seamclientCalls() *prometheus.CounterVec { return seamclient.CallsForTest() }

// The client sends the registered documents, under the caller's tenant and a minted bearer, and
// reads every field of an answer, null ones as nil.
func TestTheClientSendsTheRegisteredDocumentsAndReadsTheAnswers(t *testing.T) {
	dm := seamtest.NewDeviceManagement(t, byField(seamtest.Accepted(3, 5), seamtest.Intersects(true)))
	c := newClient(t, dm)

	a, err := c.Digest(tenantCtx(t), self, "dim")
	require.NoError(t, err)
	require.Equal(t, model.DigestAnswer{ResolvedVersion: 3, MemberCount: 5, Digest: ptr(fmt.Sprintf("sha256:%064d", 0)),
		Declarations: []model.Declaration{{DeclaredValueType: ptr("LONG"), Count: 5}}}, a)

	i, err := c.Intersect(tenantCtx(t), self, other)
	require.NoError(t, err)
	require.Equal(t, model.IntersectAnswer{Intersects: ptr(true)}, i)

	bounded, err := c.DigestBounded(tenantCtx(t), self, "dim", 25_000)
	require.NoError(t, err)
	require.Equal(t, a, bounded)

	reqs := dm.Requests()
	require.Len(t, reqs, 3)
	docs := seamclient.Documents()
	require.Equal(t, docs[0].Text, reqs[0].Query)
	require.Equal(t, docs[1].Text, reqs[1].Query)
	require.Equal(t, docs[6].Text, reqs[2].Query)
	require.Contains(t, reqs[2].Query, "observationBound: $observationBound")
	require.Equal(t, float64(25_000), reqs[2].Variables["observationBound"])
	for _, r := range reqs {
		require.Equal(t, tenant, r.Tenant)
		require.Equal(t, "Bearer seamtest-seamclient-test", r.Header.Get("Authorization"))
	}
	require.Equal(t, map[string]any{"target": map[string]any{"groupToken": "quay-lamps", "version": float64(3)}, "key": "dim"}, reqs[0].Variables)
	require.Equal(t, map[string]any{
		"a": map[string]any{"groupToken": "quay-lamps", "version": float64(3)},
		"b": map[string]any{"groupToken": "pier-lamps", "version": float64(7)},
	}, reqs[1].Variables)
}

func TestARejectionIsReadAsOne(t *testing.T) {
	dm := seamtest.NewDeviceManagement(t, byField(
		seamtest.Data("configurationKeyStateDigest", `{"rejected":true,"code":"GROUP_NOT_VERSIONED","reason":"static","resolvedVersion":0,"memberCount":0,"digest":null,"declarations":[],"presentCount":0,"oversizeCount":0}`),
		seamtest.Data("groupTargetsIntersect", `{"rejected":true,"code":"GROUP_NOT_FOUND","reason":"gone","intersects":null}`)))
	c := newClient(t, dm)
	a, err := c.Digest(tenantCtx(t), self, "dim")
	require.NoError(t, err)
	require.True(t, a.Rejected)
	require.Equal(t, "GROUP_NOT_VERSIONED", *a.Code)
	require.Nil(t, a.Digest)
	i, err := c.Intersect(tenantCtx(t), self, other)
	require.NoError(t, err)
	require.True(t, i.Rejected)
	require.Nil(t, i.Intersects, "a null intersects stays nil, never false")
}

// The digest of large values is one more document, and an answer that says there are some without
// it is no answer.
func TestTheOversizeDigestIsAskedApart(t *testing.T) {
	const head = `{"rejected":false,"resolvedVersion":3,"memberCount":5,"digest":"sha256:0","declarations":[],"presentCount":2,"oversizeCount":`
	for rest, want := range map[string]string{
		`2,"oversizeDigest":"sha256:1"}`: "sha256:1",
		`0,"oversizeDigest":null}`:       "",
		`2,"oversizeDigest":null}`:       "malformed",
	} {
		dm := seamtest.NewDeviceManagement(t, byField(seamtest.Data("configurationKeyStateDigest", head+rest), seamtest.Intersects(false)))
		got, err := newClient(t, dm).DigestOversize(tenantCtx(t), self, "dim", 700)
		require.Equal(t, seamclient.Documents()[7].Text, dm.Requests()[0].Query)
		require.EqualValues(t, 700, dm.Requests()[0].Variables["observationBound"], "the bound of the first read")
		if want == "malformed" {
			require.Error(t, err, rest)
			continue
		}
		require.NoError(t, err)
		require.Equal(t, "sha256:0", *got.Digest)
		if want == "" {
			require.Nil(t, got.OversizeDigest)
			continue
		}
		require.Equal(t, want, *got.OversizeDigest)
	}
}

// An answer missing what the schema says is never null is no answer: a count read as zero, or
// a rejection read as false, would be a plausible value.
func TestAMissingFieldIsNoAnswer(t *testing.T) {
	cases := map[string]seamtest.Reply{
		"field null":        seamtest.Data("configurationKeyStateDigest", "null"),
		"data null":         {Body: `{"data":null}`},
		"no data":           {Body: `{}`},
		"rejected missing":  seamtest.Data("configurationKeyStateDigest", `{"resolvedVersion":3,"memberCount":5,"declarations":[],"presentCount":0,"oversizeCount":0}`),
		"count missing":     seamtest.Data("configurationKeyStateDigest", `{"rejected":false,"resolvedVersion":3,"declarations":[],"presentCount":0,"oversizeCount":0}`),
		"version missing":   seamtest.Data("configurationKeyStateDigest", `{"rejected":false,"memberCount":5,"declarations":[],"presentCount":0,"oversizeCount":0}`),
		"present missing":   seamtest.Data("configurationKeyStateDigest", `{"rejected":false,"resolvedVersion":3,"memberCount":5,"declarations":[],"oversizeCount":0}`),
		"oversize missing":  seamtest.Data("configurationKeyStateDigest", `{"rejected":false,"resolvedVersion":3,"memberCount":5,"declarations":[],"presentCount":0}`),
		"declarations null": seamtest.Data("configurationKeyStateDigest", `{"rejected":false,"resolvedVersion":3,"memberCount":5,"declarations":null,"presentCount":0,"oversizeCount":0}`),
		"declaration count": seamtest.Data("configurationKeyStateDigest", `{"rejected":false,"resolvedVersion":3,"memberCount":5,"declarations":[{"declaredValueType":"LONG"}],"presentCount":0,"oversizeCount":0}`),
		"wrong type":        seamtest.Data("configurationKeyStateDigest", `{"rejected":"no","resolvedVersion":3,"memberCount":5,"declarations":[],"presentCount":0,"oversizeCount":0}`),
	}
	for name, reply := range cases {
		t.Run(name, func(t *testing.T) {
			dm := seamtest.NewDeviceManagement(t, byField(reply, seamtest.Intersects(false)))
			c := newClient(t, dm)
			before := counter(seamclient.OpDigest, seamclient.ResultMalformed)
			_, err := c.Digest(tenantCtx(t), self, "dim")
			require.Error(t, err)
			require.Equal(t, before+1, counter(seamclient.OpDigest, seamclient.ResultMalformed))

			_, err = model.PhaseA(tenantCtx(t), publishRequest(t), c, model.DefaultRulings())
			require.Equal(t, model.CodeDependencyUnavailable, model.CodeOf(err), "%v", err)
		})
	}
	for name, reply := range map[string]seamtest.Reply{
		"field null":       seamtest.Data("groupTargetsIntersect", "null"),
		"rejected missing": seamtest.Data("groupTargetsIntersect", `{"intersects":false}`),
	} {
		t.Run("intersect "+name, func(t *testing.T) {
			dm := seamtest.NewDeviceManagement(t, byField(seamtest.Accepted(3, 5), reply))
			_, err := model.PhaseA(tenantCtx(t), publishRequest(t), newClient(t, dm), model.DefaultRulings())
			require.Equal(t, model.CodeDependencyUnavailable, model.CodeOf(err), "%v", err)
		})
	}
}

// SEAM_BUSY and SEAM_TIMEOUT arrive as GraphQL errors, which svcclient never calls unavailable;
// they are read from the codes first, so a busy seam is retried once inside the deadline and a
// timeout is named and not retried. Neither is ever an answer.
func TestTheSeamsOwnRefusalsAreReadFromTheirCodes(t *testing.T) {
	t.Run("busy is retried once, then refused naming it", func(t *testing.T) {
		dm := seamtest.NewDeviceManagement(t, byField(seamtest.Errors(model.SeamBusy, "busy"), seamtest.Intersects(false)))
		c := newClient(t, dm)
		before := counter(seamclient.OpDigest, seamclient.ResultBusy)
		_, err := model.PhaseA(tenantCtx(t), publishRequest(t), c, model.DefaultRulings())
		var e *model.Error
		require.ErrorAs(t, err, &e)
		require.Equal(t, model.CodeDependencyUnavailable, e.Code)
		require.Equal(t, model.SeamBusy, e.SeamCode)
		require.Len(t, dm.Requests(), 2, "one call and one retry")
		require.Equal(t, before+2, counter(seamclient.OpDigest, seamclient.ResultBusy), "each attempt is counted")
	})
	t.Run("busy then an answer publishes", func(t *testing.T) {
		n := 0
		dm := seamtest.NewDeviceManagement(t, func(r seamtest.Request) seamtest.Reply {
			if r.Field() != "configurationKeyStateDigest" {
				return seamtest.Intersects(false)
			}
			n++
			if n == 1 {
				return seamtest.Errors(model.SeamBusy, "busy")
			}
			return seamtest.Accepted(3, 5)
		})
		p, err := model.PhaseA(tenantCtx(t), publishRequest(t), newClient(t, dm), model.DefaultRulings())
		require.NoError(t, err)
		require.Equal(t, int64(5), p.MemberCount)
	})
	t.Run("timeout is named and not retried", func(t *testing.T) {
		dm := seamtest.NewDeviceManagement(t, byField(seamtest.Accepted(3, 5), seamtest.Errors(model.SeamTimeout, "over budget")))
		c := newClient(t, dm)
		before := counter(seamclient.OpIntersect, seamclient.ResultTimeout)
		_, err := model.PhaseA(tenantCtx(t), publishRequest(t), c, model.DefaultRulings())
		var e *model.Error
		require.ErrorAs(t, err, &e)
		require.Equal(t, model.CodeDependencyUnavailable, e.Code)
		require.Equal(t, model.SeamTimeout, e.SeamCode)
		require.Len(t, dm.Requests(), 2, "the digest and one intersection")
		require.Equal(t, before+1, counter(seamclient.OpIntersect, seamclient.ResultTimeout))
	})
	t.Run("the error type", func(t *testing.T) {
		dm := seamtest.NewDeviceManagement(t, byField(seamtest.Errors(model.SeamTimeout, "over budget"), seamtest.Intersects(false)))
		_, err := newClient(t, dm).Digest(tenantCtx(t), self, "dim")
		var se *model.SeamError
		require.ErrorAs(t, err, &se)
		require.Equal(t, model.SeamTimeout, se.Code)
	})
}

// 🔴 A ROLLING UPGRADE FROM v1.10: a device-management pod of that release serves no seam, and
// answers the documents with validation errors under a 200. That is no answer, wherever it lands:
// on the digest, or on an intersection after earlier calls succeeded on a new pod. Publish is
// refused DEPENDENCY_UNAVAILABLE, never published over and never read as "disjoint".
func TestAnOlderDeviceManagementIsNoAnswer(t *testing.T) {
	t.Run("on the digest", func(t *testing.T) {
		dm := seamtest.NewDeviceManagement(t, byField(seamtest.OldPod("configurationKeyStateDigest"), seamtest.Intersects(false)))
		c := newClient(t, dm)
		before := counter(seamclient.OpDigest, seamclient.ResultUnserved)
		_, err := model.PhaseA(tenantCtx(t), publishRequest(t), c, model.DefaultRulings())
		var e *model.Error
		require.ErrorAs(t, err, &e)
		require.Equal(t, model.CodeDependencyUnavailable, e.Code)
		require.Empty(t, e.SeamCode, "an older pod is not a seam refusal")
		require.Len(t, dm.Requests(), 1, "not retried")
		require.Equal(t, before+1, counter(seamclient.OpDigest, seamclient.ResultUnserved))
	})
	t.Run("on an intersection after the digest succeeded", func(t *testing.T) {
		dm := seamtest.NewDeviceManagement(t, byField(seamtest.Accepted(3, 5), seamtest.OldPod("groupTargetsIntersect")))
		_, err := model.PhaseA(tenantCtx(t), publishRequest(t), newClient(t, dm), model.DefaultRulings())
		require.Equal(t, model.CodeDependencyUnavailable, model.CodeOf(err), "%v", err)
		require.Len(t, dm.Requests(), 2)
	})
	t.Run("control: a new pod answering disjoint publishes", func(t *testing.T) {
		dm := seamtest.NewDeviceManagement(t, byField(seamtest.Accepted(3, 5), seamtest.Intersects(false)))
		_, err := model.PhaseA(tenantCtx(t), publishRequest(t), newClient(t, dm), model.DefaultRulings())
		require.NoError(t, err)
	})
}

// Every other failure is classified by what it is, and refused.
func TestEveryOtherFailureIsRefused(t *testing.T) {
	cases := []struct {
		name   string
		reply  seamtest.Reply
		result string
	}{
		{"forbidden", seamtest.Errors("FORBIDDEN", "not the automation service"), seamclient.ResultRefused},
		{"5xx", seamtest.Reply{Status: http.StatusServiceUnavailable, Body: "down"}, seamclient.ResultUnavailable},
		{"429", seamtest.Reply{Status: http.StatusTooManyRequests, Body: "slow down"}, seamclient.ResultUnavailable},
		{"404", seamtest.Reply{Status: http.StatusNotFound, Body: "no"}, seamclient.ResultError},
		{"not json", seamtest.Reply{Body: "<html>"}, seamclient.ResultError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dm := seamtest.NewDeviceManagement(t, byField(tc.reply, seamtest.Intersects(false)))
			c := newClient(t, dm)
			before := counter(seamclient.OpDigest, tc.result)
			_, err := model.PhaseA(tenantCtx(t), publishRequest(t), c, model.DefaultRulings())
			require.Equal(t, model.CodeDependencyUnavailable, model.CodeOf(err), "%v", err)
			require.Equal(t, before+1, counter(seamclient.OpDigest, tc.result))
		})
	}
}

// One deadline bounds every call: a device-management that holds the request past it ends the
// call, and the publish is refused, with the attempt counted as the deadline's.
func TestThePublishDeadlineEndsAHangingCall(t *testing.T) {
	release := make(chan struct{})
	dm := seamtest.NewDeviceManagement(t, func(seamtest.Request) seamtest.Reply {
		<-release
		return seamtest.Accepted(3, 5)
	})
	// Registered after the server, so it runs first: the server's Close waits for this handler.
	t.Cleanup(func() { close(release) })
	c := newClient(t, dm)
	ctx, cancel := context.WithTimeout(core.WithTenant(context.Background(), tenant), 200*time.Millisecond)
	defer cancel()
	before := counter(seamclient.OpDigest, seamclient.ResultDeadline)
	start := time.Now()
	_, err := model.PhaseA(ctx, publishRequest(t), c, model.DefaultRulings())
	require.Equal(t, model.CodeDependencyUnavailable, model.CodeOf(err), "%v", err)
	require.Less(t, time.Since(start), 5*time.Second)
	require.Equal(t, before+1, counter(seamclient.OpDigest, seamclient.ResultDeadline))
}

func TestAFailedTokenMintIsNotADeviceManagementCall(t *testing.T) {
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusNotFound} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			mint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
			}))
			t.Cleanup(mint.Close)
			dm := seamtest.NewDeviceManagement(t, byField(seamtest.Accepted(3, 5), seamtest.Intersects(false)))
			c := clientWithMint(t, dm, mint)
			before := make(map[string]float64)
			for _, result := range seamclient.Results {
				before[result] = counter(seamclient.OpDigest, result)
			}
			_, err := c.Digest(tenantCtx(t), self, "dim")
			require.ErrorIs(t, err, svcclient.ErrServiceToken)
			require.ErrorContains(t, err, "user-management service-token mint failed")
			require.NotContains(t, err.Error(), "device-management")
			require.Empty(t, dm.Requests())
			for _, result := range seamclient.Results {
				require.Equal(t, before[result], counter(seamclient.OpDigest, result), result)
			}
			_, err = model.PhaseA(tenantCtx(t), publishRequest(t), c, model.DefaultRulings())
			require.Equal(t, model.CodeDependencyUnavailable, model.CodeOf(err), "%v", err)
			require.Empty(t, dm.Requests())
		})
	}
}

func TestCancellationDuringACallIsNotAPublishDeadline(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	dm := seamtest.NewDeviceManagement(t, func(seamtest.Request) seamtest.Reply {
		close(started)
		<-release
		return seamtest.Accepted(3, 5)
	})
	t.Cleanup(func() { close(release) })
	c := newClient(t, dm)
	ctx, cancel := context.WithCancel(tenantCtx(t))
	defer cancel()
	beforeDeadline := counter(seamclient.OpDigest, seamclient.ResultDeadline)
	beforeError := counter(seamclient.OpDigest, seamclient.ResultError)
	done := make(chan error, 1)
	go func() {
		_, err := c.Digest(ctx, self, "dim")
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("device-management did not receive the call")
	}
	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(5 * time.Second):
		t.Fatal("cancellation did not end the call")
	}
	require.Len(t, dm.Requests(), 1)
	require.Equal(t, beforeDeadline, counter(seamclient.OpDigest, seamclient.ResultDeadline))
	require.Equal(t, beforeError+1, counter(seamclient.OpDigest, seamclient.ResultError))
}

// A call with no tenant is refused before it is sent, and a call never sent is not an attempt:
// the counter does not move.
func TestACallNeedsATenant(t *testing.T) {
	dm := seamtest.NewDeviceManagement(t, byField(seamtest.Accepted(3, 5), seamtest.Intersects(false)))
	total := func() (n float64) {
		for _, r := range seamclient.Results {
			n += counter(seamclient.OpDigest, r)
		}
		return n
	}
	before := total()
	_, err := newClient(t, dm).Digest(context.Background(), self, "dim")
	require.Error(t, err)
	require.Empty(t, dm.Requests())
	require.Equal(t, before, total(), "nothing was sent, so nothing is counted")
}

// The metric's labels are the fixed vocabularies and nothing else: an unknown refusal code, or a
// message naming a tenant, becomes no series, whatever was called before.
func TestTheMetricLabelsAreFixed(t *testing.T) {
	dm := seamtest.NewDeviceManagement(t, byField(seamtest.Errors("SOMETHING_NEW", "tenant acme token x"), seamtest.Intersects(false)))
	_, _ = newClient(t, dm).Digest(tenantCtx(t), self, "dim")
	require.Equal(t, len(seamclient.Ops)*len(seamclient.Results), testutil.CollectAndCount(seamclientCalls()),
		"every series is pre-registered and no other exists")
	// The exported name is fixed: alerts, the metrics reference and the release notes name it.
	require.Equal(t, len(seamclient.Ops)*len(seamclient.Results),
		testutil.CollectAndCount(seamclientCalls(), "devicechain_automation_intent_seam_calls_total"))
}

func ptr[T any](v T) *T { return &v }
