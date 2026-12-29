// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package geo

import (
	"strings"
	"testing"
)

func TestZoneFrameIdentity(t *testing.T) {
	const raw = `{"kind":"PRISM_3D","zone":{"frame":{"token":"bay","revision":3,"latitude":35,"longitude":-115,"elevationMeters":800,"yawDegrees":90},"points":[[0,0],[1,0],[0,1]],"minZ":0,"maxZ":1}}`
	doc, err := DecodeZone([]byte(raw), nil)
	if err != nil {
		t.Fatal(err)
	}
	f := doc.Zone.Frame
	for _, change := range []string{`"revision":2`, `"revision":3,"extra":0`, `"revision":2,"revision":3`} {
		if _, err := DecodeZone([]byte(strings.Replace(raw, `"revision":3`, change, 1)), &f); err == nil {
			t.Errorf("accepted %s", change)
		}
	}
}
