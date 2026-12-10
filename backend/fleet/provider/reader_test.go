// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"testing"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// scriptedReader answers each enrollment Get from a script, one entry per call, and calls
// onList when the Instances are listed.
type scriptedReader struct {
	gets    []struct{ uid, rv string }
	calls   int
	lists   int
	listErr error
}

func (r *scriptedReader) Get(_ context.Context, _ client.ObjectKey, obj client.Object, _ ...client.GetOption) error {
	if r.calls >= len(r.gets) {
		return errors.New("unscripted read")
	}
	next := r.gets[r.calls]
	r.calls++
	e := obj.(*dcv1beta1.ExecutorEnrollment)
	e.UID, e.ResourceVersion = types.UID(next.uid), next.rv
	return nil
}

func (r *scriptedReader) List(_ context.Context, list client.ObjectList, _ ...client.ListOption) error {
	r.lists++
	if r.listErr != nil {
		return r.listErr
	}
	list.(*dcv1beta1.InstanceList).Items = []dcv1beta1.Instance{{}}
	return nil
}

func steps(pairs ...string) []struct{ uid, rv string } {
	out := make([]struct{ uid, rv string }, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, struct{ uid, rv string }{pairs[i], pairs[i+1]})
	}
	return out
}

func TestReadClusterBindsInstancesOnlyToAnUnmovedEnrollment(t *testing.T) {
	for _, tc := range []struct {
		name      string
		gets      []struct{ uid, rv string }
		wantUID   string
		instances bool
	}{
		{"steady", steps("a", "1", "a", "1"), "a", true},
		{"replaced during the list, then steady", steps("a", "1", "b", "1", "b", "1", "b", "1"), "b", true},
		{"updated during the list, then steady", steps("a", "1", "a", "2", "a", "2", "a", "2"), "a", true},
		{"keeps moving", steps("a", "1", "b", "2", "b", "2", "c", "3"), "c", false},
		{"updated on every read", steps("a", "1", "a", "2", "a", "3", "a", "4"), "a", false},
		{"no resourceVersion", steps("a", "", "a", "", "a", "", "a", ""), "a", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader := &scriptedReader{gets: tc.gets}
			enrollment, instances := ReadCluster(t.Context(), reader)
			if enrollment == nil || string(enrollment.UID) != tc.wantUID || (instances != nil) != tc.instances {
				t.Fatalf("ReadCluster = %v, %v; want enrollment %s, instances %v", enrollment, instances, tc.wantUID, tc.instances)
			}
		})
	}
	reader := &scriptedReader{gets: steps("a", "1"), listErr: errors.New("forbidden")}
	if enrollment, instances := ReadCluster(t.Context(), reader); enrollment == nil || instances != nil {
		t.Fatalf("a failed list = %v, %v; want the enrollment alone", enrollment, instances)
	}
	if enrollment, instances := ReadCluster(t.Context(), &scriptedReader{}); enrollment != nil || instances != nil {
		t.Fatal("an unreadable enrollment returned an observation")
	}
}
