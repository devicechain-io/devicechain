// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Command patterns builds the shared-helper catalog (backend/core/PATTERNS.md and the project
// skill) from the `Pattern:` blocks in package doc comments, and checks the tree against it.
//
//	patterns -root <repo> check            fail on a stale catalog, a bad block, or a covered package with no block
//	patterns -root <repo> write            regenerate PATTERNS.md and the skill
//	patterns -root <repo> seed-baseline    rewrite hack/shared-patterns-baseline.txt (one-off)
package main

import (
	"flag"
	"fmt"
	"os"
)

func main() {
	root := flag.String("root", ".", "repository root")
	flag.Parse()
	cmd := flag.Arg(0)
	pkgs, err := Scan(*root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "patterns:", err)
		os.Exit(2)
	}
	switch cmd {
	case "check":
		fs := Verify(*root, pkgs)
		for _, f := range fs {
			fmt.Println(f)
		}
		n := 0
		for _, p := range pkgs {
			n += len(p.Blocks)
		}
		if len(fs) > 0 {
			fmt.Fprintf(os.Stderr, "patterns: %d finding(s)\n", len(fs))
			os.Exit(1)
		}
		fmt.Printf("patterns: ok (%d packages scanned, %d blocks)\n", len(pkgs), n)
	case "write":
		if err := Write(*root, pkgs); err != nil {
			fmt.Fprintln(os.Stderr, "patterns:", err)
			os.Exit(2)
		}
	case "seed-baseline":
		if err := WriteBaseline(*root, pkgs); err != nil {
			fmt.Fprintln(os.Stderr, "patterns:", err)
			os.Exit(2)
		}
	default:
		fmt.Fprintln(os.Stderr, "usage: patterns -root <repo> check|write|seed-baseline")
		os.Exit(2)
	}
}
