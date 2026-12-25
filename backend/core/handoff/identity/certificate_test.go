// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	h "github.com/devicechain-io/dc-microservice/handoff"
)

type fixture struct {
	issuer  Certifier
	cluster *rsa.PrivateKey
	now     time.Time
	binding h.Binding
	ctx     context.Context
}

func setup(t *testing.T) fixture {
	t.Helper()
	key, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	cluster, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	return fixture{
		issuer:  Certifier{"um", key, "cluster", &cluster.PublicKey},
		cluster: cluster,
		now:     time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC),
		binding: h.Binding{
			Activation:     control.PolicyStamp{Tenant: "acme", Epoch: 7, Revision: 12},
			Incarnation:    31,
			DMErasureEpoch: 41,
			CDErasureEpoch: 82,
			PlacementGroup: 2,
			PlacementEpoch: 9,
			GateSequence:   3,
			RequestID:      "66de1d64-1640-4000-8800-55efeada196c",
		},
		ctx: core.WithTenant(t.Context(), "acme"),
	}
}

func (f fixture) grant(t *testing.T, from, to string, op h.Operation) (Grant, ed25519.PrivateKey) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	return Grant{
		Namespace:      "instance",
		ServiceAccount: "dc-" + from,
		AccountUID:     "sa-" + from,
		PodName:        from + "-1",
		Producer:       h.Producer{Workload: from, Release: "v2", PodUID: from + "-uid", BootID: "boot", KeyID: BootKeyID(pub)},
		PublicKey:      pub,
		Tenant:         "acme",
		Incarnation:    31,
		Lifecycle:      TenantActive,
		Operation:      op,
		Audience:       to,
		ValidUntil:     f.now.Add(time.Minute),
	}, key
}

func (f fixture) projection(t *testing.T, g Grant, audiences ...string) string {
	t.Helper()
	if len(audiences) == 0 {
		audiences = []string{WorkloadAudience}
	}
	claims := jwt.MapClaims{
		"iss": "cluster",
		"aud": audiences,
		"sub": "system:serviceaccount:" + g.Namespace + ":" + g.ServiceAccount,
		"iat": f.now.Unix(),
		"exp": f.now.Add(2 * time.Minute).Unix(),
		"kubernetes.io": map[string]any{
			"namespace":      g.Namespace,
			"serviceaccount": map[string]string{"name": g.ServiceAccount, "uid": g.AccountUID},
			"pod":            map[string]string{"name": g.PodName, "uid": g.Producer.PodUID},
		},
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodRS256, claims).SignedString(f.cluster)
	require.NoError(t, err)
	return token
}

func (f fixture) certify(t *testing.T, g Grant) (h.Certification, Expected) {
	t.Helper()
	c, err := f.issuer.Certify(f.projection(t, g), g, f.now)
	require.NoError(t, err)
	return c, Expected{
		Issuer: "um", Key: &f.issuer.Key.PublicKey, Producer: g.Producer, Audience: g.Audience, Binding: f.binding,
	}
}

func (f fixture) service(t *testing.T, name string, authority auth.Authority) (context.Context, string) {
	t.Helper()
	mint := auth.NewIssuer(f.issuer.Key, "um", 0, 0)
	token, err := mint.IssueService(name, []string{string(authority)}, "id")
	require.NoError(t, err)
	claims, err := auth.NewValidator(&f.issuer.Key.PublicKey).ValidateService(token.Token)
	require.NoError(t, err)
	return auth.WithClaims(f.ctx, claims), token.Token
}

func TestOldMintCannotCertifyOrCoordinate(t *testing.T) {
	f := setup(t)
	ctx, token := f.service(t, cd, auth.DeviceRead)
	require.NoError(t, auth.Authorize(ctx, auth.DeviceRead))
	require.Error(t, auth.Authorize(ctx, auth.CommandClaim))
	require.Equal(t, auth.CeilingOver, auth.CheckServiceCeiling(cd, []string{string(auth.CommandClaim)}).Verdict)
	for _, name := range []string{lwm, spark, lpwan, pull} {
		require.Equal(t, auth.CeilingWithin, auth.CheckServiceCeiling(name, []string{string(auth.CommandClaim)}).Verdict)
	}

	g, _ := f.grant(t, cd, dm, h.OpDrained)
	_, err := f.issuer.Certify(token, g, f.now)
	require.ErrorIs(t, err, ErrWorkload)
	_, want := f.certify(t, g)
	_, err = Verify(ctx, h.Envelope[h.Drained]{}, want, f.now, nil)
	require.ErrorIs(t, err, ErrCertificate)

	t.Setenv("DC_POD_UID", "writer")
	spoof, _ := f.service(t, auth.ReadinessCaller, auth.TenantRead)
	_, err = controljournal.AuthorizeReadinessEvidence(spoof, dm)
	require.ErrorIs(t, err, auth.ErrForbidden)
	mint := auth.NewIssuer(f.issuer.Key, "um", 0, 0)
	local, err := mint.IssueReadinessEvidence("acme", dm, "writer", "local")
	require.NoError(t, err)
	claims, err := auth.NewValidator(&f.issuer.Key.PublicKey).ValidateService(local.Token)
	require.NoError(t, err)
	_, err = controljournal.AuthorizeReadinessEvidence(auth.WithClaims(f.ctx, claims), dm)
	require.NoError(t, err)
	_, err = f.issuer.Certify(local.Token, g, f.now)
	require.ErrorIs(t, err, ErrWorkload)
	require.False(t, controljournal.ReadinessProbe("acme").CanEnforce)
}

func TestWorkloadBinding(t *testing.T) {
	f := setup(t)
	g, _ := f.grant(t, dm, cd, h.OpSeal)
	token := f.projection(t, g)
	for name, mutate := range map[string]func(*Grant){
		"pod":         func(g *Grant) { g.Producer.PodUID += "-replaced" },
		"account":     func(g *Grant) { g.AccountUID += "-replaced" },
		"namespace":   func(g *Grant) { g.Namespace = "other" },
		"lifecycle":   func(g *Grant) { g.Lifecycle = "" },
		"boot key":    func(g *Grant) { g.Producer.KeyID = "other" },
		"release":     func(g *Grant) { g.Producer.Release = "" },
		"expired":     func(g *Grant) { g.ValidUntil = f.now },
		"wrong owner": func(g *Grant) { g.Operation, g.Audience = h.OpDrained, dm },
		"unknown":     func(g *Grant) { g.Operation = "ACTIVATION_RELEASE" },
		"audience":    func(g *Grant) { g.Audience = dm },
	} {
		t.Run(name, func(t *testing.T) {
			changed := g
			mutate(&changed)
			_, err := f.issuer.Certify(token, changed, f.now)
			require.ErrorIs(t, err, ErrWorkload)
		})
	}
	for _, bad := range []string{"", f.projection(t, g, "other"), f.projection(t, g, WorkloadAudience, "other")} {
		_, err := f.issuer.Certify(bad, g, f.now)
		require.ErrorIs(t, err, ErrWorkload)
	}
	g.ValidUntil = f.now.Add(time.Hour)
	c, err := f.issuer.Certify(token, g, f.now)
	require.NoError(t, err)
	require.Equal(t, f.now.Add(2*time.Minute), c.ValidUntil)
	_, err = f.issuer.Certify(token, g, c.ValidUntil)
	require.ErrorIs(t, err, ErrWorkload)
	f.issuer.ClusterKey = &f.issuer.Key.PublicKey
	_, err = f.issuer.Certify(token, g, f.now)
	require.ErrorIs(t, err, ErrWorkload)
}

func TestDispatchClient(t *testing.T) {
	f := setup(t)
	g, _ := f.grant(t, cd, cd, h.OpReserve)
	lookup := func(string) *rsa.PublicKey { return &f.issuer.Key.PublicKey }
	// Only a build that enforces has a client.
	require.Equal(t, control.Enforced,
		NewDispatchClient(&controljournal.OwnerProcess{}, func() string { return "um" }, lookup) != nil)
	synctest.Test(t, func(t *testing.T) {
		b := controljournal.OwnerBoot{Area: cd, PodUID: g.Producer.PodUID, Release: g.Producer.Release, KeyID: g.Producer.BootID}
		s := controljournal.DispatchTenant{Tenant: g.Tenant, Incarnation: g.Incarnation, Audience: g.Audience}
		ops := []h.Operation{g.Operation, h.OpStatus}
		var calls atomic.Int32
		answer := func([]h.Certification) ([]h.Certification, error) { return nil, errors.New("unreachable") }
		d := newDispatchClient(func(time.Time) (controljournal.OwnerBoot, ed25519.PublicKey, error) { return b, g.PublicKey, nil },
			func() string { return f.issuer.Issuer }, lookup,
			func(_ context.Context, tenant controljournal.DispatchTenant, ops []h.Operation, _ h.Producer) ([]h.Certification, error) {
				calls.Add(1)
				var out []h.Certification
				for _, op := range ops {
					g := g
					g.Tenant, g.Incarnation, g.Operation, g.ValidUntil = tenant.Tenant, tenant.Incarnation, op, time.Now().UTC().Add(2*time.Minute)
					c, err := f.issuer.CertifyReviewed(g, time.Now(), g.ValidUntil)
					require.NoError(t, err)
					out = append(out, c)
				}
				return answer(out)
			})
		none := func(why string) {
			t.Helper()
			for _, op := range ops {
				_, err := d.Local(s.Scope(op), time.Now())
				require.Error(t, err, why)
			}
		}
		// A refused tenant is asked for again only after a pause, whatever the refusal was.
		for name, bad := range map[string]func([]h.Certification) ([]h.Certification, error){
			"unreachable": answer,
			"short":       func(c []h.Certification) ([]h.Certification, error) { return c[:1], nil },
			"other order": func(c []h.Certification) ([]h.Certification, error) { return []h.Certification{c[1], c[0]}, nil },
			"second is another tenant's": func(c []h.Certification) ([]h.Certification, error) {
				c[1].Tenant = "other"
				return c, nil
			},
		} {
			answer = bad
			before := calls.Load()
			for range 3 {
				require.Error(t, d.Prepare(t.Context(), s, ops...), name)
			}
			require.Equal(t, before+1, calls.Load(), name)
			none(name)
			time.Sleep(dispatchRetry)
		}
		// Callers of one tenant share a request.
		release := make(chan struct{})
		answer = func(c []h.Certification) ([]h.Certification, error) { <-release; return c, nil }
		before := calls.Load()
		done := make(chan error, 8)
		for range cap(done) {
			go func() { done <- d.Prepare(t.Context(), s, ops...) }()
		}
		synctest.Wait()
		none("still out")
		close(release)
		for range cap(done) {
			require.NoError(t, <-done)
		}
		require.Equal(t, before+1, calls.Load())
		c, err := d.Local(s.Scope(ops[0]), time.Now())
		require.NoError(t, err)
		require.Equal(t, ops[0], c.Operation)
		_, err = d.Local(s.Scope(ops[0]), c.ValidUntil.Add(-time.Second))
		require.Error(t, err)
		for name, change := range map[string]func(*h.Certification){
			"issuer":    func(x *h.Certification) { x.Issuer = "other" },
			"tenant":    func(x *h.Certification) { x.Tenant = "other" },
			"audience":  func(x *h.Certification) { x.Audience = dm },
			"producer":  func(x *h.Certification) { x.Producer.PodUID = "different" },
			"operation": func(x *h.Certification) { x.Operation = h.OpReserved },
		} {
			wrong := c
			change(&wrong)
			require.Error(t, VerifyDispatch(c, wrong, lookup(""), time.Now()), name)
		}
		// Before the end the old credentials serve while new ones are fetched. At the end they do
		// not, whatever the renewal is doing.
		renewed := make(chan struct{})
		answer = func(c []h.Certification) ([]h.Certification, error) { <-renewed; return nil, errors.New("refused") }
		time.Sleep(time.Until(c.ValidUntil.Add(-controljournal.OwnerClockSkew - time.Nanosecond)))
		require.NoError(t, d.Prepare(t.Context(), s, ops...))
		_, err = d.Local(s.Scope(ops[0]), time.Now())
		require.NoError(t, err)
		time.Sleep(time.Nanosecond)
		none("ended")
		require.Error(t, d.Prepare(t.Context(), s, ops...))
		close(renewed)
		synctest.Wait()
		time.Sleep(dispatchRetry)
		answer = func(c []h.Certification) ([]h.Certification, error) { return c, nil }
		require.Error(t, d.Prepare(t.Context(), s, ops...), "nobody waits until a request is answered again")
		synctest.Wait()
		require.NoError(t, d.Prepare(t.Context(), s, ops...))
		// A new incarnation ends the old one, and the old one cannot come back.
		next := s
		next.Incarnation++
		require.NoError(t, d.Prepare(t.Context(), next, ops...))
		none("retired")
		require.Error(t, d.Prepare(t.Context(), s, ops...))
		// A full cache gives up the tenant whose credentials were used longest ago.
		for i := range maxDispatchTenants {
			time.Sleep(dispatchPace)
			require.NoError(t, d.Prepare(t.Context(), controljournal.DispatchTenant{Tenant: strconv.Itoa(i), Incarnation: 1, Audience: s.Audience}, ops...))
		}
		require.Len(t, d.tenants, maxDispatchTenants)
		_, err = d.Local(next.Scope(ops[0]), time.Now())
		require.Error(t, err)
		at := func(tenant string) controljournal.DispatchTenant {
			return controljournal.DispatchTenant{Tenant: tenant, Incarnation: 1, Audience: s.Audience}
		}
		time.Sleep(dispatchPace)
		_, err = d.Local(at("0").Scope(ops[0]), time.Now()) // a send that is under way
		require.NoError(t, err)
		require.NoError(t, d.Prepare(t.Context(), at("more"), ops...))
		_, err = d.Local(at("0").Scope(ops[0]), time.Now())
		require.NoError(t, err, "in use")
		_, err = d.Local(at("1").Scope(ops[0]), time.Now())
		require.Error(t, err, "idle for longest")
		last := controljournal.DispatchTenant{Tenant: strconv.Itoa(maxDispatchTenants - 1), Incarnation: 1, Audience: s.Audience}
		_, err = d.Local(last.Scope(ops[0]), time.Now())
		require.NoError(t, err)
		b.KeyID = "new process"
		_, err = d.Local(last.Scope(ops[0]), time.Now())
		require.Error(t, err)
	})
}

// The sweep visits 500 tenants with a waiting command every 30 seconds, one after another. The
// window and the endorsement, renewed every 30 seconds, are those of user-management.
func TestDispatchClientServesAFullInstance(t *testing.T) {
	const tenants, sweeps, every = 500, 10, 30 * time.Second
	f := setup(t)
	g, _ := f.grant(t, cd, cd, h.OpReserve)
	// The owner renews its endorsement this long after a sweep starts. Negative: no answers at all.
	for _, phase := range []time.Duration{0, 15 * time.Second, -1} {
		dead := phase < 0
		t.Run(phase.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				b := controljournal.OwnerBoot{Area: cd, PodUID: g.Producer.PodUID, Release: g.Producer.Release, KeyID: g.Producer.BootID}
				limit := controljournal.NewOwnerLimit(300, 100, 10*time.Second)
				var asked, first []string
				var mu sync.Mutex
				out, most, refused := 0, 0, 0
				d := newDispatchClient(func(time.Time) (controljournal.OwnerBoot, ed25519.PublicKey, error) { return b, g.PublicKey, nil },
					func() string { return f.issuer.Issuer }, func(string) *rsa.PublicKey { return &f.issuer.Key.PublicKey },
					func(ctx context.Context, tenant controljournal.DispatchTenant, ops []h.Operation, _ h.Producer) ([]h.Certification, error) {
						now := time.Now()
						mu.Lock()
						asked = append(asked, tenant.Tenant)
						out++
						most = max(most, out)
						ok := limit.Take("cd", now)
						if !ok {
							refused++
						}
						mu.Unlock()
						defer func() { mu.Lock(); out--; mu.Unlock() }()
						if dead {
							<-ctx.Done()
							return nil, ctx.Err()
						}
						time.Sleep(40 * time.Millisecond)
						if !ok {
							return nil, errors.New("429")
						}
						g := g
						g.Tenant, g.Incarnation, g.Operation = tenant.Tenant, 1, ops[0]
						g.ValidUntil = start.Add((now.Sub(start) - phase + every).Truncate(every) - every + phase + controljournal.OwnerLifetime).UTC()
						c, err := f.issuer.CertifyReviewed(g, now, g.ValidUntil)
						return []h.Certification{c}, err
					})
				var without []int
				longest := time.Duration(0)
				for sweep := range sweeps {
					time.Sleep(time.Until(start.Add(time.Duration(sweep) * every)))
					began, missing := time.Now(), 0
					for i := range tenants {
						tenant := strconv.Itoa(i)
						if sweep == 0 {
							first = append(first, tenant)
						}
						if d.Prepare(t.Context(), controljournal.DispatchTenant{Tenant: tenant, Incarnation: 1, Audience: g.Audience}, g.Operation) != nil {
							missing++
						}
					}
					without, longest = append(without, missing), max(longest, time.Since(began))
				}
				mu.Lock()
				inSweeps := len(asked)
				mu.Unlock()
				t.Logf("tenants without credentials in each sweep: %v; longest sweep waited %s; %.1f requests in 10 s", without, longest,
					float64(inSweeps)/float64(sweeps*3))
				time.Sleep(time.Hour) // the queue ends
				mu.Lock()
				defer mu.Unlock()
				require.LessOrEqual(t, longest, dispatchWait, "every other tenant in the sweep waits this long")
				require.LessOrEqual(t, most, 2, "the pod's other connections stay free")
				if dead {
					return
				}
				require.Equal(t, first, asked[:tenants], "first asked, first served")
				require.Zero(t, refused, "user-management refused a request")
				require.Greater(t, without[1], 0)
				for _, n := range without[2:] {
					require.Zero(t, n, "%v", without)
				}
			})
		})
	}
}

// The issuer is read when it is needed: unknown means refuse, and a later answer is used.
func TestDispatchClientPrepareNeedsAKnownIssuer(t *testing.T) {
	var name string
	d := newDispatchClient(func(time.Time) (controljournal.OwnerBoot, ed25519.PublicKey, error) {
		return controljournal.OwnerBoot{Area: cd}, make(ed25519.PublicKey, ed25519.PublicKeySize), nil
	}, func() string { return name }, nil,
		func(context.Context, controljournal.DispatchTenant, []h.Operation, h.Producer) ([]h.Certification, error) {
			t.Fatal("fetched without a known issuer")
			return nil, nil
		})
	require.ErrorIs(t, d.Prepare(t.Context(), controljournal.DispatchTenant{Tenant: "t"}, h.OpReserve), controljournal.ErrOwnerProof)
}
