// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// The intent events feed across a rolling upgrade, on a real PostgreSQL, as the area's runtime role.
//
// An upgrade is in place and rolling: the new release's migration job runs first, then old and new
// automation pods serve side by side, and BOTH keep writing the lifecycle and evaluation journals the
// feed reads. A feed that served only what the new release wrote would lose exactly the events of the
// roll, silently, with a cursor that still looks valid. So this test runs the PREVIOUS RELEASE'S OWN
// CODE as the old pod: it checks the baseline tag out into a git worktree, copies
// testdata/rollwriter/rollwriter_probe.go into that tree's automation/model package and runs it
// there, against the database this tree's migration chain built. Its writes are interleaved with this
// tree's (the new pod's) inside one intent, across epochs and within one, and the new reader must
// serve every one of them once, in journal order, across a resume from a cursor saved mid-roll. Every
// poll is also judged write-free: the database's whole contents, each row with its xmin, and every
// sequence are byte-identical before and after the reads.
//
// The baseline is DC_BASELINE_TAG (CI sets it with hack/fleet-baseline-tag.sh), else the newest
// stable tag that does not point at HEAD. A missing baseline FAILS: this test never skips.
//
// Run it on both supported PostgreSQL majors:
//
//	DC_IT_PGPORT=$PORT go test -tags integration -count=1 -run TestTheFeedServesAPreviousRelease ./model/ -v
package model

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/stretchr/testify/require"
)

// rollGit runs git in the repository that holds this package.
func rollGit(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", args...).CombinedOutput()
	require.NoError(t, err, "git %s: %s", strings.Join(args, " "), out)
	return strings.TrimSpace(string(out))
}

var stableTag = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)

// rollBaseline names the release the old pod runs: DC_BASELINE_TAG, else the newest stable tag that
// is not HEAD's own.
func rollBaseline(t *testing.T) string {
	t.Helper()
	if tag := strings.TrimSpace(os.Getenv("DC_BASELINE_TAG")); tag != "" {
		return tag
	}
	self := map[string]bool{}
	for _, tag := range strings.Fields(rollGit(t, "tag", "--points-at", "HEAD")) {
		self[tag] = true
	}
	for _, tag := range strings.Fields(rollGit(t, "tag", "-l", "v[0-9]*.[0-9]*.[0-9]*", "--sort=-v:refname")) {
		if stableTag.MatchString(tag) && !self[tag] {
			return tag
		}
	}
	t.Fatal("no stable release tag is visible to run as the old pod; fetch tags or set DC_BASELINE_TAG")
	return ""
}

// oldPod is the previous release's automation/model package, checked out with the writer probe in it.
type oldPod struct {
	t    *testing.T
	f    *pgFixture
	dir  string
	work string
	tag  string
}

func newOldPod(t *testing.T, f *pgFixture) *oldPod {
	t.Helper()
	tag := rollBaseline(t)
	commit := rollGit(t, "rev-parse", "--verify", tag+"^{commit}")
	probe, err := os.ReadFile(filepath.Join("testdata", "rollwriter", "rollwriter_probe.go"))
	require.NoError(t, err)
	tree := filepath.Join(t.TempDir(), "baseline")
	rollGit(t, "worktree", "add", "--detach", tree, commit)
	t.Cleanup(func() {
		_ = exec.Command("git", "worktree", "remove", "--force", tree).Run()
		_ = exec.Command("git", "worktree", "prune").Run()
	})
	dir := filepath.Join(tree, "backend", "services", "automation")
	// The old pod's writers are the old release's: its tree must carry the journal writers this test drives.
	_, err = os.Stat(filepath.Join(dir, "model", "api_tick.go"))
	require.NoError(t, err, "baseline %s has no automation journal writer", tag)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "model", "zz_rollwriter_probe_test.go"), probe, 0o600))
	t.Logf("old pod: automation at %s (%s)", tag, commit)
	return &oldPod{t: t, f: f, dir: dir, work: filepath.Join(tree, "go.work"), tag: tag}
}

// run performs ops (see the probe's doc) as the old release's serving pod, and fails unless the
// probe itself ran and passed.
func (p *oldPod) run(token string, ops ...string) {
	p.t.Helper()
	cmd := exec.Command("go", "test", "-tags", "integration", "-count=1", "-v", "-run", "^TestRollWriterProbe$", "./model/")
	cmd.Dir = p.dir
	cmd.Env = append(os.Environ(),
		// The baseline's own workspace, never this tree's: the old pod is built from the old release alone.
		"GOWORK="+p.work, "GOFLAGS=",
		"DC_ROLL_PGHOST="+p.f.host, fmt.Sprintf("DC_ROLL_PGPORT=%d", p.f.port),
		"DC_ROLL_INSTANCE="+p.f.instance, "DC_ROLL_ROLE="+p.f.role,
		"DC_ROLL_TOKEN="+token, "DC_ROLL_OPS="+strings.Join(ops, ","))
	out, err := cmd.CombinedOutput()
	require.NoError(p.t, err, "the %s pod's writes failed:\n%s", p.tag, out)
	require.Contains(p.t, string(out), "--- PASS: TestRollWriterProbe (", "the %s pod's probe did not run:\n%s", p.tag, out)
	for _, op := range ops {
		require.Contains(p.t, string(out), "roll writer: "+op+" done", "the %s pod did not perform %s:\n%s", p.tag, op, out)
	}
}

// dbState is every row of every table in the fixture's database, each with its xmin (any insert,
// update or delete, even one that rewrites a row unchanged, moves it), and every sequence's position.
func dbState(t *testing.T, f *pgFixture) string {
	t.Helper()
	db := f.asSuper()
	var tables []string
	require.NoError(t, db.Raw(`SELECT quote_ident(table_schema) || '.' || quote_ident(table_name) FROM information_schema.tables
		WHERE table_type = 'BASE TABLE' AND table_schema NOT IN ('pg_catalog', 'information_schema') ORDER BY 1`).Scan(&tables).Error)
	require.NotEmpty(t, tables)
	var b strings.Builder
	for _, table := range tables {
		var digest string
		require.NoError(t, db.Raw(fmt.Sprintf(`SELECT count(*) || ':' || coalesce(md5(string_agg(r, '|' ORDER BY r)), '')
			FROM (SELECT t.xmin::text || ':' || t::text AS r FROM %s t) s`, table)).Scan(&digest).Error)
		fmt.Fprintf(&b, "%s=%s\n", table, digest)
	}
	var seqs []string
	require.NoError(t, db.Raw(`SELECT quote_ident(schemaname) || '.' || quote_ident(sequencename) || '=' || coalesce(last_value::text, '-')
		FROM pg_sequences ORDER BY 1`).Scan(&seqs).Error)
	b.WriteString(strings.Join(seqs, "\n"))
	return b.String()
}

type rollEvent struct {
	kind string
	code string // OWNER_STANDING's code, or STATUS's recorded state[:code], CLEARED included
}

func (e rollEvent) String() string { return e.kind + "=" + e.code }

func rollEventOf(ev JournalEvent) rollEvent {
	out := rollEvent{kind: ev.Kind, code: ev.Code}
	if sc := ev.StatusChange; sc != nil {
		switch {
		case sc.Cleared:
			out.code = StatusCleared
		case sc.Code != "":
			out.code = string(sc.State) + ":" + sc.Code
		default:
			out.code = string(sc.State)
		}
	}
	return out
}

func TestTheFeedServesAPreviousReleasesWriterDuringTheRoll(t *testing.T) {
	f := newPGFixture(t) // this tree's chain: the new release's migration job runs before any new pod
	old := newOldPod(t, f)
	api := NewApi(f.serve(), newStoreSeam()) // the new pod
	ctx := tenantCtx(tenantA)
	owner := f.asOwner()
	cursors, err := NewFeedCursors(strings.Repeat("0a", 32))
	require.NoError(t, err)
	const token = "rolling"
	due := func() { // the next evaluation is due now (an evaluation sets a due time an interval away)
		t.Helper()
		require.NoError(t, owner.Exec(`UPDATE intent_runtime SET next_due_at = NULL WHERE tenant_id = ?`, tenantA).Error)
	}
	newEval := func(events ...rollEvent) {
		t.Helper()
		in, err := api.IntentByToken(ctx, token)
		require.NoError(t, err)
		done := outcome(intent.OutcomeDependencyFailure)
		for _, e := range events {
			done.Events = append(done.Events, CompletionEvent{Kind: e.kind, Code: e.code})
		}
		res, err := api.CompleteEvaluation(ctx, mustAcquire(t, api, tenantA, int64(in.ID)), done)
		require.NoError(t, err)
		require.False(t, res.EpochMoved)
	}
	// drain polls from a cursor ("" is the start of history) to the head, page by page, and judges
	// every poll write-free. It returns the events and the cursor to resume from.
	drain := func(after string, first int) ([]JournalEvent, string) {
		t.Helper()
		var got []JournalEvent
		before := dbState(t, f)
		for range 50 {
			page, err := api.ReadIntentFeed(ctx, cursors, token, after, false, first)
			require.NoError(t, err)
			require.LessOrEqual(t, len(page.Edges), first)
			for _, e := range page.Edges {
				got = append(got, e.Event)
			}
			after = page.NextCursor
			if !page.HasMore {
				_, err := api.ReadIntentFeed(ctx, cursors, token, "", true, first)
				require.NoError(t, err)
				require.Equal(t, before, dbState(t, f), "a feed poll wrote to the database")
				return got, after
			}
		}
		t.Fatal("the feed never reached its head")
		return nil, ""
	}
	kinds := func(evs []JournalEvent) []string {
		out := make([]string, len(evs))
		for i, ev := range evs {
			out[i] = rollEventOf(ev).String()
		}
		return out
	}

	// Before the roll reaches automation: only the old release serves, and it creates, publishes and
	// evaluates the intent.
	old.run(token, "create", "publish", "eval:OWNER_STANDING="+OwnerStandingQualifies+"+STATUS=CONVERGING")
	first, resume := drain("", 1)
	wantFirst := []string{EventCreated + "=", EventPublished + "=", "OWNER_STANDING=" + OwnerStandingQualifies, "STATUS=CONVERGING"}
	require.Equal(t, wantFirst, kinds(first), "the old release's writes, read by the new release")

	// The roll: old and new pods write the same intent's journals, in turn, across epochs and within one.
	_, err = api.Suspend(ctx, token, nil, person) // new: epoch 2
	require.NoError(t, err)
	_, err = api.Resume(ctx, token, person) // new: epoch 3
	require.NoError(t, err)
	// A new pod serves the reported-state counts: the only rows a v1.12 pod never writes.
	_, err = api.ReadConfigurationCounts(ctx, token, nil)
	require.NoError(t, err)
	old.run(token, "eval:STATUS=SATISFIED") // old, epoch 3
	due()
	newEval(rollEvent{EventStatus, string(intent.StateBlocked) + ":" + intent.StatusNotActivated}) // new, epoch 3
	due()
	old.run(token, "eval:OWNER_STANDING="+OwnerStandingNotQualified+"+STATUS="+StatusCleared, "retire") // old, epoch 3, then 4
	wantRoll := []string{EventSuspended + "=", EventResumed + "=", "STATUS=SATISFIED",
		"STATUS=" + string(intent.StateBlocked) + ":" + intent.StatusNotActivated,
		"OWNER_STANDING=" + OwnerStandingNotQualified, "STATUS=" + StatusCleared, EventRetired + "="}

	// The cursor saved before the roll resumes exactly after it: every event of the roll once, in order.
	rolled, _ := drain(resume, 2)
	require.Equal(t, wantRoll, kinds(rolled), "resumed across the roll from a cursor saved before it")
	// From the start of history, on another page size, the same journal.
	all, _ := drain("", 3)
	require.Equal(t, append(append([]string{}, wantFirst...), wantRoll...), kinds(all), "the whole journal across the roll")
	ids := map[string]bool{}
	for i, ev := range all {
		require.False(t, ids[ev.ID], "event ID %s served twice", ev.ID)
		ids[ev.ID] = true
		require.Equal(t, token, ev.Token)
		if i < len(first) {
			require.Equal(t, first[i].ID, ev.ID)
		} else {
			require.Equal(t, rolled[i-len(first)].ID, ev.ID)
		}
	}
	epochs := make([]int64, len(all))
	for i, ev := range all {
		epochs[i] = ev.Epoch
	}
	require.Equal(t, []int64{0, 1, 1, 1, 2, 3, 3, 3, 3, 3, 4}, epochs, "each writer's events carry the epoch it wrote them in")
}
