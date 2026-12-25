// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/stretchr/testify/require"
)

type passOwners struct {
	mu       sync.Mutex
	renewed  map[string][]string
	identify map[string]int
	send     func(ctx context.Context, ip, statement string) (bool, error)
	silent   string
}

func (o *passOwners) open(ctx context.Context, tenants int) *ReleasePass {
	o.renewed, o.identify = map[string][]string{}, map[string]int{}
	writers := map[string][]Writer{cj.DeviceManagement: {{Name: "dm-1", IP: "dm-1"}, {Name: "dm-2", IP: "dm-2"}},
		cj.CommandDelivery: {{Name: "cd-1", IP: "cd-1"}, {Name: "cd-2", IP: "cd-2"}}}
	return startPass(ctx, writers, tenants, &ReleasePass{
		identify: func(ctx context.Context, area string, w Writer) (AbortTarget, error) {
			o.mu.Lock()
			o.identify[w.Name]++
			o.mu.Unlock()
			if w.Name == o.silent {
				time.Sleep(ownerRequestTimeout)
				return AbortTarget{}, context.DeadlineExceeded
			}
			return AbortTarget{Boot: cj.OwnerBoot{Area: area, PodName: w.Name}}, nil
		},
		current: func(_ context.Context, _ string, w Writer) (Writer, error) { return w, nil },
		send: func(ctx context.Context, ip string, _ cj.OwnerBoot, statement []byte) (bool, error) {
			replaced, err := o.send(ctx, ip, string(statement))
			if err == nil {
				o.mu.Lock()
				defer o.mu.Unlock()
				o.renewed[ip] = append(o.renewed[ip], string(statement))
			}
			return replaced, err
		},
	})
}

// The slow owner answers in 20 ms: the time measured for two user-management pods that
// wait on one evidence connection, with some margin. One silent replica costs its own
// renewals and nothing else.
func TestReleasePassHoldsFiveHundredTenants(t *testing.T) {
	const tenants = 500
	for _, silent := range []string{"", "cd-2"} {
		t.Run("silent "+silent, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				o := &passOwners{silent: silent, send: func(context.Context, string, string) (bool, error) {
					time.Sleep(20 * time.Millisecond)
					return false, nil
				}}
				started := time.Now()
				pass := o.open(t.Context(), tenants)
				for i := range tenants {
					pass.Send([]byte(fmt.Sprint("t", i)))
				}
				err := pass.Close()
				require.LessOrEqual(t, time.Since(started), 10*time.Second)
				for _, w := range []string{"dm-1", "dm-2", "cd-1", "cd-2"} {
					require.Equal(t, 1, o.identify[w])
					if w != silent {
						require.Len(t, o.renewed[w], tenants)
					}
				}
				if silent == "" {
					require.NoError(t, err)
					return
				}
				var gone *SilentWriters
				require.ErrorAs(t, err, &gone)
				require.Equal(t, []string{"command-delivery/cd-2"}, gone.Writers)
				require.Equal(t, tenants, gone.Missed)
				require.Empty(t, o.renewed[silent])
			})
		})
	}
}

func TestReleasePassFailures(t *testing.T) {
	refuse := &net.OpError{Op: "dial", Err: errors.New("refused")}
	for name, tc := range map[string]struct {
		send     func(calls int, statement string) (bool, error)
		renewed  int
		identify int
		silent   bool
	}{
		"one tenant refused": {func(_ int, s string) (bool, error) {
			if s == "t3" {
				return false, cj.ErrOwnerProof
			}
			return false, nil
		}, 9, 1, false},
		"a short busy spell": {func(calls int, _ string) (bool, error) {
			if calls <= renewBusyLimit-1 {
				return false, cj.ErrStoreUnavailable
			}
			return false, nil
		}, 8, 1, true},
		"one tenant too slow": {func(_ int, s string) (bool, error) {
			return false, map[bool]error{true: context.DeadlineExceeded}[s == "t3"]
		}, 9, 1, true},
		"many tenants too slow": {func(calls int, _ string) (bool, error) {
			return false, map[bool]error{true: context.DeadlineExceeded}[calls%2 == 0]
		}, 3, 1, true},
		"busy for good": {func(int, string) (bool, error) { return false, cj.ErrStoreUnavailable }, 0, 1, true},
		"gone half way": {func(calls int, _ string) (bool, error) { return false, map[bool]error{true: refuse}[calls > 5] }, 5, 1, true},
		"no answer":     {func(int, string) (bool, error) { return false, context.DeadlineExceeded }, 0, 1, true},
		"replaced once": {func(calls int, _ string) (bool, error) {
			return calls == 4, map[bool]error{true: cj.ErrOwnerProof}[calls == 4]
		}, 10, 2, false},
		"replaced twice": {func(calls int, _ string) (bool, error) {
			return calls == 4 || calls > 6, map[bool]error{true: cj.ErrOwnerProof}[calls == 4 || calls > 6]
		}, 5, 2, true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				calls := 0
				o := &passOwners{send: func(_ context.Context, ip, statement string) (bool, error) {
					if ip != "cd-1" {
						return false, nil
					}
					calls++
					return tc.send(calls, statement)
				}}
				pass := o.open(t.Context(), 10)
				for i := range 10 {
					pass.Send([]byte(fmt.Sprint("t", i)))
				}
				err := pass.Close()
				require.Len(t, o.renewed["cd-1"], tc.renewed)
				require.Equal(t, tc.identify, o.identify["cd-1"])
				answered := slices.ContainsFunc(pass.Answered()[cj.CommandDelivery], func(w Writer) bool { return w.Name == "cd-1" })
				require.Equal(t, tc.renewed > 0, answered)
				for _, w := range []string{"dm-1", "dm-2", "cd-2"} {
					require.Len(t, o.renewed[w], 10, "another writer paid for this one")
				}
				var gone *SilentWriters
				require.Equal(t, tc.silent, errors.As(err, &gone))
				if tc.silent {
					require.Equal(t, 10-tc.renewed, gone.Missed, "every missed renewal is reported")
				} else {
					require.NoError(t, err)
				}
				require.LessOrEqual(t, calls, 11)
			})
		})
	}
	require.ErrorIs(t, (*OwnerClient)(nil).OpenPass(t.Context(), nil, 1).Close(), cj.ErrOwnerProof)
}

func TestPassReadsEachKeyOnce(t *testing.T) {
	reads := map[string]int{}
	keys := passKeys(cj.CollectorKeys{Live: func(kid string) (ed25519.PublicKey, error) {
		if reads[kid]++; kid == "retired" {
			return nil, cj.ErrOwnerProof
		}
		return ed25519.PublicKey(kid), nil
	}})
	for range 3 {
		got, err := keys.Live("current")
		require.NoError(t, err)
		require.Equal(t, ed25519.PublicKey("current"), got)
		_, err = keys.Live("retired")
		require.Error(t, err)
	}
	require.Equal(t, map[string]int{"current": 1, "retired": 3}, reads)
}

// A pass runs on writers that proved themselves. One that did not answer is left out, and
// anything a writer or the inventory positively shows stops the pass.
func TestRenewableNeedsOneProvenWriterInEachArea(t *testing.T) {
	good := func() Census {
		c := Census{Writers: map[string][]Writer{}, Evidence: map[string]cj.ReadinessEvidence{}, Blockers: []cj.ReadinessBlocker{}}
		for i, area := range []string{cj.UserManagement, cj.DeviceManagement, cj.CommandDelivery} {
			c.Writers[area] = []Writer{{Name: area, UID: area, IP: fmt.Sprintf("10.0.0.%d", i+1), ExpectedArea: true, Trusted: true}}
			c.Evidence[area] = cj.ReadinessEvidence{WriterProtocol: cj.WriterProtocol, CanEnforce: true,
				Transports: []string{"mqtt", "lwm2m", "http_pull", "sparkplug", "lpwan"}}
		}
		return c
	}
	require.True(t, good().Renewable())
	c := good()
	c.Blockers = append(c.Blockers, cj.ReadinessBlocker{Area: cj.CommandDelivery, Code: "WRITER_UNVERIFIED", Subject: "cd-2"})
	require.True(t, c.Renewable(), "one replica did not answer")
	for name, break_ := range map[string]func(*Census){
		"old writer": func(c *Census) { c.Blockers = append(c.Blockers, cj.ReadinessBlocker{Code: "LIVE_OLD_WRITER"}) },
		"no transport": func(c *Census) {
			c.Blockers = append(c.Blockers, cj.ReadinessBlocker{Code: "WRITER_TRANSPORT_UNSUPPORTED"})
		},
		"area silent": func(c *Census) { delete(c.Evidence, cj.CommandDelivery) },
		"cannot enforce": func(c *Census) {
			c.Evidence[cj.DeviceManagement] = cj.ReadinessEvidence{WriterProtocol: cj.WriterProtocol}
		},
		"unattested replica": func(c *Census) { c.Writers[cj.DeviceManagement][0].Trusted = false },
		"unproven issuer":    func(c *Census) { c.Writers[cj.UserManagement][0].Trusted = false },
		"no inventory":       func(c *Census) { c.Writers = nil },
	} {
		c := good()
		break_(&c)
		require.False(t, c.Renewable(), name)
	}
}
