// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Command replaymanifest is the release pipeline's tool for the replay protocol manifest. It is
// run by .github/workflows/release.yml (generate, check), replay-manifest-approval.yml (check,
// verify) and replay-manifest-dryrun.yml; it is not part of dcctl and is not
// shipped. Every check it makes is the backend/cli/replaymanifest package's, so the pipeline
// and dcctl cannot disagree about what a valid manifest or signature is.
//
//	replaymanifest areas
//	replaymanifest generate --release T --commit C --registry R --platforms linux/amd64,linux/arm64 --images DIR --out FILE
//	replaymanifest trusted-root --out FILE
//	replaymanifest check --manifest F --publication B --trusted-root T --repo O/N --release T [--commit C] [--sha256 S]
//	replaymanifest verify --manifest F --publication B --approval B --trusted-root T --repo O/N --release T [--commit C] [--sha256 S]
//
// generate reads, for each area, DIR/ref-<area>/ref.txt (the reference the images job pushed)
// and DIR/ref-<area>/index.json (that image index's bytes, read back from the registry).
// check and verify take --publisher and --approver (certificate identities) only for the
// dry-run workflow, whose signatures are its own; without them the identities are the
// release workflow's and the approval workflow's at refs/tags/<release>.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/devicechain-io/dc-microservice/rolloutfence"
	"github.com/devicechain-io/dcctl/replaymanifest"
	"github.com/sigstore/sigstore-go/pkg/bundle"
	"github.com/sigstore/sigstore-go/pkg/root"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "replaymanifest:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: replaymanifest areas|generate|trusted-root|check|verify [flags]")
	}
	switch args[0] {
	case "areas":
		for _, area := range rolloutfence.ReplayManifestAreas() {
			fmt.Fprintln(stdout, area)
		}
		return nil
	case "generate":
		return generate(args[1:], stdout)
	case "trusted-root":
		return trustedRoot(args[1:])
	case "check":
		return check(args[1:], stdout, false)
	case "verify":
		return check(args[1:], stdout, true)
	}
	return fmt.Errorf("unknown command %q", args[0])
}

func newFlags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

// required refuses an empty flag by name: a missing input is an error, never a default.
func required(values map[string]string) error {
	for _, name := range slices.Sorted(maps.Keys(values)) {
		if values[name] == "" {
			return fmt.Errorf("--%s is required", name)
		}
	}
	return nil
}

func generate(args []string, stdout io.Writer) error {
	fs := newFlags("generate")
	release := fs.String("release", "", "release tag")
	commit := fs.String("commit", "", "full commit the release was built from")
	registry := fs.String("registry", "", "repository prefix the images are pushed under")
	platforms := fs.String("platforms", "", "comma-separated os/arch pairs the release builds")
	images := fs.String("images", "", "directory holding ref-<area>/ref.txt and ref-<area>/index.json")
	out := fs.String("out", "", "file to write the manifest to")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := required(map[string]string{"release": *release, "commit": *commit, "registry": *registry,
		"platforms": *platforms, "images": *images, "out": *out}); err != nil {
		return err
	}
	in := replaymanifest.GenerateInput{
		Release: *release, Commit: *commit, Registry: *registry,
		Platforms: strings.Split(*platforms, ","), Images: map[string]replaymanifest.AreaImage{},
		Levels: rolloutfence.ReplayLevels(),
	}
	for _, area := range rolloutfence.ReplayManifestAreas() {
		dir := filepath.Join(*images, "ref-"+area)
		ref, err := os.ReadFile(filepath.Join(dir, "ref.txt"))
		if err != nil {
			return fmt.Errorf("area %s: %w", area, err)
		}
		index, err := os.ReadFile(filepath.Join(dir, "index.json"))
		if err != nil {
			return fmt.Errorf("area %s: %w", area, err)
		}
		in.Images[area] = replaymanifest.AreaImage{Reference: strings.TrimSpace(string(ref)), Index: index}
	}
	raw, err := replaymanifest.Generate(in)
	if err != nil {
		return err
	}
	if err := os.WriteFile(*out, raw, 0o644); err != nil {
		return err
	}
	fmt.Fprintln(stdout, rolloutfence.ReplayManifestSHA256(raw))
	return nil
}

// trustedRoot fetches Sigstore's public-good trusted root through TUF, the way cosign does, and
// writes it for check and verify, which never fetch anything themselves.
func trustedRoot(args []string) error {
	fs := newFlags("trusted-root")
	out := fs.String("out", "", "file to write trusted_root.json to")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := required(map[string]string{"out": *out}); err != nil {
		return err
	}
	tr, err := root.FetchTrustedRoot()
	if err != nil {
		return err
	}
	raw, err := tr.MarshalJSON()
	if err != nil {
		return err
	}
	return os.WriteFile(*out, raw, 0o644)
}

func check(args []string, stdout io.Writer, withApproval bool) error {
	name := "check"
	if withApproval {
		name = "verify"
	}
	fs := newFlags(name)
	manifestPath := fs.String("manifest", "", "the manifest")
	publicationPath := fs.String("publication", "", "the publication bundle")
	approvalPath := fs.String("approval", "", "the approval bundle (verify only)")
	trustedPath := fs.String("trusted-root", "", "a Sigstore trusted_root.json")
	repo := fs.String("repo", "", "the repository, owner/name")
	release := fs.String("release", "", "the release tag the manifest must be for")
	commit := fs.String("commit", "", "when set, the commit the manifest must name")
	sha := fs.String("sha256", "", "when set, the sha256:<hex> the manifest's bytes must have")
	publisher := fs.String("publisher", "", "dry run only: the publisher's certificate identity")
	approver := fs.String("approver", "", "dry run only: the approver's certificate identity")
	if err := fs.Parse(args); err != nil {
		return err
	}
	need := map[string]string{"manifest": *manifestPath, "publication": *publicationPath,
		"trusted-root": *trustedPath, "repo": *repo, "release": *release}
	if withApproval {
		need["approval"] = *approvalPath
	} else if *approvalPath != "" {
		return errors.New("check does not read --approval; verify does")
	}
	if err := required(need); err != nil {
		return err
	}
	policy, err := replaymanifest.ReleasePolicy(*repo, *release)
	if err != nil {
		return err
	}
	if (*publisher == "") != (*approver == "") {
		return errors.New("--publisher and --approver are given together or not at all")
	}
	if *publisher != "" {
		policy.Publisher.SubjectAlternativeName = *publisher
		policy.Approver.SubjectAlternativeName = *approver
	}
	trusted, err := root.NewTrustedRootFromPath(*trustedPath)
	if err != nil {
		return fmt.Errorf("trusted root: %w", err)
	}
	v, err := replaymanifest.NewVerifier(trusted, policy)
	if err != nil {
		return err
	}
	manifest, err := os.ReadFile(*manifestPath)
	if err != nil {
		return err
	}
	publication, err := readBundle(*publicationPath)
	if err != nil {
		return fmt.Errorf("publication: %w", err)
	}
	var p replaymanifest.Published
	if withApproval {
		approval, err := readBundle(*approvalPath)
		if err != nil {
			return fmt.Errorf("approval: %w", err)
		}
		verified, err := v.Verify(manifest, publication, approval)
		if err != nil {
			return err
		}
		p = replaymanifest.Published(verified)
	} else if p, err = v.VerifyPublication(manifest, publication); err != nil {
		return err
	}
	if *commit != "" && p.Manifest.Commit != *commit {
		return fmt.Errorf("the manifest names commit %s, not %s", p.Manifest.Commit, *commit)
	}
	if *sha != "" && p.SHA256 != *sha {
		return fmt.Errorf("the manifest's bytes are %s, not the %s given", p.SHA256, *sha)
	}
	summarize(stdout, p, withApproval)
	return nil
}

func readBundle(path string) (*bundle.Bundle, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, replaymanifest.MaxBundleBytes+1))
	if err != nil {
		return nil, err
	}
	b, err := replaymanifest.ParseBundle(raw)
	if err != nil {
		return nil, err
	}
	return b, nil
}

// summarize prints the manifest as markdown, for the job summary a reviewer reads before
// approving.
func summarize(w io.Writer, p replaymanifest.Published, approved bool) {
	state := "published (signature verified), NOT approved"
	if approved {
		state = "published AND approved (both signatures verified)"
	}
	m := p.Manifest
	fmt.Fprintf(w, "### Replay protocol manifest %s\n\n", m.Release)
	fmt.Fprintf(w, "- state: %s\n- sha256: `%s`\n- commit: `%s`\n\n", state, p.SHA256, m.Commit)
	fmt.Fprintln(w, "| area | level | required | index | platforms |")
	fmt.Fprintln(w, "| --- | --- | --- | --- | --- |")
	for _, a := range m.Areas {
		var platforms []string
		for _, pl := range a.Platforms {
			platforms = append(platforms, fmt.Sprintf("%s `%s`", pl.Platform, pl.Digest))
		}
		fmt.Fprintf(w, "| %s | %d | %d | `%s` | %s |\n", a.Area, a.Level, a.RequiredLevel, a.Index, strings.Join(platforms, "<br>"))
	}
}
