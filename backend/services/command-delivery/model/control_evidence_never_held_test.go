// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/svcclient"
)

// evidenceClock is a clock a test moves by hand.
type evidenceClock struct{ now time.Time }

func (c *evidenceClock) advance(d time.Duration) { c.now = c.now.Add(d) }

// neverHeldFixture is an Api with a confirming enqueue validator, a scripted evidence reader,
// observable metrics and a hand-moved clock. The reader answers as device-management does for a
// tenant with no claim head (ADMITTED at generation 0) until a test scripts otherwise.
func neverHeldFixture(t *testing.T) (*Api, *fakeEvidence, *evidenceClock) {
	t.Helper()
	api := newBatchTestApi(t)
	api.EnqueueValidator = passingEnqueueValidator{}
	api.BatchValidator = &countingValidator{}
	api.ControlEvidenceMetrics = observableEvidenceMetrics()
	clock := &evidenceClock{now: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)}
	api.controlEvidenceNow = func() time.Time { return clock.now }
	f := watchEvidence(t, api, "")
	f.answer = answerAll(string(control.OutcomeAdmitted), 0)
	return api, f, clock
}

// answerAll judges every device asked about as outcome at generation.
func answerAll(outcome string, generation int64) func(evidenceCall) (ControlEvidenceAnswer, error) {
	return func(c evidenceCall) (ControlEvidenceAnswer, error) {
		out := ControlEvidenceAnswer{Evidence: map[string]ControlEvidence{}}
		for _, d := range c.devices {
			out.Evidence[d] = ControlEvidence{WouldRefuse: outcome, Generation: generation}
		}
		return out, nil
	}
}

func (f *fakeEvidence) script(answer func(evidenceCall) (ControlEvidenceAnswer, error)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answer = answer
}

var neverHeldSeq int

// enqueueOne creates one command for tenant on a device of its own and returns it.
func enqueueOne(t *testing.T, api *Api, tenant string) *Command {
	t.Helper()
	neverHeldSeq++
	ctx := as(core.WithTenant(context.Background(), tenant), personClaims())
	created, err := api.CreateCommand(ctx, &CommandCreateRequest{
		Token: fmt.Sprintf("nh-%d", neverHeldSeq), DeviceToken: fmt.Sprintf("dev-%d", neverHeldSeq), Name: "reboot"})
	require.NoError(t, err)
	return created
}

// TestANeverHeldTenantIsAskedOnceAndThenStampedWithoutAsking: the first command of a tenant with
// no claim head asks; the commands after it ask NOTHING and still record ADMITTED at generation
// 0, on the returned row and the stored one. What is remembered is per tenant: another tenant's
// first command asks for itself.
func TestANeverHeldTenantIsAskedOnceAndThenStampedWithoutAsking(t *testing.T) {
	api, f, _ := neverHeldFixture(t)
	first := enqueueOne(t, api, "A")
	requireEvidence(t, first, "ADMITTED", 0)
	require.Len(t, f.asked(), 1)

	for i := 0; i < 5; i++ {
		created := enqueueOne(t, api, "A")
		requireEvidence(t, created, "ADMITTED", 0)
		ctx := core.WithTenant(context.Background(), "A")
		requireEvidence(t, loadOrFail(t, api, ctx, created.ID), "ADMITTED", 0)
	}
	require.Len(t, f.asked(), 1, "a tenant remembered as never-held was asked about again")

	requireEvidence(t, enqueueOne(t, api, "B"), "ADMITTED", 0)
	calls := f.asked()
	require.Len(t, calls, 2, "tenant B was stamped from what tenant A's answer said")
	require.Equal(t, "B", calls[1].tenant)

	m := api.ControlEvidenceMetrics.devices
	require.Equal(t, float64(2), counterValue(t, m, evidencePathSingle, evidenceRecorded))
	require.Equal(t, float64(5), counterValue(t, m, evidencePathSingle, evidenceShortCircuit))
	require.Zero(t, counterValue(t, m, evidencePathSingle, evidenceUnavailable))
}

// TestAFirstHoldShowsAfterTheWindowAndNoLater: the stated approximation, at its edges. Once a
// tenant's first claim is placed, commands record ADMITTED at generation 0 until the window that
// began when the question was SENT has run out; the first command at or after that asks and
// records the claim's verdict. Hits in between do not extend the window, and neither does the
// time the answer took to arrive.
func TestAFirstHoldShowsAfterTheWindowAndNoLater(t *testing.T) {
	api, f, clock := neverHeldFixture(t)
	sent := clock.now
	// The answer takes 300 ms to come back: the window is measured from the send.
	f.script(func(c evidenceCall) (ControlEvidenceAnswer, error) {
		clock.advance(300 * time.Millisecond)
		return answerAll("ADMITTED", 0)(c)
	})
	requireEvidence(t, enqueueOne(t, api, "A"), "ADMITTED", 0)

	// The tenant's first hold is placed now.
	f.script(answerAll(control.CodeControlHold, 1))
	clock.now = sent.Add(time.Second)
	requireEvidence(t, enqueueOne(t, api, "A"), "ADMITTED", 0)
	require.Len(t, f.asked(), 1, "asked inside the window")

	clock.now = sent.Add(DefaultControlEvidenceNeverHeldTTL)
	requireEvidence(t, enqueueOne(t, api, "A"), control.CodeControlHold, 1)
	require.Len(t, f.asked(), 2, "the window outlived its TTL: the first hold is still invisible")

	// And from here the tenant holds a claim: asked every time.
	requireEvidence(t, enqueueOne(t, api, "A"), control.CodeControlHold, 1)
	require.Len(t, f.asked(), 3)
}

func readNeverHeldForTest(api *Api, tenant, device string, confirmed bool) map[string]ControlEvidence {
	ctx := core.WithTenant(context.Background(), tenant)
	evidence := api.controlEvidenceFor(ctx, evidencePathSingle, []string{device}, "reboot", ControlEffect{}, confirmed)
	return observedEnqueueEvidence(evidence, device)
}

func observedEnqueueEvidence(evidence enqueueControlEvidence, devices ...string) map[string]ControlEvidence {
	observed := make(map[string]ControlEvidence, len(devices))
	for _, device := range devices {
		if evidence.allCached.entry != nil || evidence.cached[device] != nil {
			observed[device] = neverHeldEvidence
		} else if value, ok := evidence.devices[device]; ok {
			observed[device] = value
		}
	}
	return observed
}

func TestNeverHeldColdDiscoveryCoalesces(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api := NewApi(nil)
		entered := make(chan struct{}, 16)
		release := make(chan struct{})
		finish := sync.OnceFunc(func() { close(release) })
		defer finish()
		api.ControlEvidence = readerFunc(func(_ context.Context, devices []string) (ControlEvidenceAnswer, error) {
			entered <- struct{}{}
			<-release
			return answerAll("ADMITTED", 0)(evidenceCall{devices: devices})
		})
		const callers = 8
		results := make([]map[string]ControlEvidence, callers)
		for i := 0; i < callers; i++ {
			go func() {
				device := fmt.Sprintf("device-%d", i)
				results[i] = readNeverHeldForTest(api, "A", device, true)
			}()
		}
		synctest.Wait()
		require.Len(t, entered, 1, "concurrent confirmed enqueues duplicated tenant discovery")
		finish()
		synctest.Wait()
		for i, got := range results {
			device := fmt.Sprintf("device-%d", i)
			require.Equal(t, map[string]ControlEvidence{device: neverHeldEvidence}, got)
		}
		require.Len(t, entered, 1)
	})
}

func TestNeverHeldDiscoveryWaiterRetriesAfterLeaderDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api := NewApi(nil)
		tenant := core.WithTenant(context.Background(), "A")
		// Use the shared allowance to give each enqueue a short read window while
		// keeping its write reserve out of this discovery test.
		leader, _ := withCampaignEvidenceBudget(tenant, 600*time.Millisecond, time.Now)
		waiter, _ := withCampaignEvidenceBudget(tenant, 5*time.Second, time.Now)
		// The waiter's retry calls the reader from its own goroutine after the test
		// goroutine has read asked, so asked is guarded: the race detector flags the
		// unordered read and write even though synctest serialises them in time.
		var askedMu sync.Mutex
		var asked []string
		askedSoFar := func() []string {
			askedMu.Lock()
			defer askedMu.Unlock()
			return append([]string(nil), asked...)
		}
		api.ControlEvidence = readerFunc(func(ctx context.Context, devices []string) (ControlEvidenceAnswer, error) {
			askedMu.Lock()
			asked = append(asked, devices[0])
			askedMu.Unlock()
			select {
			case <-ctx.Done():
				return ControlEvidenceAnswer{}, ctx.Err()
			case <-time.After(80 * time.Millisecond):
				return answerAll("ADMITTED", 0)(evidenceCall{devices: devices})
			}
		})
		read := func(ctx context.Context, device string) map[string]ControlEvidence {
			evidence := api.controlEvidenceFor(ctx, evidencePathSingle, []string{device}, "reboot", ControlEffect{}, true)
			return observedEnqueueEvidence(evidence, device)
		}
		leaderResult := make(chan map[string]ControlEvidence, 1)
		go func() { leaderResult <- read(leader, "leader") }()
		synctest.Wait()
		waiterResult := make(chan map[string]ControlEvidence, 1)
		go func() { waiterResult <- read(waiter, "waiter") }()
		synctest.Wait()
		require.Equal(t, []string{"leader"}, askedSoFar(), "waiter did not join discovery")
		require.Empty(t, <-leaderResult)
		require.Equal(t, map[string]ControlEvidence{"waiter": neverHeldEvidence}, <-waiterResult)
		require.Equal(t, []string{"leader", "waiter"}, askedSoFar())
	})
}

func TestNeverHeldColdDiscoveryIsBoundedWithAFullCache(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api := NewApi(nil)
		api.ControlEvidence = readerFunc(func(_ context.Context, devices []string) (ControlEvidenceAnswer, error) {
			return answerAll("ADMITTED", 0)(evidenceCall{devices: devices})
		})
		for i := 0; i < neverHeldMaxTenants; i++ {
			readNeverHeldForTest(api, fmt.Sprintf("tenant-%d", i), "warm", true)
		}
		const callers = 16
		entered := make(chan struct{}, callers+1)
		release := make(chan struct{})
		finish := sync.OnceFunc(func() { close(release) })
		defer finish()
		api.ControlEvidence = readerFunc(func(_ context.Context, devices []string) (ControlEvidenceAnswer, error) {
			entered <- struct{}{}
			<-release
			return answerAll("ADMITTED", 0)(evidenceCall{devices: devices})
		})
		for i := 0; i < callers; i++ {
			go readNeverHeldForTest(api, "overflow", fmt.Sprintf("device-%d", i), true)
		}
		synctest.Wait()
		require.Len(t, entered, neverHeldMaxOverflowReads, "exceeded the full-cache allowance or refused all overflow")
		require.Equal(t, neverHeldMaxTenants, api.neverHeld.size())
		finish()
		synctest.Wait()
		require.Equal(t, neverHeldEvidence, readNeverHeldForTest(api, "next-overflow", "next", true)["next"],
			"overflow capacity was not returned when the reads completed")
	})
}

func TestNeverHeldRefreshCapacityIsSharedAcrossTenants(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api := NewApi(nil)
		api.StartControlEvidenceRefreshes(context.Background())
		started := make(chan string, 32)
		release := make(chan struct{})
		finish := sync.OnceFunc(func() { close(release) })
		defer finish()
		zero := answerAll("ADMITTED", 0)
		api.ControlEvidence = readerFunc(func(ctx context.Context, devices []string) (ControlEvidenceAnswer, error) {
			if devices[0] == "refresh" {
				tenant, _ := core.TenantFromContext(ctx)
				started <- tenant
				select {
				case <-release:
				case <-ctx.Done():
					return ControlEvidenceAnswer{}, ctx.Err()
				}
			}
			return zero(evidenceCall{devices: devices})
		})
		for i := 0; i < 16; i++ {
			readNeverHeldForTest(api, fmt.Sprint(i), "warm", true)
		}
		time.Sleep(1800 * time.Millisecond)
		for i := 0; i < 4; i++ {
			require.Equal(t, neverHeldEvidence, readNeverHeldForTest(api, fmt.Sprint(i), "refresh", true)["refresh"])
		}
		synctest.Wait()
		require.Len(t, started, 4, "refresh pool did not fill")
		// Replenish the burst while those four calls are still blocked. Only the
		// concurrency cap can protect the reader from this second group.
		time.Sleep(100 * time.Millisecond)
		for i := 4; i < 8; i++ {
			readNeverHeldForTest(api, fmt.Sprint(i), "refresh", true)
		}
		synctest.Wait()
		require.Len(t, started, 4, "background refresh concurrency exceeded the shared cap")
		finish()
		synctest.Wait()

		for i := 8; i < 16; i++ {
			readNeverHeldForTest(api, fmt.Sprint(i), "refresh", true)
			synctest.Wait()
		}
		require.Len(t, started, 8, "fast refresh completions bypassed the shared start-rate limit")
	})
}

func TestNeverHeldRefreshEligibilityIsSpreadAcrossTenants(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api := NewApi(nil)
		api.StartControlEvidenceRefreshes(context.Background())
		started := make(chan struct{}, 64)
		api.ControlEvidence = readerFunc(func(_ context.Context, devices []string) (ControlEvidenceAnswer, error) {
			if devices[0] == "refresh" {
				started <- struct{}{}
			}
			return answerAll("ADMITTED", 0)(evidenceCall{devices: devices})
		})
		for i := 0; i < 32; i++ {
			readNeverHeldForTest(api, fmt.Sprint(i), "cold", true)
		}
		time.Sleep(1500 * time.Millisecond)
		for i := 0; i < 32; i++ {
			readNeverHeldForTest(api, fmt.Sprint(i), "refresh", true)
		}
		synctest.Wait()
		require.Empty(t, started, "warm tenants all became eligible at the opening of the refresh window")
		time.Sleep(250 * time.Millisecond)
		for i := 0; i < 32; i++ {
			readNeverHeldForTest(api, fmt.Sprint(i), "refresh", true)
		}
		synctest.Wait()
		require.NotEmpty(t, started, "jitter eliminated refresh eligibility before the ceiling")
	})
}

func TestNeverHeldRefreshInvalidationFencesForegroundProof(t *testing.T) {
	for _, foregroundFirst := range []bool{true, false} {
		for _, failRefresh := range []bool{true, false} {
			t.Run(fmt.Sprintf("foreground-first=%t/refresh-fails=%t", foregroundFirst, failRefresh), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					api := NewApi(nil)
					api.StartControlEvidenceRefreshes(context.Background())
					foreground, refresh := make(chan struct{}), make(chan struct{})
					finishForeground := sync.OnceFunc(func() { close(foreground) })
					finishRefresh := sync.OnceFunc(func() { close(refresh) })
					defer finishForeground()
					defer finishRefresh()
					api.ControlEvidence = readerFunc(func(_ context.Context, devices []string) (ControlEvidenceAnswer, error) {
						switch devices[0] {
						case "foreground":
							<-foreground
						case "refresh":
							<-refresh
							if failRefresh {
								return ControlEvidenceAnswer{}, errors.New("reader unavailable")
							}
							fallthrough
						case "after":
							return answerAll(control.CodeControlHold, 1)(evidenceCall{devices: devices})
						}
						return answerAll("ADMITTED", 0)(evidenceCall{devices: devices})
					})
					readNeverHeldForTest(api, "A", "warm", true)
					time.Sleep(1800 * time.Millisecond)
					require.Equal(t, neverHeldEvidence, readNeverHeldForTest(api, "A", "refresh", true)["refresh"])
					synctest.Wait()
					done := make(chan struct{})
					go func() {
						readNeverHeldForTest(api, "A", "foreground", false)
						close(done)
					}()
					synctest.Wait()
					if foregroundFirst {
						finishForeground()
						<-done
						finishRefresh()
					} else {
						finishRefresh()
						synctest.Wait()
						finishForeground()
						<-done
					}
					synctest.Wait()
					want := ControlEvidence{WouldRefuse: control.CodeControlHold, Generation: 1}
					require.Equal(t, want, readNeverHeldForTest(api, "A", "after", true)["after"],
						"an overlapping foreground read left generation-zero proof after refresh invalidation")
				})
			})
		}
	}
}

func TestNeverHeldRefreshStopCancelsAndJoins(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api := NewApi(nil)
		service, cancelService := context.WithCancel(context.Background())
		defer cancelService()
		api.StartControlEvidenceRefreshes(service)
		canceled := make(chan error, 1)
		workerStarted := make(chan struct{}, 2)
		exited := make(chan struct{})
		release := make(chan struct{})
		finish := sync.OnceFunc(func() { close(release) })
		defer finish()
		api.ControlEvidence = readerFunc(func(ctx context.Context, devices []string) (ControlEvidenceAnswer, error) {
			if devices[0] == "refresh" {
				workerStarted <- struct{}{}
				select {
				case <-ctx.Done():
				case <-release:
					return ControlEvidenceAnswer{}, context.Canceled
				}
				canceled <- ctx.Err()
				<-release
				close(exited)
				return ControlEvidenceAnswer{}, ctx.Err()
			}
			return answerAll("ADMITTED", 0)(evidenceCall{devices: devices})
		})
		readNeverHeldForTest(api, "A", "cold", true)
		readNeverHeldForTest(api, "B", "cold", true)
		time.Sleep(1800 * time.Millisecond)
		readNeverHeldForTest(api, "A", "refresh", true)
		synctest.Wait()
		require.Len(t, workerStarted, 1, "refresh did not start")
		stopCtx, cancelStop := context.WithTimeout(context.Background(), time.Second)
		defer cancelStop()
		stopped := make(chan error, 1)
		go func() { stopped <- api.StopControlEvidenceRefreshes(stopCtx) }()
		synctest.Wait()
		require.Len(t, canceled, 1, "stop did not cancel the refresh")
		require.ErrorIs(t, <-canceled, context.Canceled)
		require.Empty(t, stopped, "stop returned while a refresh worker was still running")
		readNeverHeldForTest(api, "B", "refresh", true)
		synctest.Wait()
		require.Len(t, workerStarted, 1, "shutdown admitted a new refresh")
		finish()
		require.NoError(t, <-stopped)
		select {
		case <-exited:
		default:
			t.Fatal("stop returned before the reader exited")
		}
	})
}

func TestNeverHeldRefreshCannotStartADetachedTokenMint(t *testing.T) {
	clock := &evidenceClock{now: time.Now()}
	api := NewApi(nil)
	api.controlEvidenceNow = func() time.Time { return clock.now }
	api.ControlEvidenceNeverHeldTTL = 20 * time.Second
	api.controlEvidenceCallTimeout = 5 * time.Second
	api.StartControlEvidenceRefreshes(context.Background())

	renewal := make(chan struct{})
	release := make(chan struct{})
	var mints atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != auth.ServiceTokenPath {
			_, _ = w.Write([]byte(`{"data":{}}`))
			return
		}
		if mints.Add(1) == 1 {
			// Force the refresh to encounter an expired token regardless of test timing.
			_ = json.NewEncoder(w).Encode(auth.ServiceTokenResponse{Token: "service-token", ExpiresAt: 1})
			return
		}
		close(renewal)
		<-release
	}))
	defer peer.Close()
	defer close(release)
	host, portText, err := net.SplitHostPort(peer.Listener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.ParseUint(portText, 10, 32)
	require.NoError(t, err)
	client := svcclient.New(config.UserManagementConfiguration{Hostname: host, InternalPort: uint32(port)},
		"secret", "command-delivery", nil)
	refreshReturned := make(chan error, 1)
	api.ControlEvidence = readerFunc(func(ctx context.Context, devices []string) (ControlEvidenceAnswer, error) {
		err := client.QueryOnBehalfOfScopedCaller(ctx, peer.URL, "A", "query{x}", nil, nil)
		if devices[0] == "refresh" {
			refreshReturned <- err
		}
		if err != nil {
			return ControlEvidenceAnswer{}, err
		}
		return answerAll("ADMITTED", 0)(evidenceCall{devices: devices})
	})

	require.Equal(t, neverHeldEvidence, readNeverHeldForTest(api, "A", "warm", true)["warm"])
	clock.advance(18 * time.Second)
	require.Equal(t, neverHeldEvidence, readNeverHeldForTest(api, "A", "refresh", true)["refresh"])
	stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	select {
	case <-renewal:
		require.NoError(t, api.StopControlEvidenceRefreshes(stopCtx))
		t.Fatal("the refresh started a detached token mint that is still blocked after shutdown")
	case err := <-refreshReturned:
		require.ErrorIs(t, err, svcclient.ErrServiceToken)
	case <-stopCtx.Done():
		t.Fatal("the refresh did not complete")
	}
	require.NoError(t, api.StopControlEvidenceRefreshes(stopCtx))
	require.EqualValues(t, 1, mints.Load())
}

func TestNeverHeldCeilingSamplesTimeWhileLocked(t *testing.T) {
	api := NewApi(nil)
	now := time.Now()
	api.controlEvidenceNow = func() time.Time { return now }
	api.ControlEvidence = readerFunc(func(_ context.Context, devices []string) (ControlEvidenceAnswer, error) {
		return answerAll("ADMITTED", 0)(evidenceCall{devices: devices})
	})
	readNeverHeldForTest(api, "A", "cold", true)
	api.ControlEvidence = readerFunc(func(_ context.Context, devices []string) (ControlEvidenceAnswer, error) {
		return answerAll(control.CodeControlHold, 1)(evidenceCall{devices: devices})
	})
	// Model a lock acquisition that crosses the expiry boundary.
	api.controlEvidenceNow = func() time.Time {
		if api.neverHeld.mu.TryLock() {
			api.neverHeld.mu.Unlock()
			return now.Add(DefaultControlEvidenceNeverHeldTTL - time.Millisecond)
		}
		return now.Add(DefaultControlEvidenceNeverHeldTTL)
	}
	require.Equal(t, ControlEvidence{WouldRefuse: control.CodeControlHold, Generation: 1},
		readNeverHeldForTest(api, "A", "at-ceiling", true)["at-ceiling"])
}

func TestNeverHeldCeilingAlsoAppliesAtTheRowStamp(t *testing.T) {
	api, f, clock := neverHeldFixture(t)
	enqueueOne(t, api, "A")
	clock.advance(DefaultControlEvidenceNeverHeldTTL - time.Millisecond)
	ctx := core.WithTenant(context.Background(), "A")
	evidence := api.controlEvidenceFor(ctx, evidencePathSingle, []string{"device"}, "reboot", ControlEffect{}, true)
	clock.advance(time.Millisecond)
	row := &Command{DeviceToken: "device"}
	stampControlEvidence(row, evidence)
	require.Len(t, f.asked(), 1)
	requireNoEvidence(t, row)
}

func TestNeverHeldRefreshCoalescesAndStopsServingAtTheCeiling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api := NewApi(nil)
		api.StartControlEvidenceRefreshes(context.Background())
		metrics := observableEvidenceMetrics()
		api.ControlEvidenceMetrics = metrics
		ctx := core.WithTenant(context.Background(), "A")
		fetches := make(chan string, 64)
		refreshEnded := make(chan error, 1)
		release := make(chan struct{})
		finish := sync.OnceFunc(func() { close(release) })
		defer finish()
		api.ControlEvidence = readerFunc(func(ctx context.Context, devices []string) (ControlEvidenceAnswer, error) {
			tenant, _ := core.TenantFromContext(ctx)
			fetches <- tenant
			if len(devices) > 1 {
				select {
				case <-ctx.Done():
				case <-release:
					return ControlEvidenceAnswer{}, context.Canceled
				}
				refreshEnded <- ctx.Err()
				<-release
				return ControlEvidenceAnswer{}, ctx.Err()
			}
			if devices[0] == "at-expiry" {
				return answerAll(control.CodeControlHold, 1)(evidenceCall{devices: devices})
			}
			return answerAll("ADMITTED", 0)(evidenceCall{devices: devices})
		})
		read := func(ctx context.Context, devices []string) map[string]ControlEvidence {
			evidence := api.controlEvidenceFor(ctx, evidencePathBatch, devices, "reboot", ControlEffect{}, true)
			return observedEnqueueEvidence(evidence, devices...)
		}
		require.Equal(t, neverHeldEvidence, read(ctx, []string{"first"})["first"])
		require.Equal(t, "A", <-fetches)

		// The cache is eligible for refresh and still safe to serve until the hard ceiling.
		time.Sleep(DefaultControlEvidenceNeverHeldTTL - time.Millisecond)
		devices := []string{"d1", "d2"}
		want := map[string]ControlEvidence{"d1": neverHeldEvidence, "d2": neverHeldEvidence}
		const workers = 32
		results := make(chan map[string]ControlEvidence, workers)
		for i := 0; i < workers; i++ {
			go func() { results <- read(ctx, devices) }()
		}
		synctest.Wait()
		require.Len(t, results, workers, "enqueues waited for the refresh")
		require.Len(t, fetches, 1, "want exactly one refresh while all enqueues use the cache")
		require.Equal(t, float64(1), testutil.ToFloat64(metrics.refreshAttempts))
		require.Equal(t, float64(1), testutil.ToFloat64(metrics.refreshInflight))
		require.Equal(t, "A", <-fetches)
		for i := 0; i < workers; i++ {
			require.Equal(t, want, <-results)
		}

		// The original proof expires even though the refresh is still in flight.
		time.Sleep(time.Millisecond)
		go func() { results <- read(ctx, []string{"at-expiry"}) }()
		synctest.Wait()
		require.Len(t, results, 1, "the enqueue waited at the hard ceiling")
		require.Equal(t, ControlEvidence{WouldRefuse: control.CodeControlHold, Generation: 1}, (<-results)["at-expiry"])
		require.Len(t, fetches, 1, "expiry suppressed the authoritative foreground read")
		require.Len(t, refreshEnded, 1, "refresh lived past the original proof")
		require.ErrorIs(t, <-refreshEnded, context.DeadlineExceeded)

		finish()
		synctest.Wait()
		require.Equal(t, float64(1), testutil.ToFloat64(metrics.expiries))
		require.Equal(t, float64(1), counterValue(t, metrics.refreshOutcomes, "failed"))
		require.Zero(t, testutil.ToFloat64(metrics.refreshInflight))
	})
}

func TestNeverHeldExpiredRefreshKeepsNewerForegroundProof(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api := NewApi(nil)
		api.StartControlEvidenceRefreshes(context.Background())
		ctx := core.WithTenant(context.Background(), "A")
		release := make(chan struct{})
		finish := sync.OnceFunc(func() { close(release) })
		defer finish()
		timedOut := make(chan error, 1)
		// The background refresh calls the reader from its own goroutine, so asked is
		// guarded for the same reason as in TestNeverHeldDiscoveryWaiterRetriesAfterLeaderDeadline.
		var askedMu sync.Mutex
		var asked []string
		askedSoFar := func() []string {
			askedMu.Lock()
			defer askedMu.Unlock()
			return append([]string(nil), asked...)
		}
		api.ControlEvidence = readerFunc(func(ctx context.Context, devices []string) (ControlEvidenceAnswer, error) {
			askedMu.Lock()
			asked = append(asked, devices[0])
			askedMu.Unlock()
			if devices[0] == "refresh" {
				<-ctx.Done()
				timedOut <- ctx.Err()
				<-release
				return ControlEvidenceAnswer{}, ctx.Err()
			}
			return answerAll("ADMITTED", 0)(evidenceCall{devices: devices})
		})
		read := func(device string) enqueueControlEvidence {
			return api.controlEvidenceFor(ctx, evidencePathSingle, []string{device}, "reboot", ControlEffect{}, true)
		}

		require.Equal(t, neverHeldEvidence, observedEnqueueEvidence(read("warm"), "warm")["warm"])
		time.Sleep(DefaultControlEvidenceNeverHeldTTL - time.Millisecond)
		require.Equal(t, neverHeldEvidence, observedEnqueueEvidence(read("refresh"), "refresh")["refresh"])
		synctest.Wait()
		time.Sleep(time.Millisecond)
		synctest.Wait()
		require.Len(t, timedOut, 1)
		require.ErrorIs(t, <-timedOut, context.DeadlineExceeded)

		require.Equal(t, neverHeldEvidence, observedEnqueueEvidence(read("fresh"), "fresh")["fresh"])
		pending := read("pending")
		require.NotNil(t, pending.allCached.entry)
		require.Equal(t, []string{"warm", "refresh", "fresh"}, askedSoFar())

		finish()
		synctest.Wait()
		cmd := &Command{DeviceToken: "pending"}
		stampControlEvidence(cmd, pending)
		requireEvidence(t, cmd, "ADMITTED", 0)
		require.NotNil(t, read("later").allCached.entry)
		require.Equal(t, []string{"warm", "refresh", "fresh"}, askedSoFar())
	})
}

func TestNeverHeldRefreshReplacesTheProofOrFallsBackToUnavailable(t *testing.T) {
	for _, failed := range []bool{false, true} {
		name := "hold placed"
		if failed {
			name = "reader unavailable"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				api := NewApi(nil)
				api.StartControlEvidenceRefreshes(context.Background())
				now := time.Now()
				api.controlEvidenceNow = func() time.Time { return now }
				calls := 0
				var refreshContextErr error
				release := make(chan struct{})
				api.ControlEvidence = readerFunc(func(ctx context.Context, devices []string) (ControlEvidenceAnswer, error) {
					calls++
					if calls == 1 {
						return answerAll("ADMITTED", 0)(evidenceCall{devices: devices})
					}
					if calls == 2 {
						<-release
						refreshContextErr = ctx.Err()
					}
					if failed {
						return ControlEvidenceAnswer{}, errors.New("device-management unavailable")
					}
					return answerAll(control.CodeControlHold, 1)(evidenceCall{devices: devices})
				})
				ctx := core.WithTenant(context.Background(), "A")
				read := func(ctx context.Context) map[string]ControlEvidence {
					evidence := api.controlEvidenceFor(ctx, evidencePathSingle, []string{"dev"}, "reboot", ControlEffect{}, true)
					return observedEnqueueEvidence(evidence, "dev")
				}
				require.Equal(t, neverHeldEvidence, read(ctx)["dev"])
				now = now.Add(DefaultControlEvidenceNeverHeldTTL - time.Millisecond)
				caller, cancel := context.WithCancel(ctx)
				defer cancel()
				got := read(caller)
				cancel()
				close(release)
				synctest.Wait()
				require.Equal(t, neverHeldEvidence, got["dev"])
				require.Equal(t, 2, calls, "the refresh did not run")
				require.NoError(t, refreshContextErr, "the refresh depended on the enqueue's context")
				if failed {
					require.Empty(t, read(ctx), "a failed refresh kept the old proof")
				} else {
					require.Equal(t, ControlEvidence{WouldRefuse: control.CodeControlHold, Generation: 1}, read(ctx)["dev"])
				}
				require.Equal(t, 3, calls, "a tenant without current proof was not asked")
			})
		})
	}
}

func TestNeverHeldRefreshContainsReaderPanic(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api := NewApi(nil)
		api.StartControlEvidenceRefreshes(context.Background())
		api.ControlEvidence = readerFunc(func(_ context.Context, devices []string) (ControlEvidenceAnswer, error) {
			switch devices[0] {
			case "refresh":
				panic("planted refresh failure")
			case "after":
				return answerAll(control.CodeControlHold, 1)(evidenceCall{devices: devices})
			default:
				return answerAll("ADMITTED", 0)(evidenceCall{devices: devices})
			}
		})

		readNeverHeldForTest(api, "A", "warm", true)
		time.Sleep(1800 * time.Millisecond)
		require.Equal(t, neverHeldEvidence, readNeverHeldForTest(api, "A", "refresh", true)["refresh"])
		synctest.Wait()

		want := ControlEvidence{WouldRefuse: control.CodeControlHold, Generation: 1}
		require.Equal(t, want, readNeverHeldForTest(api, "A", "after", true)["after"])
		require.NoError(t, api.StopControlEvidenceRefreshes(context.Background()))
	})
}

// TestOnlyACleanNeverHeldAnswerIsRemembered: every answer that is not "every device judged was
// ADMITTED at generation 0, none unavailable" teaches nothing, so every command asks. The first
// row is the one that matters most: a tenant that holds a claim is never remembered, whether the
// claim covers the device asked about or not.
func TestOnlyACleanNeverHeldAnswerIsRemembered(t *testing.T) {
	answers := map[string]func(evidenceCall) (ControlEvidenceAnswer, error){
		"a hold at a non-zero generation":          answerAll(control.CodeControlHold, 3),
		"a claim refusal at a non-zero generation": answerAll(control.CodeControlClaim, 3),
		"admitted, but the tenant holds a claim":   answerAll("ADMITTED", 9),
		"manual over a hold":                       answerAll(string(control.OutcomeManualOverHold), 4),
		"a refusal that claims generation zero":    answerAll(control.CodeControlHold, 0),
		"an outcome this build does not know":      answerAll("LATER_RELEASE", 0),
		"an empty outcome":                         answerAll("", 0),
		"a negative generation":                    answerAll("ADMITTED", -1),
		"a device that could not be judged": func(c evidenceCall) (ControlEvidenceAnswer, error) {
			return ControlEvidenceAnswer{Unavailable: 1}, nil
		},
		"admitted at zero beside an unavailable device": func(c evidenceCall) (ControlEvidenceAnswer, error) {
			out, _ := answerAll("ADMITTED", 0)(c)
			out.Unavailable = 1
			return out, nil
		},
		"no device found": func(c evidenceCall) (ControlEvidenceAnswer, error) {
			return ControlEvidenceAnswer{Evidence: map[string]ControlEvidence{}}, nil
		},
		"an answer about some other device": func(c evidenceCall) (ControlEvidenceAnswer, error) {
			return ControlEvidenceAnswer{Evidence: map[string]ControlEvidence{"elsewhere": neverHeldEvidence}}, nil
		},
	}
	for name, answer := range answers {
		t.Run(name, func(t *testing.T) {
			api, f, _ := neverHeldFixture(t)
			f.script(answer)
			for i := 0; i < 3; i++ {
				enqueueOne(t, api, "A")
			}
			require.Len(t, f.asked(), 3, "the answer was remembered as never-held")
			require.Zero(t, api.neverHeld.size())
			require.Zero(t, counterValue(t, api.ControlEvidenceMetrics.devices, evidencePathSingle, evidenceShortCircuit))
		})
	}
}

// TestAnAnswerThatIsNotNeverHeldForgetsTheTenant: a tenant remembered as never-held is forgotten
// at once by any real answer that says otherwise, without waiting for the window. Here the
// answer arrives on a path that always asks.
func TestAnAnswerThatIsNotNeverHeldForgetsTheTenant(t *testing.T) {
	api, f, _ := neverHeldFixture(t)
	enqueueOne(t, api, "A")
	enqueueOne(t, api, "A")
	require.Len(t, f.asked(), 1)

	f.script(answerAll(control.CodeControlHold, 1))
	ctx := core.WithTenant(context.Background(), "A")
	got := api.controlEvidenceFor(ctx, evidencePathProposal, []string{"unconfirmed"}, "reboot", ControlEffect{}, false).devices
	require.Equal(t, map[string]ControlEvidence{"unconfirmed": {WouldRefuse: control.CodeControlHold, Generation: 1}}, got)

	requireEvidence(t, enqueueOne(t, api, "A"), control.CodeControlHold, 1)
	require.Len(t, f.asked(), 3, "a tenant seen holding a claim was still stamped ADMITTED from memory")
}

// TestAFailedReadTeachesNothingAndForgets: no answer is never "no claim". A read that fails,
// whatever the failure, leaves the command without evidence, is not remembered, and takes with
// it whatever was remembered about the tenant.
func TestAFailedReadTeachesNothingAndForgets(t *testing.T) {
	failures := map[string]error{
		"an error":                     errors.New("connection refused"),
		"a deadline":                   context.DeadlineExceeded,
		"an older device-management":   errors.New(`graphql: Cannot query field "controlAdmission" on type "Query"`),
		"an answer that did not parse": errors.New("verify: control-admission claim generation \"x\" is not a non-negative 64-bit decimal"),
	}
	for name, failure := range failures {
		t.Run(name, func(t *testing.T) {
			api, f, _ := neverHeldFixture(t)
			failing := func(evidenceCall) (ControlEvidenceAnswer, error) { return ControlEvidenceAnswer{}, failure }
			f.script(failing)
			for i := 0; i < 3; i++ {
				requireNoEvidence(t, enqueueOne(t, api, "A"))
			}
			require.Len(t, f.asked(), 3, "a failed read was remembered as never-held")

			// Remembered from a real answer, then a failure on a path that always asks.
			f.script(answerAll("ADMITTED", 0))
			enqueueOne(t, api, "A")
			enqueueOne(t, api, "A")
			require.Len(t, f.asked(), 4)
			f.script(failing)
			ctx := core.WithTenant(context.Background(), "A")
			require.Empty(t, api.controlEvidenceFor(ctx, evidencePathProposal, []string{"unconfirmed"}, "reboot", ControlEffect{}, false).devices)
			requireNoEvidence(t, enqueueOne(t, api, "A"))
			require.Len(t, f.asked(), 6, "the tenant was still remembered after a failed read")
		})
	}
}

// TestADeviceTheValidatorDidNotConfirmIsAlwaysAskedAbout: what is remembered says the tenant has
// no claim, not that a device exists, and device-management records nothing for a device that is
// not there. So with no validator wired every command and every batch asks, a remembered tenant
// included; an answer for such a device is still a real answer and is still learned from.
func TestADeviceTheValidatorDidNotConfirmIsAlwaysAskedAbout(t *testing.T) {
	api, f, _ := neverHeldFixture(t)
	api.EnqueueValidator, api.BatchValidator = nil, nil
	for i := 0; i < 3; i++ {
		requireEvidence(t, enqueueOne(t, api, "A"), "ADMITTED", 0)
	}
	require.Len(t, f.asked(), 3, "a device nobody confirmed was stamped without asking")
	require.Equal(t, 1, api.neverHeld.size(), "a real never-held answer was not learned from")

	ctx := as(core.WithTenant(context.Background(), "A"), personClaims())
	_, err := api.CreateCommandBatch(ctx, batchRequest("unconfirmed", deviceTokens(3)))
	require.NoError(t, err)
	require.Len(t, f.asked(), 4, "a batch nobody validated was stamped without asking")

	// The device does not exist: device-management finds nothing, and nothing is recorded.
	f.script(func(evidenceCall) (ControlEvidenceAnswer, error) {
		return ControlEvidenceAnswer{Evidence: map[string]ControlEvidence{}}, nil
	})
	require.Empty(t, api.controlEvidenceFor(ctx, evidencePathSingle, []string{"ghost"}, "reboot", ControlEffect{}, false).devices)
	require.Len(t, f.asked(), 5)
	require.Zero(t, counterValue(t, api.ControlEvidenceMetrics.devices, evidencePathSingle, evidenceShortCircuit))
}

// TestAnApprovedProposalAlwaysAsks: the enqueue validator does not run on the proposal path, so
// its command is asked about even for a tenant this replica remembers as never-held.
func TestAnApprovedProposalAlwaysAsks(t *testing.T) {
	r := newCommandRig(t)
	f := watchEvidence(t, r.api, "")
	f.answer = answerAll("ADMITTED", 0)
	r.api.neverHeld = &neverHeldTenants{}
	readNeverHeldForTest(r.api, "acme", "warm", false)
	readNeverHeldForTest(r.api, "acme", "warm", true)
	require.Len(t, f.asked(), 1)
	p := r.propose(t, commandReq("one")).Proposal
	done, err := r.approve(p)
	require.NoError(t, err)
	require.Equal(t, "EXECUTED", done.State)
	require.Len(t, f.asked(), 2, "a proposal's command was stamped without asking")
}

// TestABatchStopsAskingOnceAChunkShowsNoClaim: 1,201 validated devices of a never-held tenant
// cost one question, not three; every command records ADMITTED at generation 0; and the next
// batch inside the window asks nothing. A tenant that holds a claim still costs all three.
func TestABatchStopsAskingOnceAChunkShowsNoClaim(t *testing.T) {
	api, f, _ := neverHeldFixture(t)
	ctx := as(core.WithTenant(context.Background(), "A"), personClaims())
	batch, err := api.CreateCommandBatch(ctx, batchRequest("first", deviceTokens(1201)))
	require.NoError(t, err)
	require.Equal(t, 1201, batch.Accepted)
	calls := f.asked()
	require.Len(t, calls, 1)
	require.Len(t, calls[0].devices, 500)
	rows := commandsOf(t, api, ctx, "first")
	require.Len(t, rows, 1201)
	for _, c := range rows {
		requireEvidence(t, c, "ADMITTED", 0)
	}
	m := api.ControlEvidenceMetrics.devices
	require.Equal(t, float64(500), counterValue(t, m, evidencePathBatch, evidenceRecorded))
	require.Equal(t, float64(701), counterValue(t, m, evidencePathBatch, evidenceShortCircuit))

	_, err = api.CreateCommandBatch(ctx, batchRequest("second", deviceTokens(1201)))
	require.NoError(t, err)
	require.Len(t, f.asked(), 1, "a batch inside the window asked")
	require.Equal(t, float64(1902), counterValue(t, m, evidencePathBatch, evidenceShortCircuit))
	for _, c := range commandsOf(t, api, ctx, "second") {
		requireEvidence(t, c, "ADMITTED", 0)
	}

	held, asked, _ := neverHeldFixture(t)
	asked.script(answerAll(control.CodeControlHold, 2))
	_, err = held.CreateCommandBatch(ctx, batchRequest("held", deviceTokens(1201)))
	require.NoError(t, err)
	require.Len(t, asked.asked(), 3, "a tenant that holds a claim was not asked about every chunk")
	for _, c := range commandsOf(t, held, ctx, "held") {
		requireEvidence(t, c, control.CodeControlHold, 2)
	}
}

// TestARememberedTenantIsStampedEvenWithNoTimeToAsk: a caller with less left than the floor is
// not asked for, and without the short-circuit records nothing. Stamping from memory takes no
// time from it, so it is served.
func TestARememberedTenantIsStampedEvenWithNoTimeToAsk(t *testing.T) {
	api, f, _ := neverHeldFixture(t)
	enqueueOne(t, api, "A")
	ctx, cancel := context.WithTimeout(core.WithTenant(context.Background(), "A"), 100*time.Millisecond)
	defer cancel()
	evidence := api.controlEvidenceFor(ctx, evidencePathSingle, []string{"dev-x"}, "reboot", ControlEffect{}, true)
	got := observedEnqueueEvidence(evidence, "dev-x")
	require.Equal(t, map[string]ControlEvidence{"dev-x": neverHeldEvidence}, got)
	require.Len(t, f.asked(), 1)
}

// TestTheShortCircuitIsOffWhenItsWindowIsNegative: every command asks, and nothing is remembered.
func TestTheShortCircuitIsOffWhenItsWindowIsNegative(t *testing.T) {
	api, f, _ := neverHeldFixture(t)
	api.ControlEvidenceNeverHeldTTL = -1
	for i := 0; i < 3; i++ {
		requireEvidence(t, enqueueOne(t, api, "A"), "ADMITTED", 0)
	}
	require.Len(t, f.asked(), 3)
	require.Zero(t, api.neverHeld.size())
}

// TestTheNeverHeldTableIsBounded: it never holds more than neverHeldMaxTenants tenants. A tenant
// that does not fit is not remembered (it keeps asking); a tenant already in it is refreshed;
// and room is made from entries that have expired, never from live ones.
func TestTheNeverHeldTableIsBounded(t *testing.T) {
	api := NewApi(nil)
	api.ControlEvidence = readerFunc(func(_ context.Context, devices []string) (ControlEvidenceAnswer, error) {
		return answerAll("ADMITTED", 0)(evidenceCall{devices: devices})
	})
	clock := &evidenceClock{now: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)}
	api.controlEvidenceNow = func() time.Time { return clock.now }
	holds := func(tenant string) bool {
		proof := api.cachedNeverHeld(tenant, DefaultControlEvidenceNeverHeldTTL, []string{"dev"}, "reboot", ControlEffect{})
		return proof.entry != nil
	}
	warm := func(tenant string) { readNeverHeldForTest(api, tenant, "dev", false) }
	for i := 0; i < neverHeldMaxTenants; i++ {
		warm(fmt.Sprintf("tenant-%d", i))
	}
	require.Equal(t, neverHeldMaxTenants, api.neverHeld.size())

	warm("one-too-many")
	require.Equal(t, neverHeldMaxTenants, api.neverHeld.size(), "the table grew past its bound")
	require.False(t, holds("one-too-many"))
	require.True(t, holds("tenant-0"), "a live entry was evicted to make room")

	clock.advance(time.Second)
	warm("tenant-0")
	clock.advance(DefaultControlEvidenceNeverHeldTTL - time.Second)
	require.True(t, holds("tenant-0"), "a tenant already in a full table was not refreshed")

	// Everything but tenant-0 has expired: the next tenant fits, and the expired are gone.
	warm("after")
	require.True(t, holds("after"))
	require.Equal(t, 2, api.neverHeld.size())

	clock.advance(DefaultControlEvidenceNeverHeldTTL)
	require.False(t, holds("after"))
	require.Equal(t, 1, api.neverHeld.size())
}

// TestTheDefaultWindowIsWithinTheRuledRange: between one and five seconds, and what an Api with
// nothing set uses.
func TestTheDefaultWindowIsWithinTheRuledRange(t *testing.T) {
	require.GreaterOrEqual(t, DefaultControlEvidenceNeverHeldTTL, time.Second)
	require.LessOrEqual(t, DefaultControlEvidenceNeverHeldTTL, 5*time.Second)
	window, on := (&Api{}).neverHeldWindow()
	require.True(t, on)
	require.Equal(t, DefaultControlEvidenceNeverHeldTTL, window)
}
