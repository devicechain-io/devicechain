// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	dcv1 "github.com/devicechain-io/dc-k8s/api/v1"
	api "github.com/devicechain-io/dc-k8s/api/v1beta1"

	"github.com/devicechain-io/dc-fleet/opjournal"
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
		// unfinished: the last run failed after it had started
		unfinished bool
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
		{"disable again what an interrupted run left behind", func(i *input) {
			i.change = disable
			i.record.Spec.ExtraFunctionalAreas = nil
			i.record.Status.Areas = []dcv1.AreaStatus{{Name: "automation", Present: new(true), Enabled: new(false)}}
			i.facts.enrollment.Spec.ApprovedReleases[0].Release = "v1.14.0"
		}, ""},
		{"disable an area that is off", func(i *input) {
			i.change = disable
			i.record.Spec.ExtraFunctionalAreas = nil
			i.record.Status.Areas = []dcv1.AreaStatus{{Name: "automation", Present: new(false), Enabled: new(false)}}
			i.facts.enrollment.Spec.ApprovedReleases[0].Release = "v1.14.0"
		}, "AreaNotAvailable"},
		{"enable again what an interrupted run did not deploy", func(i *input) {
			i.change = enable("mcp")
			i.record.Spec.ExtraFunctionalAreas = []string{"mcp"}
			i.record.Status.Areas = []dcv1.AreaStatus{{Name: "mcp", Present: new(false), Enabled: new(true)}}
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
		{"not ready after a run that failed", func(i *input) { i.record.Status.Conditions, i.unfinished = nil, true }, ""},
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
			in := input{f.target, Management{State: ManagementActive}, clusterFacts{f.enrollment, &now}, false, upgrade, false}
			tc.edit(&in)
			o := &operations{maxAge: time.Minute, now: func() time.Time { return now }}
			got, body := o.check(in.record, in.managed, in.facts, in.active, in.unfinished, in.change)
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

func TestOperationViewSaysOnlyWhatIsKnown(t *testing.T) {
	f := newRequestFixture(t, "Upgrade")
	now := f.op.CreatedAt
	expires := now.Add(time.Hour)
	f.op.ExpiresAt = &expires
	o := &operations{now: func() time.Time { return now }}
	view, err := o.viewOf(f.op, delivery{})
	require.NoError(t, err)
	require.Equal(t, "REQUESTED", view.State)
	require.NotNil(t, view.Approval)
	require.NotEmpty(t, view.Approval.SelfPhrase)
	require.Nil(t, view.Progress)

	now = expires
	view, err = o.viewOf(f.op, delivery{})
	require.NoError(t, err)
	require.Equal(t, "EXPIRED", view.State)
	require.Nil(t, view.Approval, "an expired request cannot be approved")

	f.op.State = opjournal.StateDispatched
	view, err = o.viewOf(f.op, delivery{Phase: "Running", Step: "services", Quarantine: "OperationMissing"})
	require.NoError(t, err)
	require.Equal(t, "DISPATCHED", view.State, "an unknown outcome is neither success nor failure")
	require.Equal(t, "OperationMissing", view.Progress.Attention)
	require.Equal(t, "services", view.Progress.Step)
}

func TestOperationErrors(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{refusal{status: 409, code: "PreflightFailed", problems: []Problem{{Code: "RunnerOffline"}}}, 409, "PreflightFailed"},
		{refusal{status: 403, code: "StepUpRequired"}, 403, "StepUpRequired"},
		{opjournal.ErrNotFound, 404, CodeNotFound},
		{ErrNotFound, 404, CodeNotFound},
		{opjournal.ErrStale, 409, "OperationMoved"},
		{opjournal.ErrActiveOperation, 409, "OperationActive"},
		{opjournal.ErrRequestReused, 409, "RequestReused"},
		{opjournal.ErrInvalid, 400, "InvalidRequest"},
		{errors.New("db"), 503, "InventoryUnavailable"},
	} {
		w := httptest.NewRecorder()
		operationError(w, tc.err)
		require.Equal(t, tc.status, w.Code, tc.code)
		var body struct {
			Code     string
			Problems []Problem
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		require.Equal(t, tc.code, body.Code)
		require.Equal(t, tc.code == "PreflightFailed", len(body.Problems) == 1)
	}
}

// Bodies are refused before anything is read: these operations have no journal to reach.
func TestOperationBodies(t *testing.T) {
	h := &handler{store: &contractStore{}, ops: &operations{}, verify: func(ctx context.Context, token string) (Actor, error) {
		actor, err := previewActor(ctx, token)
		actor.console = true
		return actor, err
	}}
	mux := http.NewServeMux()
	h.registerRoutes(mux.HandleFunc)
	for path, bodies := range map[string][]string{
		"/instances/instance-1/operations": {"", "{}", `{"requestId":"short","action":"Upgrade"}`,
			`{"requestId":"request-one","action":"Upgrade","binding":{}}`, `{"requestId":"request-one","action":"Upgrade"} {}`},
		"/instances/instance-1/operations/op-1/approvals": {"", `{"digest":"x","subject":"bob"}`},
	} {
		for _, body := range bodies {
			r := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/provider/v1/projects/project-a"+path, strings.NewReader(body))
			r.Header.Set("Authorization", "Bearer test")
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, r)
			require.Equal(t, http.StatusBadRequest, w.Code, body)
		}
	}
}

func TestPreflightBoundsTheAreas(t *testing.T) {
	h := &handler{store: &contractStore{}, ops: &operations{}, verify: previewActor}
	mux := http.NewServeMux()
	h.registerRoutes(mux.HandleFunc)
	previewRequest(t, mux, http.MethodGet, "/instances/instance-1/preflight?action=AreaChange"+strings.Repeat("&enable=mcp", maxEnableAreas+1),
		nil, http.StatusBadRequest)
}

// A request id names one change: a retry matches it whole, except for the release that an area
// change takes from the instance.
func TestARetryAsksForTheSameChange(t *testing.T) {
	mcp := &api.AreaChangeInput{Disable: "mcp"}
	for _, tc := range []struct {
		journalled string
		asked      changeRequest
		same       bool
	}{
		{"Upgrade", changeRequest{Action: "Upgrade", Release: "v1.17.0"}, true},
		{"Upgrade", changeRequest{Action: "Upgrade", Release: "v1.18.0"}, false},
		{"Upgrade", changeRequest{Action: "AreaChange", AreaChange: mcp}, false},
		{"AreaChange", changeRequest{Action: "AreaChange", AreaChange: mcp}, true},
		{"AreaChange", changeRequest{Action: "AreaChange", AreaChange: &api.AreaChangeInput{Disable: "automation"}}, false},
		{"AreaChange", changeRequest{Action: "AreaChange"}, false},
	} {
		same, err := tc.asked.asked(newRequestFixture(t, tc.journalled).op)
		require.NoError(t, err)
		require.Equal(t, tc.same, same, "%+v", tc.asked)
	}
}
