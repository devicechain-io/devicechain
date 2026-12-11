// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package manageropts

import (
	"flag"
	"fmt"
)

type Modes struct {
	Executor     bool
	FleetManager bool
}

func BindModeFlags(flags *flag.FlagSet) *Modes {
	modes := &Modes{}
	flags.BoolVar(&modes.Executor, "executor", false, "Run the Preview executor controllers.")
	flags.BoolVar(&modes.FleetManager, "fleet-manager", false, "Observe the Preview FleetManager kind.")
	return modes
}

// Controllers selects the components for exactly one operator mode.
func (m Modes) Controllers() ([]string, error) {
	switch {
	case m.Executor && m.FleetManager:
		return nil, fmt.Errorf("--executor and --fleet-manager cannot be combined")
	case m.Executor:
		return []string{"executor"}, nil
	case m.FleetManager:
		return []string{"fleet-manager"}, nil
	default:
		return []string{"instance", "snapshot-retention"}, nil
	}
}
