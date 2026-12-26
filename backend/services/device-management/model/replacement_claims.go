// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/devicechain-io/dc-microservice/unitswap/unitclient"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Sends that were on the wire when the unit closed normally end within one publish.
const (
	settleTries = 4
	settleWait  = 2 * time.Second
)

// ReplacementGuarantee says what is known about work that was meant for the outgoing unit.
type ReplacementGuarantee string

const (
	// ReplacementFull: nothing meant for the old unit can reach the new one.
	ReplacementFull ReplacementGuarantee = "FULL"
	// ReplacementOperatorConfirmed: a person accepted what the server could not exclude.
	ReplacementOperatorConfirmed ReplacementGuarantee = "OPERATOR_CONFIRMED"
)

// ReplacementConfirmation is an operator's acceptance of what the server cannot exclude. It never
// stands in for a closed gate, an open command send, the broker proof or the check inside the swap.
type ReplacementConfirmation struct {
	Reason string
	// OpenUpdates are the tickets of the firmware publications accepted as still open.
	OpenUpdates *[]string
}

const maxConfirmationReason = 1024

// check runs before anything is prepared or closed. c is nil without a confirmation. notice is
// unenforcedNotice's.
func (c *ReplacementConfirmation) check(active control.PolicyStamp, notice string) error {
	enforces := active != control.PolicyStamp{}
	switch {
	case c == nil && !enforces:
		return fmt.Errorf("%w: this tenant does not enforce claims, so the server cannot exclude everything meant for the old device. "+
			"%sTo go on, confirm with a reason: a command that was fetched over HTTP or taken by an adapter before the replacement may still run on "+
			"the old or the new device, and may be shown as failed. To exclude it instead, a platform operator checks "+
			"tenantControlAdmissionReadiness and then calls requestTenantControlEnforcement on the admin API", unitswap.ErrBlocked, notice)
	case c == nil:
		return nil
	case strings.TrimSpace(c.Reason) == "" || utf8.RuneCountInString(c.Reason) > maxConfirmationReason:
		return fmt.Errorf("%w: a confirmation needs a reason of at most %d characters", unitswap.ErrBlocked, maxConfirmationReason)
	case enforces && (c.OpenUpdates == nil || len(*c.OpenUpdates) == 0):
		return fmt.Errorf("%w: this tenant enforces claims, so only open firmware messages can be confirmed, each by its ticket. "+
			"Leave the confirmation out", unitswap.ErrBlocked)
	}
	return nil
}

// record chooses the guarantee from the list read in this attempt, so a ticket that settled after
// the operator named it still gives FULL.
func (c *ReplacementConfirmation) record(r *DeviceReplacement, op UnitReplacement, open []unitswap.OpenUpdate) error {
	if err := c.check(op.activation, op.notice); err != nil {
		return err
	}
	var unnamed []string
	for _, u := range open {
		if u.Live {
			unnamed = append(unnamed, fmt.Sprintf("ticket %s in pod %s, which still exists or cannot be checked now", u.Ticket, u.PodUID))
		} else if c == nil || c.OpenUpdates == nil || !slices.Contains(*c.OpenUpdates, u.Ticket) {
			unnamed = append(unnamed, fmt.Sprintf("ticket %s in pod %s", u.Ticket, u.PodUID))
		}
	}
	if len(unnamed) > 0 {
		return fmt.Errorf("%w: replacement %s remains pending: firmware messages to the old device have not ended (%s). Wait, then resume this "+
			"operation. If you cannot wait, first stop the node of each pod and delete the pod, then resume with a confirmation that names every "+
			"ticket. A ticket whose pod still exists is not accepted. Firmware meant for the old device may still be offered to the new one, "+
			"without a time limit while that pod's process could be running", unitswap.ErrBlocked, op.Operation, strings.Join(unnamed, ", "))
	}
	if op.activation != (control.PolicyStamp{}) && len(open) == 0 {
		r.Guarantee = rdb.NullStrOf(new(string(ReplacementFull)))
		return nil
	}
	accepted, err := json.Marshal(append([]unitswap.OpenUpdate{}, open...))
	if err != nil {
		return err
	}
	r.Guarantee, r.ConfirmationReason, r.OpenUpdates = rdb.NullStrOf(new(string(ReplacementOperatorConfirmed))), rdb.NullStrOf(&c.Reason), accepted
	return nil
}

// unitOwners is unitclient.Client.
type unitOwners interface {
	Exchange(context.Context, string, unitswap.Binding, uint) (unitswap.Receipt, error)
	Settle(ctx context.Context, owner string, b unitswap.Binding, device string, active control.PolicyStamp) (unitswap.Settled, error)
	StillLive(context.Context, []unitswap.OpenUpdate) []unitswap.OpenUpdate
}

var _ unitOwners = (*unitclient.Client)(nil)

// ClaimsReplacement serves replacements. Only in a tenant that enforces claims does every command
// send leave a row in command-delivery's ledger, which is what makes Drain's answer complete. Any
// other tenant needs an operator's confirmation.
type ClaimsReplacement struct {
	unitOwners
	Api  *Api
	wait time.Duration
}

var _ ReplacementOwners = ClaimsReplacement{}

// NewClaimsReplacement asks command-delivery and update-management through client.
func NewClaimsReplacement(api *Api, client *unitclient.Client) ClaimsReplacement {
	return ClaimsReplacement{Api: api, unitOwners: client}
}

// Admit reads the activation under the owner fence, with the database clock after its lock waits.
func (r ClaimsReplacement) Admit(tx *gorm.DB) (control.PolicyStamp, error) {
	var none control.PolicyStamp
	if !attributeClaimsEnabled {
		return none, unitswap.ErrUnavailable
	}
	active, err := r.Api.readAttributeActivation(tx, r.Api.RDB.EvidencePlacementOf(tx.Statement.Context), true)
	if err != nil {
		return none, fmt.Errorf("%w: the tenant's claims enforcement cannot be confirmed now. Try again: %w", unitswap.ErrBlocked, err)
	}
	if !active.Verified {
		return none, nil
	}
	// In any other mode an event without a credential is taken at its word, over HTTP or an
	// external broker, so the old unit could still speak as this device.
	if mode := r.Api.DeviceAuthMode; mode != "required" {
		return none, fmt.Errorf("%w: deviceAuthMode is %q. Set it to required in device-management's configuration, "+
			"or the old device can still send data as this device", unitswap.ErrBlocked, mode)
	}
	return active.PolicyStamp, nil
}

// ClosedRoutes uses the same closure as readiness: bound to this tenant incarnation and placement,
// and settled.
func (r ClaimsReplacement) ClosedRoutes(tx *gorm.DB, tenant string, pin bool) (configuration, mqtt5 bool, err error) {
	if !routeFenced(tx) {
		return false, false, nil
	}
	now, err := rdb.WallNow(tx, time.Now)
	if err != nil {
		return false, false, err
	}
	b, err := readRouteBinding(tx, tenant, r.Api.RDB.EvidencePlacementOf(tx.Statement.Context), now)
	if err != nil {
		return false, false, err
	}
	rows := tx
	if pin {
		rows = tx.Clauses(clause.Locking{Strength: "SHARE", Options: "NOWAIT"})
	}
	closed, err := excludedDeviceRoutes(rows.Session(&gorm.Session{}), b)
	if err != nil {
		return false, false, err
	}
	_, configuration = closed[RouteDesiredConfiguration]
	_, mqtt5 = closed[RouteMQTT5]
	return configuration, mqtt5, nil
}

// Drain asks both owners for the sends that have not ended. It asks again for a few seconds and
// then leaves the operation pending: a stopped sender has no upper limit, so time proves nothing.
// No confirmation covers an open command send. An open firmware publication is the caller's to judge.
func (r ClaimsReplacement) Drain(ctx context.Context, b unitswap.Binding, device string, active control.PolicyStamp) ([]unitswap.OpenUpdate, error) {
	wait := r.wait
	if wait == 0 {
		wait = settleWait
	}
	for try := 1; ; try++ {
		commands, err := r.Settle(ctx, unitswap.Commands, b, device, active)
		if err != nil {
			return nil, fmt.Errorf("replacement %s remains pending: %w", b.Operation, err)
		}
		updates, err := r.Settle(ctx, unitswap.Updates, b, device, active)
		if err != nil {
			return nil, fmt.Errorf("replacement %s remains pending: %w", b.Operation, err)
		}
		if commands.Open == 0 && (updates.Open == 0 || try == settleTries) {
			return r.StillLive(ctx, updates.Updates), nil
		}
		if try == settleTries {
			return nil, fmt.Errorf("%w: replacement %s remains pending: %d command sends to the old device have not ended (command-delivery pod UIDs: %s). "+
				"Wait, then resume this operation: a running pod ends its own sends. Do not delete the pod. If it no longer exists, a platform operator "+
				"finds it with blockedCommandPublishers and decides with assumeCommandPublisherSends on the admin API",
				unitswap.ErrBlocked, b.Operation, commands.Open, strings.Join(commands.Pods, ", "))
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
		}
	}
}

// Qualify runs in the swap transaction with the device and the operation locked. The drain counted
// the sends of one activation, so any other one refuses, and a resume starts again.
func (r ClaimsReplacement) Qualify(tx *gorm.DB, _ unitswap.Binding, want control.PolicyStamp) error {
	got, err := r.Admit(tx)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("%w: the tenant's claims activation changed during the replacement. Resume this operation", unitswap.ErrBlocked)
	}
	return nil
}
