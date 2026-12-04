// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"fmt"
	"io"

	"github.com/devicechain-io/dc-microservice/rdb/migrationreg"
)

// writeChainIDs prints, for every selected area in registry order, the chain gormigrate runs as
// `chain<TAB>area<TAB>id` rows, then the chain's frozen legacy prefix as `legacy<TAB>area<TAB>id`
// rows, each in chain order. An empty legacy prefix has one legacy row with an
// empty ID. The landing guard builds its own probe from each checkout.
//
// It refuses an area whose chain is missing or whose Migrations value is not the chain's own
// assembly, so the rows it prints are the chain the service runs.
func writeChainIDs(w io.Writer, selected []area) error {
	if len(selected) == 0 {
		return fmt.Errorf("no area selected: an empty listing would compare as an unchanged one")
	}
	out := bufio.NewWriter(w)
	for _, a := range selected {
		if err := checkAreaChain(a); err != nil {
			return err
		}
		for _, m := range a.migrations {
			fmt.Fprintf(out, "chain\t%s\t%s\n", a.name, m.ID)
		}
		legacy := a.chain.Legacy()
		if len(legacy) == 0 {
			fmt.Fprintf(out, "legacy\t%s\t\n", a.name)
		}
		for _, m := range legacy {
			fmt.Fprintf(out, "legacy\t%s\t%s\n", a.name, m.ID)
		}
	}
	return out.Flush()
}

// checkAreaChain asserts that an area's registry entry is coherent: its chain is named for the
// area, and the migrations it runs are that chain's assembly.
func checkAreaChain(a area) error {
	if a.chain == nil {
		return fmt.Errorf("area %s has no migration chain in registry.go", a.name)
	}
	if a.chain.Area() != a.name {
		return fmt.Errorf("area %s is registered with the migration chain of %q", a.name, a.chain.Area())
	}
	assembled, err := a.chain.Assemble()
	if err != nil {
		return err
	}
	if got, want := migrationreg.IDs(a.migrations), migrationreg.IDs(assembled); got != want {
		return fmt.Errorf("area %s runs a Migrations value that is not its chain's assembly", a.name)
	}
	return nil
}
