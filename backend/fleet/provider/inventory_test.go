// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	dcv1 "github.com/devicechain-io/dc-k8s/api/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func observedInstance(now time.Time) InventoryRecord {
	return InventoryRecord{
		ID: "instance-1", Project: "project-a", ClusterProject: "project-a",
		Binding: Binding{
			ClusterID: "cluster-1", EnrollmentUID: "enrollment-1",
			InstanceName: "test", InstanceUID: "uid-1",
		},
		CurrentEnrollmentUID: "enrollment-1", EnrollmentVerified: true, Connected: true,
		Generation: 4, ObservedAt: now,
		Spec: dcv1.InstanceSpec{Provider: "local", Profile: "default", ImageVersion: "v1.14.0"},
		Status: dcv1.InstanceStatus{
			ObservedGeneration: 4,
			Conditions: []metav1.Condition{{
				Type: dcv1.ConditionReady, Reason: dcv1.ReasonReady,
				Status: metav1.ConditionTrue, ObservedGeneration: 4,
			}},
		},
	}
}

func TestInventoryRequiresCurrentGeneration(t *testing.T) {
	now := time.Date(2026, 12, 5, 15, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		edit func(*InventoryRecord)
		want metav1.ConditionStatus
	}{
		{"current", func(*InventoryRecord) {}, metav1.ConditionTrue},
		{"old healthy condition", func(r *InventoryRecord) { r.Generation++; r.Status.ObservedGeneration++ }, metav1.ConditionUnknown},
		{"disconnected", func(r *InventoryRecord) { r.Connected = false }, metav1.ConditionUnknown},
		{"unknown reason", func(r *InventoryRecord) { r.Status.Conditions[0].Reason = "FutureReason" }, metav1.ConditionUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := observedInstance(now)
			tc.edit(&r)
			got, err := inventoryFor("project-a", r, now, time.Minute)
			if err != nil || got.Ready != tc.want {
				t.Fatalf("inventory verdict = %q, %v, want %q", got.Ready, err, tc.want)
			}
			if got.Status.Conditions[0].Status != metav1.ConditionTrue {
				t.Fatal("the historical observation must remain available")
			}
		})
	}
}

func TestPlanningRefusesForeignBindingsAndStaleEnrollments(t *testing.T) {
	now := time.Date(2026, 12, 5, 15, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		edit func(*InventoryRecord)
		want error
	}{
		{"verified target", func(*InventoryRecord) {}, nil},
		{"foreign project binding", func(r *InventoryRecord) { r.ClusterProject = "project-b" }, ErrNotFound},
		{"stale enrollment", func(r *InventoryRecord) { r.CurrentEnrollmentUID = "enrollment-2" }, ErrStaleBinding},
	} {
		t.Run(tc.name, func(t *testing.T) {
			record := observedInstance(now)
			tc.edit(&record)
			err := checkAdoption("project-a", record.Binding, record, now, time.Minute)
			if !errors.Is(err, tc.want) {
				t.Fatalf("adoption verdict = %v, want %v", err, tc.want)
			}
		})
	}
}

type oneInstanceStore struct{ record InventoryRecord }

func (s oneInstanceStore) Authorized(_ context.Context, project string, _ Actor, _ string) (bool, error) {
	return project == "project-a", nil
}

func (s oneInstanceStore) List(_ context.Context, _, _, _ string, _ int) ([]InventoryRecord, error) {
	return []InventoryRecord{s.record}, nil
}

func (s oneInstanceStore) Get(_ context.Context, _, _ string) (InventoryRecord, error) {
	return s.record, nil
}

func (s oneInstanceStore) AdoptionTarget(_ context.Context, _, _, _ string) (InventoryRecord, error) {
	return s.record, nil
}

func previewRequest(t *testing.T, h http.Handler, method, path string, body any, status int) []byte {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(method, "/provider/v1/projects/project-a"+path, bytes.NewReader(data))
	r.Header.Set("Authorization", "Bearer test")
	resp := httptest.NewRecorder()
	h.ServeHTTP(resp, r)
	if resp.Code != status {
		t.Fatalf("%s %s = %d, want %d: %s", method, path, resp.Code, status, resp.Body)
	}
	return resp.Body.Bytes()
}

func TestPreviewPlansOldProfilesWithExecutionDisabled(t *testing.T) {
	now := time.Now()
	for _, profile := range []string{"default", "full", "telemetry", "ingest-only"} {
		t.Run(profile, func(t *testing.T) {
			record := observedInstance(now)
			record.Spec.Profile = profile
			record.Spec.ExtraFunctionalAreas = []string{"lwm2m-ingest"}
			h, err := NewHandler(oneInstanceStore{record}, func(context.Context, string) (Actor, error) {
				return Actor{Issuer: "issuer", Subject: "actor"}, nil
			}, BuildCatalog("v1.14.0"), time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			raw := previewRequest(t, h, "POST", "/instance-plans", planRequest{Action: "adopt", Binding: record.Binding}, http.StatusOK)
			var plan adoptionPlan
			if err := json.Unmarshal(raw, &plan); err != nil {
				t.Fatal(err)
			}
			if plan.Digest == "" || plan.Mode != "observeOnly" || plan.ExpectedGeneration != record.Generation ||
				!plan.ExpiresAt.After(now) || !slices.Contains(plan.ResolvedAreas, "lwm2m-ingest") {
				t.Fatalf("incomplete Preview adoption plan: %+v", plan)
			}
			raw = previewRequest(t, h, "GET", "/instances/instance-1/capabilities", nil, http.StatusOK)
			var caps capabilities
			if err := json.Unmarshal(raw, &caps); err != nil {
				t.Fatal(err)
			}
			if caps.ExecutableActions == nil || len(caps.ExecutableActions) != 0 || caps.Reason != "NotExecutableInThisBuild" {
				t.Fatalf("Preview advertised executable capabilities: %+v", caps)
			}
			previewRequest(t, h, "POST", "/instances/instance-1/operations", nil, http.StatusNotImplemented)
		})
	}
}
