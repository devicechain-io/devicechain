// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && claimsfixture

package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

// sharedGate is one gate used by several pods at once. onDrain runs with no lock held,
// where the real gate would be waiting for commands already being sent.
type sharedGate struct {
	mu      sync.Mutex
	fake    *holdFake
	onDrain func()
}

func (g *sharedGate) Coordinates(ctx context.Context) (holdCoordinates, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.fake.Coordinates(ctx)
}
func (g *sharedGate) Prepare(ctx context.Context, b handoff.Binding) error {
	return g.fake.Prepare(ctx, b)
}
func (g *sharedGate) Current(ctx context.Context, r holdRequest, c holdCoordinates, now time.Time) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.fake.Current(ctx, r, c, now)
}
func (g *sharedGate) SignSeal(i handoff.Intent, now time.Time) (holdSeal, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.fake.SignSeal(i, now)
}
func (g *sharedGate) SignDecision(d handoff.Decision, now time.Time) (holdAnswer, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.fake.SignDecision(d, now)
}
func (g *sharedGate) Verify(ctx context.Context, p holdProof, i handoff.Intent, h handoff.Digest, now time.Time) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.fake.Verify(ctx, p, i, h, now)
}
func (g *sharedGate) Seal(ctx context.Context, s holdSeal) (holdProof, error) {
	if g.onDrain != nil {
		g.onDrain()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.fake.Seal(ctx, s)
}
func (g *sharedGate) Reopen(ctx context.Context, d holdAnswer) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.fake.Reopen(ctx, d)
}

func holdPods(t *testing.T) (one, two *Api, gate *sharedGate, ctx context.Context, tenant string) {
	t.Helper()
	one, ctx, tenant = controlPG(t)
	activateFixture(t, one, ctx, 17, 3, control.ModeEnforce)
	forceClaimsWriter(t, tenant)
	gate = &sharedGate{fake: &holdFake{seq: 1}}
	two = NewApi(one.RDB)
	sharePlacement(one, two)
	for _, pod := range []*Api{one, two} {
		pod.holds = holdCoordinator{gate: gate, authority: gate}
	}
	return one, two, gate, ctx, tenant
}

func setClimate(api *Api, ctx context.Context, device, value string) error {
	_, err := api.SetEntityAttribute(ctx, &EntityAttributeSetRequest{EntityType: "device", Entity: device, Scope: "SHARED",
		AttrKey: "climate", ValueType: "STRING", Value: &value})
	return err
}

func TestClaimsV20DMDeliveryAndClaimUnderStrictDefault(t *testing.T) {
	const database = "dcclaimsstrict"
	api, ctx, tenant := controlPGOn(t, postgresRdbManagerWithMigrations(t, database, schema.Migrations))
	activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
	forceClaimsWriter(t, tenant)
	gate := installHoldFake(api)

	sys := api.RDB.DB(core.WithSystemContext(context.Background()))
	require.NoError(t, sys.Exec("ALTER DATABASE "+database+" SET default_transaction_isolation = 'repeatable read'").Error)
	t.Cleanup(func() {
		require.NoError(t, sys.Exec("ALTER DATABASE "+database+" RESET default_transaction_isolation").Error)
	})
	pool, err := sys.DB()
	require.NoError(t, err)
	pool.SetMaxIdleConns(0) // Existing connections retain their original default.
	pool.SetMaxIdleConns(10)
	var isolation string
	require.NoError(t, sys.Raw("SHOW transaction_isolation").Scan(&isolation).Error)
	require.Equal(t, "repeatable read", isolation)

	// An enforcing tenant of a build that fences routes has MQTT 5 closed, and a
	// downlink read of it says so.
	downlink := func(t *testing.T) {
		mode, err := api.DownlinkMode(ctx)
		if control.Enforced {
			require.ErrorIs(t, err, ErrDeviceRouteExcluded)
			return
		}
		require.NoError(t, err)
		require.Equal(t, control.ModeEnforce, mode)
	}
	t.Run("downlink", downlink)
	t.Run("dormant downlink", func(t *testing.T) {
		// A dormant build still reads the policy for a listener that can enforce,
		// so its transaction must open READ COMMITTED too, or the read defers.
		attributeClaimsEnabled = false
		defer func() { attributeClaimsEnabled = true }()
		downlink(t)
	})
	t.Run("configuration delivery", func(t *testing.T) {
		// The legacy desired channel is allowed for a tenant in SHADOW.
		shadow := attributeTestTenant(tenant + "-shadow")
		publisher := &recordingDesired{}
		api.DeviceDesiredPublisher = publisher
		revision := &DeviceConfigurationRevision{Revision: 1}
		if control.Enforced { // The publish is recorded against the stored revision first.
			_, err := api.CreateDeviceType(shadow, &DeviceTypeCreateRequest{Token: "sensor"})
			require.NoError(t, err)
			revision.DeviceId, revision.Digest = seedDevice(t, api, shadow, "d-shadow"), "sha256:"+strings.Repeat("a", 64)
			require.NoError(t, api.RDB.DB(shadow).Create(revision).Error)
		}
		require.NoError(t, api.sendDesiredConfiguration(shadow, "d-shadow", revision))
		require.Equal(t, []sentRevision{{token: "d-shadow", revision: 1, digest: revision.Digest}}, publisher.snapshot())
	})
	t.Run("attribute write", func(t *testing.T) {
		require.NoError(t, setClimate(api, ctx, "d-humid", "temperate"))
	})
	t.Run("claim round", func(t *testing.T) {
		claim, err := api.PlaceControlHold(ctx, pgDeviceHold("d-arid"))
		require.NoError(t, err)
		require.NotEmpty(t, claim.Token)
		require.EqualValues(t, 1, controlGeneration(t, api, ctx))
		require.Len(t, gate.seals, 1)
		require.Len(t, gate.answers, 1)
		require.Equal(t, handoff.Committed, gate.answers[0].Body.Kind)
	})
}

// A pending hold is committed and visible to every pod before its drain is asked for.
// A write arriving in that window waits, and one arriving after the decision does not.
func TestClaimsV20DMHoldPendingStopsOtherPods(t *testing.T) {
	one, two, gate, ctx, _ := holdPods(t)
	var during, second error
	gate.onDrain = func() {
		gate.onDrain = nil
		during = setClimate(two, ctx, "d-arid", "changed")
		_, second = two.PlaceControlHold(ctx, pgDeviceHold("d-humid"))
	}
	claim, err := one.PlaceControlHold(ctx, pgDeviceHold("d-arid"))
	require.NoError(t, err)
	require.NotEmpty(t, claim.Token)
	require.ErrorIs(t, during, errControlDeferred)
	require.ErrorIs(t, second, ErrControlClaimsBusy)
	require.EqualValues(t, 1, controlGeneration(t, one, ctx))
	require.NoError(t, setClimate(two, ctx, "d-arid", "changed"))
}

// A cancellation and a drained commit meet under the tenant's claims lock. Exactly one
// terminal answer is stored, and the claim exists only when that answer is a commit.
func TestClaimsV20DMHoldCancelRacesCommit(t *testing.T) {
	one, two, gate, ctx, tenant := holdPods(t)
	ctx = auth.WithClaims(ctx, &auth.Claims{Username: "tester", Tenant: tenant, TokenType: auth.TokenTypeAccess,
		Authorities: []string{string(auth.ControlHold)}})
	outcomes := map[string]int{}
	for i := range 30 {
		req := pgDeviceHold("d-arid")
		req.RequestID = uuid.NewString()
		cancelled := make(chan error, 1)
		gate.onDrain = func() {
			done := make(chan struct{})
			go func() {
				defer close(done)
				cancelled <- two.CancelPendingControlHold(ctx, req.RequestID)
			}()
			switch i % 3 {
			case 0: // the cancellation is stored before the drain answers
				<-done
			case 1: // they overlap
				time.Sleep(time.Duration(i) * 200 * time.Microsecond)
			}
		}
		before := controlGeneration(t, one, ctx)
		claim, placeErr := one.PlaceControlHold(ctx, req)
		cancelErr := <-cancelled
		gate.onDrain = nil
		for _, err := range []error{placeErr, cancelErr} {
			require.False(t, rdb.IsDeadlock(err), "%v", err)
		}
		var row holdIntent
		require.NoError(t, one.RDB.DB(ctx).Where("request_id = ?", req.RequestID).Take(&row).Error)
		outcomes[row.Phase]++
		var answer holdAnswer
		require.NoError(t, json.Unmarshal(row.Decision, &answer))
		require.Equal(t, row.Phase, string(answer.Body.Kind))
		if row.Phase == string(handoff.Cancelled) {
			require.Error(t, placeErr)
			require.Nil(t, claim)
			require.Equal(t, before, controlGeneration(t, one, ctx))
		} else {
			require.Equal(t, string(handoff.Committed), row.Phase)
			require.Equal(t, before+1, controlGeneration(t, one, ctx))
		}
		require.NoError(t, one.recoverHold(controlFactContext(ctx), "", false))
		row, err := outstandingHold(one.RDB.DB(ctx))
		require.NoError(t, err)
		require.Empty(t, row.RequestID)
	}
	t.Logf("outcomes: %v", outcomes)
	require.GreaterOrEqual(t, outcomes[string(handoff.Cancelled)], 10)
	require.NotZero(t, outcomes[string(handoff.Committed)])
}

// Joins to a held group, ordinary device writes, placements and releases from two pods
// take the device, family and claims locks in one order. None may deadlock, and every
// membership row left behind agrees with the stored attribute.
func TestClaimsV20DMHoldWritersDoNotDeadlock(t *testing.T) {
	one, two, _, ctx, tenant := holdPods(t)
	_, err := one.PlaceControlHold(ctx, groupHold("arid", 1))
	require.NoError(t, err)
	var wg sync.WaitGroup
	failures := make(chan error, 200)
	run := func(name string, work func(i int) error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 20 {
				err := work(i)
				var busy *AttributeWriteBusyError
				if err == nil || errors.Is(err, errControlDeferred) || errors.Is(err, ErrControlClaimsBusy) ||
					errors.Is(err, errHoldCancelled) || errors.As(err, &busy) {
					continue
				}
				failures <- fmt.Errorf("%s: %w", name, err)
			}
		}()
	}
	climate := func(i int) string { return []string{"arid", "humid"}[i%2] }
	run("join one", func(i int) error { return setClimate(one, ctx, "d-humid", climate(i)) })
	run("join two", func(i int) error { return setClimate(two, ctx, "d-arid", climate(i)) })
	run("same device", func(i int) error { return setClimate(two, ctx, "d-humid", climate(i+1)) })
	run("place and release", func(int) error {
		claim, err := two.PlaceControlHold(ctx, pgDeviceHold("d-arid"))
		if err != nil {
			return err
		}
		_, err = one.ReleaseControlHold(ctx, claim.Token)
		return err
	})
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Error(err)
	}
	// Whatever was left pending resumes or ends. Then both devices can still join.
	system := controlFactContext(ctx)
	require.NoError(t, one.recoverHold(system, "", true))
	for _, device := range []string{"d-arid", "d-humid"} {
		require.NoError(t, setClimate(one, ctx, device, "humid"))
		require.NoError(t, setClimate(two, ctx, device, "arid"))
	}
	require.ElementsMatch(t, []string{"d-arid", "d-humid"}, heldMemberTokens(t, one, ctx, "arid", 1))
	var open int64
	require.NoError(t, one.RDB.DB(core.WithSystemContext(ctx)).Model(&holdIntent{}).Where("tenant_id = ? AND NOT reopened", tenant).Count(&open).Error)
	require.Zero(t, open)
}

// Every writer that can mint a revision takes the device, policy, family and claims locks
// before the configuration lock. Two pods run them all against one device while profile
// changes declare and drop a key and holds on that key come and go. No writer may deadlock,
// and while a hold is in place the device keeps what it has for the held key.
func TestClaimsV20DMHeldKeyWritersDoNotDeadlock(t *testing.T) {
	one, two, _, ctx, _ := holdPods(t)
	armed(t)
	keys := []ConfigurationKey{{Key: "k", ValueType: "STRING"}}
	withNew := append(slices.Clone(keys), ConfigurationKey{Key: "new", ValueType: "STRING"})
	// holdPods already made the device type "sensor", so this device gets a profile of its own.
	seedProfileWithRule(t, one, ctx, "prof", "r1", false)
	declare := func(api *Api, declared []ConfigurationKey) error {
		if _, err := api.SetDeviceProfileConfigurationDeclaration(ctx, "prof", declared); err != nil {
			return err
		}
		_, err := api.PublishDeviceProfile(ctx, "prof", nil, nil, "tester")
		return err
	}
	require.NoError(t, declare(one, withNew))
	profile := "prof"
	_, err := one.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "configured", ProfileToken: &profile})
	require.NoError(t, err)
	dev, err := one.CreateDevice(ctx, &DeviceCreateRequest{Token: "dev", DeviceTypeToken: "configured"})
	require.NoError(t, err)
	setConfigAttr(t, one, originService(ctx), AttributeScopeShared, "new", AttributeValueString, "new")
	// Revisions 2 to 4, for the restores below. They hold the key "new" as it is stored, so a
	// restore never writes it.
	for i := range 3 {
		setConfigAttr(t, one, ctx, AttributeScopeShared, "k", AttributeValueString, fmt.Sprintf("v%d", i))
	}
	_, err = one.SetFacetKey(ctx, &FacetKeySetRequest{MemberType: "device", Key: "k", ValueType: "STRING"})
	require.NoError(t, err)
	var tick atomic.Int64
	oldClock, start := syncClock, time.Now().UTC()
	syncClock = func() time.Time { return start.Add(time.Duration(tick.Add(1)) * SyncCooldown) }
	t.Cleanup(func() { syncClock = oldClock })

	deadlocks := func() (n float64) {
		for _, path := range []string{"set", "unset", "restore", "import", "bulk", "repair"} {
			n += testutil.ToFloat64(deviceAttributeWriteDeadlocks.WithLabelValues(path))
		}
		return n
	}
	deadlocksBefore := deadlocks()
	var mu sync.Mutex
	done, refused, retried := map[string]int{}, map[string]int{}, map[string]int{}
	var writers, changers sync.WaitGroup
	stop := make(chan struct{})
	failures := make(chan error, 1000)
	settle := func(name string, err error) {
		var busy *AttributeWriteBusyError
		var refusal *ConfigurationRefusal
		mu.Lock()
		defer mu.Unlock()
		switch {
		case err == nil:
			done[name]++
		case errors.As(err, &refusal):
			if refusal.Code == control.CodeControlHold && !strings.Contains(refusal.Message, `"new"`) {
				failures <- fmt.Errorf("%s: %w", name, err)
			}
			refused[refusal.Code]++
		case errors.Is(err, errControlDeferred), errors.Is(err, ErrControlClaimsBusy), errors.Is(err, errHoldCancelled), errors.As(err, &busy):
			retried[name]++
		default:
			failures <- fmt.Errorf("%s: %w", name, err)
		}
	}
	run := func(name string, times int, work func(i int) error) {
		writers.Add(1)
		go func() {
			defer writers.Done()
			for i := range times {
				settle(name, work(i))
			}
		}()
	}
	set := func(api *Api, value string) error {
		_, err := api.SetEntityAttribute(ctx, &EntityAttributeSetRequest{EntityType: "device", Entity: "dev", Scope: "SHARED",
			AttrKey: "k", ValueType: "STRING", Value: &value})
		return err
	}
	run("set one", 40, func(i int) error { return set(one, fmt.Sprintf("a%d", i)) })
	run("set two", 40, func(i int) error { return set(two, fmt.Sprintf("b%d", i)) })
	run("delete", 40, func(int) error {
		_, err := two.DeleteEntityAttribute(ctx, "device", "dev", "SHARED", "k")
		return err
	})
	run("import", 40, func(i int) error {
		rows, err := one.ImportFacetValues(ctx, []*FacetValueImportRow{{MemberType: "device", Token: "dev", Key: "k", Value: fmt.Sprintf("c%d", i)}}, false)
		return heldKeyImportResult(rows, err)
	})
	run("restore", 40, func(i int) error {
		_, err := two.RestoreDeviceConfiguration(ctx, "dev", int64(2+i%3))
		return err
	})
	run("sync", 40, func(int) error { _, err := one.SyncDeviceConfiguration(ctx, "dev", 0); return err })
	run("bulk", min(20, ledger.TenantCreatesPerHour), func(i int) error {
		token := fmt.Sprintf("bulk-%d", i)
		req := setReq(token, "dev")
		req.ConfigSet.Key, req.ConfigSet.Value = "k", sptr(token)
		op, err := two.CreateFleetOperation(ctx, req, "creator")
		if err != nil {
			return err
		}
		cleanupFleetTestOperation(t, two, ctx, token)
		if op, err = two.StartFleetOperation(ctx, token, op.ContractDigest, alice); err != nil {
			return err
		}
		var line FleetOperationLine
		if err := two.RDB.DB(ctx).Where("operation_id = ?", op.ID).First(&line).Error; err != nil {
			return err
		}
		// A line never waits for the device's lock. Ask again until it gets through.
		var posted FleetPostResult
		for range 200 {
			if posted, err = two.PostFleetLine(ctx, op.ID, line.ID, s5Lease(op)); err != nil {
				return err
			}
			if posted.Outcome == FleetPosted || posted.Outcome == FleetPostRefused {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if posted.Outcome == FleetPostRefused && posted.Code == control.CodeControlHold {
			if err := two.RDB.DB(ctx).First(&line, line.ID).Error; err != nil {
				return err
			}
			_, _ = two.AbortFleetOperation(ctx, token, alice.Name)
			return &ConfigurationRefusal{Code: line.Code, Message: line.Detail}
		}
		if _, err = two.AbortFleetOperation(ctx, token, alice.Name); err != nil {
			return err
		}
		if posted.Outcome != FleetPosted {
			// The line yields to other writers of the device and would be tried again.
			return fmt.Errorf("%w: %s %s", errControlDeferred, posted.Outcome, posted.Code)
		}
		return nil
	})

	// What the device has for the key "new", read from its latest revision.
	given := func() (string, error) {
		rev, err := latestConfigurationRevision(one.RDB.DB(ctx), dev.ID)
		if err != nil || rev == nil {
			return "", err
		}
		var doc map[string]json.RawMessage
		err = json.Unmarshal([]byte(rev.Document), &doc)
		return string(doc["new"]), err
	}
	changers.Add(2)
	go func() {
		defer changers.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			case <-time.After(10 * time.Millisecond):
			}
			if err := declare(one, [][]ConfigurationKey{withNew, keys}[i%2]); err != nil {
				failures <- fmt.Errorf("publish: %w", err)
			}
		}
	}()
	held := 0
	go func() {
		defer changers.Done()
		for {
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond):
			}
			req := pgDeviceHold("dev")
			req.Points = []control.Point{{Kind: control.PointKey, Name: "new"}}
			claim, err := two.PlaceControlHold(ctx, req)
			if err != nil {
				settle("place", err)
				continue
			}
			before, err := given()
			settle("read", err)
			time.Sleep(150 * time.Millisecond)
			after, err := given()
			settle("read", err)
			if before != after {
				failures <- fmt.Errorf("the device was given %s for a held key, and had %s", after, before)
			}
			held++
			_, err = one.ReleaseControlHold(ctx, claim.Token)
			settle("release", err)
		}
	}()
	writers.Wait()
	close(stop)
	changers.Wait()
	close(failures)
	for err := range failures {
		t.Error(err)
	}
	t.Logf("applied %v, refused %v, to retry %v, holds %d", done, refused, retried, held)
	require.Equal(t, deadlocksBefore, deadlocks(), "a deadlock that was retried is still a deadlock")
	require.NotZero(t, held)
	require.NotZero(t, refused[control.CodeControlHold], "no write met a hold")
	// A restore usually loses to the other writers (CONFIGURATION_CONFLICT), so it is not sure
	// to be applied here.
	for _, name := range []string{"set one", "set two", "delete", "import", "bulk", "sync"} {
		require.NotZero(t, done[name], name)
	}
}
