// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intent

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestListingCountLabels(t *testing.T) {
	for _, value := range []any{[]Intent{{Token: "one"}}, []Version{{Version: 1, Spec: "{}"}}} {
		var out bytes.Buffer
		if err := Print(&out, value, "table"); err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(out.String(), "totalRecords: 1\nCounts are from the desired record, not from device reports.\n") {
			t.Fatalf("missing positive count label: %s", &out)
		}
		out.Reset()
		if err := Print(&out, value, "json"); err != nil {
			t.Fatal(err)
		}
		var decoded struct {
			Results      []json.RawMessage
			TotalRecords int
			CountBasis   string
		}
		if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
			t.Fatal(err)
		}
		if decoded.CountBasis != "desired-record" || decoded.TotalRecords != 1 || len(decoded.Results) != 1 {
			t.Fatalf("missing JSON count label: %s", &out)
		}
	}
}
