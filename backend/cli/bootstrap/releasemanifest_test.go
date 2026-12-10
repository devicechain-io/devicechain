// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/devicechain-io/dcctl/releasemanifest"
)

// TestAnUnstampedBuildHasNoReleaseManifest: a dev build answers ErrNotStamped, never an empty
// manifest a caller could mistake for "this release published nothing".
func TestAnUnstampedBuildHasNoReleaseManifest(t *testing.T) {
	saved := DefaultReleaseManifest
	t.Cleanup(func() { DefaultReleaseManifest = saved })
	DefaultReleaseManifest = ""
	if _, err := StampedReleaseManifest(); !errors.Is(err, releasemanifest.ErrNotStamped) {
		t.Fatalf("err = %v, want ErrNotStamped", err)
	}
}

// TestTheReleaseStampsTheReleaseManifest: goreleaser stamps DefaultReleaseManifest from the
// release's own push records, and the release refuses a dcctl that does not report its digest. A
// Go test cannot run goreleaser, so this pins the places the stamp travels through. An ldflags
// -X naming a variable that does not exist is silently ignored, which is why the path is pinned
// here next to the variable it must name.
func TestTheReleaseStampsTheReleaseManifest(t *testing.T) {
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	read := func(rel string) string {
		b, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	_ = DefaultReleaseManifest // the variable the ldflags line below names
	if !strings.Contains(read("backend/cli/.goreleaser.yaml"),
		`-X github.com/devicechain-io/dcctl/bootstrap.DefaultReleaseManifest={{ index .Env "DC_RELEASE_MANIFEST" }}`) {
		t.Error(".goreleaser.yaml no longer stamps bootstrap.DefaultReleaseManifest from DC_RELEASE_MANIFEST")
	}
	wf := read(".github/workflows/release.yml")
	for _, want := range []string{
		"pattern: ref-*",
		// The guard refuses a tag the manifest and the executor's fields could not hold, before
		// anything is pushed.
		`if [ "${#version}" -gt ` + strconv.Itoa(releasemanifest.MaxReleaseLength) + ` ]; then`,
		`SIGN: ${{ needs.guard.outputs.sign }}`,
		`./releasemanifest/cmd/releasemanifest`,
		`>> "$GITHUB_ENV"`,
		`manifest="$("$binary" version | awk '$1 == "manifest:" { print $2 }')"`,
		// The comparison and its exit together: a mismatch that is only logged would publish.
		"if [ \"$manifest\" != \"$DC_RELEASE_MANIFEST_DIGEST\" ]; then\n" +
			"            echo \"::error::the released dcctl carries release manifest '$manifest', but this release generated $DC_RELEASE_MANIFEST_DIGEST\"\n" +
			"            \"$binary\" version\n" +
			"            exit 1\n" +
			"          fi",
	} {
		if !strings.Contains(wf, want) {
			t.Errorf("release.yml lacks %q: the release manifest no longer reaches, or is no longer checked in, the released dcctl", want)
		}
	}
}
