// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/ledger"
)

const (
	snapshotTargets = 100_000
	pollGap         = 2 * time.Second
	drainHold       = 12 * time.Second
	withdrawalHold  = 30 * time.Second
	cleanCensus     = 30 * time.Second
)

type snapshotRelease struct {
	Tag, Commit, CLIArchive, CLIBinary, Chart, Image, ImageDigest, ImageIndex string
}

// The expected identity comes from the caller's run manifest, independently
// of the bundle being judged. Neither file needs credentials.
type snapshotRun struct {
	Version                                  int
	Session, ClusterUID, Namespace, Instance string
	FixtureID                                string
	PGMajor                                  int
	Baseline, Candidate                      snapshotRelease
}

func validHexDigest(s string, bytes int) bool {
	_, err := hex.DecodeString(s)
	return len(s) == bytes*2 && s == strings.ToLower(s) && err == nil
}

func (r snapshotRelease) complete() bool {
	return validHexDigest(r.Commit, 20) && validHexDigest(r.CLIArchive, 32) &&
		validHexDigest(r.CLIBinary, 32) && validHexDigest(r.Chart, 32) &&
		strings.HasSuffix(r.Image, "/device-management:"+r.Tag) && !strings.Contains(r.Image, "@") &&
		validSHA256(r.ImageDigest) && (r.ImageIndex == "" || validSHA256(r.ImageIndex))
}

func validSHA256(digest string) bool {
	value, ok := strings.CutPrefix(digest, "sha256:")
	return ok && validHexDigest(value, 32)
}

func (r snapshotRelease) matchesWriter(w snapshotWriter) bool {
	ref, pin, pinned := strings.Cut(w.Image, "@")
	if ref != r.Image || (w.ImageDigest != r.ImageDigest && (r.ImageIndex == "" || w.ImageDigest != r.ImageIndex)) {
		return false
	}
	if r.ImageIndex != "" {
		return !pinned || pin == r.ImageIndex || pin == r.ImageDigest
	}
	digest, sha256 := strings.CutPrefix(pin, "sha256:")
	return !pinned || sha256 && validHexDigest(strings.ToLower(digest), 32)
}

func (r snapshotRun) matches(want snapshotRun) bool {
	rc, rcErr := strconv.Atoi(strings.TrimPrefix(r.Candidate.Tag, "v2.0.0-rc."))
	patch, patchErr := strconv.Atoi(strings.TrimPrefix(r.Baseline.Tag, "v1.18."))
	return r == want && r.Version == 1 && r.Session != "" && r.ClusterUID != "" &&
		r.Namespace != "" && r.Instance != "" && r.FixtureID != "" && (r.PGMajor == 16 || r.PGMajor == 17) &&
		patchErr == nil && patch >= 0 && r.Baseline.Tag == "v1.18."+strconv.Itoa(patch) &&
		(r.Candidate.Tag == "v2.0.0" || rcErr == nil && rc >= 0 && r.Candidate.Tag == "v2.0.0-rc."+strconv.Itoa(rc)) &&
		r.Baseline.complete() && r.Candidate.complete() && r.Baseline.Commit != r.Candidate.Commit &&
		r.Baseline.Image != r.Candidate.Image && r.Baseline.ImageDigest != r.Candidate.ImageDigest
}

// ElapsedMS is session-monotonic. DBUS is the database clock in Unix
// microseconds. Compare row timestamps only with other database timestamps.
type snapshotStamp struct {
	Session   string
	ElapsedMS int64
	DBUS      int64
}

func (s snapshotStamp) after(prev snapshotStamp) bool {
	return s.ElapsedMS > prev.ElapsedMS && s.DBUS > prev.DBUS
}

type snapshotWriter struct {
	UID, Container, Image, ImageDigest, ResponderUID string
	Ready, OptIn                                     bool
	Terminating                                      *bool
	Restarts                                         int
	HTTPStatus                                       int
	GraphQLErrors                                    *int
	Activated                                        *bool
	DriverPasses                                     *int64
	ContractVersion, MaxTargets                      int32
	DriverProtocol                                   ledger.DriverProtocol
	MaxKeys, MaxIntentBytes                          int32
	Kinds                                            []string
}

type snapshotPoll struct {
	snapshotStamp
	InventoryVersion string
	Complete         bool
	Writers          []snapshotWriter
}

type snapshotOperation struct {
	ID, SnapshotID, StartedUS, ApprovedUS, GrantBoundUS int64
	Tenant, Token, Kind, TargetKind                     string
	RequestDigest, PlanDigest, ContractDigest           string
	Initiator, Grantee, ApprovedBy, ApprovalKind        string
	ContractVersion, DriverProtocol, ContractCount      int
	Copied, Verified                                    int
	PlanningDigest, VerifiedDigest                      string
	Key, Value                                          string
}

type snapshotMember struct {
	Ordinal               int
	DeviceID, Incarnation int64
	Token                 string
}

type snapshotValue struct {
	Value                string
	Revision, Generation int64
}

type snapshotSeed struct {
	snapshotMember
	Before snapshotValue
}

// The posting decision and device head come from different rows in the same
// consistent read. Settlement is intentionally outside the posting projection.
type snapshotPost struct {
	PostedUS, Epoch, ClaimGeneration int64
	ImageVersion                     int
	Prior, Posted                    snapshotValue
}

type snapshotReport struct {
	Decision, Basis, Outcome string
	Revision, SettledUS      int64
}

type snapshotLine struct {
	snapshotMember
	Posting        string
	Wave, Attempts *int
	Head           snapshotValue
	Post           *snapshotPost
	Report         *snapshotReport
}

func (r snapshotLine) samePost(other snapshotLine) bool {
	return r.snapshotMember == other.snapshotMember && r.Posting == other.Posting && r.Head == other.Head &&
		*r.Attempts == *other.Attempts && (r.Post == nil && other.Post == nil || r.Post != nil && other.Post != nil && *r.Post == *other.Post)
}

type snapshotPermit struct {
	WindowUS int64
	Issued   int
}

type snapshotPacing struct {
	Operation, TenantSnapshot, Instance *snapshotPermit
}

type snapshotPoint struct {
	snapshotStamp
	Operation           snapshotOperation
	Dispatch, Evidence  string
	Epoch               int64
	ActiveWave          *int
	Controls            []control
	Lines               []snapshotLine
	Pacing              *snapshotPacing
	PostingTransactions *int
}

type snapshotRequest struct {
	snapshotStamp
	Verb, WriterUID, Token, ContractDigest string
}

type snapshotUpgrade struct {
	snapshotStamp
	Command, CandidateCommit string
	Exit                     *int
}

type snapshotProgress struct {
	snapshotStamp
	OperationID int64
	Ordinal     int
	Post        *snapshotPost
}

type snapshotBundle struct {
	Run                         snapshotRun
	SeedSnapshotID              int64
	RetainedUID                 string
	Seed                        []snapshotSeed
	Requests                    []snapshotRequest
	Upgrade                     []snapshotUpgrade
	Baseline                    snapshotPoll
	Mixed, Candidate            []snapshotPoll
	Transition                  []snapshotStamp
	Partial, Drained, Withdrawn snapshotPoint
	First                       snapshotProgress
	Final                       snapshotPoint
}

type snapshotSize struct {
	targets, overlapReports, newPosts int
}

// A malformed or incomplete capture is inconclusive. In particular, a missing
// boolean or counter must not stand for an observed false or zero.
func (b snapshotBundle) complete(size snapshotSize) error {
	if b.SeedSnapshotID <= 0 || b.RetainedUID == "" || len(b.Seed) != size.targets || len(b.Requests) < 2 ||
		len(b.Upgrade) != 2 || len(b.Mixed) < 2 || len(b.Candidate) < 2 || b.First.Post == nil {
		return fmt.Errorf("incomplete snapshot evidence: missing ledger, request log, upgrade, inventory, or first committed post")
	}
	for _, p := range []snapshotPoint{b.Partial, b.Drained, b.Withdrawn, b.Final} {
		if len(p.Lines) != size.targets || p.ActiveWave == nil || p.Controls == nil {
			return fmt.Errorf("incomplete snapshot checkpoint at %d ms", p.ElapsedMS)
		}
		for _, r := range p.Lines {
			if r.Wave == nil || r.Attempts == nil || r.Posting == "" || r.Posting == "POSTED" && r.Post == nil {
				return fmt.Errorf("incomplete line evidence at %d ms, ordinal %d", p.ElapsedMS, r.Ordinal)
			}
		}
	}
	for _, p := range []snapshotPoint{b.Drained, b.Withdrawn} {
		if p.PostingTransactions == nil || p.Pacing == nil || p.Pacing.Operation == nil ||
			p.Pacing.TenantSnapshot == nil || p.Pacing.Instance == nil {
			return fmt.Errorf("incomplete drain or pacing evidence at %d ms", p.ElapsedMS)
		}
	}
	for _, polls := range [][]snapshotPoll{{b.Baseline}, b.Mixed, b.Candidate} {
		for _, p := range polls {
			for _, w := range p.Writers {
				if w.Terminating == nil || w.Activated == nil || w.GraphQLErrors == nil || w.DriverPasses == nil {
					return fmt.Errorf("incomplete writer evidence at %d ms for %s", p.ElapsedMS, w.UID)
				}
			}
		}
	}
	return nil
}

// Start opens wave zero without a separate WAVE_OPENED event. Draining the
// final wave produces DISPATCHED and advances the execution epoch to two.
func (p snapshotPoint) running(op snapshotOperation, final bool) bool {
	want := []control{{Kind: "CREATE"}, {Kind: "START", Epoch: 1}}
	dispatch, evidence, epoch := "RUNNING", "OPEN", int64(1)
	if final {
		want = append(want, control{Kind: "DISPATCHED", Epoch: 2})
		dispatch, evidence, epoch = "DISPATCHED", "CLOSED", 2
	}
	return p.Operation == op && *p.ActiveWave == 0 && p.Dispatch == dispatch && p.Evidence == evidence &&
		p.Epoch == epoch && slices.Equal(p.Controls, want)
}

func (p snapshotPoint) reconcile(seed []snapshotSeed) (posted, confirmed int, ok bool) {
	op := p.Operation
	ok = true
	for i, s := range seed {
		r := p.Lines[i]
		if r.snapshotMember != s.snapshotMember || *r.Wave != 0 || *r.Attempts < 0 {
			ok = false
		}
		switch r.Posting {
		case "PLANNED":
			ok = ok && r.Head == s.Before && r.Post == nil && r.Report == nil
		case "POSTED":
			posted++
			post := r.Post
			ok = ok && post.PostedUS >= op.StartedUS && post.PostedUS <= p.DBUS && post.Epoch == 1 &&
				post.ImageVersion == 2 && post.Prior == s.Before && post.Posted == r.Head &&
				r.Head.Value == op.Value && r.Head.Revision == s.Before.Revision+1 &&
				r.Head.Generation > s.Before.Generation && post.ClaimGeneration == r.Head.Generation
			if a := r.Report; a != nil {
				confirmed++
				ok = ok && a.Decision == "CONFIRMED" && a.Basis == "REPORT_LOG" && a.Outcome == "APPLIED" &&
					a.Revision == r.Head.Revision && a.SettledUS >= post.PostedUS && a.SettledUS <= p.DBUS
			}
		default:
			ok = false
		}
	}
	return posted, confirmed, ok
}

func (b snapshotBundle) partial(size snapshotSize) bool {
	p, op := b.Partial, b.Partial.Operation
	if !p.running(op, false) || op.ID <= 0 || op.SnapshotID != b.SeedSnapshotID ||
		op.Tenant == "" || op.Token == "" || op.Kind != "config.set" || op.TargetKind != "SNAPSHOT" ||
		op.ContractVersion != ledger.SnapshotPlanContractVersion || op.DriverProtocol != 2 || op.ContractCount != 1 ||
		op.Copied != size.targets || op.Verified != size.targets || op.PlanDigest == "" ||
		op.PlanningDigest != op.PlanDigest || op.VerifiedDigest != op.PlanDigest ||
		op.RequestDigest == "" || op.ContractDigest == "" || op.Key == "" || op.Value == "" ||
		op.Initiator == "" || op.Grantee == "" || op.ApprovalKind != "HUMAN_DIRECT" || op.ApprovedBy != op.Grantee ||
		op.StartedUS <= 0 || op.ApprovedUS != op.StartedUS || op.GrantBoundUS != op.StartedUS {
		return false
	}
	seen := make(map[int64]bool, len(b.Seed))
	tokens := make(map[string]bool, len(b.Seed))
	for i, s := range b.Seed {
		if s.Ordinal != i+1 || s.DeviceID <= 0 || s.Incarnation <= 0 || s.Token == "" ||
			s.Before.Revision <= 0 || s.Before.Generation < 0 || s.Before.Value == op.Value || seen[s.DeviceID] || tokens[s.Token] {
			return false
		}
		seen[s.DeviceID], tokens[s.Token] = true, true
	}
	writers, ok := b.Baseline.inventory(b.Run, "baseline")
	create, start := b.Requests[0], b.Requests[1]
	for _, w := range writers {
		ok = ok && *w.Activated
	}
	_, createdOnOld := writers[create.WriterUID]
	_, startedOnOld := writers[start.WriterUID]
	posted, confirmed, valid := p.reconcile(b.Seed)
	return ok && createdOnOld && startedOnOld && create.Verb == "CREATE" && start.Verb == "START" &&
		create.Token == op.Token && start.Token == op.Token && start.ContractDigest == op.ContractDigest &&
		create.DBUS < op.StartedUS && start.DBUS >= op.StartedUS && valid && confirmed == 0 &&
		posted*10 >= size.targets && posted*10 <= size.targets*3
}

// Inventory is an exhaustive poll including starting and terminating writers.
// A qualification interval uses a stable, Ready set with direct capability
// responses. A missing, replaced or terminating responder breaks that window.
func (p snapshotPoll) inventory(r snapshotRun, phase string) (map[string]snapshotWriter, bool) {
	writers := make(map[string]snapshotWriter, len(p.Writers))
	old, next := false, false
	for _, w := range p.Writers {
		baseline := r.Baseline.matchesWriter(w)
		candidate := r.Candidate.matchesWriter(w)
		if w.UID == "" || w.Container == "" || w.ResponderUID != w.UID || !w.Ready || !w.OptIn || *w.Terminating ||
			w.Restarts < 0 || w.HTTPStatus != http.StatusOK || *w.GraphQLErrors != 0 ||
			*w.DriverPasses < 0 || (!baseline && !candidate) {
			return nil, false
		}
		// Validate the protocol and limits even when execution is withdrawn.
		caps := ledger.SnapshotPlanCapabilities{
			ContractVersion: w.ContractVersion, DriverProtocol: w.DriverProtocol,
			SupportedKinds: w.Kinds, MaxTargets: w.MaxTargets, MaxKeys: w.MaxKeys,
			MaxIntentBytes: w.MaxIntentBytes, StartActivated: true,
		}
		if !caps.CanStart("config.set") || (*w.Activated && w.MaxTargets != snapshotTargets) ||
			(!*w.Activated && w.MaxTargets != 256) {
			return nil, false
		}
		if _, duplicate := writers[w.UID]; duplicate {
			return nil, false
		}
		writers[w.UID] = w
		old, next = old || baseline, next || candidate
	}
	return writers, p.Complete && p.InventoryVersion != "" && old == (phase != "candidate") && next == (phase != "baseline")
}

func stableWriters(prev, next map[string]snapshotWriter) bool {
	if len(prev) != len(next) {
		return false
	}
	for uid, w := range prev {
		n, ok := next[uid]
		if !ok || n.Image != w.Image || n.ImageDigest != w.ImageDigest || n.Container != w.Container ||
			n.Restarts != w.Restarts || *n.DriverPasses < *w.DriverPasses {
			return false
		}
	}
	return true
}

func (b snapshotBundle) withdrawal(size snapshotSize) bool {
	d, w := b.Drained, b.Withdrawn
	first, last := b.Mixed[0], b.Mixed[len(b.Mixed)-1]
	op := b.Partial.Operation
	baseline, ok := b.Baseline.inventory(b.Run, "baseline")
	if _, retained := baseline[b.RetainedUID]; !ok || !retained {
		return false
	}
	if !d.running(op, false) || !w.running(op, false) ||
		d.ElapsedMS-first.ElapsedMS < drainHold.Milliseconds() || w.ElapsedMS-d.ElapsedMS < withdrawalHold.Milliseconds() ||
		last.ElapsedMS < w.ElapsedMS || last.DBUS < w.DBUS ||
		*d.PostingTransactions != 0 || *w.PostingTransactions != 0 {
		return false
	}
	for _, pair := range [][2]*snapshotPermit{
		{d.Pacing.Operation, w.Pacing.Operation}, {d.Pacing.TenantSnapshot, w.Pacing.TenantSnapshot}, {d.Pacing.Instance, w.Pacing.Instance},
	} {
		if pair[0].Issued <= 0 || pair[0].WindowUS <= 0 || pair[0].WindowUS > d.DBUS || *pair[0] != *pair[1] {
			return false
		}
	}
	var prev, drained map[string]snapshotWriter
	withdrawnObserved := false
	for _, p := range b.Mixed {
		writers, ok := p.inventory(b.Run, "mixed")
		if !ok || (prev != nil && !stableWriters(prev, writers)) {
			return false
		}
		retained, ok := writers[b.RetainedUID]
		if !ok || !b.Run.Baseline.matchesWriter(retained) {
			return false
		}
		for _, pod := range writers {
			if *pod.Activated {
				return false
			}
		}
		if p.ElapsedMS <= d.ElapsedMS && d.ElapsedMS-p.ElapsedMS <= pollGap.Milliseconds() && p.DBUS <= d.DBUS {
			drained = writers
		}
		if p.ElapsedMS >= w.ElapsedMS && p.ElapsedMS-w.ElapsedMS <= pollGap.Milliseconds() && p.DBUS >= w.DBUS {
			withdrawnObserved = true
		}
		prev = writers
	}
	if drained == nil || !withdrawnObserved {
		return false
	}
	for uid, pod := range prev {
		if *pod.DriverPasses-*drained[uid].DriverPasses < 2 {
			return false
		}
	}
	dp, _, dvalid := d.reconcile(b.Seed)
	_, _, wvalid := w.reconcile(b.Seed)
	if !dvalid || !wvalid || dp == 0 || dp == size.targets {
		return false
	}
	settled := 0
	for i, before := range d.Lines {
		r := w.Lines[i]
		partial := b.Partial.Lines[i]
		if !before.samePost(r) || (partial.Post != nil && !partial.samePost(before)) ||
			(before.Report != nil && (r.Report == nil || *r.Report != *before.Report)) {
			return false
		}
		if before.Report == nil && r.Report != nil && r.Report.SettledUS > d.DBUS {
			settled++
		}
	}
	return settled >= size.overlapReports
}

func (b snapshotBundle) continuation(size snapshotSize) bool {
	op, f := b.Partial.Operation, b.Final
	if len(b.Requests) != 2 || !f.running(op, true) {
		return false
	}
	var prev map[string]snapshotWriter
	var firstActive, lastInactive snapshotStamp
	startClean := b.Candidate[0].ElapsedMS
	for i, p := range b.Candidate {
		writers, ok := p.inventory(b.Run, "candidate")
		if !ok || (prev != nil && !stableWriters(prev, writers)) {
			return false
		}
		allActive := true
		for _, w := range writers {
			allActive = allActive && *w.Activated
			if *w.Activated {
				if p.ElapsedMS-b.Withdrawn.ElapsedMS < cleanCensus.Milliseconds() {
					return false
				}
				if firstActive.DBUS == 0 {
					firstActive = p.snapshotStamp
				}
			} else if old, ok := prev[w.UID]; ok && *old.Activated {
				return false
			}
		}
		if firstActive.DBUS == 0 {
			lastInactive = p.snapshotStamp
		}
		if i == len(b.Candidate)-1 && (!allActive || p.ElapsedMS-startClean > (120*time.Second).Milliseconds()) {
			return false
		}
		prev = writers
	}
	if lastInactive.DBUS == 0 || !b.First.after(firstActive) || b.First.ElapsedMS-firstActive.ElapsedMS > time.Minute.Milliseconds() ||
		b.First.OperationID != op.ID || b.First.Ordinal <= 0 || b.First.Ordinal > size.targets {
		return false
	}
	newPosts := 0
	for i, r := range f.Lines {
		before := b.Withdrawn.Lines[i]
		if before.Post != nil {
			if !before.samePost(r) || before.Report != nil && (r.Report == nil || *before.Report != *r.Report) {
				return false
			}
		} else if r.Post != nil {
			newPosts++
			if r.Post.PostedUS <= lastInactive.DBUS {
				return false
			}
		}
	}
	i := b.First.Ordinal - 1
	post := f.Lines[i].Post
	posted, confirmed, valid := f.reconcile(b.Seed)
	return valid && posted == size.targets && confirmed == size.targets && newPosts >= size.newPosts &&
		b.Withdrawn.Lines[i].Post == nil && post != nil && *b.First.Post == *post &&
		post.PostedUS <= b.First.DBUS
}

func (b snapshotBundle) provenance(want snapshotRun) bool {
	if !b.Run.matches(want) {
		return false
	}
	for _, chain := range [][]snapshotStamp{
		{b.Baseline.snapshotStamp, b.Requests[0].snapshotStamp, b.Requests[1].snapshotStamp, b.Partial.snapshotStamp,
			b.Upgrade[0].snapshotStamp, b.Upgrade[1].snapshotStamp, b.Withdrawn.snapshotStamp, b.First.snapshotStamp, b.Final.snapshotStamp},
		{b.Partial.snapshotStamp, b.Mixed[0].snapshotStamp, b.Drained.snapshotStamp, b.Withdrawn.snapshotStamp,
			b.Candidate[0].snapshotStamp, b.Candidate[len(b.Candidate)-1].snapshotStamp, b.Final.snapshotStamp},
	} {
		prev := snapshotStamp{}
		for _, s := range chain {
			if s.Session != want.Session || !s.after(prev) {
				return false
			}
			prev = s
		}
	}
	prev := b.Mixed[0].snapshotStamp
	var polls []snapshotStamp
	for _, p := range b.Mixed[1:] {
		polls = append(polls, p.snapshotStamp)
	}
	polls = append(polls, b.Transition...)
	for _, p := range b.Candidate {
		polls = append(polls, p.snapshotStamp)
	}
	for _, p := range polls {
		if p.Session != want.Session || !p.after(prev) || p.ElapsedMS-prev.ElapsedMS > pollGap.Milliseconds() {
			return false
		}
		prev = p
	}
	for i, u := range b.Upgrade {
		if u.Command != []string{"install", "upgrade"}[i] || u.CandidateCommit != want.Candidate.Commit || u.Exit == nil || *u.Exit != 0 {
			return false
		}
	}
	return true
}

func judgeSnapshot(b snapshotBundle, want snapshotRun, size snapshotSize) (failures, error) {
	if err := b.complete(size); err != nil {
		return nil, err
	}
	bad := failures{}
	if !b.provenance(want) {
		bad["PROVENANCE"] = true
	}
	if !b.partial(size) {
		bad["PARTIAL"] = true
	}
	if !b.withdrawal(size) {
		bad["WITHDRAWAL"] = true
	}
	if !b.continuation(size) {
		bad["CONTINUATION"] = true
	}
	return bad, nil
}

// Exercise isolated defects against the live recording as well as the offline
// fixture. Undo each plant before running the next judge.
func snapshotRollPlants(b *snapshotBundle, want snapshotRun, size snapshotSize, out io.Writer) error {
	if bad, err := judgeSnapshot(*b, want, size); err != nil || len(bad) != 0 {
		return fmt.Errorf("clean roll: %s %v", bad, err)
	}
	post := b.Final.Lines[0]
	writer := &b.Mixed[0].Writers[0]
	op := b.Final.Operation
	permit := b.Withdrawn.Pacing.Instance
	originalImage := writer.Image
	for _, plant := range []struct {
		name, reason string
		change, undo func()
	}{
		{"N01 incorrect overlap image", "WITHDRAWAL",
			func() { writer.Image = "other-registry/device-management" },
			func() { writer.Image = originalImage }},
		{"N08 substituted frozen identity", "CONTINUATION",
			func() { b.Final.Lines[0].Incarnation++ }, func() { b.Final.Lines[0] = post }},
		{"N09 repeated ordinal", "CONTINUATION",
			func() { b.Final.Lines[0].Ordinal = b.Final.Lines[1].Ordinal }, func() { b.Final.Lines[0] = post }},
		{"N10 unjournaled generation", "CONTINUATION",
			func() { b.Final.Lines[0].Head.Generation++ }, func() { b.Final.Lines[0] = post }},
		{"N17 stale candidate SHA", "PROVENANCE",
			func() { b.Run.Candidate.Commit = strings.Repeat("0", 40) },
			func() { b.Run.Candidate.Commit = want.Candidate.Commit }},
		{"changed operation identity", "CONTINUATION",
			func() { b.Final.Operation.ID++ }, func() { b.Final.Operation = op }},
		{"permit spent while withdrawn", "WITHDRAWAL",
			func() {
				b.Withdrawn.Pacing.Instance = &snapshotPermit{WindowUS: permit.WindowUS, Issued: permit.Issued + 1}
			},
			func() { b.Withdrawn.Pacing.Instance = permit }},
		{"closure withheld", "CONTINUATION",
			func() { b.Final.Evidence = "OPEN" }, func() { b.Final.Evidence = "CLOSED" }},
	} {
		plant.change()
		bad, err := judgeSnapshot(*b, want, size)
		plant.undo()
		if err != nil || bad.String() != plant.reason {
			return fmt.Errorf("%s: expected only %s, got %s %v", plant.name, plant.reason, bad, err)
		}
		fmt.Fprintf(out, "KILLED %s (%s)\n", plant.name, plant.reason)
	}
	return nil
}

func checkSnapshotRoll(bundlePath, expectedPath string, out, problems io.Writer) int {
	var bundle snapshotBundle
	var want snapshotRun
	for _, input := range []struct {
		path string
		dst  any
	}{{bundlePath, &bundle}, {expectedPath, &want}} {
		if err := readSnapshotFile(input.path, input.dst); err != nil {
			fmt.Fprintln(problems, err)
			return 2
		}
	}
	if err := snapshotRollPlants(&bundle, want, snapshotSize{snapshotTargets, 100, 101}, out); err != nil {
		fmt.Fprintln(problems, err)
		return 3
	}
	return 0
}

func readSnapshotFile(path string, dst any) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	d := json.NewDecoder(f)
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("%s: unexpected data after evidence", path)
	}
	return nil
}

func checkSnapshotFiles(bundle, expected string, out, errOut io.Writer) int {
	var b snapshotBundle
	var want snapshotRun
	for _, input := range []struct {
		path string
		dst  any
	}{{bundle, &b}, {expected, &want}} {
		if err := readSnapshotFile(input.path, input.dst); err != nil {
			fmt.Fprintln(errOut, err)
			return 2
		}
	}
	bad, err := judgeSnapshot(b, want, snapshotSize{snapshotTargets, 100, 101})
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 2
	}
	if len(bad) != 0 {
		fmt.Fprintln(out, "snapshot", bad)
		return 3
	}
	fmt.Fprintln(out, "snapshot DISPATCHED/CLOSED posted=100000 confirmed=100000")
	return 0
}
