// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package charttest

import (
	"fmt"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-deploy/charttest/rootkeytest"
)

func TestMalformedRootKeyConfigErrorOmitsKey(t *testing.T) {
	key := rootkeytest.FakeKey()
	input := "instance:\n  existingSecret: " + configSecret +
		"\n  existingRootKeySecret: " + rootKeySecret + "\n"
	for _, tc := range []struct {
		path, runtime string
	}{
		{"infrastructure", fmt.Sprintf(`{"infrastructure":%q}`, key)},
		{"infrastructure.secrets", fmt.Sprintf(`{"infrastructure":{"secrets":%q}}`, key)},
	} {
		t.Run(tc.path, func(t *testing.T) {
			live := map[string]string{
				rootKeySecret: rootKeyLookupData(t, map[string][]byte{"rootKey": []byte(key)}),
				configSecret: rootKeyLookupData(t, map[string][]byte{
					"instance-runtime": []byte(tc.runtime),
				}),
			}
			_, err := renderWithRootKeyLookup(t, input, live)
			if err == nil {
				t.Fatal("expected Helm to reject malformed configuration")
			}
			if strings.Contains(err.Error(), key) {
				t.Fatal("Helm included the fixture key in its error")
			}
			want := "entry instance-runtime: " + tc.path + " must be a JSON object"
			if !strings.Contains(err.Error(), configSecret+" "+want) {
				t.Fatalf("expected Helm to identify %s, got %v", want, err)
			}
		})
	}
}
