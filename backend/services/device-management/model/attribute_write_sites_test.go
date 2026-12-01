// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"
	"testing"
)

// Every attribute/generation write entrance, including generic destructive paths.
// The frozen dedupe migration predates the protocol and is a named exception.
//
// Origin is what each entrance records on a device SHARED head (ADR-088 C1), each row pinned by a
// test in attribute_origin_test.go; an exception records nothing and says why that is correct.
var attributeWriteSites = []struct {
	Name, Function, Origin, Exception string
}{
	{"setEntityAttribute", "Api.SetEntityAttribute", "FromClaims(caller) / WriterFor(caller)", ""},
	{"deleteEntityAttribute", "Api.DeleteEntityAttribute", "FromClaims(caller) / WriterFor(caller); the unset is stamped", ""},
	{"restore", "Api.RestoreDeviceConfiguration", "FromClaims(caller) / WriterFor(caller); a SkipUnchanged no-op keeps the head", ""},
	{"copy", "Api.CopyDeviceConfiguration", "FromClaims(caller) / WriterFor(caller)", ""},
	{"facet import", "Api.ImportFacetValues", "FromClaims(caller) / WriterFor(caller)", ""},
	{"fleet line", "Api.PostFleetLine", "the contract's approval kind (HUMAN_DIRECT is MANUAL, else OPTIMIZATION) / fleetop:<operation>", ""},
	{"repair", "Api.repairAttribute", "", "locks and recomputes the historic dedupe result; writes no attribute value and bumps no head, so the stamp of the value that stands is unchanged"},
	{"device delete", "Api.DeleteDevice", "", "hard cascade under the device lock; the head goes with the device"},
	{"tenant purge", "purge.Relational.Erase", "", "destructive marker without per-device locks; the heads go with the tenant"},
	{"orphan sweep", "Api.SweepDeviceAttributeOrphans", "", "the device no longer exists"},
	{"dedupe migration", "schema.NewEntityAttributeUniqueKeySchema", "", "historic 20261201090000; runs before protocol activation"},
}

func checkAttributeWriteSiteCoverage(exercised map[string]bool) error {
	for _, site := range attributeWriteSites {
		if !exercised[site.Name] {
			return fmt.Errorf("attribute write site %q (%s) was not exercised", site.Name, site.Function)
		}
	}
	return nil
}

func TestAttributeWriteSiteCompleteness(t *testing.T) {
	covered := map[string]bool{}
	for _, site := range attributeWriteSites {
		covered[site.Name] = true
	}
	if err := checkAttributeWriteSiteCoverage(covered); err != nil {
		t.Fatal(err)
	}
	delete(covered, "tenant purge")
	if err := checkAttributeWriteSiteCoverage(covered); err == nil {
		t.Fatal("missing purge entrance escaped the completeness check")
	}
}

// TestEveryAttributeWriteSiteStatesItsOrigin: an entrance either records an origin or says why it
// does not, never neither and never both.
func TestEveryAttributeWriteSiteStatesItsOrigin(t *testing.T) {
	for _, site := range attributeWriteSites {
		if (site.Origin == "") == (site.Exception == "") {
			t.Errorf("attribute write site %q must state exactly one of an origin or an exception", site.Name)
		}
	}
}
