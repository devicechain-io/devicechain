// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

func runVerify(ctx context.Context, argv []string) error {
	return verifyTo(ctx, argv, os.Stdout)
}

// verifyTo is runVerify writing its report — the per-row lines, the coverage summary
// and any retry the session took — to out, so a test can read what the operator reads.
func verifyTo(ctx context.Context, argv []string, out io.Writer) error {
	fs := flagSetFor("verify")
	var c connection
	c.bind(fs)
	var receipt string
	fs.StringVar(&receipt, "receipt", "", "path to the receipt seed wrote (required)")
	var window time.Duration
	fs.DurationVar(&window, "auth-window", 0,
		"retry budget, measured from the start of verify, for a read refused with 401 or a sign-in the "+
			"platform refused; each retry signs in again. 0 (the default) retries nothing. Only an "+
			"upgrade that replaces the signing key needs one")
	var authoredVia string
	fs.StringVar(&authoredVia, "authored-via", "",
		"when set, every version of the seeded device profile must read exactly this one save door in "+
			"authoredVia. The upgrade drill passes UNKNOWN when the baseline recorded no doors")
	if err := fs.Parse(argv); err != nil {
		return failWith(exitSetup, "%w", err)
	}
	if strings.TrimSpace(receipt) == "" {
		return failWith(exitSetup, "--receipt is required")
	}
	if window < 0 {
		return failWith(exitSetup, "--auth-window %s is negative; 0 is how to allow no retries", window)
	}

	rec, err := readReceipt(receipt)
	if err != nil {
		return err
	}
	// The receipt names the tenant, so honour it over the flag's default —
	// verifying the wrong tenant would report every entity missing, which is a
	// false FINDING rather than a setup error, and the loudest possible way to
	// mislead someone mid-upgrade.
	c.tenant = rec.Tenant
	session := newRotationTolerant(func() signedInQuerier { return c.session(rec.Identity) }, window, out)

	// byName lets a receipt be verified against the current table even if the
	// table has since grown: an entity the receipt does not carry was not seeded
	// by the build that wrote it, and is not this run's business.
	byName := map[string]entity{}
	for _, e := range allEntities() {
		byName[e.Name] = e
	}

	checked := 0
	for _, r := range rec.Entities {
		e, ok := byName[r.Name]
		if !ok {
			// The receipt carries an entity this build does not know how to read.
			// Inconclusive rather than a finding: the tool changed, not the data.
			return failWith(exitSetup, "receipt records %q, which this build of apiprobe cannot read back", r.Name)
		}

		if err := sameSelection(r, e); err != nil {
			return err
		}

		found, err := readRow(ctx, session, c.areaURL(e.Area), e, r.Token, r.Object)
		if err != nil {
			return err
		}

		want, err := canonical(r.Object)
		if err != nil {
			return failWith(exitSetup, "receipt entry %s is unreadable: %w", r.Name, err)
		}
		got, err := canonical(found)
		if err != nil {
			return failWith(exitShape, "read %s returned unparseable JSON: %w", r.Name, err)
		}
		if want != got {
			return failWith(exitMismatch, "%s %q CHANGED across the upgrade:\n   written: %s\n   read:    %s",
				r.Name, r.Token, want, got)
		}

		if r.Name == "building-version" {
			if err := verifyBuilding(ctx, session, c.session(rec.Identity).HTTPClient(c.server), c.areaURL(e.Area), r); err != nil {
				return err
			}
		}
		checked++
		fmt.Fprintf(out, "  ok      %-26s %s\n", r.Name, r.Token)
	}

	if authoredVia != "" {
		n, err := checkAuthoredVia(ctx, session, c.areaURL("device-management"), rec, authoredVia)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "  ok      %-26s %d version(s) read authoredVia [%s]\n", "authored-via", n, authoredVia)
	}

	// The admin-plane rows, as the superuser. After the tenant reads, so a signing key
	// the upgrade replaced has been settled by the time this signs in.
	adminChecked := 0
	if len(rec.Admin) > 0 {
		admin, err := c.adminSession(ctx)
		if err != nil {
			return err
		}
		if adminChecked, err = verifyAdminRows(ctx, admin, c.adminURL(), rec, out); err != nil {
			return err
		}
	}

	// A pass is only worth reading if it says how much it covered. "verified"
	// with no number is how a run that checked nothing reads exactly like one
	// that checked everything.
	fmt.Fprint(out, coverageSummary(rec, checked))
	if len(rec.Admin) > 0 {
		fmt.Fprintf(out, "%d of %d recorded admin-plane rows read back unchanged.\n", adminChecked, len(rec.Admin))
	}
	fmt.Fprint(out, session.settledNote())
	return nil
}

// coverageSummary is what a PASS actually claims, and it is a function rather
// than three Printf calls because it is the only thing standing between "every
// row read back" and a reader taking that as "the API survived".
//
// 🔑 Two different gaps have to reach the same reader, and neither is visible
// from the exit code. The receipt's SKIPPED list is the seed's gap — an upgrade
// drill seeds the OLD release, so entities that release never had were never
// written, and there was no old row to carry forward. The table's own shortfall
// is this build's gap. A run can have both, one, or neither, and the summary has
// to be as true in each case, because by the time anyone reads it the seed's own
// output scrolled past hours earlier.
func coverageSummary(rec Receipt, checked int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n%d of %d recorded rows read back unchanged from tenant %q.\n",
		checked, len(rec.Entities), rec.Tenant)
	if len(rec.Skipped) > 0 {
		fmt.Fprintf(&b, "⚠️  %d entities were never seeded and so are not covered by this pass: %s\n",
			len(rec.Skipped), strings.Join(rec.Skipped, ", "))
	}
	if coveredCreates() < tenantCreateMutations {
		fmt.Fprintf(&b, "⚠️  apiprobe covers %d of %d create mutations; run `apiprobe coverage` for the list.\n",
			coveredCreates(), tenantCreateMutations)
	}
	// Stated separately from the creates, because they are separate claims and the
	// gap that mattered was a full create table beside an empty publish one.
	if len(publishes) < tenantPublishMutations {
		fmt.Fprintf(&b, "⚠️  apiprobe covers %d of %d publish mutations, so a version this pass did not "+
			"write is a frozen snapshot nothing here speaks for.\n",
			len(publishes), tenantPublishMutations)
	}
	return b.String()
}

// readObject pulls the one entity out of a read-back response, in whichever of
// the two shapes the schema serves — and decides what ABSENCE means.
//
// 🔑 THIS IS WHERE exitMissing IS DECIDED, and the two shapes reach it by
// different routes: an empty list, or an explicit null. Both are the platform
// saying "there is nothing under that token", which is the finding. Anything
// else — a key that vanished, a list that became an object — is the QUERY no
// longer matching the schema, and that is exitShape: the row may be perfectly
// intact, and reporting it as data loss sends a reader into the migrations
// hunting for something that was never wrong.
//
// readRow is the whole read-back of one row: the query verify sends and the object it
// compares. The seed calls it too, to record a row whose state settles after its create
// (see entity.Settled), so what the seed records and what verify reads come from one
// function with one selection.
func readRow(ctx context.Context, q querier, url string, e entity, token string, written json.RawMessage) (json.RawMessage, error) {
	// The criteria-addressed reads take their whole variable from the table; the
	// token-addressed ones take it from the receipt. Both are deterministic, which
	// is what lets verify run in a different process from seed with only a receipt.
	readVars := map[string]any{"token": token}
	if e.ReadInput != "" {
		readVars = map[string]any{"c": e.ReadVars}
	}
	if e.ReadAll || e.Singleton {
		// No argument, so no variable: the document declares none.
		readVars = map[string]any{}
	}

	var envelope map[string]json.RawMessage
	if err := q.Query(ctx, url, e.readDoc(), readVars, &envelope); err != nil {
		// 🔴 A verdict the session already reached passes through as it is: a token
		// refused past the window (exitDenied), a sign-in that failed (exitSetup).
		// Wrapping it below would hide it, because codeOf resolves the OUTERMOST
		// code, and a refused token would be reported as a schema that moved.
		var decided *codedError
		if errors.As(err, &decided) {
			return nil, err
		}
		// The server rejected the QUERY. The row may be perfectly intact; a
		// field this tool selects no longer exists on the type. Reporting
		// that as missing data sends a reader into the migrations hunting for
		// something that was never wrong.
		return nil, failWith(exitShape, "read %s %q back: %w", e.Name, token, err)
	}
	return readObject(e, envelope, token, written)
}

func readObject(e entity, envelope map[string]json.RawMessage, token string, written json.RawMessage) (json.RawMessage, error) {
	raw, ok := envelope[e.Read]
	if !ok {
		return nil, failWith(exitShape, "read %s returned no %q key; the query's shape has changed", e.Name, e.Read)
	}

	// A criteria-addressed read arrives inside a search-results envelope. Unwrapping it
	// here rather than in the caller keeps every "what does ABSENCE mean" decision in
	// one function, which is the only reason exitMissing is reliable.
	if e.ReadInput != "" {
		var results struct {
			Results []json.RawMessage `json:"results"`
		}
		if err := json.Unmarshal(raw, &results); err != nil {
			return nil, failWith(exitShape, "read %s returned no results envelope under %q: %w",
				e.Name, e.Read, err)
		}
		if len(results.Results) == 0 {
			return nil, failWith(exitMissing, "%s %q is GONE: the API created it, and the same criteria now match nothing",
				e.Name, token)
		}
		return pickMatch(e, results.Results, token, written)
	}

	// An argument-less read returns every row of its kind, so absence is "no row in the
	// list has the written MatchBy value" — pickMatch's own definition — and never
	// results[0], which would be some other row.
	if e.ReadAll {
		var all []json.RawMessage
		if err := json.Unmarshal(raw, &all); err != nil {
			return nil, failWith(exitShape, "read %s returned a non-list under %q: %w", e.Name, e.Read, err)
		}
		if e.MatchBy == "" {
			return nil, failWith(exitSetup, "%s reads every row back and names no MatchBy, so it cannot pick its own", e.Name)
		}
		if len(all) == 0 {
			return nil, failWith(exitMissing, "%s %q is GONE: the API created it, and %s now lists nothing",
				e.Name, token, e.Read)
		}
		return pickMatch(e, all, token, written)
	}

	// A Publish read decodes as a LIST, like the default: xVersions returns
	// [XVersion!]! newest-first, so found[0] is the version just published. It is only
	// the QUERY that resembles a Single read, not the response.
	if e.Single || e.Singleton {
		if isJSONNull(raw) {
			return nil, failWith(exitMissing, "%s %q is GONE: the API created it, and %s now returns null for that token",
				e.Name, token, e.Read)
		}
		if e.AbsentIfNull != "" {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(raw, &fields); err != nil {
				return nil, failWith(exitShape, "read %s returned a non-object under %q: %w", e.Name, e.Read, err)
			}
			presence, ok := fields[e.AbsentIfNull]
			if !ok {
				return nil, failWith(exitShape, "read %s returned no %q, which its presence is judged by", e.Name, e.AbsentIfNull)
			}
			if isJSONNull(presence) {
				return nil, failWith(exitMissing, "%s %q is GONE: the API created it, and %s now answers with a null %s (none stored)",
					e.Name, token, e.Read, e.AbsentIfNull)
			}
		}
		return raw, nil
	}

	var found []json.RawMessage
	if err := json.Unmarshal(raw, &found); err != nil {
		return nil, failWith(exitShape, "read %s returned a non-list under %q: %w", e.Name, e.Read, err)
	}
	if len(found) == 0 {
		return nil, failWith(exitMissing, "%s %q is GONE: the API created it, and now returns nothing for that token",
			e.Name, token)
	}
	return found[0], nil
}

// sameSelection refuses to compare a recorded object against a read taken with a
// different selection.
//
// 🔴 THE ONE PLACE THIS DRILL CAN LIE IN ITS MOST CONVINCING VOICE. The two halves
// run as DIFFERENT BUILDS of apiprobe — seed before the upgrade, verify after —
// and nothing requires them to agree. Verify reads with the CURRENT build's Fields
// and compares against an Object the seed captured with whatever Fields it had, so
// a selection edited between the two yields objects differing in their KEYS. That
// surfaces as "CHANGED across the upgrade", with a row, a token and a diff: the
// most credible output this tool produces, about the tool.
//
// It happened, in the plainest possible form — the working tree was moved to
// another branch partway through a live run. The build failed loudly that time,
// because the branch had no apiprobe at all. A branch that has one, with one
// field added to one selection, is the same mistake with no noise in it.
//
// exitSetup, not exitMismatch: nothing has been learned about the platform either
// way, and a drill that cannot measure must say so rather than report.
func sameSelection(r Recorded, e entity) error {
	if r.Fields == e.Fields {
		return nil
	}
	return failWith(exitSetup,
		"%s was seeded with a different selection than this build reads back, so the recorded "+
			"object and a fresh read cannot be compared. This is a receipt from another build of "+
			"apiprobe, not a platform that changed.\n   seeded with: %s\n   reads back:  %s",
		r.Name, r.Fields, e.Fields)
}

// pickMatch chooses THIS row out of a results list.
//
// 🔴 results[0] IS NOT GOOD ENOUGH WHEREVER THE CRITERIA CANNOT NARROW TO ONE, and
// facetKeys is exactly that: its criteria carry no key, and the platform declares SYSTEM
// facets alongside the tenant's. Taking the first row would compare the seeded row
// against a system row and report MISMATCH — "a migration rewrote data" — on a perfectly
// healthy instance. So an entity whose criteria cannot pin a row names the field that
// identifies it, and the match is made on the value that was WRITTEN rather than on a
// value invented here.
func pickMatch(e entity, results []json.RawMessage, token string, written json.RawMessage) (json.RawMessage, error) {
	if e.MatchBy == "" {
		// The criteria pinned the row. More than one back means the criteria stopped
		// being a natural key, which is a schema change, not missing data.
		if len(results) > 1 {
			return nil, failWith(exitShape,
				"read %s returned %d rows for criteria that should identify exactly one; the read is no longer a natural key",
				e.Name, len(results))
		}
		return results[0], nil
	}

	var writtenFields map[string]json.RawMessage
	if err := json.Unmarshal(written, &writtenFields); err != nil {
		return nil, failWith(exitShape, "%s: the recorded object is not an object: %w", e.Name, err)
	}
	want, ok := writtenFields[e.MatchBy]
	if !ok {
		return nil, failWith(exitShape,
			"%s: the recorded object has no %q to match on, so the right row cannot be picked out of %d",
			e.Name, e.MatchBy, len(results))
	}

	for _, candidate := range results {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(candidate, &fields); err != nil {
			continue
		}
		if string(fields[e.MatchBy]) == string(want) {
			return candidate, nil
		}
	}
	return nil, failWith(exitMissing,
		"%s %q is GONE: %d row(s) came back and none has %s=%s",
		e.Name, token, len(results), e.MatchBy, string(want))
}
