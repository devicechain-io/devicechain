// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type activationPostgres struct{ gorm.Dialector }

func (activationPostgres) Name() string { return "postgres" }

type activationPool struct {
	*sql.DB
	isolation sql.IsolationLevel
}

func (p *activationPool) BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error) {
	if opts != nil {
		p.isolation = opts.Isolation
	}
	return p.DB.BeginTx(ctx, nil)
}

// Exercise the PostgreSQL transaction boundary over SQLite. Losing the table
// lock must abort the step even when the requested revision still matches.
func TestActivationRequiresFreshSnapshotAndInstanceLock(t *testing.T) {
	s, req := activationFixture(t)
	key := journalKey{"acme", req.Incarnation, "check"}
	require.NoError(t, s.ReadSnapshot(t.Context(), func(ctx context.Context) error {
		err := s.advanceActivation(ctx, key, nil)
		require.ErrorIs(t, err, ErrOutsideSnapshot)

		return nil
	}))
	require.NoError(t, s.InTransaction(t.Context(), func(tx *Store) error {
		err := tx.advanceActivation(t.Context(), key, nil)
		require.ErrorIs(t, err, errActivationFenced)

		return nil
	}))
	db := s.db.Database
	sqlDB, err := db.DB()
	require.NoError(t, err)
	pool := &activationPool{DB: sqlDB}
	db.Dialector = activationPostgres{db.Dialector}
	db.ConnPool, db.Statement.ConnPool = pool, pool
	lockFailed := errors.New("instance writer holds the policy table")
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("test:instance_lock", func(tx *gorm.DB) {
		if tx.Statement.SQL.String() == "LOCK TABLE iam_control_admission_policy_revisions IN SHARE ROW EXCLUSIVE MODE" {
			tx.AddError(lockFailed)
		}
	}))
	err = s.advanceActivation(t.Context(), key, nil)
	require.ErrorIs(t, err, lockFailed)

	require.Equal(t, sql.LevelReadCommitted, pool.isolation)
}

func activationFixture(t *testing.T) (*Store, journalRequest) {
	t.Helper()
	s := newTestStore(t)
	ctx := t.Context()
	db := s.sys(ctx)
	require.NoError(t, db.AutoMigrate(&ControlAdmissionPolicyRevision{}, &TenantTier{}))
	require.NoError(t, schema.NewControlActivationSchema().Migrate(db))
	tenant := Tenant{Token: "acme", Enabled: true}
	require.NoError(t, db.Create(&tenant).Error)
	_, err := appendControlAdmissionPolicy(db, ControlAdmissionPolicyRevision{TenantId: tenant.Token}, control.ModeShadow, 0, "operator", "default")
	require.NoError(t, err)
	var count int64
	require.NoError(t, db.Model(&activationEvent{}).Count(&count).Error)
	require.Zero(t, count)
	return s, journalRequest{TenantId: tenant.Token, Incarnation: tenant.ID}
}

type fixtureKeys ed25519.PrivateKey

func (k fixtureKeys) Sign(_ context.Context, purpose cj.ActivationPurpose, b []byte) ([]byte, error) {
	return cj.SignActivationEvidence(purpose, ed25519.PrivateKey(k), b)
}
func (fixtureKeys) Check(context.Context) error           { return nil }
func (fixtureKeys) Mint(context.Context, cr.Census) error { return nil }
func (k fixtureKeys) CollectorKeys(*gorm.DB) cj.CollectorKeys {
	lookup := func(string) (ed25519.PublicKey, error) {
		return ed25519.PrivateKey(k).Public().(ed25519.PublicKey), nil
	}
	return cj.CollectorKeys{Live: lookup, Stored: lookup}
}
func (k fixtureKeys) Verify(_ *gorm.DB, purpose cj.ActivationPurpose, evidence []byte) ([]byte, error) {
	return cj.VerifyActivationEvidence(purpose, evidence, func(string) (ed25519.PublicKey, error) {
		return ed25519.PrivateKey(k).Public().(ed25519.PublicKey), nil
	})
}

func cleanCensus() cr.Census { return cleanCensusFor("acme", 1) }

// censusRows remembers each fixture tenant's row ID. A scan can run while a coordinator pass holds
// the fixture's one SQLite connection, and a read then opens a second connection, which for
// ":memory:" is a second, empty database that the pass would later pick up.
var censusRows sync.Map // censusRowKey -> uint

type censusRowKey struct {
	store  *Store
	tenant string
}

// currentCensus is cleanCensus for the tenant row a scan would read now.
func currentCensus(ctx context.Context, s *Store, tenant string) cr.Census {
	key := censusRowKey{s, tenant}
	if id, ok := censusRows.Load(key); ok {
		return cleanCensusFor(tenant, id.(uint))
	}
	if row, err := s.TenantByToken(ctx, tenant); err == nil {
		censusRows.Store(key, row.ID)
		return cleanCensusFor(tenant, row.ID)
	}
	return cleanCensusFor(tenant, 1) // a scan of a tenant with no row yet
}

func cleanCensusFor(tenant string, incarnation uint) cr.Census {
	c := cr.Census{
		Writers: map[string][]cr.Writer{
			cj.DeviceManagement: {{Name: "dm", ContainerID: "dm-0", UID: "dm", ExpectedArea: true, Trusted: true, IP: "127.0.0.1"}},
			cj.CommandDelivery:  {{Name: "one", ContainerID: "cd1-0", UID: "cd1", ExpectedArea: true, Trusted: true, IP: "127.0.0.2"}, {Name: "two", ContainerID: "cd2-0", UID: "cd2", ExpectedArea: true, Trusted: true, IP: "127.0.0.3"}},
			cj.UserManagement:   {{Name: "um", ContainerID: "um-0", UID: "um", IP: "127.0.0.4", ExpectedArea: true, Trusted: true}},
			cj.UpdateManagement: {{Name: "ota", ContainerID: "ota-0", UID: "ota", IP: "127.0.0.5", ExpectedArea: true, Trusted: true}}},
		IssuerFloor: new(int64),
		Evidence: map[string]cj.ReadinessEvidence{
			cj.DeviceManagement: {Tenant: tenant, Routes: []cj.RouteEvidence{
				{Route: "HTTP_PULL", Excluded: true},
				{Route: "MQTT5", Excluded: true}, {Route: "DESIRED_CONFIGURATION", Excluded: true},
			}, Guard: cj.GuardArmed, CanEnforce: true, WriterProtocol: cj.WriterProtocol},
			cj.UpdateManagement: {Tenant: tenant, Routes: []cj.RouteEvidence{{Route: "OTA", Excluded: true}}},
			cj.CommandDelivery: {Tenant: tenant, Routes: []cj.RouteEvidence{
				{Route: "LORAWAN", Excluded: true}, {Route: "LWM2M", Excluded: true}, {Route: "SPARKPLUG", Excluded: true},
				{Route: "MARK_COMMAND_SENT", Excluded: true}, {Route: "CONFIRM_COMMAND_DISPATCH", Excluded: true},
			}, Guard: cj.GuardArmed, CanEnforce: true, WriterProtocol: cj.WriterProtocol, Transports: []string{"mqtt", "lpwan", "lwm2m", "sparkplug", "http_pull"}}},
		Blockers: []cj.ReadinessBlocker{},
	}
	for _, need := range cj.RouteRequirements() {
		if need.Owner == "event-sources" {
			continue // the listener observation below supplies these
		}
		e := c.Evidence[need.Owner]
		digest := sha256.Sum256([]byte(need.Route))
		if need.Part == "CLEAN" {
			digest = sha256.Sum256([]byte("history"))
		} else if need.Route == "MQTT5" {
			digest = [32]byte{1}
		}
		e.Tenant = tenant
		e.RouteComponents = append(e.RouteComponents, cj.RouteComponentEvidence{Route: need.Route, Part: need.Part,
			Generation: 1, Digest: digest[:], AdmissionGeneration: 1})
		c.Evidence[need.Owner] = e
	}
	// A closed owner route accounts only for the database and the policy lease. Add the listener
	// observation through the normal preflight verifier.
	issuer := fixtureKeys(ed25519.NewKeyFromSeed(make([]byte, 32)))
	key := ed25519.NewKeyFromSeed([]byte("01234567890123456789012345678901"))
	boot := cj.MQTT5Boot{Member: "member", PublicKey: [32]byte(key.Public().(ed25519.PublicKey))}
	closed := cj.MQTT5Closure{Instance: "instance", Tenant: tenant, Incarnation: incarnation, Generation: 1, Digest: [32]byte{1}}
	c.CollectMQTT5Drain(context.Background(), closed, cr.MQTT5Collector{
		Resolve: func(context.Context, string) (cr.MQTT5Inventory, error) {
			return cr.MQTT5Inventory{Closure: closed, ValidUntil: time.Now().Add(time.Minute), AdmissionGeneration: 1,
				Listeners: map[string]cr.MQTT5Listener{"listener": {PodUID: "id", ContainerID: "id-0", Boot: boot}}}, nil
		},
		Sign: issuer.Sign, Live: issuer.CollectorKeys(nil).Live,
		Probe: func(_ context.Context, _ cj.MQTT5Boot, raw []byte) ([]byte, error) {
			return cj.SignMQTT5Report(raw, key, cj.MQTT5Report{ObservedAt: time.Now(), Drained: true, PolicyAnswered: true})
		},
	})
	return c
}

func ownerFixture(_ context.Context, _ cr.Census, p cj.ActivationProof, w cr.Requirement, release *cj.ActivationReceipt) (cj.ActivationReceipt, error) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	r := cj.ActivationReceipt{ActivationProof: p, Owner: w.Owner, Kind: w.Kind, Subject: w.Subject, ObservedAt: now, Evidence: []byte("verified")}
	r.ErasureEpoch = new(int64)
	if w.Kind != cj.ReceiptAck && w.Kind != cj.ReceiptReleased {
		until := now.Add(time.Minute)
		r.ValidUntil = &until
	}
	if w.Kind == cj.ReceiptReleased && (release == nil || release.Kind != cj.ReceiptRelease) {
		return r, errActivationFenced
	}
	return r, nil
}

// collectable holds the coordinator to what the real transport needs to collect one receipt:
// a pinned manifest bound to this very proof, and a statement signed for it.
func collectable(db *gorm.DB, v cr.Census, p cj.ActivationProof, key fixtureKeys) error {
	if p.Target != control.ModeEnforce {
		// A return is collected over the plain placement statement.
		raw, err := key.Verify(db, cj.PurposeContinuity, v.Continuity)
		var s cj.Continuity
		if err != nil || json.Unmarshal(raw, &s) != nil || v.RoutePin != nil || s.Floors == nil || *s.Floors != v.Floors ||
			s.ActivationBinding != p.ActivationBinding || s.ProofRound != p.ProofRound {
			return errors.New("fixture: a return without its placement statement")
		}
		return nil
	}
	if v.RoutePin == nil {
		return errors.New("fixture: collected without a pinned manifest")
	}
	if err := v.Routes.Check(*v.RoutePin, p); err != nil {
		return fmt.Errorf("fixture: the manifest is not the proof's: %w", err)
	}
	now, err := rdb.WallNow(db, time.Now) // the slow-pod tests run this process behind the database
	if err != nil {
		return err
	}
	s, err := cj.VerifyRouteContinuity(v.RouteContinuity, key.CollectorKeys(nil).Live, *v.RoutePin, now)
	if err != nil || s.Placement.ProofRound != p.ProofRound {
		return fmt.Errorf("fixture: no route statement for the round: %w", err)
	}
	return nil
}

func collectFixture(s *Store, key fixtureKeys) cr.Collect {
	return func(ctx context.Context, v cr.Census, p cj.ActivationProof, w cr.Requirement, d *cj.ActivationReceipt) (cj.ActivationReceipt, error) {
		if err := collectable(s.sys(ctx), v, p, key); err != nil {
			return cj.ActivationReceipt{}, err
		}
		return ownerFixture(ctx, v, p, w, d)
	}
}

func registeredFixture(context.Context, cr.Census, cj.ActivationProof) ([]cj.ShadowBoot, error) {
	return []cj.ShadowBoot{{BootID: "k1", PodName: "one", PodUID: "cd1"}, {BootID: "k2", PodName: "two", PodUID: "cd2"}}, nil
}

func testCoordinator(s *Store) *Coordinator {
	key := fixtureKeys(ed25519.NewKeyFromSeed(make([]byte, 32)))
	c := s.Coordinator(func(ctx context.Context, tenant, _ string) cr.Census {
		return currentCensus(ctx, s, tenant)
	}, &cr.Owners{Collect: collectFixture(s, key), Registered: registeredFixture, Claims: confirmedClaims(s)}, key, "worker")
	c.canEnforce = true
	// The coordinator now asks every tenant for its creation proof; the fixture tenants were
	// born through the restricted path.
	db := s.sys(context.Background())
	if err := schema.NewTenantCreationMigration().Migrate(db); err != nil {
		panic(err)
	}
	if err := db.Model(&Tenant{}).Where("1 = 1").UpdateColumn("control_creation_pending", false).Error; err != nil {
		panic(err)
	}
	c.capable = scannedCapabilities(c)
	c.discovery = newDiscoveryFixture(c, s.db.Database)
	return c
}

// confirmedClaims is a tenant without claims whose operator confirms every return at once.
// The confirmation has tests of its own.
func confirmedClaims(s *Store) func(context.Context, cr.Census, cj.ClaimsLook) (cj.ClaimsSeen, error) {
	return func(ctx context.Context, _ cr.Census, q cj.ClaimsLook) (cj.ClaimsSeen, error) {
		var row journalRequest
		db := s.sys(ctx)
		err := db.Where("tenant_id = ? AND finished_at IS NULL AND target = ?", q.Tenant, control.ModeShadow).Take(&row).Error
		if err != nil {
			return cj.ClaimsSeen{}, err
		}
		return cj.ClaimsSeen{}, db.Clauses(clause.OnConflict{DoNothing: true}).Create(&returnConfirmation{TenantId: row.TenantId, Incarnation: row.Incarnation,
			RequestID: row.RequestID, Epoch: row.Epoch, Actor: "operator", Reason: "fixture", Incident: "fixture", CreatedAt: time.Now().UTC()}).Error
	}
}

// scannedCapabilities answers from the scanner the test installs last, for
// the named areas only.
func scannedCapabilities(c *Coordinator) cr.Capabilities {
	return func(ctx context.Context, tenant string, areas ...string) cr.Census {
		v := c.scan(ctx, tenant, "")
		v.Blockers = slices.DeleteFunc(v.Blockers, func(b cj.ReadinessBlocker) bool { return !slices.Contains(areas, b.Area) })
		return v
	}
}

func requested(tenant string) ControlRequest {
	return ControlRequest{Tenant: tenant, Target: control.ModeEnforce, RequestID: "one", Reason: "  fixture  ", Actor: "operator", ExpectedRevision: 1, ExpectedEffectiveRevision: 1}
}
func coordinatorFixture(t *testing.T) (*Coordinator, ControlRequest) {
	t.Helper()
	s, _ := activationFixture(t)
	require.NoError(t, s.sys(t.Context()).AutoMigrate(&journalRequest{}, &journalReceipt{}, &pendingReturn{}, &shadowReceipt{}, &deliveryRecovery{}, &returnConfirmation{}))
	return testCoordinator(s), requested("acme")
}

// Owner calls require an authoritative route. Keep the journal-only
// fixture for preflight and for proving dormant status reads no placement.
func placedCoordinatorFixture(t *testing.T) (*Coordinator, ControlRequest) {
	t.Helper()
	c, in := coordinatorFixture(t)
	s := c.store
	s.db.Microservice = &core.Microservice{InstanceId: "instance", FunctionalArea: "user-management"}
	db := s.sys(t.Context())
	require.NoError(t, db.AutoMigrate(&PartitionConfig{}, &VPartitionAssignment{}, &TenantVPartitionOverride{}, &controlPlacementInterval{}))
	_, err := s.EnsurePlacement(t.Context(), 4)
	require.NoError(t, err)
	return c, in
}

func TestActivationRequiresEveryRouteFence(t *testing.T) {
	c, in := coordinatorFixture(t)
	v := cleanCensus()
	c.scan = func(context.Context, string, string) cr.Census { return v }
	count := 0
	for _, e := range v.Evidence {
		for i, proof := range e.Routes {
			count++
			t.Run(proof.Route, func(t *testing.T) {
				e.Routes[i].Excluded = false
				got, err := c.Request(t.Context(), in)
				require.NoError(t, err)
				require.Equal(t, "BLOCKED", got.Phase)
				require.Len(t, got.Blockers, 1)
				require.Equal(t, proof.Route+"_EXCLUSION_UNPROVEN", got.Blockers[0].Code)
				require.NotEmpty(t, got.Blockers[0].Subject)
				e.Routes[i] = proof
			})
		}
	}
	require.Equal(t, 9, count)
	require.Len(t, v.RouteBlockers("peer"), count)
}

func TestActivationPreflight(t *testing.T) {
	c, in := coordinatorFixture(t)
	ctx := t.Context()
	blockedWriter := cleanCensus()
	blockedWriter.Blockers = []cj.ReadinessBlocker{{Code: "ANY_OPEN_BLOCKER"}}
	dormant := cleanCensus()
	dm := dormant.Evidence[cj.DeviceManagement]
	dm.Guard = cj.GuardDormant
	dormant.Evidence[cj.DeviceManagement] = dm
	for _, blocked := range []cr.Census{{}, blockedWriter, dormant} {
		c.scan = func(context.Context, string, string) cr.Census { return blocked }
		status, err := c.Request(ctx, in)
		require.NoError(t, err)
		require.Equal(t, "BLOCKED", status.Phase)
	}
	c = testCoordinator(c.store)
	closed := c.store.Coordinator(c.scan, &cr.Owners{Collect: c.owners, Registered: c.registered}, c.keys, c.worker)
	status, err := closed.Request(ctx, in)
	require.NoError(t, err)
	require.Equal(t, "BLOCKED", status.Phase)
	require.Equal(t, "ENFORCEMENT_UNAVAILABLE", status.Blockers[0].Code)
	for _, model := range []any{&journalRequest{}, &journalReceipt{}, &activationEvent{}} {
		var n int64
		require.NoError(t, c.store.sys(ctx).Model(model).Count(&n).Error)
		require.Zero(t, n)
	}
	p, err := c.store.ControlAdmissionPolicy(ctx, in.Tenant)
	require.NoError(t, err)
	require.EqualValues(t, 1, p.Revision)
	require.Equal(t, control.ModeShadow, p.Requested)
}

func TestActivationRestartAndAcknowledgements(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	ctx := t.Context()
	db := c.store.sys(ctx)
	status, err := c.Request(ctx, in)
	require.NoError(t, err)
	require.Equal(t, prepareActivation, status.Phase)
	for _, phase := range []string{drainActivation, quiesceActivation, commitActivation, ackActivation, releaseActivation, completeActivation} {
		c = testCoordinator(NewStore(c.store.db))
		c.worker = phase
		require.NoError(t, c.Resume(ctx))
		got, err := c.Request(ctx, in)
		require.NoError(t, err)
		require.Equal(t, phase, got.Phase)
		require.EqualValues(t, 1, got.Epoch)
		require.Equal(t, phase == completeActivation, got.Active)
		require.Equal(t, !got.Active, got.Fenced)
	}
	var events []activationEvent
	require.NoError(t, db.Find(&events).Error)
	require.Len(t, events, 5)
	for _, e := range events {
		require.Equal(t, "operator", e.Actor)
		require.Equal(t, "fixture", e.Reason)
	}
	closed := c.store.Coordinator(c.scan, &cr.Owners{Collect: c.owners, Registered: c.registered}, c.keys, c.worker)
	got, err := closed.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.False(t, got.Active)
	in.Target = control.ModeShadow
	_, err = c.Request(ctx, in)
	require.ErrorIs(t, err, errActivationFenced)
	in.RequestID = "two"
	in.ExpectedRevision, in.ExpectedEffectiveRevision = 2, 2
	c.scan = func(context.Context, string, string) cr.Census {
		v := cleanCensus()
		v.Blockers = []cj.ReadinessBlocker{{Code: "POLICY_FLOOR_STALE"}}
		return v
	}
	got, err = c.Request(ctx, in)
	require.NoError(t, err)
	require.EqualValues(t, 2, got.Epoch)
	for range 6 {
		require.NoError(t, c.Resume(ctx))
	}
	got, err = c.Request(ctx, in)
	require.NoError(t, err)
	require.Equal(t, completeActivation, got.Phase)
	require.False(t, got.Fenced)
	require.False(t, got.Active)
	p, err := c.store.ControlAdmissionPolicy(ctx, "acme")
	require.NoError(t, err)
	require.EqualValues(t, 3, p.Revision)
	require.Equal(t, control.ModeShadow, p.Requested)
}

// A database can hold enforcement state written by another build. This build has no owner to
// finish or undo it, so it reports the state, calls nobody and writes nothing.
func TestOwnerStateNeedsRecoveryInThisBuild(t *testing.T) {
	enforce := func(t *testing.T, c *Coordinator, steps int) {
		t.Helper()
		_, err := c.Request(t.Context(), requested("acme"))
		require.NoError(t, err)
		for range steps {
			require.NoError(t, c.Resume(t.Context()))
		}
	}
	back := func(t *testing.T, c *Coordinator, steps int) {
		t.Helper()
		in := requested("acme")
		in.Target, in.RequestID, in.ExpectedRevision, in.ExpectedEffectiveRevision = control.ModeShadow, "back", 2, 2
		_, err := c.Request(t.Context(), in)
		require.NoError(t, err)
		for range steps {
			require.NoError(t, c.Resume(t.Context()))
		}
	}
	for name, state := range map[string]struct {
		prepare  func(*testing.T, *Coordinator)
		epoch    int64
		target   control.Mode
		recovers bool
	}{
		"policy row only": {func(t *testing.T, c *Coordinator) {
			_, err := appendControlAdmissionPolicy(c.store.sys(t.Context()), ControlAdmissionPolicyRevision{TenantId: "acme", Revision: 1}, control.ModeEnforce, 1, "other", "armed build")
			require.NoError(t, err)
		}, 0, control.ModeEnforce, true},
		"open before commit": {func(t *testing.T, c *Coordinator) { enforce(t, c, 1) }, 1, control.ModeEnforce, true},
		"open after commit":  {func(t *testing.T, c *Coordinator) { enforce(t, c, 3) }, 1, control.ModeEnforce, true},
		"return queued":      {func(t *testing.T, c *Coordinator) { enforce(t, c, 3); back(t, c, 0) }, 1, control.ModeEnforce, true},
		"enforcing":          {func(t *testing.T, c *Coordinator) { enforce(t, c, 6) }, 1, control.ModeEnforce, true},
		"return open":        {func(t *testing.T, c *Coordinator) { enforce(t, c, 6); back(t, c, 1) }, 2, control.ModeShadow, true},
		// The policy is SHADOW again, but the owners have not released it.
		"return committed": {func(t *testing.T, c *Coordinator) { enforce(t, c, 6); back(t, c, 3) }, 2, control.ModeShadow, true},
		// A v1.18 pod does not know ENFORCE and appends over it. The owners still enforce.
		"legacy append over enforcing": {func(t *testing.T, c *Coordinator) {
			enforce(t, c, 6)
			_, err := appendControlAdmissionPolicy(c.store.sys(t.Context()), ControlAdmissionPolicyRevision{TenantId: "acme", Revision: 2}, control.ModeShadow, 2, "v1.18", "legacy append")
			require.NoError(t, err)
		}, 1, control.ModeEnforce, true},
		"returned": {func(t *testing.T, c *Coordinator) { enforce(t, c, 6); back(t, c, 6) }, 2, control.ModeShadow, false},
	} {
		t.Run(name, func(t *testing.T) {
			armed, _ := placedCoordinatorFixture(t)
			state.prepare(t, armed)
			ctx := t.Context()
			db := armed.store.sys(ctx)
			rows := func() (out [6]int64) {
				for i, model := range []any{&journalRequest{}, &journalReceipt{}, &activationEvent{}, &pendingReturn{}, &ControlAdmissionPolicyRevision{}, &deliveryRecovery{}} {
					require.NoError(t, db.Model(model).Count(&out[i]).Error)
				}
				return out
			}
			before := rows()
			var journal []journalRequest
			require.NoError(t, db.Order("epoch").Find(&journal).Error)

			closed := armed.store.Coordinator(func(context.Context, string, string) cr.Census {
				require.False(t, state.recovers, "a tenant that needs recovery must not be scanned")
				return cleanCensus()
			}, &cr.Owners{Registered: registeredFixture, Collect: func(context.Context, cr.Census, cj.ActivationProof, cr.Requirement, *cj.ActivationReceipt) (cj.ActivationReceipt, error) {
				require.Fail(t, "this build called an owner")
				return cj.ActivationReceipt{}, errActivationFenced
			}}, armed.keys, "worker")
			require.ErrorIs(t, closed.Resume(ctx), errActivationFenced)
			status, err := closed.Status(ctx, "acme")
			require.NoError(t, err)
			require.Equal(t, state.epoch, status.Epoch)
			require.Equal(t, state.target, status.Target)
			require.False(t, status.Active)
			require.Equal(t, state.recovers, status.Fenced)
			require.Equal(t, state.recovers, status.Phase == recoveryRequired)

			for _, target := range []control.Mode{control.ModeShadow, control.ModeEnforce} {
				in := requested("acme")
				in.Target, in.RequestID = target, "after "+string(target)
				in.ExpectedRevision, in.ExpectedEffectiveRevision = 3, 3
				got, err := closed.Request(ctx, in)
				if target == control.ModeShadow && (name == "return queued" || name == "return open" || name == "return committed") {
					require.ErrorContains(t, err, "another control return is queued or open")
					require.Nil(t, got)
					continue
				}
				require.NoError(t, err)
				if !state.recovers {
					require.Equal(t, map[control.Mode]string{control.ModeShadow: completeActivation, control.ModeEnforce: "BLOCKED"}[target], got.Phase)
					continue
				}
				require.Equal(t, recoveryRequired, got.Phase)
				require.Equal(t, in.RequestID, got.RequestID)
				require.Equal(t, target, got.Target)
				require.Equal(t, []cj.ReadinessBlocker{{Area: cj.UserManagement, Code: "RECOVERY_REQUIRED"}}, got.Blockers)
				require.Zero(t, got.Epoch)
				require.True(t, got.Fenced)
			}
			// The retry of a request another build accepted is not progress either.
			if state.recovers && state.epoch != 0 {
				got, err := closed.Request(ctx, requested("acme"))
				require.NoError(t, err)
				require.Equal(t, recoveryRequired, got.Phase)
				require.Equal(t, "one", got.RequestID)
				require.Equal(t, control.ModeEnforce, got.Target)
			}
			require.Equal(t, before, rows())
			var after []journalRequest
			require.NoError(t, db.Order("epoch").Find(&after).Error)
			require.Equal(t, journal, after)
		})
	}
}

// The switch alone does not arm a build: an epoch opened with no owner wired never finishes.
func TestCoordinatorWithoutOwnersIsClosed(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	c.owners = nil
	require.True(t, c.canEnforce)
	status, err := c.Request(t.Context(), in)
	require.NoError(t, err)
	require.Equal(t, "BLOCKED", status.Phase)
	require.Equal(t, "ENFORCEMENT_UNAVAILABLE", status.Blockers[0].Code)
	require.ErrorIs(t, c.Resume(t.Context()), errActivationFenced)
}

func TestDrainCoversBothBootsBeforeStoreCheck(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	ctx := t.Context()
	_, err := c.Request(ctx, in)
	require.NoError(t, err)
	require.NoError(t, c.Resume(ctx)) // PREPARE
	missing := map[string]bool{"k1": true, "k2": true}
	var calls []string
	c.owners = func(ctx context.Context, v cr.Census, p cj.ActivationProof, w cr.Requirement, d *cj.ActivationReceipt) (cj.ActivationReceipt, error) {
		switch w.Kind {
		case cj.ReceiptHandoffsClear:
			calls = append(calls, w.Subject)
			delete(missing, w.Subject)
			if len(calls) == 1 {
				// Even plausible columns must never reach the journal if the
				// transport refused the owner's evidence.
				receipt, _ := ownerFixture(ctx, v, p, w, d)
				return receipt, cj.ErrOwnerProof
			}
		case cj.ReceiptGrantsClear:
			// Store requests always land on cd1, even after a retry.
			calls = append(calls, "store@cd1")
			require.Equal(t, []string{"k1", "k2"}, v.ClearedBoots())
			if len(missing) != 0 {
				return cj.ActivationReceipt{}, errActivationFenced
			}
		}
		return ownerFixture(ctx, v, p, w, d)
	}
	err = c.Resume(ctx)
	var refused int64
	require.NoError(t, c.store.sys(ctx).Model(&journalReceipt{}).Where("kind = ? AND subject = ?", cj.ReceiptHandoffsClear, "k1").Count(&refused).Error)
	require.Zero(t, refused, "refused evidence must leave the durable slot empty")
	require.ErrorContains(t, err, cj.ErrOwnerProof.Error())
	require.NoError(t, c.store.sys(ctx).Model(&journalRequest{}).Where("tenant_id = ?", in.Tenant).
		UpdateColumn("lease_until", time.Now().Add(-time.Minute)).Error)
	require.NoError(t, c.Resume(ctx))
	require.Equal(t, []string{"k1", "k1", "k2", "store@cd1"}, calls)
	got, err := c.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.Equal(t, quiesceActivation, got.Phase)
}

func TestDrainNeedsEveryRegisteredBoot(t *testing.T) {
	for _, missing := range []string{"orphan", "same-pod", "legacy"} {
		t.Run(missing, func(t *testing.T) {
			c, in := placedCoordinatorFixture(t)
			ctx := t.Context()
			c.registered = func(ctx context.Context, v cr.Census, p cj.ActivationProof) ([]cj.ShadowBoot, error) {
				var staged int64
				require.NoError(t, c.store.sys(ctx).Model(&journalReceipt{}).Where("kind = ?", cj.ReceiptStaged).Count(&staged).Error)
				require.EqualValues(t, 2, staged)
				boots, _ := registeredFixture(ctx, v, p)
				if missing == "legacy" {
					return boots[:1], nil
				}
				b := boots[0]
				if missing == "orphan" {
					b.PodUID = "gone"
				}
				b.BootID = "predecessor"
				return append(boots, b), nil
			}
			c.owners = func(ctx context.Context, v cr.Census, p cj.ActivationProof, w cr.Requirement, d *cj.ActivationReceipt) (cj.ActivationReceipt, error) {
				if w.Subject == "predecessor" {
					w.Subject = "k1"
				}
				return ownerFixture(ctx, v, p, w, d)
			}
			_, err := c.Request(ctx, in)
			require.NoError(t, err)
			require.NoError(t, c.Resume(ctx))
			err = c.Resume(ctx)
			if missing == "legacy" {
				require.ErrorContains(t, err, "cd2")
			} else {
				require.ErrorContains(t, err, "predecessor")
			}
		})
	}
}

func TestActivationRejectsIncompleteAndForeignReceipts(t *testing.T) {
	for _, bad := range []cr.Requirement{
		storeProof(cj.DeviceManagement, cj.ReceiptWritersIdle), storeProof(cj.CommandDelivery, cj.ReceiptWritersIdle),
		storeProof(cj.CommandDelivery, cj.ReceiptGrantsClear), {Owner: cj.CommandDelivery, Kind: cj.ReceiptHandoffsClear, Subject: "k2"},
		storeProof(cj.CommandDelivery, cj.ReceiptAck), storeProof(cj.DeviceManagement, cj.ReceiptReleased)} {
		t.Run(string(bad.Kind)+bad.Owner, func(t *testing.T) {
			c, in := placedCoordinatorFixture(t)
			ctx := t.Context()
			_, err := c.Request(ctx, in)
			require.NoError(t, err)
			c.owners = func(ctx context.Context, v cr.Census, p cj.ActivationProof, w cr.Requirement, d *cj.ActivationReceipt) (cj.ActivationReceipt, error) {
				if w == bad {
					p.Incarnation++
				}
				return ownerFixture(ctx, v, p, w, d)
			}
			for range 6 {
				if err = c.Resume(ctx); err != nil {
					break
				}
			}
			require.Error(t, err)
			got, err := c.Status(ctx, in.Tenant)
			require.NoError(t, err)
			require.True(t, got.Fenced)
			require.False(t, got.Active)
			if bad.Kind == cj.ReceiptGrantsClear || bad.Kind == cj.ReceiptWritersIdle || bad.Kind == cj.ReceiptHandoffsClear {
				require.Equal(t, drainActivation, got.Phase)
			}
		})
	}
}

func TestActivationSupersession(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	ctx := t.Context()
	_, err := c.Request(ctx, in)
	require.NoError(t, err)
	require.NoError(t, c.Resume(ctx))
	require.NoError(t, c.Resume(ctx))
	c.scan = func(context.Context, string, string) cr.Census {
		v := cleanCensus()
		v.Writers[cj.CommandDelivery][1].UID = "replacement"
		return v
	}
	require.NoError(t, c.Resume(ctx))
	db := c.store.sys(ctx)
	var row journalRequest
	require.NoError(t, db.Take(&row).Error)
	require.EqualValues(t, 2, row.ProofRound)
	require.Equal(t, prepareActivation, row.Phase)
	require.NoError(t, db.Model(&Tenant{}).Where("token = ?", in.Tenant).Update("purge_state", PurgePurging).Error)
	require.Error(t, c.Resume(ctx))
	_, err = c.Request(ctx, in)
	require.ErrorIs(t, err, ErrTenantPurging)
}

func TestActivationEpochExhaustion(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	ctx := t.Context()
	require.NoError(t, c.store.sys(ctx).Create(&activationEvent{TenantId: in.Tenant, Incarnation: 1, Epoch: math.MaxInt64, Revision: 1, Step: prepareActivation, Actor: "operator", Reason: "last"}).Error)
	_, err := c.Request(ctx, in)
	require.ErrorIs(t, err, errActivationFenced)
}

func TestActivationFailedFinalReceiptStaysFenced(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	ctx := t.Context()
	_, err := c.Request(ctx, in)
	require.NoError(t, err)
	for range 6 {
		require.NoError(t, c.Resume(ctx))
	}
	db := c.store.sys(ctx)
	require.NoError(t, db.Where("kind = ? AND owner = ?", cj.ReceiptReleased, cj.CommandDelivery).Delete(&journalReceipt{}).Error)
	status, err := c.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.True(t, status.Fenced)
	require.False(t, status.Active)
	require.NoError(t, db.Model(&journalReceipt{}).Where("kind = ?", cj.ReceiptAck).Update("observed_at", time.Now().Add(time.Hour)).Error)
	_, err = c.Status(ctx, in.Tenant)
	require.ErrorIs(t, err, errActivationFenced)
}

func TestQueuedReturnAndPolicyFence(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	ctx := t.Context()
	_, err := c.Request(ctx, in)
	require.NoError(t, err)
	_, err = c.store.SetInstanceControlAdmissionPolicy(ctx, control.ModeShadow, 0, "other", "stale")
	require.ErrorIs(t, err, errActivationFenced)
	_, err = c.store.SetControlAdmissionPolicy(ctx, "acme", control.ModeShadow, 1, "other", "stale")
	require.ErrorIs(t, err, errActivationFenced)
	for range 3 {
		require.NoError(t, c.Resume(ctx))
	}
	in.Target = control.ModeShadow
	in.RequestID = "return"
	in.ExpectedRevision, in.ExpectedEffectiveRevision = 2, 2
	for range 2 {
		status, err := c.Request(ctx, in)
		require.NoError(t, err)
		require.Equal(t, "QUEUED", status.Phase)
		require.True(t, status.Fenced)
	}
	for range 9 {
		require.NoError(t, c.Resume(ctx))
	}
	status, err := c.Request(ctx, in)
	require.NoError(t, err)
	require.EqualValues(t, 2, status.Epoch)
	require.Equal(t, completeActivation, status.Phase)
	require.Equal(t, control.ModeShadow, status.Effective)
	_, err = c.store.SetInstanceControlAdmissionPolicy(ctx, control.ModeShadow, 0, "other", "released")
	require.NoError(t, err)
}

func TestReturnRequestIdentity(t *testing.T) {
	c, activate := placedCoordinatorFixture(t)
	ctx := t.Context()
	_, err := c.Request(ctx, activate)
	require.NoError(t, err)
	back := activate
	back.Target, back.RequestID = control.ModeShadow, "back"
	queued, err := c.Request(ctx, back)
	require.NoError(t, err)
	require.Equal(t, back.RequestID, queued.RequestID)
	require.Equal(t, "QUEUED", queued.Phase)
	tenant, err := c.store.TenantByToken(ctx, back.Tenant)
	require.NoError(t, err)
	key := journalKey{back.Tenant, tenant.ID, back.RequestID}
	closed := c.store.Coordinator(nil, nil, nil, "")
	recovery, err := closed.Request(ctx, back)
	require.NoError(t, err)
	require.Equal(t, recoveryRequired, recovery.Phase)
	require.Equal(t, back.RequestID, recovery.RequestID)
	require.EqualValues(t, 3, recovery.Revision)
	other := key
	other.id = "unknown"
	_, err = c.status(ctx, other)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	for _, phase := range []string{"QUEUED", prepareActivation, completeActivation} {
		if phase != "QUEUED" {
			for range 6 {
				require.NoError(t, c.Resume(ctx))
			}
		}
		t.Run(phase, func(t *testing.T) {
			c := testCoordinator(NewStore(c.store.db))
			if phase != completeActivation {
				other := back
				other.RequestID = "competitor"
				got, err := c.Request(ctx, other)
				require.ErrorContains(t, err, "another control return is queued or open")
				require.Nil(t, got)
			}
			changed := back
			changed.Actor = "someone else"
			_, err := c.Request(ctx, changed)
			require.ErrorIs(t, err, errActivationFenced)
			got, err := c.Request(ctx, back)
			require.NoError(t, err)
			require.Equal(t, back.RequestID, got.RequestID)
			require.Equal(t, phase, got.Phase)
			require.EqualValues(t, 3, got.Revision)
			if phase != "QUEUED" {
				require.EqualValues(t, 2, got.Epoch)
			}
			byID, err := c.status(ctx, key)
			require.NoError(t, err)
			require.Equal(t, got, byID)
			original, err := c.Request(ctx, activate)
			require.NoError(t, err)
			require.Equal(t, activate.RequestID, original.RequestID)
		})
	}
	activate.RequestID, activate.ExpectedRevision, activate.ExpectedEffectiveRevision = "later", 3, 3
	_, err = c.Request(ctx, activate)
	require.NoError(t, err)
	got, err := c.Request(ctx, back)
	require.NoError(t, err)
	require.Equal(t, back.RequestID, got.RequestID)
	require.EqualValues(t, 2, got.Epoch)
	require.Equal(t, completeActivation, got.Phase)
}

func TestShadowNoOpReplay(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	ctx := t.Context()
	c.canEnforce = false
	in.Target = control.ModeShadow
	_, err := c.store.SetInstanceControlAdmissionPolicy(ctx, control.ModeShadow, 0, "operator", "instance")
	require.NoError(t, err)
	in.ExpectedEffectiveRevision = 2
	first, err := c.Request(ctx, in)
	require.NoError(t, err)
	require.EqualValues(t, 2, first.Revision)
	require.Equal(t, completeActivation, first.Phase)
	require.Zero(t, first.Epoch)
	var receipt shadowReceipt
	require.NoError(t, c.store.sys(ctx).Take(&receipt).Error)
	require.Equal(t, in.Tenant, receipt.TenantId)
	require.Equal(t, in.RequestID, receipt.RequestID)
	require.Equal(t, first.Revision, receipt.Revision)
	require.Len(t, receipt.RequestHash, sha256.Size)
	for _, change := range []string{"reason", "target", "revision"} {
		t.Run(change, func(t *testing.T) {
			other := in
			switch change {
			case "reason":
				other.Reason = "different"
			case "target":
				other.Target = control.ModeEnforce
			case "revision":
				other.ExpectedEffectiveRevision++
			}
			got, err := c.Request(ctx, other)
			require.ErrorIs(t, err, errActivationFenced)
			require.Nil(t, got)
		})
	}
	_, err = c.store.SetControlAdmissionPolicy(ctx, in.Tenant, control.ModeInherit, 1, "operator", "change")
	require.NoError(t, err)
	restarted := NewStore(c.store.db).Coordinator(nil, nil, nil, "")
	got, err := restarted.Request(ctx, in)
	require.NoError(t, err)
	require.Equal(t, first, got)
	current, err := restarted.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.Nil(t, current)

	// Even a retained receipt from a previous incarnation cannot claim a new ID.
	require.NoError(t, c.store.sys(ctx).Model(&shadowReceipt{}).Where("tenant_id = ?", in.Tenant).
		Update("incarnation", receipt.Incarnation+1).Error)
	_, err = restarted.Request(ctx, in)
	require.ErrorIs(t, err, ErrControlAdmissionPolicyRevision)
}

func shadowReceipts(t *testing.T, s *Store) int64 {
	t.Helper()
	var kept int64
	require.NoError(t, s.sys(t.Context()).Model(&shadowReceipt{}).Count(&kept).Error)
	return kept
}

// A request that changes nothing completes whether or not a receipt can be kept.
func TestShadowNoOpCompletesWithoutAReceipt(t *testing.T) {
	older := cleanCensus()
	older.Writers[cj.UserManagement] = append(older.Writers[cj.UserManagement], cr.Writer{Name: "older"})
	// The chart leaves claimReadinessCensus off, so the pod has neither the config secret
	// name nor the mounted credential. This is the scanner main.go wires, over no peers.
	chartDefault := func(ctx context.Context, tenant, revision string) cr.Census {
		return cr.NewScanner(nil, func(string, string, string) (auth.IssuedToken, error) {
			return auth.IssuedToken{}, errors.New("no peer")
		}, cr.InClusterInventory("instance"), config.ServiceEndpoint{}, config.ServiceEndpoint{})(ctx, tenant, revision)
	}
	t.Setenv("DC_CLAIM_READINESS_CONFIG_SECRET", "")
	for name, scan := range map[string]cr.Scanner{
		"chart default": chartDefault,
		"an older pod":  func(context.Context, string, string) cr.Census { return older },
		"no scanner":    nil,
	} {
		t.Run(name, func(t *testing.T) {
			c, in := placedCoordinatorFixture(t)
			in.Target = control.ModeShadow
			c.scan = scan
			for range 2 {
				got, err := c.Request(t.Context(), in)
				require.NoError(t, err)
				require.Equal(t, &ControlStatus{Tenant: in.Tenant, RequestID: in.RequestID, Phase: completeActivation,
					Target: control.ModeShadow, Effective: control.ModeShadow, Revision: 1}, got)
			}
			require.Zero(t, shadowReceipts(t, c.store))
			stale := in
			stale.ExpectedEffectiveRevision = 2
			_, err := c.Request(t.Context(), stale)
			require.ErrorIs(t, err, ErrControlAdmissionPolicyRevision)
			// Once every pod is proven current the same request keeps its receipt.
			got, err := testCoordinator(c.store).Request(t.Context(), in)
			require.NoError(t, err)
			require.Equal(t, completeActivation, got.Phase)
			require.EqualValues(t, 1, shadowReceipts(t, c.store))
		})
	}
}

// The state is judged again after the census, which runs outside the locks.
func TestShadowNoOpRechecksAfterTheCensus(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	in.Target = control.ModeShadow
	c.scan = func(ctx context.Context, _, _ string) cr.Census {
		_, err := c.store.SetControlAdmissionPolicy(ctx, in.Tenant, control.ModeInherit, 1, "other", "change")
		require.NoError(t, err)
		return cr.Census{}
	}
	_, err := c.Request(t.Context(), in)
	require.ErrorIs(t, err, ErrControlAdmissionPolicyRevision)
}

func TestShadowReceiptsAreBoundedAtOneRevision(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	in.Target = control.ModeShadow
	first := in
	for i := range maxShadowReceipts + 2 {
		if i > 0 {
			in.RequestID = fmt.Sprintf("request-%d", i)
		}
		got, err := c.Request(t.Context(), in)
		require.NoError(t, err)
		require.Equal(t, in.RequestID, got.RequestID)
		require.Equal(t, completeActivation, got.Phase)
	}
	require.EqualValues(t, maxShadowReceipts, shadowReceipts(t, c.store))
	// A receipt already kept still answers its own request, and only that one.
	_, err := c.Request(t.Context(), first)
	require.NoError(t, err)
	first.Reason = "different"
	_, err = c.Request(t.Context(), first)
	require.ErrorIs(t, err, errActivationFenced)
	// The bound is per revision.
	_, err = c.store.SetInstanceControlAdmissionPolicy(t.Context(), control.ModeShadow, 0, "operator", "instance")
	require.NoError(t, err)
	in.RequestID, in.ExpectedEffectiveRevision = "next", 2
	_, err = c.Request(t.Context(), in)
	require.NoError(t, err)
	require.EqualValues(t, maxShadowReceipts+1, shadowReceipts(t, c.store))
}

// A return that read an older policy must not run on the revisions of the activation it
// would queue behind.
func TestStaleReturnIsNotQueued(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	ctx := t.Context()
	_, err := c.Request(ctx, in)
	require.NoError(t, err)
	back := in
	back.Target, back.RequestID = control.ModeShadow, "back"
	for _, stale := range [][2]int64{{0, 1}, {1, 2}, {0, 0}} {
		back.ExpectedRevision, back.ExpectedEffectiveRevision = stale[0], stale[1]
		_, err := c.Request(ctx, back)
		require.ErrorIs(t, err, ErrControlAdmissionPolicyRevision)
	}
	var queued int64
	require.NoError(t, c.store.sys(ctx).Model(&pendingReturn{}).Count(&queued).Error)
	require.Zero(t, queued)
	back.ExpectedRevision, back.ExpectedEffectiveRevision = 1, 1
	got, err := c.Request(ctx, back)
	require.NoError(t, err)
	require.Equal(t, "QUEUED", got.Phase)
}

func TestShadowNoOpReturnsItsOwnReceipt(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	ctx := t.Context()
	require.NoError(t, c.store.sys(ctx).Create(&Tenant{Token: "peer", Enabled: true}).Error)
	in.Tenant, in.Target = "peer", control.ModeShadow
	in.ExpectedRevision, in.ExpectedEffectiveRevision = 0, 0
	first, err := c.Request(ctx, in)
	require.NoError(t, err)
	require.EqualValues(t, 1, first.Epoch)
	in.RequestID, in.ExpectedRevision, in.ExpectedEffectiveRevision = "second", 1, 1
	second, err := c.Request(ctx, in)
	require.NoError(t, err)
	require.Equal(t, in.RequestID, second.RequestID)
	require.Equal(t, completeActivation, second.Phase)
	require.EqualValues(t, 1, second.Revision)
	require.Zero(t, second.Epoch)
	current, err := c.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.Equal(t, first, current)
}

func TestActivationAcceptsAnInheritedEffectiveRevision(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	ctx := t.Context()
	peer := Tenant{Token: "peer", Enabled: true}
	require.NoError(t, c.store.sys(ctx).Create(&peer).Error)
	require.NoError(t, c.store.sys(ctx).Model(&peer).UpdateColumn("control_creation_pending", false).Error)
	in.Tenant = "peer"
	in.ExpectedRevision, in.ExpectedEffectiveRevision = 0, 0
	_, err := c.Request(ctx, in)
	require.ErrorIs(t, err, errActivationFenced)
	_, err = c.store.SetInstanceControlAdmissionPolicy(ctx, control.ModeShadow, 0, "operator", "default")
	require.NoError(t, err)
	in.ExpectedEffectiveRevision = 1
	status, err := c.Request(ctx, in)
	require.NoError(t, err)
	require.EqualValues(t, 2, status.Revision)
}

func TestActivationTakeoverLosesRouteExclusion(t *testing.T) {
	for _, steps := range []int{1, 2} {
		t.Run(fmt.Sprint(steps), func(t *testing.T) {
			c, in := placedCoordinatorFixture(t)
			ctx := t.Context()
			_, err := c.Request(ctx, in)
			require.NoError(t, err)
			for range steps {
				require.NoError(t, c.Resume(ctx))
			}
			before, err := c.Status(ctx, in.Tenant)
			require.NoError(t, err)
			c = testCoordinator(c.store)
			c.worker = "replacement"
			c.scan = withoutRoute(c.scan)
			OnOwnerCallForTest(c, func() { t.Fatal("owner called without a route fence") })
			require.ErrorContains(t, c.Resume(ctx), errActivationFenced.Error())
			after, err := c.Status(ctx, in.Tenant)
			require.NoError(t, err)
			require.Equal(t, before.Phase, after.Phase)
			require.False(t, after.Active)
			var n int64
			require.NoError(t, c.store.sys(ctx).Model(&deliveryRecovery{}).Count(&n).Error)
			require.Zero(t, n)
		})
	}
	for _, tc := range []struct {
		name    string
		steps   int
		partial bool
	}{
		{"commit", 3, false}, {"partial ACK", 3, true}, {"ACK", 4, false},
		{"release", 5, false}, {"partial RELEASE", 5, true}, {"completed", 6, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, in := placedCoordinatorFixture(t)
			checkRestrictedRecovery(t, c, in, tc.steps, tc.partial)
		})
	}
}

func TestActivationTakeoverAfterPartialAck(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	ctx := t.Context()
	_, err := c.Request(ctx, in)
	require.NoError(t, err)
	for range 3 {
		require.NoError(t, c.Resume(ctx))
	}
	c.owners = func(ctx context.Context, v cr.Census, p cj.ActivationProof, w cr.Requirement, d *cj.ActivationReceipt) (cj.ActivationReceipt, error) {
		if w.Owner == cj.CommandDelivery {
			return cj.ActivationReceipt{}, errActivationFenced
		}
		return ownerFixture(ctx, v, p, w, d)
	}
	require.Error(t, c.Resume(ctx))
	status, err := c.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.True(t, status.DeviceAck)
	require.False(t, status.CommandAck)
	require.True(t, status.Fenced)
	db := c.store.sys(ctx)
	require.NoError(t, db.Model(&journalRequest{}).Where("tenant_id = ?", in.Tenant).UpdateColumn("lease_until", time.Now().Add(-time.Minute)).Error)
	c = testCoordinator(c.store)
	c.worker = "replacement"
	for range 3 {
		require.NoError(t, c.Resume(ctx))
	}
	status, err = c.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.True(t, status.Active)
	require.EqualValues(t, 1, status.Epoch)
}

func TestActivationRechecksBeforeCommit(t *testing.T) {
	for _, fault := range []string{"blocker", "expired", "disabled", "stale", "closed", "missing grant", "missing writer", "missing handoff", "late boot"} {
		t.Run(fault, func(t *testing.T) {
			c, in := placedCoordinatorFixture(t)
			ctx := t.Context()
			db := c.store.sys(ctx)
			_, err := c.Request(ctx, in)
			require.NoError(t, err)
			require.NoError(t, c.Resume(ctx))
			require.NoError(t, c.Resume(ctx))
			switch fault {
			case "blocker":
				c.scan = func(context.Context, string, string) cr.Census {
					v := cleanCensus()
					v.Blockers = []cj.ReadinessBlocker{{Code: "LIVE_OLD_WRITER"}}
					return v
				}
			case "expired":
				var grant journalReceipt
				require.NoError(t, db.Where("kind = ?", cj.ReceiptGrantsClear).Take(&grant).Error)
				at := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Second)
				grant.ValidUntil = &at
				grant.ObservedAt = at.Add(-time.Second)
				sig, err := cr.Attest(ctx, c.keys, grant.ActivationReceipt)
				require.NoError(t, err)
				sum := sha256.Sum256(sig)
				require.NoError(t, db.Model(&journalReceipt{}).Where("kind = ?", cj.ReceiptGrantsClear).UpdateColumns(map[string]any{"observed_at": grant.ObservedAt, "valid_until": at, "evidence": sig, "evidence_hash": sum[:]}).Error)
			case "disabled":
				require.NoError(t, db.Model(&Tenant{}).Where("token = ?", in.Tenant).Update("enabled", false).Error)
			case "stale":
				require.NoError(t, db.Create(&ControlAdmissionPolicyRevision{Revision: 1, Requested: control.ModeShadow, Actor: "old", Reason: "old pod"}).Error)
			case "closed":
				c.canEnforce = false
			case "missing grant":
				require.NoError(t, db.Where("kind = ?", cj.ReceiptGrantsClear).Delete(&journalReceipt{}).Error)
			case "missing writer":
				require.NoError(t, db.Where("kind = ? AND owner = ?", cj.ReceiptWritersIdle, cj.DeviceManagement).Delete(&journalReceipt{}).Error)
			case "missing handoff":
				require.NoError(t, db.Where("subject = ?", "k2").Delete(&journalReceipt{}).Error)
			case "late boot":
				// Registry changes before Kubernetes reports the new container.
				c.registered = func(ctx context.Context, v cr.Census, p cj.ActivationProof) ([]cj.ShadowBoot, error) {
					boots, _ := registeredFixture(ctx, v, p)
					next := boots[0]
					next.BootID = "late-key"
					return append(boots, next), nil
				}
			}
			err = c.Resume(ctx)
			if fault == "late boot" {
				require.ErrorContains(t, err, "late-key")
			}
			if fault == "expired" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
			p, err := c.store.ControlAdmissionPolicy(ctx, in.Tenant)
			require.NoError(t, err)
			require.Equal(t, control.ModeShadow, p.Requested)
			status, err := c.Status(ctx, in.Tenant)
			require.NoError(t, err)
			require.False(t, status.Active)
			if fault == "expired" {
				require.Equal(t, prepareActivation, status.Phase)
			}
		})
	}
}

func TestActivationRejectsRecreatedOwnerBeforeSigning(t *testing.T) {
	proof := journalRequest{TenantId: "acme", Incarnation: 2, RequestID: "r", Epoch: 1, Revision: 2, Target: control.ModeEnforce, ProofRound: 1}.proof(cleanCensus().Hash())
	ack := storeProof(cj.CommandDelivery, cj.ReceiptAck)
	r, err := ownerFixture(t.Context(), cleanCensus(), proof, ack, nil)
	require.NoError(t, err)
	require.True(t, matchesReceipt(r, proof, ack))
	r.Incarnation--
	require.False(t, matchesReceipt(r, proof, ack))
}

func TestSamePodRestartRestagesBeforeCommit(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	ctx := t.Context()
	_, err := c.Request(ctx, in)
	require.NoError(t, err)
	require.NoError(t, c.Resume(ctx))
	require.NoError(t, c.Resume(ctx))
	c.scan = func(context.Context, string, string) cr.Census {
		v := cleanCensus()
		v.Writers[cj.CommandDelivery][0].ContainerID = "new-container"
		return v
	}
	require.NoError(t, c.Resume(ctx))
	status, err := c.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.Equal(t, prepareActivation, status.Phase)
}

func TestNewCensusRestagesBeforeDrain(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	ctx := t.Context()
	_, err := c.Request(ctx, in)
	require.NoError(t, err)
	require.NoError(t, c.Resume(ctx))
	c.scan = func(context.Context, string, string) cr.Census {
		v := cleanCensus()
		v.Writers[cj.CommandDelivery][1].UID = "replacement"
		return v
	}
	c.owners = func(context.Context, cr.Census, cj.ActivationProof, cr.Requirement, *cj.ActivationReceipt) (cj.ActivationReceipt, error) {
		t.Fatal("old round issued a drain operation against a new replica")
		return cj.ActivationReceipt{}, errActivationFenced
	}
	require.NoError(t, c.Resume(ctx))
	status, err := c.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.Equal(t, prepareActivation, status.Phase)
}

func TestOpenEpochReportsStaleInstanceRevision(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	ctx := t.Context()
	_, err := c.Request(ctx, in)
	require.NoError(t, err)
	back := in
	back.Target, back.RequestID = control.ModeShadow, "back"
	_, err = c.Request(ctx, back)
	require.NoError(t, err)
	// Simulate drift that predates the database guard. The tenant revision
	// itself is current, and even the instance mode is unchanged.
	require.NoError(t, c.store.sys(ctx).Create(&ControlAdmissionPolicyRevision{
		Revision: 1, Requested: control.ModeShadow, Actor: "old", Reason: "overlap",
	}).Error)
	require.ErrorContains(t, c.Resume(ctx), ErrControlAdmissionPolicyRevision.Error())
	closed := c.store.Coordinator(nil, nil, nil, "")
	for _, reader := range []*Coordinator{c, closed} {
		status, err := reader.Status(ctx, in.Tenant)
		require.NoError(t, err)
		changed := cj.ReadinessBlocker{Area: cj.UserManagement, Code: "POLICY_CHANGED"}
		require.Contains(t, status.Blockers, changed)
		if reader == closed {
			fresh := in
			fresh.RequestID = "retry"
			refused, err := reader.Request(ctx, fresh)
			require.NoError(t, err)
			require.Contains(t, refused.Blockers, changed)
		}
		for _, replay := range []ControlRequest{in, back} {
			status, err = reader.Request(ctx, replay)
			require.NoError(t, err)
			require.Contains(t, status.Blockers, changed)
			require.True(t, status.Fenced)
			require.False(t, status.Active)
		}
	}
}

func TestRecoveryRefusesOldWriters(t *testing.T) {
	for _, fault := range []string{"old issuer", "old replica", "early owner", "unattested owner", "incapable owner"} {
		t.Run(fault, func(t *testing.T) {
			ctx := t.Context()
			c, in := placedCoordinatorFixture(t)
			bad := cleanCensus()
			owner := bad.Evidence[cj.CommandDelivery]
			switch fault {
			case "old issuer":
				bad.Writers[cj.UserManagement] = append(bad.Writers[cj.UserManagement], cr.Writer{
					Name: "old", UID: "old", ExpectedArea: true, IP: "127.0.0.5",
				})
			case "old replica":
				bad.Blockers = []cj.ReadinessBlocker{{Area: cj.CommandDelivery, Code: "LIVE_OLD_WRITER", Subject: "two"}}
			case "early owner":
				owner.WriterProtocol = 2
			case "unattested owner":
				bad.Writers[cj.DeviceManagement][0].Trusted = false
			case "incapable owner":
				owner.CanEnforce = false
			}
			bad.Evidence[cj.CommandDelivery] = owner
			overlap := func(context.Context, string, string) cr.Census { return bad }
			current := c.scan
			c.scan = overlap
			status, err := c.Request(ctx, in)
			require.NoError(t, err)
			require.Equal(t, "BLOCKED", status.Phase)
			c.scan = current
			_, err = c.Request(ctx, in)
			require.NoError(t, err)
			for range 3 {
				require.NoError(t, c.Resume(ctx))
			}
			// After COMMIT even a complete stage and an existing signing
			// key must not let a takeover skip the writer census.
			c.scan = overlap
			c.owners = func(context.Context, cr.Census, cj.ActivationProof, cr.Requirement, *cj.ActivationReceipt) (cj.ActivationReceipt, error) {
				t.Fatal("called an owner during overlap")
				return cj.ActivationReceipt{}, nil
			}
			require.Error(t, c.Resume(ctx))
			back := in
			back.Target, back.RequestID = control.ModeShadow, "back"
			back.ExpectedRevision, back.ExpectedEffectiveRevision = 2, 2
			queued, err := c.Request(ctx, back)
			require.NoError(t, err)
			require.Equal(t, "QUEUED", queued.Phase)
			require.True(t, queued.Fenced)
			require.Contains(t, queued.Blockers, deliveryRecoveryBlocker)
			status, err = c.Request(ctx, in)
			require.NoError(t, err)
			require.Equal(t, commitActivation, status.Phase)
			require.False(t, status.DeviceAck || status.CommandAck)
			// A clean replacement cannot erase a decision. The original
			// operation now needs both durable holds before it can progress.
			c = testCoordinator(c.store)
			require.Error(t, c.Resume(ctx))
			status, err = c.Request(ctx, back)
			require.NoError(t, err)
			require.Equal(t, queued, status)

			// The overlap can also start after ENFORCE completed. The return
			// itself must then find the loss: nothing has fenced the release.
			c, in = placedCoordinatorFixture(t)
			_, err = c.Request(ctx, in)
			require.NoError(t, err)
			for range 6 {
				require.NoError(t, c.Resume(ctx))
			}
			db := c.store.sys(ctx)
			var decisions int64
			require.NoError(t, db.Model(&deliveryRecovery{}).Count(&decisions).Error)
			require.Zero(t, decisions)
			c.scan = overlap
			queued, err = c.Request(ctx, back)
			require.NoError(t, err)
			require.Equal(t, "QUEUED", queued.Phase)
			require.True(t, queued.Fenced)
			require.Contains(t, queued.Blockers, deliveryRecoveryBlocker)
			var epochs []journalRequest
			require.NoError(t, db.Find(&epochs).Error)
			require.Len(t, epochs, 1, "an unfenced return opened its own epoch")
			require.Equal(t, completeActivation, epochs[0].Phase)
			var decision deliveryRecovery
			require.NoError(t, db.Take(&decision).Error)
			require.Equal(t, epochs[0].Epoch, decision.Epoch)
			// The fence outlives the overlap and the process.
			c = testCoordinator(NewStore(c.store.db))
			status, err = c.Status(ctx, in.Tenant)
			require.NoError(t, err)
			require.Equal(t, queued, status)

			// A normal return already admitted before overlap still refuses
			// unqualified writers in PREPARE.
			c, in = placedCoordinatorFixture(t)
			_, err = c.Request(ctx, in)
			require.NoError(t, err)
			for range 6 {
				require.NoError(t, c.Resume(ctx))
			}
			_, err = c.Request(ctx, back)
			require.NoError(t, err)
			c.scan = overlap
			require.Error(t, c.Resume(ctx))
			status, err = c.Status(ctx, in.Tenant)
			require.NoError(t, err)
			require.Equal(t, prepareActivation, status.Phase)
		})
	}
}

func TestNonHomeOwnerRequestDoesNotOpen(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	for vp := range 4 {
		require.NoError(t, c.store.AssignVPartition(t.Context(), vp, 1))
	}
	_, err := c.Request(t.Context(), in)
	require.ErrorIs(t, err, errActivationFenced)
	var rows int64
	require.NoError(t, c.store.sys(t.Context()).Model(&journalRequest{}).Count(&rows).Error)
	require.Zero(t, rows)
}

// A drain observed for an earlier occupant of a tenant token does not follow the token to a new one.
func TestMQTT5DrainDoesNotFollowReusedToken(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	ctx := t.Context()
	old, err := c.store.TenantByToken(ctx, in.Tenant)
	require.NoError(t, err)
	before := c.census(ctx, in.Tenant, 1)
	require.Empty(t, before.ReadinessBlockers(in.Tenant))
	db := c.store.sys(ctx)
	require.NoError(t, db.Unscoped().Delete(old).Error)
	fresh := Tenant{Token: in.Tenant, Enabled: true}
	require.NoError(t, db.Create(&fresh).Error)
	require.NotEqual(t, old.ID, fresh.ID)
	censusRows.Store(censusRowKey{c.store, in.Tenant}, fresh.ID)
	// Give the new row a creation record, so only the listener observation can block it.
	require.NoError(t, db.Model(&Tenant{}).Where("id = ?", fresh.ID).UpdateColumn("control_creation_pending", false).Error)
	scan := c.scan
	c.scan = func(context.Context, string, string) cr.Census { return before }
	got, err := c.Request(ctx, in)
	require.NoError(t, err)
	require.Equal(t, "BLOCKED", got.Phase)
	require.True(t, slices.ContainsFunc(got.Blockers, func(b cj.ReadinessBlocker) bool { return b.Code == "MQTT5_EXCLUSION_UNPROVEN" }))
	c.scan = scan
	got, err = c.Request(ctx, in)
	require.NoError(t, err)
	require.Equal(t, prepareActivation, got.Phase)
}
