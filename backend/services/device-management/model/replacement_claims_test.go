// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/devicealias"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/devicechain-io/dc-microservice/unitswap/unitclient"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// claimsSwap is ClaimsReplacement with a command-delivery pod answering in memory. The update
// owner (swapOwners), the route evidence and the broker proof are stand-ins.
type claimsSwap struct {
	ClaimsReplacement
	steps  []string
	asked  []unitswap.Request
	open   []int // answers to settle, the last one repeated
	clear  func()
	mqtt5  bool // the MQTT 5 route is open
	routes bool // read the real route records

	updates []unitswap.OpenUpdate
}

type swapOwners struct {
	*unitclient.Client
	swap *claimsSwap
}

// updateManagement gives the receipt the real handler gives. That handler itself is asked by
// update-management's TestReplacementDrainAsksForOpenPublications.
func updateManagement(_ context.Context, _, query string, vars map[string]any, out any) error {
	generation := any("0")
	if strings.Contains(query, "otaFleetUnitRelease") {
		generation = vars["next"]
	}
	raw, err := json.Marshal(map[string]any{"receipt": map[string]any{"tenant": vars["tenant"], "tenantEpoch": vars["tenantEpoch"],
		"deviceId": vars["deviceId"], "expected": vars["expected"], "next": vars["next"], "operation": vars["operation"],
		"owner": unitswap.Updates, "generation": generation, "routes": unitswap.PhysicalRoutes()}})
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func (o swapOwners) Settle(ctx context.Context, owner string, b unitswap.Binding, device string, active control.PolicyStamp) (unitswap.Settled, error) {
	if owner == unitswap.Updates && len(o.swap.updates) > 0 {
		return unitswap.Settled{Binding: b, Open: len(o.swap.updates), Updates: o.swap.updates}, nil
	}
	return o.Client.Settle(ctx, owner, b, device, active)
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

func (s *claimsSwap) ClearMQTT(context.Context, unitswap.Binding, string, func(context.Context) error) error {
	if s.clear != nil {
		s.clear()
	}
	return nil
}

func (s *claimsSwap) ClosedRoutes(tx *gorm.DB, tenant string, pin bool) (bool, bool, error) {
	if s.routes {
		return s.ClaimsReplacement.ClosedRoutes(tx, tenant, pin)
	}
	return false, !s.mqtt5, nil
}

func newClaimsSwap(t *testing.T, api *Api) *claimsSwap {
	t.Helper()
	enabled := attributeClaimsEnabled
	t.Cleanup(func() { attributeClaimsEnabled = enabled })
	attributeClaimsEnabled = true
	api.DeviceAuthMode = "required"
	s := &claimsSwap{}
	s.ClaimsReplacement = ClaimsReplacement{Api: api, wait: time.Millisecond, unitOwners: swapOwners{swap: s, Client: &unitclient.Client{
		Resolve: func(context.Context) ([]string, error) { return []string{"127.0.0.1"}, nil }, Call: s.call, Mutate: updateManagement}}}
	api.Replacement = s
	return s
}

func claimsSwapFixture(t *testing.T) (*Api, context.Context, *claimsSwap, func(*unitswap.Binding, ...*ReplacementConfirmation) error) {
	t.Helper()
	api, ctx := replacementTestApi(t)
	if replacementStore == nil {
		require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).AutoMigrate(&DeviceProfile{}, &DeviceProfileVersion{}, &Integration{}, &IntegrationDeviceType{},
			&holdIntent{}, &controlProjection{}, &controlOwner{}, &controlRelease{},
			&controljournal.ActivationUndo{}, &controljournal.ActivationAbort{}, &controljournal.DeliveryHold{}, &controljournal.ActivationStage{}, &ControlClaimHead{}))
	}
	d := seedReplacementDevice(t, api, ctx, "dozer")
	seedCredential(t, api, ctx, d.Token, "old", "old-unit-0123456789abcdefghij", true, nil)
	return api, ctx, newClaimsSwap(t, api), func(resume *unitswap.Binding, confirm ...*ReplacementConfirmation) error {
		req := &DeviceReplaceRequest{DeviceToken: d.Token}
		if len(confirm) != 0 {
			req.Confirmation = confirm[0]
		}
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
	require.Equal(t, "dozer", owner.asked[1].DeviceToken)
	require.Equal(t, "FULL", lastSwap(t, api, ctx).Guarantee.String)
}

func lastSwap(t *testing.T, api *Api, ctx context.Context) DeviceReplacement {
	t.Helper()
	var r DeviceReplacement
	require.NoError(t, api.RDB.DB(ctx).Order("id DESC").First(&r).Error)
	return r
}

// The confirmation of a tenant that does not enforce claims skips no step and is recorded.
func TestReplacementConfirmedWithoutEnforcement(t *testing.T) {
	api, ctx, owner, swap := claimsSwapFixture(t)
	activateFixture(t, api, ctx, 17, 3, control.ModeShadow)
	for _, blank := range []string{"", " \t", strings.Repeat("x", maxConfirmationReason+1)} {
		require.ErrorContains(t, swap(nil, &ReplacementConfirmation{Reason: blank}), "needs a reason")
	}
	require.Zero(t, rowsOf(t, api, ctx, &UnitReplacement{}))
	confirm := &ReplacementConfirmation{Reason: "burnt out"}
	owner.open = []int{1}
	require.ErrorContains(t, swap(nil, confirm), "1 command sends")
	require.Zero(t, rowsOf(t, api, ctx, &DeviceReplacement{}), "a confirmation covered an open command send")
	b := owner.asked[0].Binding
	owner.open, owner.steps = nil, nil
	require.ErrorContains(t, swap(&b), "does not enforce claims", "a resume without the confirmation")
	require.NoError(t, swap(&b, confirm))
	require.Equal(t, []string{"settle", "settle", "release"}, owner.steps)
	require.Zero(t, owner.asked[len(owner.asked)-2].Epoch)
	got := lastSwap(t, api, ctx)
	require.Equal(t, "OPERATOR_CONFIRMED", got.Guarantee.String)
	require.Equal(t, "burnt out", got.ConfirmationReason.String)
	require.JSONEq(t, "[]", string(got.OpenUpdates))
	require.Equal(t, "tech", got.Actor)
}

// v1.18 replaced each of these, so a tenant that does not enforce claims still can, once the operator
// has read which of them this device uses. An enforcing tenant is refused.
func TestReplacementConfirmationCoversTheRoutesOfTheDevice(t *testing.T) {
	names := []string{"gateway child", RouteHTTPPull, RouteSparkplug, RouteLwM2M, RouteLoRaWAN, "HTTP webhook integration", RouteDesiredConfiguration, RouteMQTT5}
	confirm := &ReplacementConfirmation{Reason: "burnt out"}
	open := func(t *testing.T, api *Api, ctx context.Context, owner *claimsSwap, route string) {
		t.Helper()
		db := api.RDB.DB(ctx)
		var d Device
		require.NoError(t, db.Where("token = ?", "dozer").Take(&d).Error)
		create := func(row any) { require.NoError(t, db.Create(row).Error) }
		dt := func(column string, value any) {
			require.NoError(t, db.Model(&DeviceType{}).Where("id = ?", d.DeviceTypeId).Update(column, value).Error)
		}
		switch route {
		case "gateway child":
			gw := seedReplacementDevice(t, api, ctx, "relay")
			require.NoError(t, db.Model(&d).Update("gateway_id", gw.ID).Error)
		case RouteHTTPPull:
			dt("command_channel", CommandChannelHTTPPull)
		case RouteSparkplug, RouteLwM2M:
			profile := DeviceProfile{ActiveVersion: sql.NullInt32{Valid: true, Int32: 1}}
			profile.Token = "protocol"
			create(&profile)
			snapshot, err := json.Marshal(ProfileSnapshot{Commands: []*CommandDefinition{{CommandKey: strings.ToLower(route) + ".write"}}})
			require.NoError(t, err)
			create(&DeviceProfileVersion{DeviceProfileId: profile.ID, Version: 1, Snapshot: snapshot})
			dt("profile_id", profile.ID)
		case RouteLoRaWAN:
			create(&DeviceAlias{DeviceId: d.ID, Scheme: devicealias.SchemeDevEUI, Value: "70B3D57ED0000001"})
		case "HTTP webhook integration":
			create(&DeviceAlias{DeviceId: d.ID, Scheme: "custom.sensor", Value: "meter"})
			hook := Integration{Type: string(IntegrationGenericJSON), Enabled: true, Identity: "ALIAS:custom.sensor"}
			hook.Token = "hook"
			create(&hook)
			create(&IntegrationDeviceType{IntegrationId: hook.ID, DeviceTypeId: d.DeviceTypeId})
		case RouteDesiredConfiguration:
			create(&DeviceConfigurationRevision{DeviceId: d.ID, Revision: 1, Digest: "x", Document: "{}"})
		case RouteMQTT5:
			owner.mqtt5 = true
		}
	}
	for _, route := range names {
		t.Run(route, func(t *testing.T) {
			api, ctx, owner, swap := claimsSwapFixture(t)
			require.NotContains(t, swap(nil).Error(), "also covers", "a plain device")
			open(t, api, ctx, owner, route)
			err := swap(nil)
			require.ErrorIs(t, err, unitswap.ErrBlocked)
			require.ErrorContains(t, err, "outside its own MQTT session: "+route+". ")
			require.Empty(t, owner.steps)
			if route == RouteHTTPPull { // A tenant with an open pull cannot start to enforce.
				require.NoError(t, api.RDB.DB(ctx).Model(&DeviceType{}).Where("token = ?", "dozer-type").Update("command_channel", CommandChannelPublish).Error)
			}
			activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
			if route == RouteHTTPPull {
				open(t, api, ctx, owner, route)
			}
			require.ErrorContains(t, swap(nil), route)
			require.Empty(t, owner.steps)
			activateFixture(t, api, ctx, 18, 4, control.ModeShadow)
			owner.open = []int{1}
			require.ErrorContains(t, swap(nil, confirm), "1 command sends")
			b := owner.asked[0].Binding
			owner.open = nil
			require.NoError(t, swap(&b, confirm))
			got := lastSwap(t, api, ctx)
			require.Equal(t, "OPERATOR_CONFIRMED", got.Guarantee.String)
			require.JSONEq(t, `["`+route+`"]`, string(got.CoveredRoutes))
		})
	}
	t.Run("several", func(t *testing.T) {
		api, ctx, owner, swap := claimsSwapFixture(t)
		open(t, api, ctx, owner, RouteHTTPPull)
		open(t, api, ctx, owner, RouteLoRaWAN)
		open(t, api, ctx, owner, RouteDesiredConfiguration)
		require.ErrorContains(t, swap(nil), RouteHTTPPull+", "+RouteLoRaWAN+", "+RouteDesiredConfiguration+". ")
		// Recorded as found inside the swap, not as read before.
		owner.clear = func() { open(t, api, ctx, owner, RouteMQTT5) }
		require.NoError(t, swap(nil, confirm))
		require.JSONEq(t, `["HTTP_PULL","LORAWAN","DESIRED_CONFIGURATION","MQTT5"]`, string(lastSwap(t, api, ctx).CoveredRoutes))
	})
}

func TestClaimsReplacementChecksTheRoutesAgainAtTheSwap(t *testing.T) {
	api, ctx, owner, swap := claimsSwapFixture(t)
	activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
	owner.clear = func() {
		require.NoError(t, api.RDB.DB(ctx).Model(&DeviceType{}).Where("token = ?", "dozer-type").Update("command_channel", CommandChannelHTTPPull).Error)
	}
	require.ErrorContains(t, swap(nil), RouteHTTPPull)
	require.Zero(t, rowsOf(t, api, ctx, &DeviceReplacement{}))
}

func TestReplacementConfirmationWarnsAboutDeviceAuthentication(t *testing.T) {
	api, _, _, swap := claimsSwapFixture(t)
	for mode, warns := range map[string]bool{"": false, "required": false, "optional": true, "disabled": true} {
		api.DeviceAuthMode = mode
		require.Equal(t, warns, strings.Contains(swap(nil).Error(), fmt.Sprintf("device authentication is %q", mode)), mode)
	}
	require.NoError(t, swap(nil, &ReplacementConfirmation{Reason: "burnt out"}), "a warning refuses nothing")
}

func TestClaimsReplacementNeedsRequiredDeviceAuthentication(t *testing.T) {
	api, ctx, owner, swap := claimsSwapFixture(t)
	activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
	for _, mode := range []string{"", "optional", "disabled"} {
		api.DeviceAuthMode = mode
		require.ErrorContains(t, swap(nil), fmt.Sprintf("deviceAuthMode is %q. Set it to required", mode))
		require.Empty(t, owner.steps)
	}
	api.DeviceAuthMode = "required"
	require.NoError(t, swap(nil))
}

// An adapter's own registration is recognized by its token. An external ID alone is not a sign of
// an adapter: ordinary devices carry a serial number there.
func TestReplacementOfADeviceAnAdapterRegistered(t *testing.T) {
	for prefix, route := range map[string]string{core.LwM2MTokenPrefix: RouteLwM2M, core.SparkplugTokenPrefix: RouteSparkplug} {
		api, ctx, owner, _ := claimsSwapFixture(t)
		external := "plant-a/node-3"
		seed := func(token string) error {
			d := seedReplacementDevice(t, api, ctx, token)
			require.NoError(t, api.RDB.DB(ctx).Model(d).Update("external_id", external).Error)
			_, err := api.ReplaceDevice(ctx, &DeviceReplaceRequest{DeviceToken: token}, "tech", time.Now())
			return err
		}
		token := core.DeriveDeviceToken(external, prefix)
		require.ErrorContains(t, seed(token), "outside its own MQTT session: "+route+". ")
		activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
		again := func() error {
			_, err := api.ReplaceDevice(ctx, &DeviceReplaceRequest{DeviceToken: token}, "tech", time.Now())
			return err
		}
		require.ErrorContains(t, again(), route+". Remove the device from the adapter")
		require.Empty(t, owner.steps)
		require.NoError(t, api.RDB.DB(ctx).Model(&Device{}).Where("token = ?", token).Update("external_id", nil).Error)
		require.NoError(t, again())
		external = "VIN-7"
		require.NoError(t, seed("truck-7"))
	}
}

func TestReplacementConfirmedStopsWhenEnforcementBegins(t *testing.T) {
	api, ctx, owner, swap := claimsSwapFixture(t)
	owner.clear = func() { activateFixture(t, api, ctx, 18, 4, control.ModeEnforce) }
	require.ErrorIs(t, swap(nil, &ReplacementConfirmation{Reason: "burnt out"}), unitswap.ErrBlocked)
	require.Zero(t, rowsOf(t, api, ctx, &DeviceReplacement{}))
}

func TestReplacementConfirmsOnlyNamedOpenUpdates(t *testing.T) {
	named := func(tickets ...string) *ReplacementConfirmation {
		return &ReplacementConfirmation{Reason: "node is off", OpenUpdates: &tickets}
	}
	for _, enforces := range []bool{true, false} {
		api, ctx, owner, swap := claimsSwapFixture(t)
		if enforces {
			activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
			require.ErrorContains(t, swap(nil, named()), "Leave the confirmation out")
			require.Empty(t, owner.steps)
		}
		owner.updates = []unitswap.OpenUpdate{{Ticket: "t-1", PodUID: "pod-1"}, {Ticket: "t-2", PodUID: "pod-2"}}
		err := swap(nil, named("t-1"))
		require.ErrorIs(t, err, unitswap.ErrBlocked)
		require.ErrorContains(t, err, "ticket t-2 in pod pod-2")
		require.NotContains(t, err.Error(), "ticket t-1")
		require.ErrorContains(t, err, "without a time limit")
		require.ErrorContains(t, err, "stop the node")
		require.Zero(t, rowsOf(t, api, ctx, &DeviceReplacement{}))
		b := owner.asked[0].Binding
		owner.open = []int{1}
		require.ErrorContains(t, swap(&b, named("t-1", "t-2")), "1 command sends")
		owner.open = nil
		require.NoError(t, swap(&b, named("t-1", "t-2")))
		got := lastSwap(t, api, ctx)
		require.Equal(t, "OPERATOR_CONFIRMED", got.Guarantee.String)
		require.JSONEq(t, `[{"Ticket":"t-1","PodUID":"pod-1"},{"Ticket":"t-2","PodUID":"pod-2"}]`, string(got.OpenUpdates))
	}
}

// A ticket in a pod that can still send is not the operator's to accept.
func TestReplacementRefusesATicketOfALivePod(t *testing.T) {
	api, ctx, owner, swap := claimsSwapFixture(t)
	activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
	confirm := &ReplacementConfirmation{Reason: "node is off", OpenUpdates: &[]string{"unit:0:x"}}
	owner.updates = []unitswap.OpenUpdate{{Ticket: "unit:0:x", PodUID: "pod-1", Live: true}}
	err := swap(nil, confirm)
	require.ErrorIs(t, err, unitswap.ErrBlocked)
	require.ErrorContains(t, err, "ticket unit:0:x in pod pod-1, which still exists or cannot be checked now")
	b := owner.asked[0].Binding
	require.ErrorIs(t, swap(&b, confirm), unitswap.ErrBlocked)
	require.Zero(t, rowsOf(t, api, ctx, &DeviceReplacement{}))
	require.EqualValues(t, 1, oldCredentials(t, api, ctx))
	owner.updates[0].Live = false
	require.NoError(t, swap(&b, confirm))
	require.JSONEq(t, `[{"Ticket":"unit:0:x","PodUID":"pod-1"}]`, string(lastSwap(t, api, ctx).OpenUpdates))

	// The ticket names no device, so it is still open for the next device's swap.
	seedReplacementDevice(t, api, ctx, "crane")
	seedCredential(t, api, ctx, "crane", "crane-old", "crane-unit-0123456789abcdefghi", true, nil)
	_, err = api.ReplaceDevice(ctx, &DeviceReplaceRequest{DeviceToken: "crane"}, "tech", time.Now())
	require.ErrorContains(t, err, "ticket unit:0:x in pod pod-1")
	require.EqualValues(t, 1, rowsOf(t, api, ctx, &DeviceReplacement{}))
}

// A ticket that ended after the operator named it leaves nothing to accept.
func TestReplacementConfirmationReadsTheUpdatesAgain(t *testing.T) {
	api, ctx, owner, swap := claimsSwapFixture(t)
	activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
	owner.updates = []unitswap.OpenUpdate{{Ticket: "t-1", PodUID: "pod-1"}}
	require.ErrorIs(t, swap(nil), unitswap.ErrBlocked)
	require.NotEmpty(t, owner.asked, "fail here, not by a panic that stops the package")
	b := owner.asked[0].Binding
	owner.updates = nil
	require.NoError(t, swap(&b, &ReplacementConfirmation{Reason: "node is off", OpenUpdates: &[]string{"t-1"}}))
	got := lastSwap(t, api, ctx)
	require.Equal(t, "FULL", got.Guarantee.String)
	require.False(t, got.ConfirmationReason.Valid)
	require.Nil(t, got.OpenUpdates)
	require.Nil(t, got.CoveredRoutes)
}

func TestClaimsReplacementWaitsForEarlierSends(t *testing.T) {
	api, ctx, owner, swap := claimsSwapFixture(t)
	activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
	owner.open = []int{2}
	err := swap(nil)
	require.ErrorIs(t, err, unitswap.ErrBlocked)
	require.NotEmpty(t, owner.asked)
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
	require.NotEmpty(t, owner.asked)
	b := owner.asked[0].Binding
	owner.open = nil
	require.NoError(t, swap(&b))
}

func TestClaimsReplacementRefusesAnotherActivationAtTheSwap(t *testing.T) {
	for name, change := range map[string]func(*testing.T, *Api, context.Context){
		"another epoch": func(t *testing.T, api *Api, ctx context.Context) {
			activateFixture(t, api, ctx, 18, 4, control.ModeShadow)
			activateFixture(t, api, ctx, 19, 5, control.ModeEnforce)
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
			require.NotEmpty(t, owner.asked)
			b := owner.asked[0].Binding
			require.NoError(t, swap(&b))
			require.EqualValues(t, 19, owner.asked[len(owner.asked)-2].Epoch, "the resume drained under the old activation")
		})
	}
}

func TestClaimsReplacementChecksWhoAnswered(t *testing.T) {
	api, ctx := replacementTestApi(t)
	owner := newClaimsSwap(t, api)
	b := unitswap.Binding{Tenant: partialUpdateTenant, Incarnation: rdb.TenantIncarnation{Known: true}, DeviceID: 4, Next: 7,
		Operation: "00000000-0000-4000-8000-000000000001"}
	drain := func() error {
		_, err := owner.Drain(ctx, b, "dozer", control.PolicyStamp{Tenant: b.Tenant, Epoch: 17, Revision: 3})
		return err
	}
	require.NoError(t, drain())
	owner.unitOwners.(swapOwners).Client.Call = func(context.Context, string, string, func(string) ([]byte, error)) ([]byte, int, error) {
		raw, err := json.Marshal(unitswap.Settled{Binding: b, Epoch: 16, Revision: 3})
		return raw, 200, err
	}
	require.ErrorIs(t, drain(), unitswap.ErrBlocked)
	// The tenant has no activation now, so the one the sends were counted under no longer holds.
	require.ErrorIs(t, api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		return owner.Qualify(tx, b, control.PolicyStamp{Tenant: b.Tenant, Epoch: 17, Revision: 3})
	}), unitswap.ErrBlocked)
}
