// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package unitclient is device-management's side of the replacement exchange with the owners of a
// unit's work. It is not in core/unitswap, which the owners themselves import.
//
// Pattern-exempt: private client of one wire protocol.
package unitclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/devicechain-io/dc-microservice/unitswap"
)

// Client asks an owner to close, settle or release one unit. It makes one request per pod at most: the
// replacement outbox asks again, with the same operation.
type Client struct {
	Resolve func(context.Context) ([]string, error)
	Call    func(ctx context.Context, ip, step string, payload func(target string) ([]byte, error)) ([]byte, int, error)
	// Mutate is the fleet-ota call to update-management, under its own credential.
	Mutate func(ctx context.Context, tenant, query string, variables map[string]any, out any) error
}

// New is nil while enforcement is compiled off or without an enrolled process. updates is
// device-management's fleet-ota seam to update-management.
func New(p *controljournal.OwnerProcess, updates svcclient.Seam) *Client {
	if !control.Enforced || p == nil {
		return nil
	}
	c := &Client{Resolve: func(ctx context.Context) ([]string, error) {
		return net.DefaultResolver.LookupHost(ctx, "command-delivery-gate")
	}, Call: p.CallUnit}
	if updates.Client != nil {
		c.Mutate = func(ctx context.Context, tenant, query string, variables map[string]any, out any) error {
			return updates.Client.Query(ctx, updates.URL, tenant, query, variables, out)
		}
	}
	return c
}

// Exchange is device-management's ReplacementOwners.Exchange. Only a receipt for exactly this step is
// an answer: from a 200 of an endorsed command-delivery pod, or from update-management's answer to
// the fleet-ota peer. Anything else leaves the slot empty.
func (c *Client) Exchange(ctx context.Context, owner string, b unitswap.Binding, generation uint) (unitswap.Receipt, error) {
	var none unitswap.Receipt
	if c != nil && owner == unitswap.Updates && c.Mutate != nil {
		return c.exchangeUpdates(ctx, b, generation)
	}
	if c == nil || c.Resolve == nil || c.Call == nil || owner != unitswap.Commands {
		return none, fmt.Errorf("%w: no exchange with %s", unitswap.ErrUnavailable, owner)
	}
	if err := b.Validate(ctx); err != nil {
		return none, err
	}
	step := "close"
	if generation != 0 {
		step = "release"
	}
	var receipt unitswap.Receipt
	if err := c.ask(ctx, step, unitswap.Request{Binding: b, Generation: generation}, &receipt); err != nil {
		return none, err
	}
	if err := unitswap.VerifyReceipt(ctx, receipt, b, owner, generation); err != nil {
		return none, err
	}
	return receipt, nil
}

// Settle asks an owner which sends to the closed unit have not ended. The answer counts only for
// this operation under this activation, which is zero for a tenant that does not enforce claims.
func (c *Client) Settle(ctx context.Context, owner string, b unitswap.Binding, device string, active control.PolicyStamp) (unitswap.Settled, error) {
	var none, got unitswap.Settled
	if c != nil && owner == unitswap.Updates && c.Mutate != nil {
		// A repeated close reads the device's open tickets again and gives no receipt while there is one.
		if _, err := c.exchangeUpdates(ctx, b, 0); err != nil {
			return none, err
		}
		return unitswap.Settled{Binding: b, Epoch: active.Epoch, Revision: active.Revision}, nil
	}
	if c == nil || c.Resolve == nil || c.Call == nil || owner != unitswap.Commands {
		return none, fmt.Errorf("%w: no exchange with %s", unitswap.ErrUnavailable, owner)
	}
	if err := b.Validate(ctx); err != nil {
		return none, err
	}
	if err := c.ask(ctx, "settle", unitswap.Request{Binding: b, Epoch: active.Epoch, Revision: active.Revision, DeviceToken: device}, &got); err != nil {
		return none, err
	}
	epoch := got.Incarnation.Epoch
	got.Incarnation.Epoch = b.Incarnation.Epoch
	if !epoch.Equal(b.Incarnation.Epoch) || got.Binding != b || active != (control.PolicyStamp{}) && active.Tenant != b.Tenant ||
		got.Epoch != active.Epoch || got.Revision != active.Revision || got.Open < 0 || len(got.Updates) != 0 {
		return none, fmt.Errorf("%w: an answer for another operation or activation", unitswap.ErrBlocked)
	}
	return got, nil
}

func (c *Client) ask(ctx context.Context, step string, in unitswap.Request, answer any) error {
	payload := func(target string) ([]byte, error) {
		in.Target, in.Deadline = target, time.Now().Add(controljournal.OwnerRPCTimeout).UTC()
		return json.Marshal(in)
	}
	ips, err := c.Resolve(ctx)
	if err != nil {
		return fmt.Errorf("%w: %w", unitswap.ErrUnavailable, err)
	}
	rand.Shuffle(len(ips), func(i, j int) { ips[i], ips[j] = ips[j], ips[i] })
	last := 0
	for _, ip := range ips {
		raw, status, err := c.Call(ctx, ip, step, payload)
		if err != nil || status != 200 {
			last = status
			continue
		}
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		if d.Decode(answer) != nil || d.More() {
			return fmt.Errorf("%w: a malformed answer to %s", unitswap.ErrBlocked, step)
		}
		return nil
	}
	return fmt.Errorf("%w: no pod of %s answered %s (last status %d)", unitswap.ErrUnavailable, unitswap.Commands, step, last)
}

func (c *Client) exchangeUpdates(ctx context.Context, b unitswap.Binding, generation uint) (unitswap.Receipt, error) {
	var none unitswap.Receipt
	if err := b.Validate(ctx); err != nil {
		return none, err
	}
	field := "otaFleetUnitClose"
	if generation != 0 {
		if generation != b.Next {
			return none, unitswap.ErrBlocked
		}
		field = "otaFleetUnitRelease"
	}
	query := `mutation($tenant:String!,$tenantEpoch:String!,$deviceId:String!,$expected:String!,$next:String!,$operation:String!){
		receipt: ` + field + `(tenant:$tenant,tenantEpoch:$tenantEpoch,deviceId:$deviceId,expected:$expected,next:$next,operation:$operation){
		tenant tenantEpoch deviceId expected next operation owner generation routes } }`
	var out struct {
		Receipt struct {
			Tenant      string
			TenantEpoch time.Time
			DeviceID    uint `json:"deviceId,string"`
			Expected    uint `json:",string"`
			Next        uint `json:",string"`
			Operation   string
			Owner       string
			Generation  uint `json:",string"`
			Routes      []unitswap.Route
		}
	}
	err := c.Mutate(ctx, b.Tenant, query, map[string]any{
		"tenant": b.Tenant, "tenantEpoch": b.Incarnation.Epoch.UTC().Format(time.RFC3339Nano),
		"deviceId": strconv.FormatUint(uint64(b.DeviceID), 10), "expected": strconv.FormatUint(uint64(b.Expected), 10),
		"next": strconv.FormatUint(uint64(b.Next), 10), "operation": b.Operation,
	}, &out)
	if olderPeer(err, field) {
		return none, fmt.Errorf("%w: %s does not serve %s yet", unitswap.ErrUnavailable, unitswap.Updates, field)
	}
	var refused *svcclient.GraphQLError
	if errors.As(err, &refused) && len(refused.Messages) == 1 {
		if reason, ok := strings.CutPrefix(refused.Messages[0], unitswap.ErrBlocked.Error()); ok {
			return none, fmt.Errorf("%s %s: %w%s", unitswap.Updates, field, unitswap.ErrBlocked, reason)
		}
	}
	if err != nil {
		return none, fmt.Errorf("%s %s: %w", unitswap.Updates, field, err)
	}
	r := out.Receipt
	receipt := unitswap.Receipt{Binding: unitswap.Binding{Tenant: r.Tenant,
		Incarnation: rdb.TenantIncarnation{Epoch: r.TenantEpoch, Known: true}, DeviceID: r.DeviceID,
		Expected: r.Expected, Next: r.Next, Operation: r.Operation}, Owner: r.Owner, Generation: r.Generation, Routes: r.Routes}
	if err := unitswap.VerifyReceipt(ctx, receipt, b, unitswap.Updates, generation); err != nil {
		return none, err
	}
	return receipt, nil
}

// olderPeer is true only for the one answer of an update-management that predates field: a single
// unknown-field error naming it, with or without the server's spelling suggestion.
func olderPeer(err error, field string) bool {
	var refused *svcclient.GraphQLError
	if !errors.As(err, &refused) || len(refused.Messages) != 1 {
		return false
	}
	rest, ok := strings.CutPrefix(refused.Messages[0], `Cannot query field "`+field+`" on type "Mutation".`)
	return ok && (rest == "" || strings.HasPrefix(rest, " Did you mean "))
}
