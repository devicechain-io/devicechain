// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func liveAveragesOverlay(on bool) map[string]interface{} {
	return map[string]interface{}{"liveAveragesPreview": map[string]interface{}{"enabled": on}}
}

func TestLiveAveragesNeedEveryPodAtV22(t *testing.T) {
	const old, now = "v2.1.3", "v2.2.0"
	for name, tc := range map[string]struct {
		on      bool
		pods    []string
		refusal string
	}{
		"every pod new":            {true, []string{now, now}, ""},
		"a later release":          {true, []string{"v2.3.1", now}, ""},
		"one old pod":              {true, []string{now, old}, "one still runs v2.1.3"},
		"one old pod, off":         {false, []string{now, old}, ""},
		"one old beside a local":   {true, []string{"dev", old}, "one still runs v2.1.3"},
		"only local builds":        {true, []string{"dev", "dev"}, ""},
		"nothing running to judge": {true, nil, "could not be read"},
	} {
		t.Run(name, func(t *testing.T) {
			typed := fake.NewSimpleClientset()
			for i, tag := range tc.pods {
				area := []string{"device-management", "event-management"}[i]
				if err := typed.Tracker().Add(skipAreaPod(area, area, "ghcr.io/devicechain-io/"+area+":"+tag, corev1.PodRunning)); err != nil {
					t.Fatal(err)
				}
			}
			// The declaration already names the new release, as it does after a rollout that stopped.
			st := &State{Instance: "i", FromImageVersion: now, ImageVersion: now, ValuesOverlay: liveAveragesOverlay(tc.on)}
			err := precheckLiveAverages(t.Context(), typed, st)
			if tc.refusal == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.refusal) || !strings.Contains(err.Error(), "Nothing has been changed") {
				t.Fatalf("got %v, want a refusal saying %q", err, tc.refusal)
			}
			for _, a := range typed.Actions() {
				if a.GetVerb() != "list" {
					t.Errorf("the check did more than read: %v", a)
				}
			}
		})
	}
}

// Upgrade needs a cluster, so the place of the call is pinned: before the declaration is written.
func TestLiveAveragesAreCheckedBeforeTheDeclarationIsWritten(t *testing.T) {
	raw, err := os.ReadFile("upgrade.go")
	if err != nil {
		t.Fatal(err)
	}
	check := strings.Index(string(raw), "precheckLiveAverages(ctx, typed, st)")
	write := strings.Index(string(raw), "recordUpgradedVersion(ctx, dyn, opts.Instance, st)")
	if check < 0 || write < 0 || check > write {
		t.Fatalf("precheckLiveAverages at %d, recordUpgradedVersion at %d", check, write)
	}
}

func TestLiveAveragesValueReachesDeviceManagementAlone(t *testing.T) {
	const key = "DC_LIVE_AVERAGES_PREVIEW"
	st := automationChartState(t, "full")
	reached := func() (names []string) {
		for _, d := range renderChartDocs(t, shippedChart(t), authoringValues(st)) {
			if d["kind"] != "Deployment" {
				continue
			}
			if value, set := containerEnv(d)[key]; set {
				names = append(names, d["metadata"].(map[string]interface{})["name"].(string)+"="+fmt.Sprint(value))
			}
		}
		return names
	}
	if got := reached(); len(got) != 0 {
		t.Fatalf("on by default: %v", got)
	}
	st.ValuesOverlay = liveAveragesOverlay(true)
	if got := reached(); len(got) != 1 || got[0] != "device-management=true" {
		t.Fatalf("switched on, it reached %v", got)
	}
	st.ValuesOverlay = map[string]interface{}{"functionalAreas": map[string]interface{}{"device-management": map[string]interface{}{
		"extraEnv": []interface{}{map[string]interface{}{"name": key, "value": "true"}}}}}
	if _, err := memoizedClientSideRender(t.Context(), shippedChart(t), authoringValues(st)); err == nil ||
		!strings.Contains(err.Error(), "Use liveAveragesPreview.enabled") {
		t.Fatalf("extraEnv may set the switch behind dcctl's back: %v", err)
	}
	for value, ok := range map[string]bool{"true": true, "false": true, "'yes'": false} {
		_, err := LoadValuesOverlay([]string{writeOverlayFile(t, "averages.yaml", "liveAveragesPreview:\n  enabled: "+value+"\n")})
		if (err == nil) != ok {
			t.Errorf("enabled=%s: %v", value, err)
		}
	}
}

// The stream reserves its room only while the switch is on: a broker that is exactly full takes
// the release with it off, and is refused, before anything is written, with it on.
func TestLiveAveragesNeedRoomOnTheBroker(t *testing.T) {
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
	full := jetStreamReservation(&doc.Infrastructure.Nats)
	check := func(on bool, room int64) error {
		st.ValuesOverlay, st.LiveMaxFileStore = liveAveragesOverlay(on), strconv.FormatInt(room, 10)
		return precheckJetStreamReservation(t.Context(), st)
	}
	if err := check(false, full); err != nil {
		t.Fatalf("off, it reserved something: %v", err)
	}
	if err := check(true, full+liveAveragesStreamCap-1); err == nil || !strings.Contains(err.Error(), liveAveragesValue+" is on") {
		t.Fatalf("on, with too little room: %v", err)
	}
	if err := check(true, full+liveAveragesStreamCap); err != nil {
		t.Fatalf("on, with exactly enough room: %v", err)
	}
}
