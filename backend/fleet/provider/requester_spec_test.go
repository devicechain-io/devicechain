// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	api "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dc-microservice/ledger"

	"github.com/devicechain-io/dc-fleet/opjournal"
	"github.com/devicechain-io/dc-fleet/settings"
	"github.com/devicechain-io/dc-fleet/stepapproval"
)

const bootstrapRequest = `{
	"version":1,"protocolVersion":2,"action":"Bootstrap","release":"v1.17.0",
	"binding":{"clusterId":"cluster-1","enrollmentUid":"enrollment-1","instanceName":"test","instanceUid":""},
	"bootstrap":{"profile":"default","size":"base","extraAreas":["mcp"]}
}`

const upgradeRequest = `{
	"version":1,"protocolVersion":2,"action":"Upgrade","release":"v1.17.0","imageVersion":"v1.17.0",
	"binding":{"clusterId":"cluster-1","enrollmentUid":"enrollment-1","instanceName":"test","instanceUid":"uid-1"}
}`

type requestFixture struct {
	op         opjournal.Operation
	target     InventoryRecord
	enrollment *api.ExecutorEnrollment
	instance   *api.Instance
}

func newRequestFixture(t *testing.T, action string) *requestFixture {
	t.Helper()
	target := observedInstance(time.Now().UTC())
	instance := &api.Instance{ObjectMeta: metav1.ObjectMeta{Name: "test", UID: "uid-1"}}
	raw := json.RawMessage(strings.Replace(upgradeRequest, "Upgrade", action, 1))
	if action == "AreaChange" {
		raw = json.RawMessage(strings.Replace(string(raw), `"version"`, `"areaChange":{"disable":"mcp"},"version"`, 1))
	}
	if action == "Bootstrap" {
		instance = nil
		target.PendingLaunch = true
		target.Binding.InstanceUID = ""
		raw = json.RawMessage(bootstrapRequest)
	}
	digest, err := ledger.Digest(raw)
	require.NoError(t, err)
	sum := "sha256:" + strings.Repeat("a", 64)
	release := api.ApprovedRelease{Release: "v1.17.0", ChartDigest: sum}
	areas, err := functionalarea.ResolveProfileAreas("full", nil)
	require.NoError(t, err)
	for _, area := range areas {
		release.Images = append(release.Images, api.ApprovedImage{Name: area, Digest: sum})
	}
	return &requestFixture{
		op: opjournal.Operation{
			ID: "op-1", Project: target.Project, Cluster: target.Binding.ClusterID, Instance: target.ID,
			Action: action, Request: raw, RequestDigest: digest, Requester: opjournal.Actor{Subject: "ada"},
			CreatedAt: target.ObservedAt, State: opjournal.StateRequested,
		},
		target: target, instance: instance,
		enrollment: &api.ExecutorEnrollment{
			ObjectMeta: metav1.ObjectMeta{Name: "cluster", UID: "enrollment-1", Generation: 1},
			Spec: api.ExecutorEnrollmentSpec{
				ProtocolVersion: 2, ExecutorImage: "executor", ApprovedReleases: []api.ApprovedRelease{release},
				ManagedInstances: []api.ManagedInstance{{Name: "test", InstanceUID: "uid-1", ApprovalID: "instance-approval"}},
			},
			Status: api.ExecutorEnrollmentStatus{
				ObservedGeneration: 1, ObservedImage: "executor", ObservedImageID: "image-id",
				Capability: &api.ExecutorCapability{ProtocolVersion: 2},
				Conditions: []metav1.Condition{{
					Type: api.ExecutorConditionReady, Status: metav1.ConditionTrue,
					Reason: api.ExecutorReasonEnrolled, ObservedGeneration: 1,
				}},
			},
		},
	}
}

func (f *requestFixture) build(t *testing.T) (requesterSpec, error) {
	t.Helper()
	before, target := f.enrollment.DeepCopy(), f.instance.DeepCopy()
	got, err := buildRequesterSpec(f.op, f.target, f.enrollment, f.instance)
	// The builder takes only snapshots, no Kubernetes writer. Refusal must also leave
	// both snapshots unchanged and return nothing a caller could submit or approve.
	require.Equal(t, before, f.enrollment)
	require.Equal(t, target, f.instance)
	if err != nil {
		require.Equal(t, requesterSpec{}, got)
	}
	return got, err
}

func TestRequesterActions(t *testing.T) {
	for _, tc := range []struct {
		action string
		want   api.OperationAction
		err    error
	}{
		{"Bootstrap", api.ActionBootstrap, nil},
		{"Upgrade", api.ActionUpgrade, nil},
		{"AreaChange", api.ActionAreaChange, nil},
		{"Restore", "", errUnsupportedAction},
		{"Teardown", "", errTeardownDisabled},
		{"Install", "", errClusterAction},
		{"UpgradeLater", "", errInvalidRequest},
		{"", "", errInvalidRequest},
	} {
		t.Run(tc.action, func(t *testing.T) {
			action, err := requesterAction(stepapproval.Action(tc.action))
			require.Equal(t, tc.want, action)
			require.ErrorIs(t, err, tc.err)
			f := newRequestFixture(t, tc.action)
			got, err := f.build(t)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				return
			}
			require.NoError(t, err)
			want := api.InstanceOperationSpec{
				Action: tc.want, EnrollmentUID: "enrollment-1", Instance: "test",
				ProtocolVersion: 2, Release: "v1.17.0",
			}
			if tc.want == api.ActionBootstrap {
				want.Bootstrap = &api.BootstrapInput{Profile: "default", Size: "base", ExtraAreas: []api.AreaName{"mcp"}}
				want.BootstrapDigest = want.Bootstrap.Digest()
			} else {
				want.InstanceUID, want.ImageVersion = "uid-1", "v1.17.0"
			}
			if tc.want == api.ActionAreaChange {
				want.AreaChange = &api.AreaChangeInput{Disable: "mcp"}
			}
			require.Equal(t, want, got.Spec)
			canonical, err := ledger.Canonical(f.op.Request)
			require.NoError(t, err)
			require.Equal(t, json.RawMessage(canonical), got.Request)
			terms, err := stepapproval.Terms(got.Step, settings.Resolve(nil, nil))
			require.NoError(t, err)
			require.Equal(t, f.op.RequestDigest, terms.Subject.Digest)
			require.Equal(t, f.op.ID, terms.Token)
			require.Equal(t, f.op.Instance, terms.Scope.Target.Ref)
			require.Equal(t, []string{"instance." + tc.action}, terms.Bounds.Kinds)
		})
	}
}

func TestRequesterReviewedBootstrap(t *testing.T) {
	f := newRequestFixture(t, "Bootstrap")
	block := &api.BootstrapInput{Profile: "default", Size: "compact"}
	body := requesterBody{
		Version: 1, ProtocolVersion: 2, Action: f.op.Action, Binding: f.target.Binding,
		Release: "v1.17.0", Bootstrap: block, BootstrapDigest: block.Digest(),
	}
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	f.op.Request, f.op.RequestDigest, err = opjournal.CanonicalRequest(raw)
	require.NoError(t, err)
	got, err := f.build(t)
	require.NoError(t, err)
	require.Equal(t, block, got.Spec.Bootstrap)
	require.Equal(t, body.BootstrapDigest, got.Spec.BootstrapDigest)
	require.Equal(t, f.op.Request, got.Request)
}

func TestRequesterRejectsBodyBeforeApproval(t *testing.T) {
	for _, tc := range []struct {
		name, action, old, replacement string
	}{
		{"unknown field", "Upgrade", `"version"`, `"extra":true,"version"`},
		{"unknown binding field", "Upgrade", `"clusterId"`, `"other":1,"clusterId"`},
		{"unknown bootstrap field", "Bootstrap", `"size"`, `"other":1,"size"`},
		{"case alias", "Upgrade", `"release"`, `"Release"`},
		{"duplicate key", "Upgrade", `"version"`, `"version":1,"version"`},
		{"trailing JSON", "Upgrade", "}\n}", "}\n}{}"},
		{"missing version", "Upgrade", `"version":1,`, ""},
		{"future version", "Upgrade", `"version":1`, `"version":2`},
		{"old protocol", "Upgrade", `"protocolVersion":2`, `"protocolVersion":1`},
		{"action disagreement", "Upgrade", "Upgrade", "AreaChange"},
		{"missing binding", "Upgrade", `"binding":{"clusterId":"cluster-1","enrollmentUid":"enrollment-1","instanceName":"test","instanceUid":"uid-1"}`, `"binding":{}`},
		{"changed cluster", "Upgrade", "cluster-1", "cluster-2"},
		{"stale enrollment", "Upgrade", "enrollment-1", "enrollment-2"},
		{"stale instance", "Upgrade", "uid-1", "uid-2"},
		{"missing release", "Upgrade", `"release":"v1.17.0",`, ""},
		{"image mismatch", "Upgrade", `"imageVersion":"v1.17.0"`, `"imageVersion":"v1.17.1"`},
		{"null bootstrap", "Upgrade", `"version"`, `"bootstrap":null,"version"`},
		{"upgrade with bootstrap", "Upgrade", `"version"`, `"bootstrap":{"profile":"default","size":"base"},"version"`},
		{"upgrade with digest", "Upgrade", `"version"`, `"bootstrapDigest":"wrong","version"`},
		{"missing block", "Bootstrap", ",\n\t" + `"bootstrap":{"profile":"default","size":"base","extraAreas":["mcp"]}`, ""},
		{"null extras", "Bootstrap", `"extraAreas":["mcp"]`, `"extraAreas":null`},
		{"missing profile", "Bootstrap", `"profile":"default",`, ""},
		{"missing size", "Bootstrap", `"size":"base",`, ""},
		{"unknown size", "Bootstrap", `"base"`, `"huge"`},
		{"unknown area", "Bootstrap", `"mcp"`, `"unknown"`},
		{"duplicate area", "Bootstrap", `"mcp"`, `"mcp","mcp"`},
		{"missing dependency", "Bootstrap", `"default","size":"base","extraAreas":["mcp"]`, `"telemetry","size":"base","extraAreas":["outbound-connectors"]`},
		{"wrong bootstrap digest", "Bootstrap", `"version"`, `"bootstrapDigest":"sha256:` + strings.Repeat("0", 64) + `","version"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRequestFixture(t, tc.action)
			require.Contains(t, string(f.op.Request), tc.old)
			f.op.Request = json.RawMessage(strings.Replace(string(f.op.Request), tc.old, tc.replacement, 1))
			if json.Valid(f.op.Request) {
				digest, err := ledger.Digest(f.op.Request)
				require.NoError(t, err)
				f.op.RequestDigest = digest
			}
			_, err := f.build(t)
			require.Error(t, err)
		})
	}
}

func TestRequesterRejectsUnverifiedInputs(t *testing.T) {
	for _, tc := range []struct {
		name, action string
		edit         func(*requestFixture)
	}{
		{"digest mismatch", "Upgrade", func(f *requestFixture) { f.op.RequestDigest = "sha256:" + strings.Repeat("0", 64) }},
		{"missing journal id", "Upgrade", func(f *requestFixture) { f.op.ID = "" }},
		{"foreign project", "Upgrade", func(f *requestFixture) { f.op.Project = "another" }},
		{"wrong cluster", "Upgrade", func(f *requestFixture) { f.op.Cluster = "another" }},
		{"wrong record", "Upgrade", func(f *requestFixture) { f.op.Instance = "another" }},
		{"disconnected", "Upgrade", func(f *requestFixture) { f.target.Connected = false }},
		{"deleting", "Upgrade", func(f *requestFixture) { f.target.Deleting = true }},
		{"not pending", "Bootstrap", func(f *requestFixture) { f.target.PendingLaunch = false }},
		{"unverified registration", "Bootstrap", func(f *requestFixture) { f.target.EnrollmentVerified = false }},
		{"replaced registration", "Upgrade", func(f *requestFixture) { f.target.CurrentEnrollmentUID = "new" }},
		{"unavailable", "Upgrade", func(f *requestFixture) { f.enrollment = nil }},
		{"replaced enrollment", "Bootstrap", func(f *requestFixture) { f.enrollment.UID = "new" }},
		{"unverified enrollment", "Upgrade", func(f *requestFixture) { f.enrollment.Status.Conditions = nil }},
		{"old executor", "Upgrade", func(f *requestFixture) { f.enrollment.Status.Capability.ProtocolVersion = 1 }},
		{"old enrollment", "Bootstrap", func(f *requestFixture) { f.enrollment.Spec.ProtocolVersion = 1 }},
		{"bootstrap exists", "Bootstrap", func(f *requestFixture) { f.instance = &api.Instance{} }},
		{"upgrade absent", "Upgrade", func(f *requestFixture) { f.instance = nil }},
		{"replaced instance", "Upgrade", func(f *requestFixture) { f.instance.UID = "new" }},
		{"wrong name", "Upgrade", func(f *requestFixture) { f.instance.Name = "other" }},
		{"bootstrap unapproved", "Bootstrap", func(f *requestFixture) { f.enrollment.Spec.ApprovedReleases = nil }},
		{"upgrade unapproved", "Upgrade", func(f *requestFixture) { f.enrollment.Spec.ApprovedReleases = nil }},
		{"invalid approval", "Upgrade", func(f *requestFixture) { f.enrollment.Spec.ApprovedReleases[0].ChartDigest = "" }},
		{"missing area image", "Bootstrap", func(f *requestFixture) {
			f.enrollment.Spec.ApprovedReleases[0].Images = f.enrollment.Spec.ApprovedReleases[0].Images[:1]
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRequestFixture(t, tc.action)
			tc.edit(f)
			_, err := f.build(t)
			require.Error(t, err)
		})
	}
}

// The journal stores canonical bytes, which collapse a repeated key, so a repeat must be refused
// before canonicalizing: approval would otherwise show a request the sender did not write.
func TestRequesterRepeatedKeyIsRefusedByTheJournal(t *testing.T) {
	f := newRequestFixture(t, "Upgrade")
	raw := json.RawMessage(strings.Replace(string(f.op.Request), `"version"`, `"version":1,"version"`, 1))
	_, _, err := opjournal.CanonicalRequest(raw)
	require.ErrorIs(t, err, opjournal.ErrInvalid)
}

func TestRequestFieldsRejectsTrailingData(t *testing.T) {
	var v int
	require.NoError(t, requestFields(json.RawMessage(`{"a":1}`), map[string]any{"a": &v}))
	for _, raw := range []string{`{"a":1}{}`, `{"a":1} 2`, `{"a":1}x`} {
		err := requestFields(json.RawMessage(raw), map[string]any{"a": new(int)})
		require.Error(t, err, raw)
	}
}
