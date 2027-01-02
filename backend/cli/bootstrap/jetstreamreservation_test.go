// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
)

func TestReservationIncludesAllAffinityBuckets(t *testing.T) {
	st := reservationState(false, "16Gi", "", nil)
	ch, err := loadEmbeddedChart()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := renderInstanceConfigDocument(t.Context(), ch, renderOnlyAuthoring(st))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := loadInstanceConfigDocument(raw)
	if err != nil {
		t.Fatal(err)
	}
	nats := &doc.Infrastructure.Nats
	base := jetStreamReservation(nats)
	st.LiveMaxFileStore = strconv.FormatInt(base, 10)
	if err := precheckJetStreamReservation(t.Context(), st); err != nil {
		t.Fatalf("the pre-affinity reservation should fit exactly: %v", err)
	}
	st.ValuesOverlay = deviceAffinityOverlay(map[string]interface{}{
		"projection": map[string]interface{}{"deviceAffinity": "on"},
	})
	// At the default sizing, the full source byte ceiling divided among the
	// 16 buckets exceeds the single-message floor.
	limit := base + nats.StreamMaxBytesFor(streams.ResolvedEvents) + messaging.ProjectionPurgeLedgerMaxBytes
	st.LiveMaxFileStore = strconv.FormatInt(limit-1, 10)
	if err := precheckJetStreamReservation(t.Context(), st); err == nil || !strings.Contains(err.Error(), "16 bucket feeds") {
		t.Fatalf("the precheck admitted affinity without the full 16-bucket and ledger reservation: %v", err)
	}
	st.LiveMaxFileStore = strconv.FormatInt(limit, 10)
	if err := precheckJetStreamReservation(t.Context(), st); err != nil {
		t.Fatalf("the full reservation fits exactly: %v", err)
	}
}

// reservationState is a State on the volume it names, with fail-closed as given.
func reservationState(compactOn bool, volume, maxFileStore string, failClosed *bool) *State {
	st := compactState(compactOn)
	st.Evolving = true
	st.LiveVolumes.JetStream = volume
	st.LiveMaxFileStore = maxFileStore
	st.MqttFailClosed = failClosed
	return st
}

func TestTheFloorRuleIsTheBrokers(t *testing.T) {
	for volume, want := range map[string]int64{"16Gi": 14 << 30, "12Gi": 10 << 30, "3Gi": 2 << 30, "14745Mi": 13270 << 20} {
		if got, err := derivedMaxFileStore(volume); err != nil || got != want {
			t.Errorf("derivedMaxFileStore(%s) = %d, %v; want %d", volume, got, err, want)
		}
	}
}

// 🔴 THE SHIPPED SIZES PASS, WITH THE SETTING OFF, ON AND UNSET, so the precheck refuses only
// what the services would.
func TestShippedAndCompactVolumesPassTheReservationCheck(t *testing.T) {
	t.Parallel()
	shipped := jetStreamStorageFor(&State{})
	for _, tc := range []struct {
		name    string
		compact bool
		volume  string
	}{{"shipped", false, shipped}, {"compact", true, compact.JetStreamStorage}} {
		for _, fc := range []*bool{nil, boolPtr(false), boolPtr(true)} {
			if err := precheckJetStreamReservation(t.Context(), reservationState(tc.compact, tc.volume, "", fc)); err != nil {
				t.Errorf("%s volume %s, failClosed=%v: %v", tc.name, tc.volume, fc, err)
			}
		}
	}
}

// An instance whose LIVE volume is smaller than shipped is refused when the setting would
// raise the reservation past what it holds, naming the numbers and the way back.
func TestAShrunkLiveVolumeIsRefusedBeforeAnythingIsWritten(t *testing.T) {
	t.Parallel()
	err := precheckJetStreamReservation(t.Context(), reservationState(false, "14Gi", "", boolPtr(true)))
	if err == nil {
		t.Fatal("a 14Gi JetStream volume (a 12Gi ceiling) was let through with fail-closed on")
	}
	for _, want := range []string{"MiB of JetStream storage", "90% of its 14Gi", "--mqtt-fail-closed=false", "Nothing has been changed"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	// The same volume holds everything it held before the setting: the refusal is the
	// setting's own doing, not the volume's.
	for _, off := range []*bool{nil, boolPtr(false)} {
		if err := precheckJetStreamReservation(t.Context(), reservationState(false, "14Gi", "", off)); err != nil {
			t.Errorf("a 14Gi volume was refused with the setting %v: %v", off, err)
		}
	}
}

// A hand-set ceiling is the broker's real one, whatever the volume.
func TestAHandSetMaxFileStoreIsTheCeiling(t *testing.T) {
	t.Parallel()
	err := precheckJetStreamReservation(t.Context(), reservationState(false, "16Gi", "1Gi", nil))
	if err == nil || !strings.Contains(err.Error(), "max_file_store, 1Gi") {
		t.Fatalf("a 1Gi max_file_store over a 16Gi volume was not refused on its own number: %v", err)
	}
	if err := precheckJetStreamReservation(t.Context(), reservationState(false, "16Gi", "14Gi", boolPtr(true))); err != nil {
		t.Errorf("the derived ceiling spelled out was refused: %v", err)
	}
}

// The refusal has to come before the declaration is written, or every flagless retry would
// read the setting back and fail again.
func TestTheReservationIsCheckedBeforeTheDeclarationIsWritten(t *testing.T) {
	raw, err := os.ReadFile("upgrade.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	check := strings.Index(src, "precheckJetStreamReservation(ctx, st)")
	write := strings.Index(src, "recordUpgradedVersion(ctx, dyn, opts.Instance, st)")
	if check < 0 || write < 0 || check > write {
		t.Fatalf("Upgrade must call precheckJetStreamReservation (at %d) before recordUpgradedVersion (at %d)", check, write)
	}
}

// The published sizing table (observability: JetStream sizing) names the volume that fits each
// design rate. A stream added to the catalogue must not move a row: an instance sized by the table
// would be refused its next upgrade. A stream for an optional feature is declared with a Switch, which
// leaves it out of the table; gatewayConfigPreview's then needs one GiB more at 10,000 events/s.
// Holds with fail-closed MQTT off (the table) and on.
func TestThePublishedSizingTableRowsHold(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		rate    int64
		off, on int64
	}{
		{1_000, 14, 15},
		{5_000, 16, 18},
		{10_000, 22, 25},
		{20_000, 34, 40},
	} {
		for failClosed, want := range map[bool]int64{false: tc.off, true: tc.on} {
			cfg := config.NewDefaultInstanceConfiguration()
			cfg.ApplyDefaults()
			n := &cfg.Infrastructure.Nats
			n.StreamDesignRate, n.StreamRunwayMinutes = tc.rate, 15
			n.MqttFailClosed = failClosed
			if got := requiredVolumeGi(jetStreamReservation(n)); got != want {
				t.Errorf("%d events/s, fail-closed %v: the reservation needs a %dGi volume, the published table says %dGi", tc.rate, failClosed, got, want)
			}
			withGateway := want
			if tc.rate == 10_000 {
				withGateway++
			}
			if got := requiredVolumeGi(jetStreamReservation(n, streams.GatewayDesired)); got != withGateway {
				t.Errorf("%d events/s, fail-closed %v, gateway configuration on: the reservation needs a %dGi volume, want %dGi", tc.rate, failClosed, got, withGateway)
			}
		}
	}
}

// Every optional stream is created by the hook and counted by the precheck when its switch is on,
// and neither when it is off. The switch is one an operator can set.
func TestAnOptionalStreamIsCreatedAndReservedOnlyWithItsSwitch(t *testing.T) {
	prev := optionalStreamProbe
	t.Cleanup(func() { optionalStreamProbe = prev })
	unreadable := errors.New("no route to the broker")
	broker := func(err error, present ...string) {
		optionalStreamProbe = func(context.Context, *State) ([]string, error) { return present, err }
	}
	ch := chartForTest(t)
	args := func(overlay map[string]interface{}) string {
		t.Helper()
		vals := acmeValues(t, "default")
		mergeOverlay(vals, overlay)
		job, _, err := brokerAdminHookObjects(renderRelease(t, vals), "acme")
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(job.Spec.Template.Spec.Containers[0].Args, " ")
	}
	if got := args(nil); strings.Contains(got, "optional-streams") {
		t.Fatalf("the default values turn an optional stream on: %s", got)
	}
	seen := 0
	for _, s := range streams.All {
		if s.Switch == "" {
			continue
		}
		seen++
		if !slices.Contains(tunableValues, s.Switch) {
			t.Errorf("%s: %s is not a value an operator can set", s.Suffix, s.Switch)
		}
		key, _, _ := strings.Cut(s.Switch, ".")
		overlay := map[string]interface{}{key: map[string]interface{}{"enabled": true}}
		if got := args(overlay); !strings.Contains(got+" ", "--optional-streams="+s.Suffix+" ") {
			t.Errorf("%s on: the hook creates the wrong streams: %s", s.Switch, got)
		}
		if on := optionalStreamsOn(ch, overlay); !slices.Equal(on, []string{s.Suffix}) {
			t.Errorf("%s on: the precheck counts %v", s.Switch, on)
		}

		// The volume holds exactly what the instance reserves with the feature off.
		st := reservationState(false, "16Gi", "", nil)
		raw, err := renderInstanceConfigDocument(t.Context(), ch, renderOnlyAuthoring(st))
		if err != nil {
			t.Fatal(err)
		}
		doc, err := loadInstanceConfigDocument(raw)
		if err != nil {
			t.Fatal(err)
		}
		st.LiveMaxFileStore = strconv.FormatInt(jetStreamReservation(&doc.Infrastructure.Nats), 10)
		broker(nil)
		if err := precheckJetStreamReservation(t.Context(), st); err != nil {
			t.Errorf("%s off: refused on the volume it had: %v", s.Switch, err)
		}
		st.ValuesOverlay = overlay
		if err := precheckJetStreamReservation(t.Context(), st); err == nil || !strings.Contains(err.Error(), s.Switch) {
			t.Errorf("%s on: the refusal does not name the switch: %v", s.Switch, err)
		}

		// Turned off again: the stream on the broker still takes its room. An unreadable broker
		// is judged by the values this run replaces.
		st.ValuesOverlay = nil
		broker(nil, s.Suffix)
		if err := precheckJetStreamReservation(t.Context(), st); err == nil {
			t.Errorf("%s turned off: the stream the broker holds is not counted", s.Switch)
		}
		broker(unreadable)
		if err := precheckJetStreamReservation(t.Context(), st); err != nil {
			t.Errorf("%s never on, broker unreadable: %v", s.Switch, err)
		}
		st.ValuesOverlayRecorded = overlay
		if err := precheckJetStreamReservation(t.Context(), st); err == nil {
			t.Errorf("%s recorded on, broker unreadable: the stream is not counted", s.Switch)
		}
		st.ValuesOverlayRecorded, st.deployedReleaseValues = nil, overlay
		if err := precheckJetStreamReservation(t.Context(), st); err == nil {
			t.Errorf("%s on in the deployed release, broker unreadable: the stream is not counted", s.Switch)
		}
	}
	if seen == 0 {
		t.Fatal("no optional stream is declared")
	}
}
