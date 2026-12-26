// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	api "github.com/devicechain-io/dc-k8s/api/v1beta1"
)

func TestPreflight(t *testing.T) {
	upgrade := changeRequest{Action: "Upgrade", Release: "v1.17.0"}
	disable := changeRequest{Action: "AreaChange", AreaChange: &api.AreaChangeInput{Disable: "automation"}}
	enable := func(area api.AreaName) changeRequest {
		return changeRequest{Action: "AreaChange", AreaChange: &api.AreaChangeInput{Enable: []api.AreaName{area}}}
	}
	type input struct {
		record  InventoryRecord
		managed Management
		facts   clusterFacts
		active  bool
		change  changeRequest
	}
	for _, tc := range []struct {
		name string
		edit func(*input)
		want string // the problem codes, in order
	}{
		{"upgrade", func(*input) {}, ""},
		{"area change", func(i *input) {
			i.change = disable
			i.facts.enrollment.Spec.ApprovedReleases[0].Release = "v1.14.0"
		}, ""},
		{"enable an area", func(i *input) {
			i.change = enable("mcp")
			i.facts.enrollment.Spec.ApprovedReleases[0].Release = "v1.14.0"
		}, ""},
		{"enable an area that is on", func(i *input) {
			i.change = enable("device-management")
			i.facts.enrollment.Spec.ApprovedReleases[0].Release = "v1.14.0"
		}, "AreaNotAvailable"},
		{"disable an area that holds data others use", func(i *input) {
			i.change = changeRequest{Action: "AreaChange", AreaChange: &api.AreaChangeInput{Disable: "device-management"}}
		}, "AreaNotAvailable"},
		{"area change of an unlisted release", func(i *input) { i.change = disable }, "ReleaseNotAllowed"},
		{"both area directions", func(i *input) {
			i.change = changeRequest{Action: "AreaChange", AreaChange: &api.AreaChangeInput{Enable: []api.AreaName{"mcp"}, Disable: "automation"}}
			i.facts.enrollment.Spec.ApprovedReleases[0].Release = "v1.14.0"
		}, "AreaChangeInvalid"},
		{"not managed", func(i *input) { i.managed.State = ManagementApproved }, "NotManaged"},
		{"owner withdrew", func(i *input) { i.facts.enrollment.Spec.ManagedInstances = nil }, "NotManaged"},
		{"not observed", func(i *input) { i.record.ObservedAt = i.record.ObservedAt.Add(-time.Hour) }, "StaleObservation"},
		{"never observed", func(i *input) { i.facts.enrollment = nil }, "StaleObservation"},
		{"not ready", func(i *input) { i.record.Status.Conditions = nil }, "InstanceNotReady"},
		{"delivery never ran", func(i *input) { i.facts.delivered = nil }, "DeliveryOff"},
		{"delivery stopped", func(i *input) { at := i.facts.delivered.Add(-time.Hour); i.facts.delivered = &at }, "DeliveryOff"},
		{"busy", func(i *input) { i.active = true }, "OperationActive"},
		{"no runner", func(i *input) { i.facts.enrollment.Status.Capability.ExecutableActions = nil }, "RunnerOffline"},
		{"downgrade", func(i *input) { i.record.Spec.ImageVersion = "v1.18.0" }, "OlderRelease"},
		{"release the owner does not allow", func(i *input) { i.change.Release = "v1.18.0" }, "ReleaseNotAllowed"},
		{"no release", func(i *input) { i.change.Release = "" }, "InvalidRequest"},
		{"bootstrap", func(i *input) { i.change.Action = "Bootstrap" }, "ActionUnsupported"},
		{"teardown", func(i *input) { i.change.Action = "Teardown" }, "ActionUnsupported"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRequestFixture(t, "Upgrade")
			now := f.target.ObservedAt
			f.enrollment.Status.Capability.ExecutableActions = []api.OperationAction{api.ActionUpgrade, api.ActionAreaChange}
			f.target.Adopted = true
			f.target.Spec.ExtraFunctionalAreas = []string{"automation"}
			in := input{f.target, Management{State: ManagementActive}, clusterFacts{f.enrollment, &now}, false, upgrade}
			tc.edit(&in)
			o := &operations{maxAge: time.Minute, now: func() time.Time { return now }}
			got, body := o.check(in.record, in.managed, in.facts, in.active, in.change)
			var codes []string
			for _, p := range got.Problems {
				codes = append(codes, p.Code)
			}
			require.Equal(t, tc.want, strings.Join(codes, ","))
			require.Equal(t, tc.want == "", got.Ready)
			if got.Ready {
				decoded, err := decodeRequesterBody(body)
				require.NoError(t, err)
				require.Equal(t, in.record.Binding, decoded.Binding, "the binding comes from the inventory")
			}
		})
	}
}

func TestPreflightBoundsTheAreas(t *testing.T) {
	h := &handler{store: &contractStore{}, ops: &operations{}, verify: previewActor}
	mux := http.NewServeMux()
	h.registerRoutes(mux.HandleFunc)
	previewRequest(t, mux, http.MethodGet, "/instances/instance-1/preflight?action=AreaChange"+strings.Repeat("&enable=mcp", maxEnableAreas+1),
		nil, http.StatusBadRequest)
}
