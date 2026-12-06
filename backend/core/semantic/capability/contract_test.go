// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package capability

import (
	"slices"
	"testing"
)

func TestLightingVocabularyV1(t *testing.T) {
	for _, tc := range []struct {
		iri  string
		role Role
		want Definition
	}{
		{"https://devicechain.io/vocab/lighting#dimLevel", "setpoint", Definition{"CONFIGURATION_KEY", "DOUBLE", "%"}},
		{"https://devicechain.io/vocab/lighting#dimLevel", "measure", Definition{"METRIC", "DOUBLE", "%"}},
		{"https://devicechain.io/vocab/lighting#illuminance", "measure", Definition{"METRIC", "DOUBLE", "lx"}},
		{"https://devicechain.io/vocab/lighting#illuminance", "setpoint", Definition{}},
		{"https://devicechain.io/vocab/lighting#dimLevel", "action", Definition{}},
		{"lighting:dimLevel", "setpoint", Definition{}},
		{"https://devicechain.io/vocab/lighting#other", "measure", Definition{}},
	} {
		got, ok := BuiltinV1(tc.iri, tc.role)
		if got != tc.want || ok != (tc.want != (Definition{})) {
			t.Errorf("%s %s = %+v, %t, want %+v", tc.iri, tc.role, got, ok, tc.want)
		}
	}
	if LightingPackID != "devicechain-lighting" || LightingPackVersion != "1" || LightingPrefix != "lighting" {
		t.Fatal("lighting provenance moved")
	}
}

func TestRefusalCodesV1(t *testing.T) {
	for _, tc := range []struct {
		code Refusal
		want string
	}{
		{InvalidSelector, "INVALID_SELECTOR"},
		{AreaNotFound, "AREA_NOT_FOUND"},
		{VocabularyUnavailable, "VOCABULARY_UNAVAILABLE"},
		{ClosureStale, "CLOSURE_STALE"},
		{ProfileBindingInvalid, "PROFILE_BINDING_INVALID"},
		{TargetTooLarge, "TARGET_TOO_LARGE"},
		{TargetCostExceeded, "TARGET_COST_EXCEEDED"},
		{TargetBusy, "TARGET_BUSY"},
		{TargetTimeout, "TARGET_TIMEOUT"},
		{DependencyUnavailable, "DEPENDENCY_UNAVAILABLE"},
		{SnapshotConflict, "CONFLICT"},
		{SnapshotExpired, "SNAPSHOT_EXPIRED"},
		{QuotaExceeded, "QUOTA_EXCEEDED"},
	} {
		if got := tc.code.Error(); got != tc.want {
			t.Errorf("refusal = %q, want %q", got, tc.want)
		}
	}
}

func TestEvidenceV1Vectors(t *testing.T) {
	area := Descriptor{AreaID: 42, AreaToken: "district-4", TopologyGeneration: 5}
	target := area
	target.FacetCEL = `attr["coastal"] == true`
	target.Capability = &Selection{
		IRI: "https://devicechain.io/vocab/lighting#dimLevel", Role: "setpoint",
		PackID: "devicechain-lighting", PackVersion: "1",
	}
	rows := []Member{
		{Incarnation: 2, Token: "lamp-a", ProfileVersionID: 31, Binding: &Binding{Key: "dimPercent", ValueType: "DOUBLE", Unit: "%", PackID: "devicechain-lighting", PackVersion: "1"}},
		{Incarnation: 10, Token: "lamp-b", ProfileVersionID: 32, Binding: &Binding{Key: "outputLevel", ValueType: "DOUBLE", Unit: "%", PackID: "devicechain-lighting", PackVersion: "1"}},
	}
	const prefix = `{"format":"devicechain.semantic-target/v1","selectorVersion":1,"resolverVersion":1,"target":{"areaId":42,"areaToken":"district-4","topologyGeneration":5,`
	const semantic = prefix + `"facetCel":"attr[\"coastal\"] == true","capability":{"iri":"https://devicechain.io/vocab/lighting#dimLevel","role":"setpoint","packId":"devicechain-lighting","packVersion":"1"}},`
	for _, tc := range []struct {
		name       string
		in         Descriptor
		rows       []Member
		want       string
		wantDigest string
	}{
		{"area only", area, []Member{{Incarnation: 2, Token: "lamp-a"}}, prefix + `"facetCel":"","capability":null},"count":1,"members":[{"incarnation":2,"token":"lamp-a","profileVersionId":0,"binding":null}]}`, "sha256:e9928d5c3f0e3e5541ea5db6f0591cf5a40fba4dcb20233192998421374ea8c9"},
		{"empty capability cohort", target, nil, semantic + `"count":0,"members":[]}`, "sha256:5c0c12dd1fd4f3fbf1253f6c684e24570afa06aea5fc84fd13f699e578e68cb0"},
		{"heterogeneous setpoints", target, rows, semantic + `"count":2,"members":[{"incarnation":2,"token":"lamp-a","profileVersionId":31,"binding":{"key":"dimPercent","valueType":"DOUBLE","unit":"%","packId":"devicechain-lighting","packVersion":"1"}},{"incarnation":10,"token":"lamp-b","profileVersionId":32,"binding":{"key":"outputLevel","valueType":"DOUBLE","unit":"%","packId":"devicechain-lighting","packVersion":"1"}}]}`, "sha256:4ecb252ae99f4f8b899d1aed88efc9c3a3cfd7d44ec7ed2310ef4d336da14a62"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := CanonicalEvidenceV1(tc.in, tc.rows)
			if err != nil || string(got) != tc.want {
				t.Fatalf("canonical evidence = %s, %v, want %s", got, err, tc.want)
			}
			if got, err := EvidenceDigestV1(tc.in, tc.rows); err != nil || got != tc.wantDigest {
				t.Fatalf("digest = %s, %v, want %s", got, err, tc.wantDigest)
			}
		})
	}
	t.Run("changed binding or identity", func(t *testing.T) {
		before, err := EvidenceDigestV1(target, rows)
		if err != nil {
			t.Fatal(err)
		}
		changed := slices.Clone(rows)
		binding := *changed[1].Binding
		binding.Key = "newLevel"
		changed[1].Binding = &binding
		recreated := target
		recreated.AreaID++
		for _, tc := range []struct {
			target Descriptor
			rows   []Member
		}{{target, changed}, {recreated, rows}, {target, []Member{{Incarnation: 3, Token: rows[0].Token, ProfileVersionID: rows[0].ProfileVersionID, Binding: rows[0].Binding}, rows[1]}}} {
			if got, err := EvidenceDigestV1(tc.target, tc.rows); err != nil || got == before {
				t.Fatalf("digest did not follow a binding or incarnation change: %q, %v", got, err)
			}
		}
	})
	t.Run("malformed evidence", func(t *testing.T) {
		for _, tc := range []struct {
			target Descriptor
			rows   []Member
		}{
			{area, []Member{{Incarnation: 10, Token: "lamp-b"}, {Incarnation: 2, Token: "lamp-a"}}},
			{area, []Member{{Incarnation: 2, Token: "lamp-a"}, {Incarnation: 2, Token: "lamp-a"}}},
			{area, rows[:1]},
			{target, []Member{{Incarnation: 2, Token: "lamp-a"}}},
		} {
			if got, err := CanonicalEvidenceV1(tc.target, tc.rows); err == nil {
				t.Errorf("malformed evidence encoded: %s", got)
			}
		}
	})
}
