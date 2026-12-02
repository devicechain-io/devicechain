// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package test

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"testing"

	"github.com/devicechain-io/dc-microservice/kv"
)

// subscriptionRoot matches a schema's Subscription root type, at the start of a line so a
// description or a comment that mentions one does not count.
var subscriptionRoot = regexp.MustCompile(`(?m)^(extend\s+)?type\s+Subscription\b`)

// The subscription-occupancy bucket names exactly the areas that serve subscriptions.
//
// core/service opens the bucket for any service whose schema has a Subscription root, and
// the broker manager refuses a bucket an area is not declared for. So an area that gained a
// Subscription root without being added to the bucket's declaration would start, serve
// subscriptions, and count each tenant per replica for ever, with a warning in its log as the
// only sign: the allowance this bucket exists for would quietly not span that area's
// replicas. An area declared here that serves none holds a grant to nothing.
func TestSubscriptionOccupancyBucketNamesEveryAreaThatServesSubscriptions(t *testing.T) {
	services := filepath.Join(workspaceRoot(t), "backend", "services")
	areas, err := os.ReadDir(services)
	if err != nil {
		t.Fatal(err)
	}
	var serving []string
	schemas := 0
	for _, a := range areas {
		if !a.IsDir() {
			continue
		}
		matches, err := filepath.Glob(filepath.Join(services, a.Name(), "graphql", "*.graphql"))
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range matches {
			raw, err := os.ReadFile(m)
			if err != nil {
				t.Fatal(err)
			}
			schemas++
			if subscriptionRoot.Match(raw) && !slices.Contains(serving, a.Name()) {
				serving = append(serving, a.Name())
			}
		}
	}
	if schemas == 0 {
		t.Fatalf("no schema files under %s, so this check asserts nothing", services)
	}
	if len(serving) == 0 {
		t.Fatal("no service schema has a Subscription root; the scan is reading nothing")
	}
	sort.Strings(serving)

	b, ok := kv.Lookup(kv.BucketSubscriptionOccupancy)
	if !ok {
		t.Fatalf("%s is not declared in core/kv", kv.BucketSubscriptionOccupancy)
	}
	for name, declared := range map[string][]string{"Writers": b.Writers, "Readers": b.Readers} {
		got := slices.Clone(declared)
		sort.Strings(got)
		if !slices.Equal(got, serving) {
			t.Errorf("%s %s = %v, but the areas whose schema has a Subscription root are %v. "+
				"An area missing from the declaration counts its tenants' subscriptions per replica",
				kv.BucketSubscriptionOccupancy, name, got, serving)
		}
	}
}
