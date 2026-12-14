// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package v1alpha1_test

import (
	"reflect"
	"testing"

	api "github.com/devicechain-io/dc-k8s/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/serializer"
)

func TestFleetManagerRoundTrip(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := api.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	codecs := serializer.NewCodecFactory(scheme)
	fleet := api.FleetManager{
		TypeMeta:   metav1.TypeMeta{APIVersion: "core.devicechain.io/v1alpha1", Kind: "FleetManager"},
		ObjectMeta: metav1.ObjectMeta{Name: "cluster", ResourceVersion: "7"},
		Spec:       api.FleetManagerSpec{Namespace: "dc-fleet"},
	}
	list := &api.FleetManagerList{
		TypeMeta: metav1.TypeMeta{APIVersion: "core.devicechain.io/v1alpha1", Kind: "FleetManagerList"},
		ListMeta: metav1.ListMeta{ResourceVersion: "7"},
		Items:    []api.FleetManager{fleet},
	}
	for _, want := range []runtime.Object{&fleet, list} {
		t.Run(want.GetObjectKind().GroupVersionKind().Kind, func(t *testing.T) {
			wire, err := runtime.Encode(codecs.LegacyCodec(api.GroupVersion), want)
			if err != nil {
				t.Fatal(err)
			}
			got, gvk, err := codecs.UniversalDeserializer().Decode(wire, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if *gvk != want.GetObjectKind().GroupVersionKind() || !reflect.DeepEqual(got, want) {
				t.Fatalf("round trip = %s, %#v, want %#v", gvk, got, want)
			}
		})
	}
}
