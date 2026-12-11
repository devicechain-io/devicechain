// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"testing"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
)

func TestVersionOnlyUpgradeKeepsConcurrentRegistryEdit(t *testing.T) {
	const registry, version = "registry.example/dc", "v1.16.0"
	st := &State{Instance: "prod", Values: map[string]string{}}
	opts := UpgradeOptions{Options: Options{ImageVersion: version}}
	if err := applyUpgradeDeclaration(st, atVersion(t, "localhost:5000", "v1.15.0"), opts); err != nil {
		t.Fatal(err)
	}
	after := raceOnce(t, st, nil, func(i *dcv1beta1.Instance) {
		i.Spec.ImageRegistry, i.Spec.ImageVersion = registry, "v1.15.1"
	})
	if after.Spec.ImageRegistry != registry || after.Spec.ImageVersion != version {
		t.Errorf("retried declaration image = %s:%s, want %s:%s", after.Spec.ImageRegistry, after.Spec.ImageVersion, registry, version)
	}
	if st.ImageRegistry != registry || st.ImageVersion != version {
		t.Errorf("retried upgrade state image = %s:%s, want %s:%s", st.ImageRegistry, st.ImageVersion, registry, version)
	}
}
