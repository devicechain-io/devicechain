// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package iam_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/identity"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/stretchr/testify/require"
)

// modelPass signs each renewal with the real key and then waits as long as an owner takes.
type modelPass struct {
	queues []chan []byte
	wg     sync.WaitGroup
	got    sync.Map // statement -> *sync.Map of writers
}

func openModel(ctx context.Context, keys *identity.ActivationSigner, writers map[string][]cr.Writer, tenants int, owner time.Duration, silent string) *modelPass {
	p := &modelPass{}
	for _, area := range []string{cj.DeviceManagement, cj.CommandDelivery} {
		for _, w := range writers[area] {
			q := make(chan []byte, tenants)
			p.queues = append(p.queues, q)
			p.wg.Go(func() {
				if w.Name == silent {
					time.Sleep(5 * time.Second) // the identify that never answers
					return
				}
				for s := range q {
					if _, err := keys.Sign(ctx, cj.PurposeRenew, s); err == nil {
						time.Sleep(owner)
						seen, _ := p.got.LoadOrStore(string(s), &sync.Map{})
						seen.(*sync.Map).Store(w.Name, true)
					}
				}
			})
		}
	}
	return p
}

func (p *modelPass) Send(s []byte) {
	for _, q := range p.queues {
		q <- s
	}
}

func (p *modelPass) Answered() map[string][]cr.Writer { return nil }

func (p *modelPass) Close() error {
	for _, q := range p.queues {
		close(q)
	}
	p.wg.Wait()
	return nil
}

// releasedFleet brings n tenants to a completed release, signed with the instance's real key,
// and returns two user-management pods that each have their own connections.
func releasedFleet(t *testing.T, n int) (*iam.Store, *identity.ActivationSigner, []string, []*iam.Coordinator) {
	t.Helper()
	s, mgr, in := iam.ClaimsPostgresForTest(t)
	ctx := t.Context()
	root := make([]byte, 32)
	_, err := rand.Read(root)
	require.NoError(t, err)
	vault, err := secrets.NewFromConfig(ctx, config.SecretsConfiguration{RootKey: base64.StdEncoding.EncodeToString(root)}, mgr.Database)
	require.NoError(t, err)
	keys := identity.NewActivationSigner(mgr, vault)
	names := append(iam.SeedTenantsForTest(t, s, n-1), in.Tenant)
	pods := []*iam.Coordinator{iam.ArmedCoordinatorForTest(s, keys), iam.ArmedCoordinatorForTest(iam.SecondPodForTest(t, s), keys)}
	for group := range slices.Chunk(names, 10) {
		iam.EndorseOwnersAgainForTest(pods[0])
		for _, name := range group {
			in.Tenant = name
			_, err = pods[0].Request(ctx, in)
			require.NoError(t, err)
		}
		for range 6 {
			require.NoError(t, pods[0].Resume(ctx))
		}
	}
	return s, keys, names, pods
}

// Two user-management pods renew the whole fleet at once, with the real journal, locks and key.
// DC_RENEW_TENANTS=500 gives the measured size. The default only checks who is renewed.
func TestRenewalPassCoversEveryReleasePostgres(t *testing.T) {
	number := func(key string, fallback int) int {
		if n, err := strconv.Atoi(os.Getenv(key)); err == nil {
			return n
		}
		return fallback
	}
	tenants, owner := number("DC_RENEW_TENANTS", 6), time.Duration(number("DC_RENEW_OWNER_MS", 1))*time.Millisecond
	ctx := t.Context()
	s, keys, names, pods := releasedFleet(t, tenants)
	for _, round := range []struct {
		silent  string
		changes bool // change policies all the while, and run the passes back to back
	}{{}, {silent: "two"}, {changes: true}} {
		silent := round.silent
		// How many sessions stand in line for the policy table, sampled while both pods run.
		sampling, stop := context.WithCancel(ctx)
		waits := make(chan [2]int64, 1)
		go func() {
			var samples, waiting int64
			for sampling.Err() == nil {
				var n int64
				if err := iam.SystemDBForTest(ctx, s).Raw(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock' AND wait_event = 'relation'`).Scan(&n).Error; err != nil {
					t.Errorf("sample: %v", err)
				}
				samples, waiting = samples+1, waiting+n
				time.Sleep(20 * time.Millisecond)
			}
			waits <- [2]int64{samples, waiting}
		}()
		var running sync.WaitGroup
		renew := func(i int, pod *iam.Coordinator) {
			var pass *modelPass
			started := time.Now()
			err := pod.RenewReleased(ctx, func(ctx context.Context, writers map[string][]cr.Writer, n int) iam.ReleasePass {
				pass = openModel(ctx, keys, writers, n, owner, silent)
				return pass
			})
			t.Logf("pod %d, silent %q: %d tenants in %s, owner %s", i, silent, tenants, time.Since(started), owner)
			if err != nil {
				t.Errorf("pass: %v", err)
				return
			}
			renewed := map[string]int{}
			pass.got.Range(func(statement, writers any) bool {
				payload, err := keys.Verify(iam.SystemDBForTest(ctx, s), cj.PurposeReleasedContinuity, []byte(statement.(string)))
				var c cj.Continuity
				if err != nil || json.Unmarshal(payload, &c) != nil {
					t.Errorf("unreadable statement: %v", err)
					return false
				}
				writers.(*sync.Map).Range(func(any, any) bool { renewed[c.TenantId]++; return true })
				return true
			})
			want := 3
			if silent != "" {
				want = 2
			}
			for _, name := range names {
				if renewed[name] != want {
					t.Errorf("%s: %d writers renewed, not %d", name, renewed[name], want)
				}
			}
		}
		for i, pod := range pods {
			running.Go(func() {
				renew(i, pod)
				if round.changes {
					renew(i, pod)
				}
			})
		}
		if round.changes {
			finished := make(chan struct{})
			go func() { running.Wait(); close(finished) }()
			changePolicies(t, s, finished)
		}
		running.Wait()
		stop()
		w := <-waits
		t.Logf("silent %q: %.1f sessions waiting for a table lock on average, %d samples", silent, float64(w[1])/float64(w[0]), w[0])
		require.Zero(t, iam.LossesForTest(t, s), "a pass recorded a loss")
	}
}

// changePolicies changes one tenant's policy, and tries to change the instance's, until the
// passes are finished. The first inserts beside the renewals' lock and the second asks for the
// table itself, so each has to get its turn between renewals that keep coming.
func changePolicies(t *testing.T, s *iam.Store, finished <-chan struct{}) {
	revision, changes, slowest := int64(1), 0, time.Duration(0)
	timed := func(change func(context.Context) error) error {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		started := time.Now()
		err := change(ctx)
		require.NoError(t, ctx.Err(), "a policy change starved behind the renewals")
		changes, slowest = changes+1, max(slowest, time.Since(started))
		return err
	}
	for {
		require.NoError(t, timed(func(ctx context.Context) error {
			next, err := s.SetControlAdmissionPolicy(ctx, "peer", control.ModeShadow, revision, "operator", "during a pass")
			revision = next.Revision
			return err
		}))
		require.Error(t, timed(func(ctx context.Context) error {
			_, err := s.SetInstanceControlAdmissionPolicy(ctx, control.ModeShadow, 0, "operator", "during a pass")
			return err
		}), "released tenants freeze the instance policy, which is checked under the lock")
		select {
		case <-finished:
			t.Logf("%d policy changes during the passes, the slowest took %s", changes, slowest)
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// A renewal checks every stored receipt, but reads the key that signed them once. It keeps
// nothing: after a rotation the next tenant is signed with the new key, its receipts by the
// retired one are still good, and a new statement by the retired one is refused.
func TestRenewalReadsAKeyOncePerTenantPostgres(t *testing.T) {
	s, keys, names, pods := releasedFleet(t, 3)
	db := iam.SystemDBForTest(t.Context(), s)
	signer := func(statement []byte, lookup cj.KeyLookup) (kid string, err error) {
		_, err = cj.VerifyActivationEvidence(cj.PurposeReleasedContinuity, statement, func(id string) (ed25519.PublicKey, error) {
			kid = id
			return lookup(id)
		})
		return kid, err
	}
	live := keys.CollectorKeys(db).Live
	before, reads := iam.ReleasedStatementForTest(t, pods[0], names[0])
	require.Equal(t, 2, reads, "the key to sign with, and the key that signed the receipts")
	old, err := signer(before, live)
	require.NoError(t, err)

	current, err := keys.Rotate(t.Context())
	require.NoError(t, err)
	require.NotEqual(t, old, current)
	_, err = signer(before, live)
	require.Error(t, err, "a statement by a retired key")
	for _, name := range names[1:] {
		after, reads := iam.ReleasedStatementForTest(t, pods[0], name)
		require.Equal(t, 2, reads, "%s", name)
		kid, err := signer(after, live)
		require.NoError(t, err)
		require.Equal(t, current, kid)
	}
}

// A pass that is too slow, or that is cut short, only makes a renewal late. It records no
// loss, and the next pass renews every tenant again.
func TestALateRenewalPassRecordsNoLossPostgres(t *testing.T) {
	s, keys, names, pods := releasedFleet(t, 3)
	iam.SlowPassForTest(t)
	renew := func(cut bool) (renewed int, err error) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		var pass *modelPass
		err = pods[0].RenewReleased(ctx, func(ctx context.Context, writers map[string][]cr.Writer, n int) iam.ReleasePass {
			pass = openModel(ctx, keys, writers, n, time.Millisecond, "")
			if cut {
				stop()
			}
			return pass
		})
		if pass != nil {
			pass.got.Range(func(any, any) bool { renewed++; return true })
		}
		return renewed, err
	}
	renewed, err := renew(false)
	require.NoError(t, err)
	require.Equal(t, len(names), renewed, "over the limit, but complete")
	renewed, err = renew(true)
	require.Error(t, err)
	require.Zero(t, renewed)
	require.Zero(t, iam.LossesForTest(t, s))
	renewed, err = renew(false)
	require.NoError(t, err)
	require.Equal(t, len(names), renewed)
	require.Zero(t, iam.LossesForTest(t, s))
}
