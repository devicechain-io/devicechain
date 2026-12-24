// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package model

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/attrprotocol"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
)

func TestFleetPGOTALostCreateReply(t *testing.T) {
	api, ctx := newF6SPostgres(t)
	armed(t)
	dev := seedConfiguredDevice(t, api, ctx, []ConfigurationKey{{Key: "mode", ValueType: "STRING"}})
	api.OTAEligibility = func(context.Context, string) (FleetOTAArtifact, []string, error) {
		return otaArtifact(), []string{"prof"}, nil
	}
	judgeOTAReplay(t, api, otaWriter(ctx), dev, func() uint {
		api.TokenQuarantine = &quarantineTestBroker{window: time.Hour}
		ok, err := api.DeleteDevice(ctx, dev.Token)
		require.NoError(t, err)
		require.True(t, ok)
		api.tokenPruneTenant, err = ctxTenant(ctx)
		require.NoError(t, err)
		require.NoError(t, api.PruneDeviceTokenTombstones(ctx))
		row, blocked, err := api.DeviceTokenQuarantine(ctx, dev.Token)
		require.NoError(t, err)
		require.True(t, blocked)
		require.NotNil(t, row)
		replacement, err := api.CreateDeviceWithTokenOverride(otaWriter(ctx), &DeviceCreateRequest{Token: dev.Token, DeviceTypeToken: "sensor"}, row.Generation)
		require.NoError(t, err)
		return replacement.ID
	})
}

// otaGate stops the first transaction that reaches one table event, so a test can
// place a second connection inside it. The real create and delete paths run unchanged.
type otaGate struct {
	pid     int64
	release func()
}

func newOTAGate(t *testing.T, api *Api, ctx context.Context, trigger string) otaGate {
	t.Helper()
	db := api.RDB.DB(ctx)
	// The paused transaction may wait past its own two-second lock bound.
	require.NoError(t, db.Exec(`CREATE FUNCTION "device-management".ota_gate() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
	PERFORM set_config('lock_timeout', '0', true);
	PERFORM pg_advisory_xact_lock(4584);
	RETURN COALESCE(NEW, OLD);
END $$`).Error)
	require.NoError(t, db.Exec(trigger).Error)
	tx := db.Begin()
	require.NoError(t, tx.Error)
	g := otaGate{release: sync.OnceFunc(func() { tx.Rollback() })}
	t.Cleanup(g.release)
	require.NoError(t, tx.Exec("SELECT pg_advisory_xact_lock(4584)").Error)
	require.NoError(t, tx.Raw("SELECT pg_backend_pid()").Scan(&g.pid).Error)
	return g
}

type otaCall struct {
	done chan struct{}
	err  error
}

func (g otaGate) start(t *testing.T, fn func() error) *otaCall {
	c := &otaCall{done: make(chan struct{})}
	go func() {
		defer close(c.done)
		c.err = fn()
	}()
	// A failed assertion must not close the pool under a paused transaction.
	t.Cleanup(func() { g.release(); <-c.done })
	return c
}

// otaFinished is the call's error once it has finished, nil while it runs: err is written before
// done closes and read only after it, so an assertion message cannot race the call.
func otaFinished(c *otaCall) error {
	select {
	case <-c.done:
		return c.err
	default:
		return nil
	}
}

// otaWaiter returns the backend waiting on holder, or zero once call finishes without waiting.
func otaWaiter(t *testing.T, api *Api, ctx context.Context, holder int64, call *otaCall) int64 {
	t.Helper()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		var pids []int64
		require.NoError(t, api.RDB.DB(ctx).Raw("SELECT pid FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid))", holder).
			Scan(&pids).Error)
		if len(pids) > 0 {
			return pids[0]
		}
		select {
		case <-call.done:
			return 0
		case <-ctx.Done():
			t.Fatal("neither a lock wait nor a result before the test budget")
		case <-tick.C:
		}
	}
}

func otaRaceFixture(t *testing.T) (*Api, context.Context, *Device) {
	t.Helper()
	api, ctx := newF6SPostgres(t)
	armed(t)
	dev := seedConfiguredDevice(t, api, ctx, []ConfigurationKey{{Key: "mode", ValueType: "STRING"}})
	api.OTAEligibility = func(context.Context, string) (FleetOTAArtifact, []string, error) {
		return otaArtifact(), []string{"prof"}, nil
	}
	return api, ctx, dev
}

func otaDelete(api *Api, ctx context.Context, token string) func() error {
	return func() error {
		ok, err := api.DeleteDevice(ctx, token)
		if err == nil && !ok {
			return errors.New("the device was not deleted")
		}
		return err
	}
}

func requireNoOTAToken(t *testing.T, api *Api, ctx context.Context, token string) {
	t.Helper()
	var n int64
	require.NoError(t, api.RDB.DB(ctx).Model(&FleetOperationLine{}).Where("target_key = ?", token).Count(&n).Error)
	require.Zero(t, n, "the ledger retained an erased token")
}

// The delete has redacted the lines it can see and removed nothing yet. A create that
// plans now still sees the device. It must wait for the delete and then be refused.
func TestFleetPGOTADeleteBeforeSeal(t *testing.T) {
	api, ctx, dev := otaRaceFixture(t)
	gate := newOTAGate(t, api, ctx, `CREATE TRIGGER ota_gate BEFORE DELETE ON "device-management".devices
FOR EACH ROW EXECUTE FUNCTION "device-management".ota_gate()`)
	del := gate.start(t, otaDelete(api, ctx, dev.Token))
	deleting := otaWaiter(t, api, ctx, gate.pid, del)
	require.NotZero(t, deleting, "the delete never reached its row: %v", otaFinished(del))
	create := gate.start(t, func() error {
		_, err := api.CreateFleetOperation(otaWriter(ctx), otaRequest(dev.Token), alice.Name)
		return err
	})
	waited := otaWaiter(t, api, ctx, deleting, create)
	gate.release()
	<-del.done
	<-create.done
	require.NoError(t, del.err)
	requireNoOTAToken(t, api, ctx, dev.Token)
	require.NotZero(t, waited, "the seal did not wait for the delete")
	requireFleetCode(t, create.err, FleetCodeConflict)
	var n int64
	require.NoError(t, api.RDB.DB(ctx).Model(&FleetOperation{}).Count(&n).Error)
	require.Zero(t, n, "the refused create left an operation")
}

// The seal holds its devices but has written no line. A delete that starts now must
// wait for the commit, and then find and redact the new line.
func TestFleetPGOTASealBeforeDelete(t *testing.T) {
	api, ctx, dev := otaRaceFixture(t)
	gate := newOTAGate(t, api, ctx, `CREATE TRIGGER ota_gate BEFORE INSERT ON "device-management".fleet_operation_lines
FOR EACH ROW EXECUTE FUNCTION "device-management".ota_gate()`)
	create := gate.start(t, func() error {
		_, err := api.CreateFleetOperation(otaWriter(ctx), otaRequest(dev.Token), alice.Name)
		return err
	})
	sealing := otaWaiter(t, api, ctx, gate.pid, create)
	require.NotZero(t, sealing, "the create never reached its lines: %v", otaFinished(create))
	del := gate.start(t, otaDelete(api, ctx, dev.Token))
	waited := otaWaiter(t, api, ctx, sealing, del)
	gate.release()
	<-create.done
	<-del.done
	require.NoError(t, create.err)
	require.NoError(t, del.err)
	requireNoOTAToken(t, api, ctx, dev.Token)
	require.NotZero(t, waited, "the delete did not wait for the seal")
	var line FleetOperationLine
	require.NoError(t, api.RDB.DB(ctx).Where("target_id = ?", dev.ID).First(&line).Error)
	require.True(t, line.RedactedAt.Valid)
}

type otaReceiptProbe struct {
	calls, reads int
	receipt      *ota.FleetReceipt
	loseReply    bool
}

func (p *otaReceiptProbe) FleetOTAHandoff(_ context.Context, req ota.FleetHandoff, send bool) (*ota.FleetReceipt, error) {
	if !send {
		p.reads++
		return p.receipt, nil
	}
	p.calls++
	p.receipt = &ota.FleetReceipt{AssignmentToken: fmt.Sprintf("assignment-%d", req.LineID), AttemptToken: "attempt"}
	if p.loseReply {
		return nil, errors.New("reply lost")
	}
	return p.receipt, nil
}

func runningOTAHandoff(t *testing.T) (*Api, context.Context, *FleetOperation, []FleetOperationLine, FleetLease, *otaReceiptProbe) {
	t.Helper()
	api, ctx, dev := otaRaceFixture(t)
	ctx = otaWriter(ctx)
	other := Device{DeviceTypeId: dev.DeviceTypeId}
	other.Token = "ota-second"
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Create(&other).Error)
	req := otaRequest(dev.Token, other.Token)
	req.OTAAssign.MaxInFlight = 1
	op, err := api.CreateFleetOperation(ctx, req, alice.Name)
	require.NoError(t, err)
	op, err = api.StartFleetOperation(ctx, req.Token, op.ContractDigest, alice)
	require.NoError(t, err)
	cleanupFleetTestOperation(t, api, ctx, req.Token)
	var lines []FleetOperationLine
	require.NoError(t, db.Where("operation_id = ?", op.ID).Order("ordinal").Find(&lines).Error)
	probe := &otaReceiptProbe{}
	api.OTAHandoff = probe
	return api, ctx, op, lines, FleetLease{op.ExecutionEpoch, op.Grantee, time.Now().Add(FleetLeaseTTL)}, probe
}

func TestFleetPGOTAHandoffLostReply(t *testing.T) {
	api, ctx, op, lines, lease, peer := runningOTAHandoff(t)
	peer.loseReply = true
	_, err := api.PostFleetLine(ctx, op.ID, lines[0].ID, lease)
	require.NoError(t, err)
	_, err = api.sendFleetOTA(ctx, op, lines[0].ID)
	require.ErrorContains(t, err, "reply lost")
	peer.loseReply = false
	_, err = api.AbortFleetOperation(ctx, op.Token, alice.Name)
	require.NoError(t, err)
	replica := NewApi(api.RDB)
	replica.OTAHandoff = peer
	require.NoError(t, replica.RunFleetDriver(ctx))
	require.Equal(t, 1, peer.calls, "receipt replay issued another assignment")
	require.NoError(t, api.RDB.DB(ctx).First(&lines[0], lines[0].ID).Error)
	require.Equal(t, peer.receipt.AssignmentToken, lines[0].OTAAssignmentToken.String)
}

func TestFleetPGOTAHandoffUnknownCapacity(t *testing.T) {
	api, ctx, op, lines, lease, peer := runningOTAHandoff(t)
	_, err := api.PostFleetLine(ctx, op.ID, lines[0].ID, lease)
	require.NoError(t, err)
	_, err = api.sendFleetOTA(ctx, op, lines[0].ID)
	require.NoError(t, err)
	require.NoError(t, api.RDB.DB(ctx).Model(&lines[0]).Update("settlement", "AMBIGUOUS").Error)
	replica := NewApi(api.RDB)
	replica.OTAHandoff = peer
	outcome, err := replica.PostFleetLine(ctx, op.ID, lines[1].ID, lease)
	require.NoError(t, err)
	require.Equal(t, FleetPostCapacity, outcome.Outcome, "unknown attempt released its slot")
	require.Equal(t, 1, peer.calls)
}

func TestFleetPGOTAHandoffRestartBeforeSend(t *testing.T) {
	api, ctx, op, lines, lease, peer := runningOTAHandoff(t)
	outcome, err := api.PostFleetLine(ctx, op.ID, lines[0].ID, lease)
	require.NoError(t, err)
	require.Equal(t, FleetPostReserved, outcome.Outcome)
	require.Zero(t, peer.calls)
	require.NoError(t, api.RDB.DB(ctx).First(&lines[0], lines[0].ID).Error)
	require.True(t, lines[0].OTATenantEpoch.Valid && lines[0].OTATenantEpoch.Time.IsZero())
	replica := NewApi(api.RDB)
	replica.OTAHandoff = peer
	_, err = replica.DriveFleetOperation(ctx, op.Token, DefaultFleetCaps)
	require.NoError(t, err)
	require.Equal(t, 1, peer.calls, "restart missed the committed reservation")
}

func TestFleetPGOTAHandoffTenantDeletion(t *testing.T) {
	api, ctx, op, lines, lease, peer := runningOTAHandoff(t)
	peer.loseReply = true
	_, err := api.PostFleetLine(ctx, op.ID, lines[0].ID, lease)
	require.NoError(t, err)
	_, err = api.sendFleetOTA(ctx, op, lines[0].ID)
	require.ErrorContains(t, err, "reply lost")
	sys := core.WithSystemContext(ctx)
	plan, err := tenantpurge.Classify(sys, api.RDB.Database)
	require.NoError(t, err)
	attrprotocol.RegisterPurge(plan)
	tenant, _ := core.TenantFromContext(ctx)
	_, err = tenantpurge.Sweep(sys, api.RDB.Database, plan, tenant, time.Now(), nil)
	require.NoError(t, err)
	result, err := api.sendFleetOTA(ctx, op, lines[0].ID)
	require.NoError(t, err)
	require.Equal(t, FleetPostLostRace, result.Outcome, "purged handoff was still eligible")
	require.Equal(t, 1, peer.reads, "purged handoff reached the peer")
}
