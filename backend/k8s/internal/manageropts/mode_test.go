// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package manageropts

import (
	"flag"
	"reflect"
	"testing"
)

func TestOperatorModes(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want []string
	}{
		{name: "default ignores FleetManager", want: []string{"instance", "snapshot-retention"}},
		{name: "explicit off ignores FleetManager", args: []string{"--fleet-manager=false"}, want: []string{"instance", "snapshot-retention"}},
		{name: "executor only", args: []string{"--executor"}, want: []string{"executor"}},
		{name: "fleet manager only", args: []string{"--fleet-manager"}, want: []string{"fleet-manager"}},
		{name: "conflicting modes refused", args: []string{"--executor", "--fleet-manager"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			flags := flag.NewFlagSet("operator", flag.ContinueOnError)
			modes := BindModeFlags(flags)
			if err := flags.Parse(tc.args); err != nil {
				t.Fatal(err)
			}
			got, err := modes.Controllers()
			if !reflect.DeepEqual(got, tc.want) || (err != nil) != (tc.want == nil) {
				t.Fatalf("operator %v selected %v, err = %v, want %v", tc.args, got, err, tc.want)
			}
		})
	}
}
