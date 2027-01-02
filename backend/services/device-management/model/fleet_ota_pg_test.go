// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package model

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/attrprotocol"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/bulkevidence"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type replacementOTAProbe struct {
	otaReceiptProbe
	live int64
	poll func()
}

func (p *replacementOTAProbe) FleetOTAHandoff(ctx context.Context, req ota.FleetHandoff, send bool) (*ota.FleetReceipt, error) {
	data, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	var input struct{ UnitGeneration *string }
	if err := json.Unmarshal(data, &input); err != nil {
		return nil, err
	}
	if input.UnitGeneration == nil || req.UnitGeneration == nil {
		return nil, errors.New("missing frozen generation")
	}
	if send && *req.UnitGeneration != p.live {
		return &ota.FleetReceipt{RefusalCode: ota.FleetDeviceReplaced}, nil
	}
	return p.otaReceiptProbe.FleetOTAHandoff(ctx, req, send)
}

func (p *replacementOTAProbe) FleetOTAAttemptStatus(ctx context.Context, req ota.FleetHandoff, assignment, attempt string) (*ota.FleetAttemptStatus, error) {
	p.poll()
	return p.otaReceiptProbe.FleetOTAAttemptStatus(ctx, req, assignment, attempt)
}

func TestFleetPGOTAReplacementSettlement(t *testing.T) {
	for _, name := range []string{"before-post", "lost-reply", "finished-result"} {
		t.Run(name, func(t *testing.T) {
			api, ctx, device := otaRaceFixture(t)
			api.Replacement = testBoundary{}
			api.DeviceSecretKey = testSecretKey
			ctx = otaWriter(ctx)
			db := api.RDB.DB(ctx)
			other := Device{DeviceTypeId: device.DeviceTypeId}
			other.Token = "ota-second"
			require.NoError(t, db.Create(&other).Error)
			req := otaRequest(device.Token, other.Token)
			req.OTAAssign.MaxInFlight = 1
			peer := &replacementOTAProbe{}
			api.OTAHandoff = peer
			op, err := api.CreateFleetOperation(ctx, req, alice.Name)
			require.NoError(t, err)
			op, err = api.StartFleetOperation(ctx, req.Token, op.ContractDigest, alice)
			require.NoError(t, err)
			cleanupFleetTestOperation(t, api, ctx, req.Token)
			var lines []FleetOperationLine
			require.NoError(t, db.Where("operation_id = ?", op.ID).Order("ordinal").Find(&lines).Error)
			post := func(index int, want FleetPostOutcome) {
				t.Helper()
				lease := FleetLease{Epoch: op.ExecutionEpoch, Grantee: op.Grantee, Deadline: time.Now().Add(FleetLeaseTTL)}
				result, err := api.PostFleetLine(ctx, op.ID, lines[index].ID, lease)
				require.NoError(t, err)
				require.Equal(t, want, result.Outcome)
			}
			budget := func(want int64) {
				t.Helper()
				got, err := fleetFailureCount(db, op)
				require.NoError(t, err)
				require.Equal(t, want, got)
			}
			budget(0)
			if name != "before-post" {
				post(0, FleetPostReserved)
				peer.loseReply = name == "lost-reply"
				_, err := api.sendFleetHandoff(ctx, op, lines[0].ID, time.Time{})
				if peer.loseReply {
					require.ErrorContains(t, err, "reply lost")
				} else {
					require.NoError(t, err)
				}
				post(1, FleetPostCapacity)
				budget(0)
			}

			swapped, err := api.ReplaceDevice(ctx, &DeviceReplaceRequest{DeviceToken: device.Token}, alice.Name, time.Now())
			require.NoError(t, err)
			peer.live = int64(swapped.Replacement.ID)
			require.Positive(t, peer.live)
			preview, err := api.PlanFleetOperation(ctx, req)
			require.NoError(t, err)
			require.NotEqual(t, op.PlanDigest, preview.PlanDigest)
			require.Equal(t, &peer.live, preview.Lines[0].UnitGeneration)
			if name == "before-post" {
				post(0, FleetPostReserved)
				result, err := api.sendFleetHandoff(ctx, op, lines[0].ID, time.Time{})
				require.NoError(t, err)
				require.Equal(t, FleetPostResult{Outcome: FleetPostRefused, Code: ota.FleetDeviceReplaced}, result)
				require.Zero(t, peer.calls)
				budget(1)
			} else {
				if peer.loseReply {
					result, err := api.sendFleetHandoff(ctx, op, lines[0].ID, time.Time{})
					require.NoError(t, err)
					require.Equal(t, FleetPosted, result.Outcome)
				}
				require.Equal(t, 1, peer.calls)
				post(1, FleetPostCapacity)
				budget(0)
				peer.status = &ota.FleetAttemptStatus{State: ota.StateUnknown, Version: 8, FailureCode: ota.FleetDeviceReplaced}
				if name == "lost-reply" {
					require.NoError(t, db.First(&lines[0], lines[0].ID).Error)
					require.NoError(t, applyFleetOTAStatus(db, &lines[0], &ota.FleetAttemptStatus{State: ota.StateUnknown, Version: 7}))
					post(1, FleetPostCapacity)
					require.NoError(t, db.Model(&lines[0]).UpdateColumn("next_attempt_at", nil).Error)
				} else {
					peer.status = &ota.FleetAttemptStatus{State: ota.StateFailed, Version: 8, FailureCode: "INSTALL_ERROR"}
				}
				var polls sync.WaitGroup
				polls.Add(2)
				peer.poll = func() { polls.Done(); polls.Wait() }
				replica := NewApi(api.RDB)
				replica.OTAHandoff = peer
				done := make(chan error, 2)
				go func() { done <- api.settleFleetHandoff(ctx, op) }()
				go func() { done <- replica.settleFleetHandoff(ctx, op) }()
				require.NoError(t, <-done)
				require.NoError(t, <-done)
				// A delayed poll cannot change the closed verdict, even if its
				// version is higher than the one the closing replicas wrote.
				require.NoError(t, db.First(&lines[0], lines[0].ID).Error)
				require.NoError(t, applyFleetOTAStatus(db, &lines[0], &ota.FleetAttemptStatus{State: ota.StateUpdated, Version: 9}))
				require.NoError(t, db.First(&lines[0], lines[0].ID).Error)
				require.EqualValues(t, 8, lines[0].EvidenceRevision.Int64)
				if name == "lost-reply" {
					require.Equal(t, "SUPERSEDED", lines[0].Settlement.String)
					require.Equal(t, ota.FleetDeviceReplaced, lines[0].Code)
					require.Equal(t, "UNKNOWN", lines[0].Detail)
					budget(0)
				} else {
					require.Equal(t, "FAILED", lines[0].Settlement.String)
					budget(1)
				}
			}
			post(1, FleetPostReserved)
			require.NoError(t, db.First(&lines[1], lines[1].ID).Error)
			require.Equal(t, fleetOTAPending, lines[1].Posting)
			budget(map[string]int64{"before-post": 1, "finished-result": 1}[name])
		})
	}
}

func TestFleetPGOTASignedEvidence(t *testing.T) {
	api, ctx, op, lines, lease, peer := runningOTAHandoff(t, true)
	db := api.RDB.DB(ctx)
	approved, err := api.FleetOperationContractBody(ctx, op)
	require.NoError(t, err)
	_, err = api.PostFleetLine(ctx, op.ID, lines[0].ID, lease)
	require.NoError(t, err)
	op, err = api.AbortFleetOperation(ctx, op.Token, alice.Name)
	require.NoError(t, err)
	replica := NewApi(api.RDB)
	replica.OTAHandoff = peer
	tenant, _ := core.TenantFromContext(ctx)
	capture := func() fleetEvidenceTestBody {
		t.Helper()
		var raw bytes.Buffer
		summary, err := replica.WriteFleetEvidenceBody(ctx, op.Token, fleetEvidenceTestIssuer, &raw)
		require.NoError(t, err)
		verifyFleetEvidenceTestBody(t, raw.Bytes(), summary, tenant)
		return decodeFleetEvidenceTestBody(t, raw.Bytes())
	}
	rejectClosed := func() {
		t.Helper()
		require.NoError(t, db.Model(op).Updates(map[string]any{"evidence": "CLOSED", "closed_at": time.Now()}).Error)
		_, err := replica.WriteFleetEvidenceBody(ctx, op.Token, fleetEvidenceTestIssuer, io.Discard)
		require.ErrorIs(t, err, bulkevidence.ErrSchema)
		require.NoError(t, db.Model(op).Update("evidence", "OPEN").Error)
	}
	pending := capture()
	require.True(t, pending.header.Unsettled)
	require.Equal(t, "DISPATCHING", pending.targets[0].Posting)
	require.Nil(t, pending.targets[0].OTAAttemptToken)
	require.Equal(t, "CANCELLED", pending.targets[1].Posting)
	rejectClosed()

	_, err = replica.sendFleetHandoff(ctx, op, lines[0].ID, time.Time{})
	require.NoError(t, err)
	require.NoError(t, db.First(&lines[0], lines[0].ID).Error)
	require.NoError(t, applyFleetOTAStatus(db, &lines[0], &ota.FleetAttemptStatus{State: ota.StateUnknown, Version: 7}))
	unknown := capture()
	require.Equal(t, sptr("UNKNOWN"), unknown.targets[0].ReasonCode)
	rejectClosed()

	require.NoError(t, applyFleetOTAStatus(db, &lines[0], &ota.FleetAttemptStatus{State: ota.StateCancelled, Version: 8, FailureDetail: "operator cancelled"}))
	require.NoError(t, replica.settleFleetHandoff(ctx, op))
	closed := capture()
	require.False(t, closed.header.Unsettled)
	target := closed.targets[0]
	require.Equal(t, sptr(peer.receipt.AssignmentToken), target.OTAAssignmentToken)
	require.Equal(t, sptr(peer.receipt.AttemptToken), target.OTAAttemptToken)
	version := int64(8)
	require.Equal(t, &version, target.EvidenceRevision)
	require.Equal(t, sptr("CANCELLED"), target.ReasonCode)
	require.Equal(t, sptr("operator cancelled"), target.OTAReason)
	require.Equal(t, op.ContractDigest, closed.header.ContractDigest)
	require.Len(t, closed.contracts, 1)
	canonical, err := ledger.Canonical(closed.contracts[0].Body)
	require.NoError(t, err)
	require.Equal(t, approved, string(canonical))
	require.Equal(t, closed.contracts[0].Body.Intent, closed.header.Intent)
	intent := string(closed.header.Intent)
	changedSigner := strings.Replace(intent, `"signerToken":"signer"`, `"signerToken":"different"`, 1)
	require.NotEqual(t, intent, changedSigner)
	require.NoError(t, db.Model(op).Update("intent", changedSigner).Error)
	_, err = replica.WriteFleetEvidenceBody(ctx, op.Token, fleetEvidenceTestIssuer, io.Discard)
	require.ErrorIs(t, err, bulkevidence.ErrIntegrity)
	require.NoError(t, db.Model(op).Update("intent", intent).Error)

	require.NoError(t, db.Model(&lines[0]).Update("redacted_at", time.Now()).Error)
	redacted := capture().targets[0]
	require.True(t, redacted.Redacted)
	require.Nil(t, redacted.TargetToken)
	require.Nil(t, redacted.OTAAssignmentToken)
	require.Nil(t, redacted.OTAAttemptToken)
	require.Nil(t, redacted.EvidenceRevision)
	require.Nil(t, redacted.OTAReason)
}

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
	status       *ota.FleetAttemptStatus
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

func (p *otaReceiptProbe) FleetOTAAttemptStatus(_ context.Context, req ota.FleetHandoff, assignment, attempt string) (*ota.FleetAttemptStatus, error) {
	if p.receipt == nil || assignment != p.receipt.AssignmentToken || attempt != p.receipt.AttemptToken ||
		assignment != fmt.Sprintf("assignment-%d", req.LineID) {
		return nil, errors.New("status did not name the original receipt and attempt")
	}
	return p.status, nil
}

func runningOTAHandoff(t *testing.T, canary ...bool) (*Api, context.Context, *FleetOperation, []FleetOperationLine, FleetLease, *otaReceiptProbe) {
	t.Helper()
	api, ctx, dev := otaRaceFixture(t)
	ctx = otaWriter(ctx)
	other := Device{DeviceTypeId: dev.DeviceTypeId}
	other.Token = "ota-second"
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Create(&other).Error)
	req := otaRequest(dev.Token, other.Token)
	req.OTAAssign.MaxInFlight = 1
	req.OTAAssign.CanaryFirst = len(canary) != 0 && canary[0]
	probe := &otaReceiptProbe{}
	api.OTAHandoff = probe
	op, err := api.CreateFleetOperation(ctx, req, alice.Name)
	require.NoError(t, err)
	op, err = api.StartFleetOperation(ctx, req.Token, op.ContractDigest, alice)
	require.NoError(t, err)
	cleanupFleetTestOperation(t, api, ctx, req.Token)
	var lines []FleetOperationLine
	require.NoError(t, db.Where("operation_id = ?", op.ID).Order("ordinal").Find(&lines).Error)
	return api, ctx, op, lines, FleetLease{Epoch: op.ExecutionEpoch, Grantee: op.Grantee, Deadline: time.Now().Add(FleetLeaseTTL)}, probe
}

func TestFleetPGOTAHandoffLostReply(t *testing.T) {
	api, ctx, op, lines, lease, peer := runningOTAHandoff(t)
	peer.loseReply = true
	_, err := api.PostFleetLine(ctx, op.ID, lines[0].ID, lease)
	require.NoError(t, err)
	op, err = api.PauseFleetOperation(ctx, op.Token, alice.Name)
	require.NoError(t, err)
	blocked, err := api.PostFleetLine(ctx, op.ID, lines[1].ID, lease)
	require.NoError(t, err)
	require.Equal(t, FleetPostFenceRefused, blocked.Outcome)
	_, err = api.sendFleetHandoff(ctx, op, lines[0].ID, time.Time{})
	require.ErrorContains(t, err, "reply lost")
	peer.loseReply = false
	op, err = api.AbortFleetOperation(ctx, op.Token, alice.Name)
	require.NoError(t, err)
	require.Equal(t, "OPEN", op.Evidence)
	exposure, err := fleetEvidenceOpenCount(api.RDB.DB(ctx), op)
	require.NoError(t, err)
	require.EqualValues(t, 1, exposure, "abort lost the committed reservation's exposure")
	require.NoError(t, api.RetainFleetOperations(ctx, time.Now().Add(fleetOpenRetention+time.Hour)))
	peer.status = &ota.FleetAttemptStatus{State: ota.StateCancelled, Version: 2}
	replica := NewApi(api.RDB)
	replica.OTAHandoff = peer
	require.NoError(t, replica.RunFleetDriver(ctx))
	require.Equal(t, 1, peer.calls, "receipt replay issued another assignment")
	require.NoError(t, api.RDB.DB(ctx).First(&lines[0], lines[0].ID).Error)
	require.Equal(t, peer.receipt.AssignmentToken, lines[0].OTAAssignmentToken.String)
	require.NoError(t, api.RDB.DB(ctx).First(op, op.ID).Error)
	require.Equal(t, "CLOSED", op.Evidence)
	require.NoError(t, api.RDB.DB(ctx).First(&lines[1], lines[1].ID).Error)
	require.Equal(t, "CANCELLED", lines[1].Posting)
	failures, err := fleetFailureCount(api.RDB.DB(ctx), op)
	require.NoError(t, err)
	require.Zero(t, failures)
}

func TestFleetPGOTAHandoffUnknownCapacity(t *testing.T) {
	api, ctx, op, lines, lease, peer := runningOTAHandoff(t)
	_, err := api.PostFleetLine(ctx, op.ID, lines[0].ID, lease)
	require.NoError(t, err)
	_, err = api.sendFleetHandoff(ctx, op, lines[0].ID, time.Time{})
	require.NoError(t, err)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.First(&lines[0], lines[0].ID).Error)
	attempt := ota.Attempt{State: ota.StateUpdating, Target: ota.Target{Version: "2", RequiresReboot: true},
		Component: "firmware", InstallBootID: "before"}
	policy := ota.Policy{Acknowledge: time.Second, Download: time.Second, Verify: time.Second, Install: time.Second, Confirm: time.Second}
	attempt, changed, err := ota.Tick(attempt, policy, time.Now())
	require.NoError(t, err)
	require.True(t, changed)
	peer.status = &ota.FleetAttemptStatus{State: attempt.State, Version: 4}
	replica := NewApi(api.RDB)
	replica.OTAHandoff = peer
	require.NoError(t, replica.RunFleetDriver(ctx))
	var observed FleetOperationLine
	require.NoError(t, db.First(&observed, lines[0].ID).Error)
	require.Equal(t, "AMBIGUOUS", observed.Settlement.String)
	require.NoError(t, applyFleetOTAStatus(db, &lines[0], &ota.FleetAttemptStatus{State: ota.StateUpdated, Version: 3}))
	outcome, err := replica.PostFleetLine(ctx, op.ID, lines[1].ID, lease)
	require.NoError(t, err)
	require.Equal(t, FleetPostCapacity, outcome.Outcome, "unknown attempt released its slot")
	require.Equal(t, 1, peer.calls)
	attempt, verdict := ota.Reconcile(attempt, ota.Report{Kind: ota.KindInventory, Component: "firmware",
		BootID: "after", Running: &ota.Running{Version: "2"}}, time.Now())
	require.Equal(t, ota.VerdictApplied, verdict)
	peer.status = &ota.FleetAttemptStatus{State: attempt.State, Version: 5}
	require.NoError(t, db.Model(&observed).UpdateColumn("next_attempt_at", nil).Error)
	require.NoError(t, replica.RunFleetDriver(ctx))
	outcome, err = replica.PostFleetLine(ctx, op.ID, lines[1].ID, lease)
	require.NoError(t, err)
	require.Equal(t, FleetPostReserved, outcome.Outcome)
	peer.receipt = nil // There is no receiver receipt yet for the second line.
	_, err = api.sendFleetHandoff(ctx, op, lines[1].ID, time.Time{})
	require.NoError(t, err)
	observed = FleetOperationLine{}
	require.NoError(t, db.First(&observed, lines[1].ID).Error)
	require.NoError(t, otaDelete(api, ctx, observed.TargetKey)())
	require.NoError(t, applyFleetOTAStatus(db, &observed, &ota.FleetAttemptStatus{State: ota.StateFailed, Version: 6}))
	var erased FleetOperationLine
	require.NoError(t, db.First(&erased, observed.ID).Error)
	require.True(t, erased.RedactedAt.Valid)
	require.False(t, erased.OTATenantEpoch.Valid)
	require.False(t, erased.EvidenceRevision.Valid)
}

func TestFleetPGOTACanaryCannotResume(t *testing.T) {
	api, ctx, op, lines, lease, peer := runningOTAHandoff(t, true)
	outcome, err := api.PostFleetLine(ctx, op.ID, lines[1].ID, lease)
	require.NoError(t, err)
	require.Equal(t, FleetPostCapacity, outcome.Outcome, "second device reserved before the canary")
	outcome, err = api.PostFleetLine(ctx, op.ID, lines[0].ID, lease)
	require.NoError(t, err)
	require.Equal(t, FleetPostReserved, outcome.Outcome)
	peer.status = &ota.FleetAttemptStatus{State: ota.StateTimedOut, Version: 3, FailureCode: "DEADLINE"}
	require.NoError(t, api.RunFleetDriver(ctx))
	require.NoError(t, api.RDB.DB(ctx).First(op, op.ID).Error)
	require.Equal(t, FleetDispatchPaused, op.Dispatch)
	require.Equal(t, "OTA_CANARY_TIMED_OUT", op.PauseReason)
	_, err = api.ResumeFleetOperation(ctx, op.Token, op.ContractDigest, nil, alice)
	require.ErrorContains(t, err, "requires a new operation and approval")
}

func TestFleetPGOTAConcurrentCapacity(t *testing.T) {
	api, ctx, op, lines, lease, _ := runningOTAHandoff(t)
	gate := newOTAGate(t, api, ctx, `CREATE TRIGGER ota_gate BEFORE UPDATE OF posting ON "device-management".fleet_operation_lines
FOR EACH ROW WHEN (NEW.ordinal = 1 AND NEW.posting = 'DISPATCHING') EXECUTE FUNCTION "device-management".ota_gate()`)
	var first, second FleetPostResult
	post := func(i int, result *FleetPostResult) func() error {
		return func() (err error) {
			*result, err = api.PostFleetLine(ctx, op.ID, lines[i].ID, lease)
			return err
		}
	}
	a := gate.start(t, post(0, &first))
	holder := otaWaiter(t, api, ctx, gate.pid, a)
	require.NotZero(t, holder)
	b := gate.start(t, post(1, &second))
	otaWaiter(t, api, ctx, holder, b)
	gate.release()
	<-a.done
	<-b.done
	require.NoError(t, a.err)
	require.NoError(t, b.err)
	require.Equal(t, FleetPostReserved, first.Outcome)
	require.Equal(t, FleetPostCapacity, second.Outcome)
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
	t.Cleanup(OpenFleetKindsForTest(ledger.Executable))
	_, err = replica.DriveFleetOperation(ctx, op.Token, DefaultFleetCaps)
	require.NoError(t, err)
	require.Equal(t, 1, peer.calls, "restart missed the committed reservation")
	require.NoError(t, api.RDB.DB(ctx).First(&lines[1], lines[1].ID).Error)
	require.Equal(t, FleetPostingPlanned, lines[1].Posting, "recovery reserved new work while admission was closed")
}

func TestFleetPGOTAHandoffTenantDeletion(t *testing.T) {
	api, ctx, op, lines, lease, peer := runningOTAHandoff(t)
	peer.loseReply = true
	_, err := api.PostFleetLine(ctx, op.ID, lines[0].ID, lease)
	require.NoError(t, err)
	_, err = api.sendFleetHandoff(ctx, op, lines[0].ID, time.Time{})
	require.ErrorContains(t, err, "reply lost")
	sys := core.WithSystemContext(ctx)
	plan, err := tenantpurge.Classify(sys, api.RDB.Database)
	require.NoError(t, err)
	attrprotocol.RegisterPurge(plan)
	tenant, _ := core.TenantFromContext(ctx)
	_, err = tenantpurge.Sweep(sys, api.RDB.Database, plan, tenant, time.Now(), nil)
	require.NoError(t, err)
	result, err := api.sendFleetHandoff(ctx, op, lines[0].ID, time.Time{})
	require.NoError(t, err)
	require.Equal(t, FleetPostLostRace, result.Outcome, "purged handoff was still eligible")
	require.Equal(t, 1, peer.reads, "purged handoff reached the peer")
}

// A posted line that never gets a readable status is handed to a person after seven days, and only on an
// authenticated null answer: a failed call, or a line younger than a week, changes nothing; later evidence
// still wins until a person resolves it.
func TestFleetPGOTAUnreadableStatusBecomesAmbiguous(t *testing.T) {
	api, ctx, op, lines, lease, peer := runningOTAHandoff(t)
	_, err := api.PostFleetLine(ctx, op.ID, lines[0].ID, lease)
	require.NoError(t, err)
	_, err = api.sendFleetHandoff(ctx, op, lines[0].ID, time.Time{})
	require.NoError(t, err)
	db := api.RDB.DB(ctx)
	age := func(days int) {
		t.Helper()
		require.NoError(t, db.Model(&FleetOperationLine{}).Where("id = ?", lines[0].ID).Updates(map[string]any{
			"posted_at":       gorm.Expr("clock_timestamp() - ? * interval '1 day'", days),
			"next_attempt_at": nil}).Error)
	}
	settle := func() FleetOperationLine {
		t.Helper()
		_ = api.settleFleetHandoff(ctx, op)
		var got FleetOperationLine
		require.NoError(t, db.First(&got, lines[0].ID).Error)
		return got
	}

	peer.status = nil // the update-management side answers null
	age(6)
	require.False(t, settle().Settlement.Valid, "a line younger than a week was handed over")

	age(8)
	receipt := peer.receipt
	peer.receipt = nil // the status call fails; that is not an answer
	require.False(t, settle().Settlement.Valid, "a failed call counted as no status")
	peer.receipt = receipt
	age(8) // the failed call pushed the next poll out; the line is due again

	got := settle()
	require.Equal(t, "AMBIGUOUS", got.Settlement.String)
	require.Equal(t, FleetOTAUnreadableCode, got.Code)
	require.False(t, got.EvidenceRevision.Valid)

	age(8)
	peer.status = &ota.FleetAttemptStatus{State: ota.StateUpdated, Version: 2}
	got = settle()
	require.Equal(t, "CONFIRMED", got.Settlement.String, "real evidence must still win over the handover")
	require.Equal(t, int64(2), got.EvidenceRevision.Int64)
}

// A reservation the update service never answered for becomes, after a week by the database clock, a
// posted ambiguous line (never "not sent"), and a person with artifact:write can resolve it.
func TestFleetPGOTAUnansweredReservationBecomesAmbiguousAndResolvable(t *testing.T) {
	api, ctx, op, lines, lease, _ := runningOTAHandoff(t)
	_, err := api.PostFleetLine(ctx, op.ID, lines[0].ID, lease) // reserved; the handoff is never sent
	require.NoError(t, err)
	db := api.RDB.DB(ctx)
	age := func(days int) {
		t.Helper()
		require.NoError(t, db.Model(&FleetOperationLine{}).Where("id = ?", lines[0].ID).
			Update("posted_at", gorm.Expr("clock_timestamp() - ? * interval '1 day'", days)).Error)
	}
	line := func() FleetOperationLine {
		t.Helper()
		var got FleetOperationLine
		require.NoError(t, db.First(&got, lines[0].ID).Error)
		return got
	}
	require.Equal(t, fleetOTAPending, line().Posting)
	age(6)
	require.NoError(t, ageOutFleetHandoffs(db, op, []uint{lines[0].ID}))
	require.Equal(t, fleetOTAPending, line().Posting, "a reservation younger than a week was handed over")

	age(8)
	require.NoError(t, ageOutFleetHandoffs(db, op, []uint{lines[0].ID}))
	got := line()
	require.Equal(t, FleetPostingPosted, got.Posting)
	require.Equal(t, "AMBIGUOUS", got.Settlement.String)
	require.Equal(t, FleetOTAUnansweredCode, got.Code)
	var pending int64
	require.NoError(t, db.Model(&FleetOperationLine{}).Where("id = ? AND ("+fleetOTAExposurePending+")", got.ID).Count(&pending).Error)
	require.Zero(t, pending, "the handed-over line is no longer a pending reservation")

	person := func(extra ...string) context.Context {
		authorities := append([]string{string(auth.DeviceWrite), string(auth.FleetOperate)}, extra...)
		return auth.WithClaims(ctx, &auth.Claims{Username: "resolver", TokenType: auth.TokenTypeAccess, Authorities: authorities,
			Amr: auth.AmrPasswordOTP(), MfaTime: jwt.NewNumericDate(time.Now()),
			RegisteredClaims: jwt.RegisteredClaims{IssuedAt: jwt.NewNumericDate(time.Now())}})
	}
	req := FleetAmbiguityResolution{Token: op.Token, AllAmbiguous: true, Verdict: "FAILED", Note: "checked with the device owner"}
	_, err = api.ResolveAmbiguousFleetLines(person(), req)
	require.ErrorIs(t, err, auth.ErrForbidden, "a firmware verdict needs artifact:write")
	_, err = api.ResolveAmbiguousFleetLines(person(string(auth.ArtifactWrite)), req)
	require.NoError(t, err)
	require.Equal(t, "RESOLVED_FAILED", line().Settlement.String)
}

// A canary no one can read the outcome of holds the operation for a person; and a resumer learns the
// canary's state only after presenting the contract's current digest.
// otaAllStanding says every asked principal still holds its authorities.
type otaAllStanding struct{}

func (otaAllStanding) PrincipalStanding(_ context.Context, principals, _ []string) (map[string]bool, error) {
	answer := map[string]bool{}
	for _, p := range principals {
		answer[p] = true
	}
	return answer, nil
}

func TestFleetPGOTAAmbiguousCanaryPausesAndResumeChecksTheDigestFirst(t *testing.T) {
	for _, verdict := range []string{"CONFIRMED", "FAILED"} {
		t.Run(verdict, func(t *testing.T) {
			api, ctx, op, lines, lease, peer := runningOTAHandoff(t, true)
			outcome, err := api.PostFleetLine(ctx, op.ID, lines[0].ID, lease)
			require.NoError(t, err)
			require.Equal(t, FleetPostReserved, outcome.Outcome)
			_, err = api.sendFleetHandoff(ctx, op, lines[0].ID, time.Time{})
			require.NoError(t, err)
			attempt := ota.Attempt{State: ota.StateUpdating, Target: ota.Target{Version: "2", RequiresReboot: true},
				Component: "firmware", InstallBootID: "before"}
			policy := ota.Policy{Acknowledge: time.Second, Download: time.Second, Verify: time.Second, Install: time.Second, Confirm: time.Second}
			attempt, _, err = ota.Tick(attempt, policy, time.Now())
			require.NoError(t, err)
			peer.status = &ota.FleetAttemptStatus{State: attempt.State, Version: 4} // UNKNOWN after the install
			require.NoError(t, api.RunFleetDriver(ctx))
			require.NoError(t, api.RDB.DB(ctx).First(op, op.ID).Error)
			require.Equal(t, FleetDispatchPaused, op.Dispatch)
			require.Equal(t, fleetOTACanaryAmbiguous, op.PauseReason)
			_, err = api.ResumeFleetOperation(ctx, op.Token, "sha256:"+strings.Repeat("0", 64), nil, alice)
			requireFleetCode(t, err, FleetCodeContractDigestMismatch)
			_, err = api.ResumeFleetOperation(ctx, op.Token, op.ContractDigest, nil, alice)
			require.ErrorContains(t, err, "resolve it before resuming")
			person := auth.WithClaims(ctx, &auth.Claims{Username: "resolver", TokenType: auth.TokenTypeAccess,
				Authorities: []string{string(auth.DeviceWrite), string(auth.FleetOperate), string(auth.ArtifactWrite)},
				Amr:         auth.AmrPasswordOTP(), MfaTime: jwt.NewNumericDate(time.Now()),
				RegisteredClaims: jwt.RegisteredClaims{IssuedAt: jwt.NewNumericDate(time.Now())}})
			_, err = api.ResolveAmbiguousFleetLines(person, FleetAmbiguityResolution{Token: op.Token, AllAmbiguous: true, Verdict: verdict, Note: "checked"})
			require.NoError(t, err)
			_, err = api.ResumeFleetOperation(ctx, op.Token, op.ContractDigest, nil, alice)
			if verdict == "FAILED" {
				require.ErrorContains(t, err, "OTA_CANARY_RESOLVED_FAILED requires a new operation and approval")
				return
			}
			require.NoError(t, err)
			db := api.RDB.DB(ctx)
			require.NoError(t, db.Model(&FleetOperationRuntime{}).Where("operation_id = ?", op.ID).Update("control_requested_at", nil).Error)
			peer.status = nil
			api.PrincipalStanding = otaAllStanding{}
			_, err = api.DriveFleetOperation(ctx, op.Token, DefaultFleetCaps)
			require.NoError(t, err)
			var second FleetOperationLine
			require.NoError(t, db.First(&second, lines[1].ID).Error)
			require.NotEqual(t, FleetPostingPlanned, second.Posting, "the second device was not sent the update")
		})
	}
}

// A week-old reservation is retried before it is handed over: one the update service now answers is
// posted as usual, and only one that goes unanswered again goes to a person.
func TestFleetPGOTAOldReservationIsRetriedBeforeItIsHandedOver(t *testing.T) {
	for _, answered := range []bool{true, false} {
		t.Run(fmt.Sprintf("answered=%t", answered), func(t *testing.T) {
			api, ctx, op, lines, lease, peer := runningOTAHandoff(t)
			_, err := api.PostFleetLine(ctx, op.ID, lines[0].ID, lease)
			require.NoError(t, err)
			db := api.RDB.DB(ctx)
			require.NoError(t, db.Model(&FleetOperationLine{}).Where("id = ?", lines[0].ID).
				Update("posted_at", gorm.Expr("clock_timestamp() - interval '8 day'")).Error)
			peer.loseReply = !answered
			_, driveErr := api.DriveFleetOperation(ctx, op.Token, DefaultFleetCaps)
			var got FleetOperationLine
			require.NoError(t, db.First(&got, lines[0].ID).Error)
			require.Equal(t, FleetPostingPosted, got.Posting, "drive: %v", driveErr)
			require.Positive(t, peer.calls, "the reservation was retried")
			if answered {
				require.True(t, got.OTAAttemptToken.Valid)
				require.NotEqual(t, FleetOTAUnansweredCode, got.Code)
				return
			}
			require.Equal(t, FleetOTAUnansweredCode, got.Code)
			require.Equal(t, "AMBIGUOUS", got.Settlement.String)
		})
	}
}
