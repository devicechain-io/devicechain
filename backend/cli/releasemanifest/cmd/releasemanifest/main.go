// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Command releasemanifest is the release pipeline's tool for the release manifest dcctl carries
// (backend/cli/releasemanifest). It is run by .github/workflows/release.yml's cli job; it is not
// part of dcctl and is not shipped.
//
//	releasemanifest generate --release T --registry R --sign JSON --refs DIR [--require-indexes]
//	releasemanifest check-bridge v1.18.P:STAMP
//
// generate prints two lines for $GITHUB_ENV: DC_RELEASE_MANIFEST (the stamp goreleaser writes
// into dcctl) and DC_RELEASE_MANIFEST_DIGEST (what the released binary must then report).
// check-bridge decodes the approved v1.18 bridge manifest a v2 build is given, with the same
// decoder dcctl runs, so a stamp dcctl would reject fails the release instead of the upgrade.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/devicechain-io/dcctl/releasemanifest"
)

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "releasemanifest:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	if len(args) == 2 && args[0] == "check-bridge" {
		return checkBridge(args[1], stderr)
	}
	if len(args) == 0 || args[0] != "generate" {
		return errors.New("usage: releasemanifest generate --release T --registry R --sign JSON --refs DIR [--require-indexes] | releasemanifest check-bridge v1.18.P:STAMP")
	}
	fs := flag.NewFlagSet("generate", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	release := fs.String("release", "", "release tag")
	registry := fs.String("registry", "", "registry the release pushed to")
	sign := fs.String("sign", "", "the guard job's sign matrix (JSON)")
	refs := fs.String("refs", "", "directory holding the ref-<artifact>/ref.txt digest records")
	requireIndexes := fs.Bool("require-indexes", false, "require ref-<artifact>/index.json for every image")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected arguments %q", fs.Args())
	}
	for _, f := range []struct{ name, v string }{{"release", *release}, {"registry", *registry}, {"sign", *sign}, {"refs", *refs}} {
		if f.v == "" {
			return fmt.Errorf("--%s is required", f.name)
		}
	}
	items, err := releasemanifest.ParseSignMatrix(*sign)
	if err != nil {
		return err
	}
	generate := releasemanifest.Generate
	if *requireIndexes {
		generate = releasemanifest.GenerateWithIndexes
	}
	m, err := generate(*release, *registry, items, *refs)
	if err != nil {
		return err
	}
	stamp, err := releasemanifest.Encode(m)
	if err != nil {
		return err
	}
	digest, err := releasemanifest.Digest(m)
	if err != nil {
		return err
	}
	for _, a := range m.Artifacts {
		fmt.Fprintf(stderr, "%-6s %-26s %s/%s@%s\n", a.Kind, a.Name, m.Registry, a.Repository, a.Digest)
	}
	fmt.Fprintf(stderr, "release manifest %s: %d artifacts, %s\n", m.Release, len(m.Artifacts), digest)
	fmt.Fprintf(stdout, "DC_RELEASE_MANIFEST=%s\nDC_RELEASE_MANIFEST_DIGEST=%s\n", stamp, digest)
	return nil
}

// bridgePattern is the approved bridge release: a stable v1.18 patch.
var bridgePattern = regexp.MustCompile(`^v1\.18\.(0|[1-9][0-9]*)$`)

func checkBridge(value string, stderr io.Writer) error {
	version, stamp, ok := strings.Cut(value, ":")
	if !ok || !bridgePattern.MatchString(version) {
		return fmt.Errorf("the approved bridge must be a stable v1.18 release tag, a colon and its release manifest stamp; got %q", version)
	}
	m, err := releasemanifest.Decode(stamp, version)
	if err != nil {
		return fmt.Errorf("the approved bridge manifest does not decode as dcctl decodes it: %w", err)
	}
	// Every v1.18 release generates its manifest with --require-indexes. A schema 1 stamp
	// would let v2 entry approve tag-only images and skip the platform-index checks, so
	// the bridge boundary takes only schema 2.
	if m.Schema != releasemanifest.IndexSchema {
		return fmt.Errorf("the approved bridge manifest is schema %d; a v1.18 bridge must be schema %d (image index digests)",
			m.Schema, releasemanifest.IndexSchema)
	}
	digest, err := releasemanifest.Digest(m)
	if err != nil {
		return err
	}
	fmt.Fprintf(stderr, "approved bridge %s: %d artifacts, %s\n", m.Release, len(m.Artifacts), digest)
	return nil
}
