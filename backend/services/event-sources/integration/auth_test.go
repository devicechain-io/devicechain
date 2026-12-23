// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package integration

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-microservice/integrationcodec"
	"github.com/stretchr/testify/require"
)

// fakeBackend is a Backend with a scripted device-management behind it.
type fakeBackend struct {
	mu sync.Mutex
	// good maps "tenant/integration" to the one bearer token that authenticates.
	good map[string]string
	// disabled lists integrations whose token matches but that are switched off.
	disabled map[string]bool
	down     bool

	authCalls    atomic.Int64
	block        chan struct{}
	entered      chan struct{}
	resolveCalls atomic.Int64
	failures     atomic.Int64
	undecoded    []undecodedCall
	resolve      func(scheme, value string) (Resolution, error)
	// resolveBearer, when set, answers by the bearer the lookup was asked with.
	resolveBearer func(bearer string) (Resolution, error)
}

type undecodedCall struct {
	tenant, integration, bearer string
	count                       int
	sample                      string
}

func newFakeBackend() *fakeBackend {
	return &fakeBackend{good: map[string]string{"acme/cs": "right-token"}, disabled: map[string]bool{}}
}

func (f *fakeBackend) Auth(ctx context.Context, tenant, integration, bearer string) (*integrationcodec.Descriptor, error) {
	f.authCalls.Add(1)
	if f.entered != nil {
		select {
		case f.entered <- struct{}{}:
		default:
		}
	}
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return nil, errors.New("device-management is unreachable")
	}
	if want, ok := f.good[tenant+"/"+integration]; !ok || want != bearer {
		return nil, nil
	}
	d := &integrationcodec.Descriptor{Token: integration, Type: integrationcodec.ChirpStackV4, Enabled: !f.disabled[tenant+"/"+integration], Identity: "DEV_EUI"}
	return d, d.Prepare()
}

func (f *fakeBackend) Resolve(_ context.Context, _, _, bearer, scheme, value string) (Resolution, error) {
	f.resolveCalls.Add(1)
	if f.resolveBearer != nil {
		return f.resolveBearer(bearer)
	}
	if f.resolve != nil {
		return f.resolve(scheme, value)
	}
	return Resolution{Outcome: Resolved, DeviceToken: "dev-" + value}, nil
}

func (f *fakeBackend) RecordUndecoded(_ context.Context, tenant, integration, bearer string, count int, sample string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return errors.New("device-management is unreachable")
	}
	f.undecoded = append(f.undecoded, undecodedCall{tenant, integration, bearer, count, sample})
	return nil
}

func (f *fakeBackend) RecordAuthFailure(context.Context, string, string) error {
	f.failures.Add(1)
	return nil
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *clock { return &clock{t: time.Date(2026, 10, 26, 12, 0, 0, 0, time.UTC)} }
func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}
func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func newAuth(f *fakeBackend, c *clock, mutate ...func(*AuthConfig)) *Authenticator {
	cfg := AuthConfig{Now: c.now}
	for _, m := range mutate {
		m(&cfg)
	}
	return NewAuthenticator(f, cfg)
}

func TestARightTokenIsServedFromMemoryUntilItIsStale(t *testing.T) {
	f, c := newFakeBackend(), newClock()
	a := newAuth(f, c)
	ctx := context.Background()

	got, err := a.Check(ctx, "acme", "cs", "right-token")
	require.NoError(t, err)
	require.True(t, got.Descriptor.Enabled)
	require.False(t, got.Stale)
	require.EqualValues(t, 1, f.authCalls.Load())

	c.advance(59 * time.Second)
	_, err = a.Check(ctx, "acme", "cs", "right-token")
	require.NoError(t, err)
	require.EqualValues(t, 1, f.authCalls.Load(), "inside the window device-management is not asked")

	c.advance(2 * time.Second)
	_, err = a.Check(ctx, "acme", "cs", "right-token")
	require.NoError(t, err)
	require.EqualValues(t, 2, f.authCalls.Load(), "past the window it is asked again")
}

// A caller whose request is cancelled stops waiting at once, while the flight it started is
// detached from that cancellation, finishes, and its answer serves the next caller.
func TestAWaiterWhoseRequestIsCancelledStopsWaitingAndTheFlightCarriesOn(t *testing.T) {
	f, c := newFakeBackend(), newClock()
	f.block = make(chan struct{})
	f.entered = make(chan struct{}, 1)
	var once sync.Once
	release := func() { once.Do(func() { close(f.block) }) }
	t.Cleanup(release)
	a := newAuth(f, c)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	aDone := make(chan error, 1)
	go func() {
		_, err := a.Check(ctx, "acme", "cs", "right-token")
		aDone <- err
	}()
	select {
	case <-f.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("device-management Auth was not entered")
	}
	cancel()
	select {
	case err := <-aDone:
		require.ErrorIs(t, err, context.Canceled)
		require.Equal(t, context.Canceled, err, "cancellation is returned unwrapped")
	case <-time.After(2 * time.Second):
		t.Fatal("a cancelled caller stayed blocked on the device-management flight")
	}

	release()
	require.Eventually(t, func() bool {
		e, ok := a.lookup(cacheKey("acme", "cs", "right-token"), c.now())
		return ok && e.desc != nil
	}, 5*time.Second, 5*time.Millisecond, "the flight was cancelled with the caller that stopped waiting; nothing was remembered")

	got, err := a.Check(context.Background(), "acme", "cs", "right-token")
	require.NoError(t, err)
	require.NotNil(t, got.Descriptor)
	require.False(t, got.Stale)
	require.EqualValues(t, 1, f.authCalls.Load(), "the remembered answer serves the next caller; the flight was asked once")
}

func TestAWrongOrUnknownTokenIsOneAnswer(t *testing.T) {
	f, c := newFakeBackend(), newClock()
	a := newAuth(f, c)
	for name, call := range map[string]func() error{
		"wrong token":         func() error { _, err := a.Check(context.Background(), "acme", "cs", "wrong"); return err },
		"unknown integration": func() error { _, err := a.Check(context.Background(), "acme", "nope", "right-token"); return err },
		"another tenant":      func() error { _, err := a.Check(context.Background(), "globex", "cs", "right-token"); return err },
	} {
		require.ErrorIs(t, call(), ErrUnauthorized, name)
	}
}

// A SPRAY OF BAD TOKENS. The bucket is taken BEFORE device-management is asked, so the spray is
// bounded to the burst however many requests it makes, and the integration's good traffic, which
// is served from memory, is untouched.
func TestASprayOfBadTokensIsBoundedBeforeItReachesDeviceManagementAndLeavesGoodTrafficAlone(t *testing.T) {
	f, c := newFakeBackend(), newClock()
	a := newAuth(f, c)
	ctx := context.Background()

	// The paired positive: the right token authenticates and is now remembered.
	_, err := a.Check(ctx, "acme", "cs", "right-token")
	require.NoError(t, err)
	before := f.authCalls.Load()

	unauthorized, limited := 0, 0
	for i := 0; i < 1000; i++ {
		_, err := a.Check(ctx, "acme", "cs", fmt.Sprintf("guess-%d", i))
		switch {
		case errors.Is(err, ErrUnauthorized):
			unauthorized++
		case errors.Is(err, ErrLimited):
			limited++
		default:
			t.Fatalf("unexpected answer %v", err)
		}
	}
	require.Equal(t, 30, unauthorized, "exactly the burst reached device-management")
	require.Equal(t, 970, limited)
	require.EqualValues(t, 30, f.authCalls.Load()-before, "device-management was asked 30 times, not 1000")

	got, err := a.Check(ctx, "acme", "cs", "right-token")
	require.NoError(t, err, "the good token, remembered, is untouched by the spray")
	require.False(t, got.Stale)

	// Another integration of the same tenant has a bucket of its own.
	f.good["acme/other"] = "other-token"
	_, err = a.Check(ctx, "acme", "other", "other-token")
	require.NoError(t, err)

	// The bucket refills at one a second.
	c.advance(5 * time.Second)
	_, err = a.Check(ctx, "acme", "cs", "guess-again")
	require.ErrorIs(t, err, ErrUnauthorized)
}

// Past the freshness window and with the bucket spent, the integration's good token is re-asked
// without being charged (only device-management can have made it remembered); a token NEVER SEEN
// is refused (429) while the spray lasts, because the credential was not even checked. That
// residual is documented: a right token first presented during an active spray waits it out.
func TestAGoodTokenIsNotLockedOutByASprayThatEmptiedTheBucket(t *testing.T) {
	f, c := newFakeBackend(), newClock()
	a := newAuth(f, c)
	ctx := context.Background()
	_, err := a.Check(ctx, "acme", "cs", "right-token")
	require.NoError(t, err)
	for i := 0; i < 40; i++ {
		_, _ = a.Check(ctx, "acme", "cs", fmt.Sprintf("guess-%d", i))
	}
	c.advance(61 * time.Second) // stale now, but the bucket has refilled one token a second...
	for i := 0; i < 40; i++ {   // ...so spend it again
		_, _ = a.Check(ctx, "acme", "cs", fmt.Sprintf("more-%d", i))
	}
	got, err := a.Check(ctx, "acme", "cs", "right-token")
	require.NoError(t, err)
	require.False(t, got.Stale, "a remembered token is re-asked without being charged, so the spent bucket does not matter")

	// A token never seen before, with the bucket spent, is refused unchecked.
	f.good["acme/cs"] = "rotated-token"
	_, err = a.Check(ctx, "acme", "cs", "rotated-token")
	require.ErrorIs(t, err, ErrLimited)
}

func TestARightTokenGivesItsChargeBack(t *testing.T) {
	f, c := newFakeBackend(), newClock()
	a := newAuth(f, c)
	for i := 0; i < 200; i++ {
		f.good[fmt.Sprintf("acme/i%d", i)] = "tok"
	}
	// 200 distinct right tokens, far more than the burst, all pass: each paid and was refunded.
	for i := 0; i < 200; i++ {
		_, err := a.Check(context.Background(), "acme", fmt.Sprintf("i%d", i), "tok")
		require.NoError(t, err)
	}
	// And the same integration, many cold-cache right tokens in a row.
	for i := 0; i < 100; i++ {
		tok := fmt.Sprintf("t%d", i)
		f.mu.Lock()
		f.good["acme/cs"] = tok
		f.mu.Unlock()
		_, err := a.Check(context.Background(), "acme", "cs", tok)
		require.NoError(t, err, "right token %d was charged as a bad one", i)
	}
}

func TestWhenDeviceManagementIsDownTheLastKnownGoodAnswerIsServedForFifteenMinutes(t *testing.T) {
	f, c := newFakeBackend(), newClock()
	a := newAuth(f, c)
	ctx := context.Background()
	_, err := a.Check(ctx, "acme", "cs", "right-token")
	require.NoError(t, err)

	f.mu.Lock()
	f.down = true
	f.mu.Unlock()

	c.advance(2 * time.Minute)
	got, err := a.Check(ctx, "acme", "cs", "right-token")
	require.NoError(t, err)
	require.True(t, got.Stale)

	c.advance(12 * time.Minute) // 14 minutes in
	got, err = a.Check(ctx, "acme", "cs", "right-token")
	require.NoError(t, err)
	require.True(t, got.Stale)

	c.advance(2 * time.Minute) // 16 minutes in
	_, err = a.Check(ctx, "acme", "cs", "right-token")
	require.ErrorIs(t, err, ErrUnavailable, "past fifteen minutes there is no answer to serve")

	// With nothing ever held, an outage is 503 for a token that might well be right.
	_, err = a.Check(ctx, "acme", "cs", "another-right-token")
	require.ErrorIs(t, err, ErrUnavailable)

	// An outage is not the sender's fault: it never drained the bucket.
	f.mu.Lock()
	f.down = false
	f.mu.Unlock()
	for i := 0; i < 30; i++ {
		_, err = a.Check(ctx, "acme", "cs", fmt.Sprintf("guess-%d", i))
		require.ErrorIs(t, err, ErrUnauthorized, "attempt %d", i)
	}
}

func TestADisabledIntegrationsTokenIsValidAndItsDescriptorSaysSo(t *testing.T) {
	f, c := newFakeBackend(), newClock()
	f.disabled["acme/cs"] = true
	a := newAuth(f, c)
	got, err := a.Check(context.Background(), "acme", "cs", "right-token")
	require.NoError(t, err, "disabled is not a failed credential")
	require.False(t, got.Descriptor.Enabled)
	for i := 0; i < 100; i++ {
		_, err = a.Check(context.Background(), "acme", "cs", "right-token")
		require.NoError(t, err)
	}
}

func TestForgetDropsARememberedAnswer(t *testing.T) {
	f, c := newFakeBackend(), newClock()
	a := newAuth(f, c)
	_, err := a.Check(context.Background(), "acme", "cs", "right-token")
	require.NoError(t, err)
	a.Forget("acme", "cs", "right-token")
	_, err = a.Check(context.Background(), "acme", "cs", "right-token")
	require.NoError(t, err)
	require.EqualValues(t, 2, f.authCalls.Load())
}

func TestAuthForgetInvalidatesPendingRefresh(t *testing.T) {
	for _, tc := range []struct {
		name string
		down bool
	}{
		{"successful response", false},
		{"stale fallback", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f, c := newFakeBackend(), newClock()
				a := newAuth(f, c)
				check := func() error {
					_, err := a.Check(t.Context(), "acme", "cs", "right-token")
					return err
				}
				require.NoError(t, check())
				c.advance(time.Minute)
				f.block, f.down = make(chan struct{}), tc.down
				done := make(chan error, 1)
				go func() { done <- check() }()
				synctest.Wait()
				require.EqualValues(t, 2, f.authCalls.Load())
				a.Forget("acme", "cs", "right-token")
				close(f.block)
				require.ErrorIs(t, <-done, ErrUnauthorized)
				require.True(t, a.WouldAsk("acme", "cs", "right-token"))

				f.down = false
				f.good["acme/cs"] = "replacement"
				require.ErrorIs(t, check(), ErrUnauthorized)
				require.EqualValues(t, 3, f.authCalls.Load())
			})
		})
	}
}

func TestAuthForgetSeparatesWaitersAndProtectsNewAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeBackend()
		f.good["acme/cs-backup"] = "right-token"
		a := newAuth(f, newClock())
		check := func() error {
			_, err := a.Check(t.Context(), "acme", "cs", "right-token")
			return err
		}
		gate := make(chan struct{})
		f.block = gate
		done, other := make(chan error, 1), make(chan error, 1)
		go func() { done <- check() }()
		go func() {
			_, err := a.Check(t.Context(), "acme", "cs-backup", "right-token")
			other <- err
		}()
		synctest.Wait()
		require.EqualValues(t, 2, f.authCalls.Load())
		a.Forget("acme", "cs", "right-token")

		// A new check can finish while both original calls are still blocked.
		f.block = nil
		require.NoError(t, check())
		require.EqualValues(t, 3, f.authCalls.Load())
		f.good["acme/cs"] = "replacement"
		close(gate)
		require.ErrorIs(t, <-done, ErrUnauthorized)
		require.NoError(t, <-other, "another integration's flight was detached")
		require.False(t, a.WouldAsk("acme", "cs-backup", "right-token"))
		require.NoError(t, check(), "the detached rejection evicted the new answer")
		require.EqualValues(t, 3, f.authCalls.Load())
	})
}

func TestAFailedAuthenticationIsMarkedOnTheIntegrationAtMostOnceAMinute(t *testing.T) {
	f, c := newFakeBackend(), newClock()
	a := newAuth(f, c)
	for i := 0; i < 5; i++ {
		_, _ = a.Check(context.Background(), "acme", "cs", fmt.Sprintf("guess-%d", i))
	}
	require.Eventually(t, func() bool { return f.failures.Load() == 1 }, time.Second, 5*time.Millisecond)
	c.advance(61 * time.Second)
	_, _ = a.Check(context.Background(), "acme", "cs", "guess-later")
	require.Eventually(t, func() bool { return f.failures.Load() == 2 }, time.Second, 5*time.Millisecond)
	require.Never(t, func() bool { return f.failures.Load() > 2 }, 50*time.Millisecond, 5*time.Millisecond)
}

// Integration names are chosen by the sender before any credential is checked, so the buckets
// are bounded: past the bound names share one, and a spray of invented names cannot grow memory.
func TestInventedNamesShareABoundedPoolOfBuckets(t *testing.T) {
	f, c := newFakeBackend(), newClock()
	a := newAuth(f, c, func(cfg *AuthConfig) { cfg.Buckets = 4 })
	for i := 0; i < 100; i++ {
		_, _ = a.Check(context.Background(), "acme", fmt.Sprintf("invented-%d", i), "x")
	}
	a.mu.Lock()
	n := len(a.buckets)
	a.mu.Unlock()
	require.LessOrEqual(t, n, 4)
	// The overflow bucket is bounded too: far fewer than 100 reached device-management.
	require.Less(t, f.authCalls.Load(), int64(100))
}

// 🔴 A SPRAY THAT OUTLASTS THE LAST-KNOWN-GOOD WINDOW. A remembered token is re-asked uncharged each
// time it goes stale, so refreshing keeps it remembered and the integration's good traffic is never
// locked out, however long the spray: here an hour, four times StaleMax.
func TestASpraySustainedLongerThanTheStaleWindowLeavesTheGoodTokenAccepted(t *testing.T) {
	f, c := newFakeBackend(), newClock()
	a := newAuth(f, c)
	ctx := context.Background()
	_, err := a.Check(ctx, "acme", "cs", "right-token")
	require.NoError(t, err)

	for second := 1; second <= 3600; second++ {
		c.advance(time.Second)
		for i := 0; i < 3; i++ { // three guesses a second, double what the bucket refills
			_, _ = a.Check(ctx, "acme", "cs", fmt.Sprintf("guess-%d-%d", second, i))
		}
		if second%61 == 0 {
			got, err := a.Check(ctx, "acme", "cs", "right-token")
			require.NoError(t, err, "at second %d", second)
			require.False(t, got.Stale, "at second %d", second)
		}
	}
	// And a token never seen before is refused for as long as the spray keeps the bucket empty.
	f.good["acme/cs"] = "rotated-token"
	_, err = a.Check(ctx, "acme", "cs", "rotated-token")
	require.ErrorIs(t, err, ErrLimited, "the documented residual")
}

// A full pool of buckets does not touch a known integration: its name is never sent to the shared
// overflow bucket, so a spray of invented names that emptied the overflow cannot refuse it.
func TestAFullPoolOfInventedNamesDoesNotAffectAKnownIntegration(t *testing.T) {
	f, c := newFakeBackend(), newClock()
	a := newAuth(f, c, func(cfg *AuthConfig) { cfg.Buckets = 4 })
	ctx := context.Background()
	_, err := a.Check(ctx, "acme", "cs", "right-token") // vouched for
	require.NoError(t, err)
	a.mu.Lock()
	delete(a.buckets, "acme\x00cs") // as if its bucket had been evicted
	a.mu.Unlock()

	for i := 0; i < 500; i++ { // fill the pool and empty the overflow bucket
		_, _ = a.Check(ctx, "acme", fmt.Sprintf("invented-%d", i), "x")
	}
	_, err = a.Check(ctx, "acme", "invented-final", "x")
	require.ErrorIs(t, err, ErrLimited, "the overflow bucket is empty")

	f.good["acme/cs"] = "rotated-token" // a token not remembered: it needs a bucket of its own
	got, err := a.Check(ctx, "acme", "cs", "rotated-token")
	require.NoError(t, err, "the known integration was sent to the exhausted overflow bucket")
	require.False(t, got.Stale)
	a.mu.Lock()
	require.LessOrEqual(t, len(a.buckets), 4+1)
	a.mu.Unlock()
}
