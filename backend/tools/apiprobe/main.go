// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Command apiprobe writes one of every entity the platform's tenant API can
// create, and later proves that every one of them still reads back the way it
// was written.
//
// # WHY IT EXISTS
//
// Two gaps, and one tool closes both because they are the same measurement taken
// at two moments.
//
// The first is BREADTH. The load-test harness drives one path very hard —
// ingest, then detection, then a command round trip — with real oracles, and it
// has found real platform defects. What it does not do is touch most of the API:
// device types and their versioned profiles, the relationship graph, groups,
// customers, areas, assets, dashboards, connectors, notification policies. A
// release can break `createDeviceProfile` outright and every existing gate stays
// green, because nothing else asks for one.
//
// The second is UPGRADE. `hack/migration-diff.sh verify` compares
// `pg_dump --schema-only`, so it captures no ROWS — a migration that creates
// every column correctly and rewrites, truncates or drops data passes with every
// area green. The only way to see that is to write rows through the real API
// before an upgrade and read them back through the real API after it.
//
// # WHAT IT PROVES, AND WHAT IT DOES NOT
//
// It proves: every entity this tool knows how to create was created by the
// deployed platform, survived whatever happened between seed and verify, and is
// still returned by the same query with the same field values.
//
// It does NOT prove anything about an entity it does not know how to create. The
// table in entities.go is therefore the coverage claim, and it is written as
// DATA precisely so that a missing entity is an absent row somebody can count
// rather than absent code nobody can see. `apiprobe coverage` prints it.
//
// 🔴 AND UNTIL `readsweep` IT PROVED NOTHING ABOUT ANYTHING DERIVED FROM A WRITE.
// Every read-back in the table is "fetch the row I just wrote, by its token" — 24
// queries against a served surface of about 124. So the claim was always the
// narrower one: EVERY ROW YOU WROTE READS BACK UNCHANGED, not "the instance still
// works". #838 sat in that gap. The geometry archive shipped with no backfill, an
// upgraded instance stopped matching geofence rules, and the fence ROW was
// untouched — so the round trip was spotless and the drill passed with the defect
// live in its database. Seeding another entity would not have helped: a round trip
// of one's own writes cannot see a derived artifact go stale. readsweep.go is the
// other half, and it derives its list from the served schema rather than a table,
// because the hand-written half is the half that was complete and still missed it.
//
// The table sweep also uses stringmetric to exercise one device's state
// projection. The load harness owns broader device-plane coverage.
//
// # THE RULE THIS IS BUILT AROUND
//
// Borrowed from the A0 HA rig and the A5 restore drill, and it is why the exit
// codes below are an interface rather than an implementation detail: a check is
// worth nothing until it has been shown to FAIL. A verify that reports success
// against an instance where a seeded row was deleted is not a check, and the only
// way a rig can tell the difference is if "the row is gone" exits differently
// from "the API would not answer".
//
// That distinction is the whole reason exitMissing, exitMismatch, exitShape and
// exitUnreadable are four codes and not one. They correspond to four genuinely
// different upgrade defects — data dropped, data rewritten, a field removed from
// the schema, and a stored shape the new release can no longer make sense of —
// and an upgrade rig that cannot tell them apart would report the third as the
// first and send somebody hunting through migrations for a resolver change.
// exitDenied is kept apart from all four for the same reason: a token the upgraded
// platform would not accept says nothing about the row it was refused on, because
// that query was never evaluated, and reporting it as exitShape told a reader the
// schema had moved. Rows verify read before the refusal did read back unchanged (their
// `ok` lines are printed); nothing is claimed about the rows after it.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
)

// Exit codes. These ARE the interface: hack/upgrade-rig.sh sources them from
// `apiprobe codes` rather than hard-coding the numbers, so that renumbering one
// cannot leave a negative control silently asserting the wrong outcome forever.
const (
	exitOK = 0

	// exitSetup is every INCONCLUSIVE outcome: bad flags, an unreachable
	// ingress, a login that failed, a tenant that does not exist. It is never a
	// verdict about the data, and a negative control that produces it has proved
	// nothing — it would exit 1 just as happily against a perfectly good
	// instance, or a broken one.
	exitSetup = 1

	// exitMissing means the entity the receipt records is NOT THERE. This is the
	// expected result of the rig's deletion control, and the signature of a
	// migration that dropped rows.
	exitMissing = 2

	// exitMismatch means the entity is there and a field differs from what was
	// written. The signature of a migration that rewrote data — the failure that
	// a schema-only diff cannot see at all.
	exitMismatch = 3

	// exitRefused means a CREATE was refused during seed. Distinct from the two
	// above because it is a verdict about the API rather than about the data: a
	// validation rule that tightened, a required field that appeared, an input
	// that was renamed.
	exitRefused = 4

	// exitShape means the read-back QUERY itself was rejected — a field this
	// tool selects no longer exists on the type. Distinct from exitMissing
	// because the row may be perfectly intact; it is the SCHEMA that moved, and
	// reporting that as missing data would send a reader into the migrations
	// looking for something that was never there.
	exitShape = 5

	// exitUnreadable means a door the platform SERVES returned an error after the
	// upgrade. Distinct from every code above: the row is present and unchanged (verify
	// says so), the query is valid against the served schema (the sweep built it FROM
	// that schema), and a client still cannot read it. That combination points at a
	// stored shape the new release can no longer make sense of — a snapshot naming rows
	// that were never migrated, a document decoded into a struct that moved — which is
	// the one class an upgrade introduces and a fresh install cannot.
	exitUnreadable = 6

	// exitCoverage means THIS TOOL's coverage claim is false: a tenant-scoped table the
	// platform has holds no row for the seeded tenant, or an exemption says a table
	// should be empty and it is not. Distinct from every code above because it is a
	// verdict about the INSTRUMENT, not about the instance — the drill is measuring
	// less than it says it does, and the fix is in entities.go rather than in a
	// migration. Reporting it as a data finding would send somebody hunting for a
	// defect that is not there; reporting it as exitSetup would file it as
	// inconclusive, which is exactly what it is not.
	exitCoverage = 7

	// exitDenied means the upgraded platform refused a FRESHLY SIGNED-IN identity's
	// token with HTTP 401 — at once, or past the retry window verify was given for an
	// upgrade that replaces the signing key. Distinct from exitShape because the query
	// was never evaluated: nothing is known about the schema or the row, only that
	// authentication across the upgrade did not settle — a key set that never
	// publishes the new key, a validator that never refetches.
	exitDenied = 8
)

const usage = `apiprobe — write one of every creatable entity, then prove it reads back unchanged.

  apiprobe seed     --instance <id> --receipt <path> [flags]
        Create one of every entity in the coverage table, with deterministic
        literal values, and write the receipt verify will read.
        --baseline-schemas <dir>  a backend/services tree from the release being
        seeded; entities that release cannot express are SKIPPED by name instead
        of being refused mid-run. This is what lets a drill seed an OLD version
        with a table built from the new one.
        --wait-building-writes  wait up to 90s for the building writer pod
        inventory to settle, retrying only a refusal before creation.
        --idp-issuer <url>  an https identity provider the INSTANCE can reach (it
        fetches the discovery document, through its egress guard); seeds a single
        sign-on connection as the superuser, left disabled. Without it the
        connection is skipped by name and the table sweep reports the tables it
        feeds as uncovered. --idp-client-id and --idp-domain have defaults.

  apiprobe verify   --receipt <path> [flags]
        Read every entity on the receipt back through the same API and compare
        it field by field.
        --auth-window <duration>  a retry budget, measured from the start of
        verify, for a read refused with 401 or a sign-in the platform refused;
        each retry signs in again and is printed with its elapsed time. The first
        seconds of an upgrade that REPLACES the signing key can refuse a valid
        token while the old user-management pod stops. Default 0: no retries, the
        first 401 exits DENIED.
        --authored-via <DOOR>  also require every version of the seeded device
        profile to read exactly [DOOR] in authoredVia (MISMATCH otherwise). The
        upgrade drill passes UNKNOWN when the baseline recorded no save doors.

  apiprobe readsweep --receipt <path> --schemas <dir> [flags]
        Call every door the DEPLOYED release's schemas serve that this tool can
        supply arguments for, and require that none ERRORS. Wider and shallower
        than verify: verify proves the rows you wrote are unchanged, this proves
        nothing the platform serves about them has become unreadable. The list is
        derived from the served SDL, so a door a later release adds is swept
        without anyone remembering it; a door that is skipped is named, with the
        reason.

  apiprobe tablesweep --dsn <conn> [--tenant <token>]
        Run seed and stringmetric for this tenant first. The sweep waits up to
        three minutes for asynchronous writes and reports the final scan.
        Ask the DATABASE whether "one of every entity" is true: every tenant-scoped
        table must hold a row for the seeded tenant, or carry a written exemption.
        The set of tables is derived from the PostgreSQL catalog by core/tenantpurge,
        not listed here, so an area added later is swept without anyone remembering
        it. This is the only subcommand that does not go through the API — no query
        returns "the rows you did not create", so the claim is unobservable from the
        client side.

  apiprobe tamper   --receipt <path> --mode delete|modify [flags]
        THE NEGATIVE CONTROL. Break one seeded entity on purpose — delete it, or
        rewrite a field verify compares — and confirm through verify's own query
        that the damage is visible. A verify that has never been shown to fail is
        not a check, and this is what shows it.

  apiprobe coverage [--baseline-schemas <dir>]
        Print the coverage table: which entities this tool creates, which service
        each belongs to, and what the controls break. This is the tool's coverage
        CLAIM — read it before believing a green run means the API is covered.
        With a baseline, also print what a drill from that release would SKIP.

  apiprobe ssobaseline --baseline-schemas <dir>
        Print "supported" or "unsupported: <reason>": whether a seed against that
        release will write the single sign-on connection (admin plane). A rig asks
        before the baseline install, so it stands up the stub identity provider only
        when the baseline can use it.

  apiprobe signerbaseline --baseline-schemas <dir>
        Print "supported" or "unsupported: <reason>": whether a seed against that
        release signs the artifact it assigns. Only for "unsupported" does the
        assignment need the instance to allow unverified artifacts, so a rig asks
        before it makes that edit.

  apiprobe attrwrite --receipt <file> [--url <graphql>] [--count N] [--key K] [--delete]
        Rewrite the seeded device's attribute with the value it already holds, N times,
        signed in as the seed's tenant identity. --url sends the writes to one pod rather
        than the ingress. The upgrade drill's attrlock phase uses it to drive a
        previous-release pod and a current one at the same device. --key writes another
        SHARED key; --delete deletes it instead, and each delete must find the row.

  apiprobe purgetenant seed --tenant <token> --out <file> [--keys N] [--intents N]
  apiprobe purgetenant delete --state <file> [--user-url <base>]
        The attrguard phase's tenant purge. seed: a throwaway tenant with one device and
        N SHARED attributes, through the instance; --intents adds that many DRAFT intents
        in the automation area, for the automation stage. delete: as the superuser, at --user-url
        (user-management's base URL, so one pod) when given, remove the tenant
        administrator's membership and deleteTenant. The rig judges the erasure in SQL.

  apiprobe bulkchange <action> ...
        The upgrade drill's bulk-change phase: seed a drill fleet on a profile of its own, plan,
        create and start a bulk change through ONE pod (--url), write and delete through a
        baseline pod, publish the devices' APPLIED reports, read every line, and judge the lines,
        the redaction of deleted devices and every recorded prior. Also attrload, the P-1
        interactive load. Actions are listed at the top of bulkchange.go.

  apiprobe stringmetric --receipt <file> --schemas <dir> [--events-url <url>] [--control read-value]
        The STRING metric phase, gated on what --schemas (the DEPLOYED release's tree) serves.
        A target that serves the text producer: declare a STRING metric, post a text reading over
        the HTTP ingress, read it back through latestMeasurements and measurementEvents (textValue
        set, value null) and require an aggregate over it to be refused. A target that does not
        (v1.9): require the declaration to be REFUSED. --control read-value plants the defect of a
        probe that reads value, and the phase must then fail.

  apiprobe reviewroll seed|bind|approve|publish --receipt <file> --state <file> [--profile legacy|bound]
        The upgrade drill's review-roll phase. seed (on the baseline; needs the superuser
        password): a second person with an authenticator, two protected profiles with a draft,
        and one review approved by the previous release. bind (after the upgrade): a review of
        the other profile approved by the upgraded release and a second one left pending.
        approve and publish send one request and print {"http":N,"body":...}; the rig judges it.

  apiprobe intentspec publishable|mismatched
        Print an intent spec aimed at the target the seed leaves publishable: the seeded
        dynamic group's version 1 and the configuration key the seeded profile declares.
        'publishable' sets the key at its declared type, so a publish on an instance that
        serves the observation seam goes through; 'mismatched' sets it at a type no member
        declares, which a target with members refuses DECLARED_TYPE_MISMATCH.

  apiprobe areas
        Print the functional areas the table writes to, one per line, so a rig can
        deploy them. Not every one is in the 'default' profile.

  apiprobe codes
        Print the exit codes as shell assignments, for a rig to source.

Common flags:
  --server        instance ingress host (and :port)          (default localhost)
  --scheme        http or https                              (default http)
  --tenant        tenant token to write under                (default apiprobe)
  --admin-email   superuser identity that creates the tenant
  --admin-password
                  superuser password; no default (else $DC_ADMIN_PASSWORD). It is
                  generated per instance: Secret dci-<id>/dci-<id>-superuser, key password
`

func printExitCodes() {
	fmt.Printf("APIPROBE_EXIT_OK=%d\n", exitOK)
	fmt.Printf("APIPROBE_EXIT_SETUP=%d\n", exitSetup)
	fmt.Printf("APIPROBE_EXIT_MISSING=%d\n", exitMissing)
	fmt.Printf("APIPROBE_EXIT_MISMATCH=%d\n", exitMismatch)
	fmt.Printf("APIPROBE_EXIT_REFUSED=%d\n", exitRefused)
	fmt.Printf("APIPROBE_EXIT_SHAPE=%d\n", exitShape)
	fmt.Printf("APIPROBE_EXIT_UNREADABLE=%d\n", exitUnreadable)
	fmt.Printf("APIPROBE_EXIT_COVERAGE=%d\n", exitCoverage)
	fmt.Printf("APIPROBE_EXIT_DENIED=%d\n", exitDenied)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(exitSetup)
	}

	var err error
	switch os.Args[1] {
	case "seed":
		err = runSeed(ctx, os.Args[2:])
	case "verify":
		err = runVerify(ctx, os.Args[2:])
	case "readsweep":
		err = runReadSweep(ctx, os.Args[2:])
	case "tablesweep":
		err = runTableSweep(ctx, os.Args[2:])
	case "tamper":
		err = runTamper(ctx, os.Args[2:])
	case "stringmetric":
		err = runStringMetric(ctx, os.Args[2:])
	case "reviewroll":
		err = runReviewRoll(ctx, os.Args[2:])
	case "attrwrite":
		err = runAttrWrite(ctx, os.Args[2:])
	case "purgetenant":
		err = runPurgeTenant(ctx, os.Args[2:])
	case "bulkchange":
		err = runBulkChange(ctx, os.Args[2:])
	case "ssobaseline":
		err = runSSOBaseline(os.Args[2:])
	case "signerbaseline":
		err = runSignerBaseline(os.Args[2:])
	case "coverage":
		err = runCoverage(os.Args[2:])
	case "intentspec":
		err = runIntentSpec(os.Args[2:])
	case "areas":
		printAreas()
		return
	case "codes":
		printExitCodes()
		return
	case "-h", "--help", "help":
		fmt.Print(usage)
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", os.Args[1], usage)
		os.Exit(exitSetup)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "\napiprobe %s: %v\n", os.Args[1], err)
		os.Exit(codeOf(err))
	}
}

func flagSetFor(name string) *flag.FlagSet {
	return flag.NewFlagSet("apiprobe "+name, flag.ContinueOnError)
}

func runCoverage(argv []string) error {
	fs := flagSetFor("coverage")
	var baselineDir string
	fs.StringVar(&baselineDir, "baseline-schemas", "",
		"also report which entities a seed against this `backend/services` tree would skip")
	if err := fs.Parse(argv); err != nil {
		return failWith(exitSetup, "%w", err)
	}
	var base *baseline
	if strings.TrimSpace(baselineDir) != "" {
		var err error
		if base, err = loadBaseline(baselineDir); err != nil {
			return err
		}
	}
	printCoverage(base)
	return nil
}
