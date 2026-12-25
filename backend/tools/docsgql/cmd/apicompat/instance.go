// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"reflect"

	"github.com/devicechain-io/dc-docsgql/apicompat/decl"
	"github.com/devicechain-io/dc-docsgql/apicompat/jsonschema"
)

func runInstanceV1(args []string) {
	fs := flag.NewFlagSet("instance-v1", flag.ExitOnError)
	base := fs.String("base", "", "the Instance v1 baseline snapshot")
	head := fs.String("head", "../../..", "the working tree")
	source := fs.String("source", "", "the tagged tree the snapshot was generated from")
	_ = fs.Parse(args)
	if *base == "" || fs.NArg() != 0 {
		fail(fmt.Errorf("-base is required"))
	}
	code, err := checkInstanceV1(*base, *head, *source, os.Stdout)
	if err != nil {
		fail(err)
	}
	if code != 0 {
		os.Exit(code)
	}
}

func checkInstanceV1(base, head, source string, out io.Writer) (int, error) {
	b, err := jsonschema.LoadInstanceSnapshot(base)
	if err != nil {
		return 2, fmt.Errorf("baseline: %w", err)
	}
	if source != "" {
		s, err := jsonschema.ReadInstanceV1(source)
		if err != nil {
			return 2, fmt.Errorf("snapshot source: %w", err)
		}
		if !reflect.DeepEqual(b, s) {
			return 2, fmt.Errorf("%s differs from its tagged Instance v1 source; regenerate the snapshot", base)
		}
	}
	h, err := jsonschema.ReadInstanceV1(head)
	if err != nil {
		return 2, fmt.Errorf("working tree: %w", err)
	}
	counts := map[decl.Severity]int{}
	for _, change := range jsonschema.CompareInstanceV1(b, h) {
		counts[change.Severity]++
		switch change.Severity {
		case decl.Breaking:
			fmt.Fprintf(out, "FAIL %s\n", change)
		case decl.Dangerous:
			fmt.Fprintf(out, "dangerous %s\n", change)
		}
	}
	fmt.Fprintf(out, "apicompat: Instance v1: %d breaking, %d dangerous, %d safe\n",
		counts[decl.Breaking], counts[decl.Dangerous], counts[decl.Safe])
	if counts[decl.Breaking] != 0 {
		return 1, nil
	}
	return 0, nil
}

func exportInstanceV1(root, out string) error {
	contract, err := jsonschema.ReadInstanceV1(root)
	if err != nil {
		return err
	}
	data, err := contract.Snapshot()
	if err != nil {
		return err
	}
	const header = "# Copyright The DeviceChain Authors\n# SPDX-License-Identifier: Apache-2.0\n\n"
	return os.WriteFile(out, append([]byte(header), data...), 0o644)
}
