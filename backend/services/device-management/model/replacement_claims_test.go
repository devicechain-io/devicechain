// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/devicechain-io/dc-microservice/unitswap/unitclient"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// claimsSwap is ClaimsReplacement with a command-delivery pod answering in memory. The update
// owner, the route evidence and the broker proof are stand-ins.
type claimsSwap struct {
	ClaimsReplacement
	steps []string
	asked []unitswap.Request
	open  []int // answers to settle, the last one repeated
	clear func()
}

func (s *claimsSwap) call(_ context.Context, _, step string, payload func(string) ([]byte, error)) ([]byte, int, error) {
	raw, err := payload("cd-0")
	if err != nil {
		return nil, 0, err
	}
	var in unitswap.Request
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, 0, err
	}
	s.steps, s.asked = append(s.steps, step), append(s.asked, in)
	var out any = unitswap.NewReceipt(in.Binding, unitswap.Commands, in.Generation)
	if step == "settle" {
		answer := unitswap.Settled{Binding: in.Binding, Epoch: in.Epoch, Revision: in.Revision}
		if len(s.open) > 0 {
			if answer.Open = s.open[0]; answer.Open > 0 {
				answer.Pods = []string{"pod-of-the-send"}
			}
			if len(s.open) > 1 {
				s.open = s.open[1:]
			}
		}
		out = answer
	}
	raw, err = json.Marshal(out)
	return raw, 200, err
}

func (s *claimsSwap) Exchange(ctx context.Context, owner string, b unitswap.Binding, g uint) (unitswap.Receipt, error) {
	if owner == unitswap.Updates {
		return unitswap.NewReceipt(b, owner, g), nil
	}
	return s.ClaimsReplacement.Exchange(ctx, owner, b, g)
}

func (s *claimsSwap) ClearMQTT(context.Context, unitswap.Binding, string, func(context.Context) error) error {
	if s.clear != nil {
		s.clear()
	}
	return nil
}

func (s *claimsSwap) RouteProof(*gorm.DB, *Device) (ReplacementProof, error) { return directMQTT, nil }

func newClaimsSwap(t *testing.T, api *Api) *claimsSwap {
	t.Helper()
	enabled := attributeClaimsEnabled
	t.Cleanup(func() { attributeClaimsEnabled = enabled })
	attributeClaimsEnabled = true
	s := &claimsSwap{}
	s.ClaimsReplacement = ClaimsReplacement{Api: api, wait: time.Millisecond, Client: &unitclient.Client{
		Resolve: func(context.Context) ([]string, error) { return []string{"127.0.0.1"}, nil }, Call: s.call}}
	api.Replacement = s
	return s
}

func claimsSwapFixture(t *testing.T) (*Api, context.Context, *claimsSwap, func(*unitswap.Binding) error) {
	t.Helper()
	api, ctx := replacementTestApi(t)
	require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).AutoMigrate(&holdIntent{}, &controlProjection{}, &controlOwner{}, &controlRelease{},
		&controljournal.ActivationUndo{}, &controljournal.ActivationAbort{}, &controljournal.DeliveryHold{}, &controljournal.ActivationStage{}, &ControlClaimHead{}))
	d := seedReplacementDevice(t, api, ctx, "dozer")
	seedCredential(t, api, ctx, d.Token, "old", "old-unit-0123456789abcdefghij", true, nil)
	return api, ctx, newClaimsSwap(t, api), func(resume *unitswap.Binding) error {
		req := &DeviceReplaceRequest{DeviceToken: d.Token}
		var err error
		if resume == nil {
			_, err = api.ReplaceDevice(ctx, req, "tech", time.Now())
		} else {
			_, err = api.ResumeReplacement(ctx, req, "tech", time.Now(), *resume)
		}
		return err
	}
}

func rowsOf(t *testing.T, api *Api, ctx context.Context, model any) int64 {
	t.Helper()
	var n int64
	require.NoError(t, api.RDB.DB(ctx).Model(model).Count(&n).Error)
	return n
}

func oldCredentials(t *testing.T, api *Api, ctx context.Context) int64 {
	t.Helper()
	var n int64
	require.NoError(t, api.RDB.DB(ctx).Model(&DeviceCredential{}).Where("token = 'old' AND enabled").Count(&n).Error)
	return n
}

// A refusal here must come before the close: closing fails the device's queued commands.
func TestClaimsReplacementRefusesATenantThatDoesNotEnforce(t *testing.T) {
	api, ctx, owner, swap := claimsSwapFixture(t)
	refused := func(message string) {
		t.Helper()
		require.ErrorContains(t, swap(nil), message)
		require.Empty(t, owner.steps, "command-delivery was asked to close")
		require.Zero(t, rowsOf(t, api, ctx, &UnitReplacement{}), "an operation was prepared")
	}
	refused("requestTenantControlEnforcement")
	activateFixture(t, api, ctx, 17, 3, control.ModeShadow)
	refused("requestTenantControlEnforcement")
	activateFixture(t, api, ctx, 18, 4, control.ModeEnforce)
	stage := controljournal.ActivationStage{TenantId: partialUpdateTenant, PreparedEpoch: 19, PreparedRevision: 5}
	require.NoError(t, api.RDB.DB(ctx).Create(&stage).Error)
	refused("cannot be confirmed now")
	require.NoError(t, api.RDB.DB(ctx).Where("1=1").Delete(&controljournal.ActivationStage{}).Error)
	attributeClaimsEnabled = false
	refused(unitswap.ErrUnavailable.Error())
	attributeClaimsEnabled = true
	require.NoError(t, swap(nil))
	require.Equal(t, []string{"close", "settle", "release"}, owner.steps)
	require.EqualValues(t, 18, owner.asked[1].Epoch)
	require.EqualValues(t, 4, owner.asked[1].Revision)
}

func TestClaimsReplacementWaitsForEarlierSends(t *testing.T) {
	api, ctx, owner, swap := claimsSwapFixture(t)
	activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
	owner.open = []int{2}
	err := swap(nil)
	require.ErrorIs(t, err, unitswap.ErrBlocked)
	b := owner.asked[0].Binding
	for _, part := range []string{b.Operation, "2 command sends", "pod-of-the-send", "blockedCommandPublishers"} {
		require.ErrorContains(t, err, part)
	}
	require.Len(t, owner.steps, 1+settleTries)
	require.EqualValues(t, 1, oldCredentials(t, api, ctx))
	require.Zero(t, rowsOf(t, api, ctx, &DeviceReplacement{}))

	owner.steps, owner.open = nil, []int{1, 0}
	require.NoError(t, swap(&b), "the same operation goes on once the sends have ended")
	require.Equal(t, []string{"settle", "settle", "release"}, owner.steps)
}

// The route check reads today's channel only. A pull handed out before the type left HTTP_PULL is the
// drain's to find: command-delivery counts it whatever the type says now
// (TestReplacementCountsAPullAfterTheTypeLeavesHTTPPull there).
func TestClaimsReplacementWaitsForAPullAfterTheTypeChange(t *testing.T) {
	api, ctx, owner, swap := claimsSwapFixture(t)
	activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
	channel := func(c string) {
		t.Helper()
		require.NoError(t, api.RDB.DB(ctx).Model(&DeviceType{}).Where("token = ?", "dozer-type").Update("command_channel", c).Error)
	}
	channel(CommandChannelHTTPPull)
	require.ErrorContains(t, swap(nil), RouteHTTPPull)
	require.Empty(t, owner.steps)
	channel(CommandChannelPublish)
	owner.open = []int{1}
	require.ErrorContains(t, swap(nil), "1 command sends")
	require.Zero(t, rowsOf(t, api, ctx, &DeviceReplacement{}))
	b := owner.asked[0].Binding
	owner.open = nil
	require.NoError(t, swap(&b))
}

func TestClaimsReplacementRefusesAnotherActivationAtTheSwap(t *testing.T) {
	for name, change := range map[string]func(*testing.T, *Api, context.Context){
		"another epoch": func(t *testing.T, api *Api, ctx context.Context) {
			activateFixture(t, api, ctx, 18, 4, control.ModeEnforce)
		},
		"back to shadow": func(t *testing.T, api *Api, ctx context.Context) {
			activateFixture(t, api, ctx, 18, 4, control.ModeShadow)
		},
		"a step in progress": func(t *testing.T, api *Api, ctx context.Context) {
			require.NoError(t, api.RDB.DB(ctx).Create(&controljournal.ActivationStage{TenantId: partialUpdateTenant, PreparedEpoch: 18, PreparedRevision: 4}).Error)
		},
	} {
		t.Run(name, func(t *testing.T) {
			api, ctx, owner, swap := claimsSwapFixture(t)
			activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
			owner.clear = func() { change(t, api, ctx) }
			require.ErrorIs(t, swap(nil), unitswap.ErrBlocked)
			require.EqualValues(t, 1, oldCredentials(t, api, ctx))
			require.Zero(t, rowsOf(t, api, ctx, &DeviceReplacement{}))
			if name != "another epoch" {
				return
			}
			owner.clear = nil
			b := owner.asked[0].Binding
			require.NoError(t, swap(&b))
			require.EqualValues(t, 18, owner.asked[len(owner.asked)-2].Epoch, "the resume drained under the old activation")
		})
	}
}

func TestClaimsReplacementChecksWhoAnswered(t *testing.T) {
	api, ctx := replacementTestApi(t)
	owner := newClaimsSwap(t, api)
	b := unitswap.Binding{Tenant: partialUpdateTenant, Incarnation: rdb.TenantIncarnation{Known: true}, DeviceID: 4, Next: 7,
		Operation: "00000000-0000-4000-8000-000000000001"}
	require.NoError(t, owner.Drain(ctx, b, control.PolicyStamp{Tenant: b.Tenant, Epoch: 17, Revision: 3}))
	owner.Client.Call = func(context.Context, string, string, func(string) ([]byte, error)) ([]byte, int, error) {
		raw, err := json.Marshal(unitswap.Settled{Binding: b, Epoch: 16, Revision: 3})
		return raw, 200, err
	}
	require.ErrorIs(t, owner.Drain(ctx, b, control.PolicyStamp{Tenant: b.Tenant, Epoch: 17, Revision: 3}), unitswap.ErrBlocked)
	require.Error(t, api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error { return owner.Qualify(tx, b, control.PolicyStamp{}) }))
}
