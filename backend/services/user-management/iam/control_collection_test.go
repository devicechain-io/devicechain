// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/stretchr/testify/require"
)

// readinessPeers serves the real scanners. Each owner admits its store reads
// through a real journal, so the production spacing between two reads applies
// in real time. Only the evidence itself is made up.
type readinessPeers struct {
	mu       sync.Mutex
	pods     func() cr.Census
	journals map[string]*cj.Journal
	refuse   func(ctx context.Context, area string, probe bool) error
	asked    []string
}

func (p *readinessPeers) QueryWithServiceToken(ctx context.Context, url, tenant, _ string, vars map[string]any, out any, uid string) error {
	v := p.pods()
	probe := vars["probe"] == true
	for _, area := range []string{cj.DeviceManagement, cj.CommandDelivery} {
		if !slices.ContainsFunc(v.Writers[area], func(w cr.Writer) bool { return w.UID == uid && strings.Contains(url, w.IP) }) {
			continue
		}
		p.mu.Lock()
		p.asked = append(p.asked, area)
		p.mu.Unlock()
		if p.refuse != nil {
			if err := p.refuse(ctx, area, probe); err != nil {
				return err
			}
		}
		if !probe {
			// This journal has no store. Its admission still runs first.
			_, err := p.journals[area].ReadReadiness(core.WithTenant(ctx, tenant), tenant, cj.GuardContract{}, nil)
			if !errors.Is(err, cj.ErrStoreUnavailable) {
				return err
			}
		}
		e := v.Evidence[area]
		e.WriterUID = uid
		data, err := json.Marshal(map[string]any{"controlAdmissionReadinessEvidence": e})
		if err != nil {
			return err
		}
		return json.Unmarshal(data, out)
	}
	return fmt.Errorf("no pod at %s", url)
}

func servePeers(c *Coordinator, pods func() cr.Census) *readinessPeers {
	p := &readinessPeers{pods: pods, journals: map[string]*cj.Journal{cj.DeviceManagement: {}, cj.CommandDelivery: {}}}
	issue := func(_, _, uid string) (auth.IssuedToken, error) { return auth.IssuedToken{Token: uid}, nil }
	inventory := func(context.Context) (map[string][]cr.Writer, error) { return pods().Writers, nil }
	at := config.ServiceEndpoint{Port: 8080}
	scan := cr.NewScanner(p, issue, inventory, at, at)
	c.scan = func(ctx context.Context, tenant, revision string) cr.Census {
		v := scan(ctx, tenant, revision)
		// This build's own switch is off. That is not evidence about an owner.
		v.Blockers = slices.DeleteFunc(v.Blockers, func(b cj.ReadinessBlocker) bool { return b.Area == "core" })
		return v
	}
	c.capable = cr.NewCapabilities(p, issue, inventory, at, at)
	return p
}

// lostRoute leaves a committed activation with a recovery decision and no hold.
func lostRoute(t *testing.T, steps int) (*Coordinator, *fakeAbortOwners, ControlRequest, func() cr.Census) {
	t.Helper()
	c, f, in := abortFixture(t, steps)
	c.scan = withoutRoute(f.census)
	if steps == 6 {
		var released journalRequest
		require.NoError(t, f.db.Take(&released).Error)
		require.NoError(t, c.fenceRelease(t.Context(), released, "EXCLUSION_LOST"))
	} else {
		require.ErrorContains(t, c.Resume(t.Context()), errActivationFenced.Error())
		ExpireLeaseForTest(t, c.store)
	}
	f.hold = func(cj.DeliveryOperation) error { return nil }
	back := requested(in.Tenant)
	back.RequestID, back.Target = "back", control.ModeShadow
	back.ExpectedRevision, back.ExpectedEffectiveRevision = 2, 2
	return c, f, back, func() cr.Census { return withoutRoute(f.census)(t.Context(), in.Tenant, "") }
}

func (f *fakeAbortOwners) recovery(t *testing.T) deliveryRecovery {
	t.Helper()
	var d deliveryRecovery
	require.NoError(t, f.db.Take(&d).Error)
	return d
}

func TestRecoveryFitsTheOwnersReadinessSpacing(t *testing.T) {
	ctx := t.Context()
	c, f, back, pods := lostRoute(t, 3)
	servePeers(c, pods)
	require.NoError(t, c.Resume(ctx), "one pass collects both holds and takes the next step")
	d := f.recovery(t)
	require.NotEmpty(t, d.DeviceHoldAck)
	require.NotEmpty(t, d.CommandHoldAck)

	c.scan, c.capable = withoutRoute(f.census), scannedCapabilities(c)
	_, err := c.Request(ctx, back)
	require.NoError(t, err)
	for range 7 {
		require.NoError(t, c.Resume(ctx))
	}
	status, err := c.Request(ctx, back)
	require.NoError(t, err)
	require.Equal(t, releaseActivation, status.Phase)
	require.Empty(t, f.lifts)
	servePeers(c, pods)
	require.NoError(t, c.Resume(ctx), "one pass reads both stores once and confirms both lifts")
	require.Len(t, f.lifts, 2)
	status, err = c.Request(ctx, back)
	require.NoError(t, err)
	require.Equal(t, completeActivation, status.Phase)
}

func TestHoldNeedsOnlyItsOwnOwner(t *testing.T) {
	const dm, cd = cj.DeviceManagement, cj.CommandDelivery
	for _, tc := range []struct{ name, area, peer string }{
		{"command-delivery unreachable", dm, cd},
		{"device-management unreachable", cd, dm},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, f, _, pods := lostRoute(t, 3)
			p := servePeers(c, func() cr.Census {
				v := pods()
				// Enough silent replicas to use up a whole scan.
				w := v.Writers[tc.peer][0]
				v.Writers[tc.peer] = nil
				for i := range 8 {
					w.UID, w.Name, w.IP = fmt.Sprint(tc.peer, i), fmt.Sprint(tc.peer, i), fmt.Sprintf("127.0.1.%d", i+1)
					v.Writers[tc.peer] = append(v.Writers[tc.peer], w)
				}
				return v
			})
			p.refuse = func(ctx context.Context, area string, _ bool) error {
				if area == tc.peer {
					<-ctx.Done()
					return ctx.Err()
				}
				return nil
			}
			var held []string
			f.hold = func(op cj.DeliveryOperation) error {
				held = append(held, op.Boot.Area)
				if tc.area == dm {
					p.mu.Lock()
					defer p.mu.Unlock()
					require.NotContains(t, p.asked, cd, "device-management's hold does not contact its peer")
				}
				return nil
			}
			require.Error(t, c.Resume(t.Context()))
			require.Equal(t, []string{tc.area}, held)
			d := f.recovery(t)
			mine, _ := d.holdAck(tc.area)
			peer, _ := d.holdAck(tc.peer)
			require.NotEmpty(t, mine)
			require.Empty(t, peer)
		})
	}
	t.Run("unsettled send", func(t *testing.T) {
		c, f, _, pods := lostRoute(t, 3)
		p := servePeers(c, pods)
		p.refuse = func(_ context.Context, area string, probe bool) error {
			if area == cd && !probe {
				return errors.New("dispatch is not idle")
			}
			return nil
		}
		require.Error(t, c.Resume(t.Context()))
		d := f.recovery(t)
		require.NotEmpty(t, d.DeviceHoldAck)
		require.NotEmpty(t, d.CommandHoldAck, "a hold protects against the send that has not settled")
		var r journalRequest
		require.NoError(t, f.db.Take(&r).Error)
		require.Equal(t, commitActivation, r.Phase, "finishing still needs the store evidence")
	})
}

// lateHoldKeys lets the owner answer in time, then holds the signature of
// the stored answer back until the request has expired.
type lateHoldKeys struct {
	cr.Keys
	deadline *time.Time
}

func (k lateHoldKeys) Sign(ctx context.Context, purpose cj.ActivationPurpose, raw []byte) ([]byte, error) {
	switch purpose {
	case cj.PurposeContinuity:
		var s cj.Continuity
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, err
		}
		s.Deadline = time.Now().UTC().Truncate(time.Microsecond).Add(250 * time.Millisecond)
		*k.deadline = s.Deadline
		var err error
		if raw, err = s.Encode(); err != nil {
			return nil, err
		}
	case cj.PurposeStoredReceipt:
		<-time.After(time.Until(*k.deadline) + time.Millisecond)
	}
	return k.Keys.Sign(ctx, purpose, raw)
}

func TestExpiredHoldAnswerIsNotStored(t *testing.T) {
	for _, steps := range []int{3, 6} {
		for name, wrap := range map[string]func(cr.Keys) cr.Keys{
			"answered late": func(k cr.Keys) cr.Keys { return expiredReturnKeys{k} },
			"stored late":   func(k cr.Keys) cr.Keys { return lateHoldKeys{k, new(time.Time)} },
		} {
			t.Run(fmt.Sprint(name, " ", steps), func(t *testing.T) {
				ctx := t.Context()
				c, f, _, _ := lostRoute(t, steps)
				var calls int
				f.hold = func(cj.DeliveryOperation) error { calls++; return nil }
				keys := c.keys
				c.keys = wrap(keys)
				require.Error(t, c.Resume(ctx))
				require.NotZero(t, calls)
				d := f.recovery(t)
				require.Empty(t, d.DeviceHoldAck)
				require.Empty(t, d.CommandHoldAck)
				c.keys = keys
				ExpireLeaseForTest(t, c.store)
				require.NoError(t, c.Resume(ctx))
				d = f.recovery(t)
				require.NotEmpty(t, d.DeviceHoldAck)
				require.NotEmpty(t, d.CommandHoldAck)
			})
		}
	}
}

func TestCorruptedHoldAnswerStopsRecovery(t *testing.T) {
	for _, steps := range []int{3, 6} {
		for _, area := range []string{cj.DeviceManagement, cj.CommandDelivery} {
			t.Run(fmt.Sprint(steps, area), func(t *testing.T) {
				ctx := t.Context()
				c, f, back, _ := lostRoute(t, steps)
				collected := f.recovery(t)
				if steps == 6 {
					require.NoError(t, c.Resume(ctx))
				} else {
					OnOwnerCallForTest(c, func() { t.Fatal("stop") })
					f.hold = func(op cj.DeliveryOperation) error { return nil }
					f.fail = "lost " + cj.CommandDelivery
					require.Error(t, c.Resume(ctx))
					ExpireLeaseForTest(t, c.store)
					f.fail = ""
				}
				_, err := c.Request(ctx, back)
				require.NoError(t, err)
				_, column := collected.holdAck(area)
				ack, _ := f.recovery(t).holdAck(cj.DeviceManagement)
				ack[len(ack)-1] ^= 1
				require.NoError(t, f.db.Model(&collected).UpdateColumn(column, ack).Error)
				f.hold = func(cj.DeliveryOperation) error { t.Fatal("asked an owner past corrupted evidence"); return nil }
				require.ErrorContains(t, c.Resume(ctx), errActivationFenced.Error())
				status, err := c.Request(ctx, back)
				require.NoError(t, err)
				require.Equal(t, "QUEUED", status.Phase)
			})
		}
	}
}

func TestOverlappingCollectors(t *testing.T) {
	for _, queued := range []bool{false, true} {
		t.Run(fmt.Sprint("queued return ", queued), func(t *testing.T) {
			ctx := t.Context()
			c, f, back, _ := lostRoute(t, 6)
			if queued {
				_, err := c.Request(ctx, back)
				require.NoError(t, err)
			}
			other := testCoordinator(NewStore(c.store.db))
			other.worker, other.discovery, other.scan = "other", f, c.scan
			var calls int
			f.hold = func(cj.DeliveryOperation) error {
				if calls++; calls == 1 {
					// The other replica finishes everything while this answer is late.
					require.NoError(t, other.Resume(ctx))
				}
				return nil
			}
			require.ErrorContains(t, c.Resume(ctx), errActivationFenced.Error())
			require.Equal(t, 3, calls)
			d := f.recovery(t)
			require.NotEmpty(t, d.DeviceHoldAck)
			require.NotEmpty(t, d.CommandHoldAck)
			var rows []journalRequest
			require.NoError(t, f.db.Order("epoch").Find(&rows).Error)
			if !queued {
				require.Len(t, rows, 1)
				return
			}
			require.Len(t, rows, 2)
			require.Equal(t, prepareActivation, rows[1].Phase)
		})
	}
}
