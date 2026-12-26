// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestMigrationDiffHarnessHost(t *testing.T) {
	// The schema job can run this suite while verifying PostgreSQL 17.
	t.Setenv("MDIFF_EXPECT_PG_MAJOR", "17")
	scriptPath, err := filepath.Abs("../../../hack/migration-diff.sh")
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ name, override, want string }{
		{"default", "", "127.0.0.1"},
		{"override", "postgres.example.test", "postgres.example.test"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := hostFixtureCommand(t, filepath.ToSlash(scriptPath), tc.override)
			out, err := cmd.CombinedOutput()
			// The stub ends verify when it reaches the integration tests.
			if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 99 {
				t.Fatalf("migration-diff.sh did not reach the integration tests: %v\n%s", err, out)
			}
			var hosts []string
			for _, line := range strings.Split(string(out), "\n") {
				if host, ok := strings.CutPrefix(line, "host="); ok {
					hosts = append(hosts, host)
				}
			}
			want := []string{tc.want, tc.want, tc.want, tc.want} // verify, coverage, both replay parts
			if !slices.Equal(hosts, want) {
				t.Errorf("migrationdiff hosts = %q, want %q", hosts, want)
			}
			markers := regexp.MustCompile(`(?m)^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ migration-diff (start .+|end .+)$`)
			var phases []string
			for _, match := range markers.FindAllStringSubmatch(string(out), -1) {
				phases = append(phases, match[1])
			}
			wantPhases := []string{
				"start verify wall time", "start PostgreSQL setup", "start PostgreSQL readiness", "end PostgreSQL readiness", "end PostgreSQL setup",
				"start verify stage goldens", "start migrationdiff verify", "end migrationdiff verify", "end verify stage goldens",
				"start verify stage coverage", "start migrationdiff coverage", "end migrationdiff coverage", "end verify stage coverage",
				"start verify stage replay", "start migrationdiff replay", "end migrationdiff replay", "end verify stage replay",
				"start verify stage replay_remaining", "start migrationdiff replay", "end migrationdiff replay", "end verify stage replay_remaining",
				"start verify stage migration_tests",
				"start PostgreSQL cleanup", "end PostgreSQL cleanup",
			}
			if !slices.Equal(phases, wantPhases) {
				t.Errorf("phase markers = %q, want %q\n%s", phases, wantPhases, out)
			}
		})
	}
}

// A zero-exit replay command that produced no database verdict must never
// publish a completion output for the matrix.
func TestReplayPartRequiresLiveSummary(t *testing.T) {
	scriptPath, err := filepath.Abs("../../../hack/migration-diff.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, part, nextStage, suppress, status string }{
		{"completed", "replay", "bulk_change", "", "0"},
		{"fleet-completed", "replay-fleet", "fleetpg", "", "0"},
		{"zero-exit-no-replay", "replay", "bulk_change", "1", "0"},
		{"fleet-zero-exit-no-replay", "replay-fleet", "fleetpg", "1", "0"},
		{"nonzero-exit-with-summary", "replay", "bulk_change", "", "1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			output := filepath.Join(t.TempDir(), "outputs")
			cmd := hostFixtureCommand(t, filepath.ToSlash(scriptPath), "", tc.part)
			cmd.Env = append(cmd.Environ(), "NO_REPLAY_SUMMARY="+tc.suppress, "REPLAY_STATUS="+tc.status, "GITHUB_OUTPUT="+output)
			log, err := cmd.CombinedOutput()
			data, readErr := os.ReadFile(output)
			if err == nil || !os.IsNotExist(readErr) {
				t.Fatalf("unfinished verify part: exit %v, output %q, log\n%s", err, data, log)
			}
			if missing := strings.Contains(string(log), "missing or duplicate replay verdict"); missing != (tc.suppress != "") {
				t.Errorf("unexpected summary verdict for %s:\n%s", tc.part, log)
			}
			// The witnesses on replay start independently. FleetPG remains serial.
			wantNext := tc.part == "replay" || (tc.suppress == "" && tc.status == "0")
			if reached := strings.Contains(string(log), "Starting verify stage "+tc.nextStage); reached != wantNext {
				t.Errorf("unexpected next stage for %s:\n%s", tc.part, log)
			}
		})
	}
}

func TestSchemaRequiresLiveTests(t *testing.T) {
	scriptPath, err := filepath.Abs("../../../hack/migration-diff.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, want string }{
		{"clean", ""},
		{"purge", "missing tenant-purge drill pass"},
		{"guest", "missing core/rdb guest pass"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := hostFixtureCommand(t, filepath.ToSlash(scriptPath), "", "schema")
			output := filepath.Join(t.TempDir(), "outputs")
			cmd.Env = append(cmd.Environ(), "SCHEMA_FIXTURE="+tc.name, "GITHUB_OUTPUT="+output)
			out, err := cmd.CombinedOutput()
			receipt, readErr := os.ReadFile(output)
			if tc.want == "" {
				if err != nil || readErr != nil || !strings.Contains(string(receipt), "schema=goldens coverage migration_tests guest rollout_fence instance_logins") {
					t.Fatalf("clean schema fixture: exit %v, receipt %q (%v)\n%s", err, receipt, readErr, out)
				}
				return
			}
			if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 || !strings.Contains(string(out), tc.want) || !os.IsNotExist(readErr) {
				t.Fatalf("schema fixture: exit %v, want %q and no receipt (got %q, %v)\n%s", err, tc.want, receipt, readErr, out)
			}
		})
	}
}

func TestPostgresStageFailureReport(t *testing.T) {
	scriptPath, err := filepath.Abs("../../../hack/migration-diff.sh")
	if err != nil {
		t.Fatal(err)
	}
	const state = "PostgreSQL container state: status=running OOMKilled=false exit_code=0"
	const crash = "PostgreSQL crashed during this stage; the migrations are not judged"
	const noCrash = "PostgreSQL restart evidence: none found in the server log"
	const fatal = "2026-12-23 01:02:03.004 UTC [42] FATAL:  the database system is in recovery mode\n"
	crashLog := strings.Repeat(fatal, 70) +
		"2026-12-23 01:02:03.005 UTC [1] LOG:  server process (PID 37) was terminated by signal 11: Segmentation fault\n" +
		"2026-12-23 01:02:03.005 UTC [1] DETAIL:  Failed process was running: SELECT 'postgresql://fixture'\n" +
		"2026-12-23 01:02:03.005 UTC [37] STATEMENT:  ALTER ROLE fixture PASSWORD\n\t'fixture-verifier'\n" +
		"2026-12-23 01:02:03.005 UTC [1] LOG:  statement: SELECT 'fixture-verifier'\n" +
		"2026-12-23 01:02:03.006 UTC [1] LOG:  all server processes terminated; reinitializing\n" + strings.Repeat(fatal, 120)
	for _, tc := range []struct{ name, schema, log, verdict string }{
		{"clean", "clean", "2026-12-23 01:02:03.004 UTC [1] LOG:  database system is ready to accept connections\n", ""},
		{"stage failure", "purge", fatal, noCrash},
		{"backend crash", "purge", crashLog, crash},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := hostFixtureCommand(t, filepath.ToSlash(scriptPath), "", "schema")
			cmd.Env = append(cmd.Environ(), "SCHEMA_FIXTURE="+tc.schema, "PG_FAILURE_LOG="+tc.log)
			out, err := cmd.CombinedOutput()
			log := string(out)
			if tc.verdict == "" {
				if err != nil || strings.Contains(log, state) || strings.Contains(log, crash) || strings.Contains(log, noCrash) {
					t.Fatalf("successful stage emitted diagnostics: %v\n%s", err, log)
				}
				return
			}
			exit, ok := err.(*exec.ExitError)
			_, report, found := strings.Cut(log, state)
			if !ok || exit.ExitCode() != 1 || !found || !strings.Contains(report, tc.verdict) ||
				!strings.Contains(report, "start PostgreSQL cleanup") {
				t.Fatalf("expected failure diagnostics before cleanup: %v\n%s", err, log)
			}
			if tc.verdict == crash && (!strings.Contains(report, "terminated by signal 11: Segmentation fault") ||
				strings.Contains(report, "STATEMENT:") || strings.Contains(report, "fixture-verifier") ||
				strings.Contains(report, "postgresql://") || strings.Count(report, "FATAL:") > 58) {
				t.Fatalf("expected a bounded, filtered crash window:\n%s", report)
			}
		})
	}
}

func TestMigrationVerifyRequiresPlannedPostgresMajor(t *testing.T) {
	scriptPath, err := filepath.Abs("../../../hack/migration-diff.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, version, want string }{
		{"pg17 job on pg17", "170003", ""},
		{"pg17 job on pg16", "160015", "migration verify expected PostgreSQL 17, but the server reports PostgreSQL 16"},
		{"unreadable server version", "", "could not read PostgreSQL server_version_num"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := hostFixtureCommand(t, filepath.ToSlash(scriptPath), "", "schema")
			output := filepath.Join(t.TempDir(), "outputs")
			cmd.Env = append(cmd.Environ(), "MDIFF_EXPECT_PG_MAJOR=17", "SERVER_VERSION_FIXTURE="+tc.version,
				"GITHUB_OUTPUT="+filepath.ToSlash(output))
			log, err := cmd.CombinedOutput()
			if tc.want == "" {
				if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 99 ||
					!strings.Contains(string(log), "Starting verify stage migration_tests") {
					t.Fatalf("matching server did not reach the test fixture: %v\n%s", err, log)
				}
				return
			}
			if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 ||
				!strings.Contains(string(log), tc.want) || strings.Contains(string(log), "Starting verify stage") {
				t.Fatalf("expected server assertion before running any stage: %v\n%s", err, log)
			}
			if _, err := os.Stat(output); !os.IsNotExist(err) {
				t.Fatalf("wrong server published a receipt: %v", err)
			}
			t.Logf("%s", log)
		})
	}
}

func TestReplayWorkers(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq is required for the real FleetPG count check")
	}
	scriptPath, err := filepath.Abs("../../../hack/migration-diff.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, plant, want string }{
		{"clean", "", ""},
		{"replay fails with a verdict", "replay", "verify workers failed: replay exit 1, witnesses exit 0"},
		{"witness fails with named passes", "permit", "verify workers failed: replay exit 0, witnesses exit 1"},
		{"missing claims witness", "claims", "missing PostgreSQL 16 pass for TestClaimsV20UMCrashReplayAndTenantErasure"},
		{"missing legacy policy witness", "claims-policy", "missing PostgreSQL 16 pass for TestClaimsV20LegacyPolicyIsolation"},
		{"missing claims signer witness", "claims-signer", "missing PostgreSQL 16 pass for TestClaimsV20ActivationSignerOldPodPostgres"},
		{"missing claims owner witness", "claims-dm", "missing PostgreSQL 16 pass for TestClaimsV20DMRequiresReadCommitted"},
		{"missing purge progress witness", "purge-two-slots", "missing PostgreSQL 16 pass for TestPurgeTwoSlotsCompletes"},
		{"missing guard traffic witness", "guard-traffic", "missing PostgreSQL 16 pass for TestMigrationLockContinuousWriters"},
		{"missing orphan sweep witness", "orphan-sweep", "missing PostgreSQL 16 pass for TestAttributeOrphanSweepRunsOnOneReplicaPostgres"},
		{"missing issuer witness", "claims-ota", "missing PostgreSQL 16 pass for TestClaimsV20OTAReplacementPostgres"},
		{"missing off-build issuer witness", "claims-off-ota", "missing PostgreSQL 16 pass for TestClaimsV20OTADormantPostgres"},
		{"missing off-build issuer startup witness", "claims-off-issuer-startup", "missing PostgreSQL 16 pass for TestIssuerRegistryStaysEmptyThroughStartup"},
		{"missing off-build CD witness", "claims-off-cd", "missing PostgreSQL 16 pass for TestClaimsV20CDBrokerDormantPostgres"},
		{"missing writer witness", "writer", "missing PostgreSQL 16 pass for TestClaimsV20CDWriterRaceAndReplay"},
		{"missing purge history witness", "history", "missing PostgreSQL 16 pass for TestClaimsV20CDExternalPurgePostgres"},
		{"missing recovery witness", "claims-cd", "missing PostgreSQL 16 pass for TestClaimsV20CDRecoveryPostgres"},
		{"missing DM owner fixture witness", "claims-dm-fixture", "missing PostgreSQL 16 pass for TestApplyControlOperation"},
		{"missing CD owner fixture witness", "claims-cd-fixture", "missing PostgreSQL 16 pass for TestShadowObservationRestart"},
		{"empty claims fixture list", "claims-empty", "no unit claims fixture tests are listed for backend/services/command-delivery"},
		{"unlisted claims fixture test", "claims-unlisted", "> model TestUnlistedFixture"},
		{"skipped claims owner subtest", "claims-subtest", "--- SKIP: TestShadowObservationBlockers/planted"},
		{"skipped claims signer subtest", "claims-signer-subtest", "--- SKIP: TestClaimsV20ActivationSignerOldPodPostgres/planted"},
		{"missing named witness", "storage", "missing protocol-2 storage PostgreSQL pass for TestFleetExecutionV2PostgresOldPurgePlannerRace"},
		{"missing FleetPG pass", "count", "14 top-level TestFleetPGBulkChange* test(s) passed"},
		{"missing OTA race pass", "ota-count", "15 top-level TestFleetPG* test(s) passed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			output := filepath.Join(dir, "outputs")
			summary := filepath.Join(dir, "summary")
			report := filepath.Join(dir, "reports")
			cmd := hostFixtureCommand(t, filepath.ToSlash(scriptPath), "", "replay")
			cmd.Env = append(cmd.Environ(), "WORKER_FIXTURE="+filepath.ToSlash(dir), "WORKER_PLANT="+tc.plant,
				"GITHUB_OUTPUT="+filepath.ToSlash(output), "GITHUB_STEP_SUMMARY="+filepath.ToSlash(summary),
				"MDIFF_REPORT_DIR="+filepath.ToSlash(report))
			log, err := cmd.CombinedOutput()
			if tc.want == "" {
				if err != nil {
					t.Fatalf("clean run failed: %v\n%s", err, log)
				}
				const want = "replay=replay bulk_change claims_journal effect_permit protocol_storage\nreplay-count=bulk_change=15 fleet_ota=16\n"
				if data, err := os.ReadFile(output); err != nil || string(data) != want {
					t.Fatalf("completion = %q, %v; want %q", data, err, want)
				}
			} else {
				if err == nil || !strings.Contains(string(log), tc.want) {
					t.Fatalf("planted failure: %v; want %q\n%s", err, tc.want, log)
				}
				if _, err := os.Stat(output); !os.IsNotExist(err) {
					t.Fatalf("planted failure wrote completion: %v", err)
				}
			}

			for file, markers := range map[string][]string{
				filepath.Join(report, "replay.log"):    {"replay met witnesses"},
				filepath.Join(report, "witnesses.log"): {"witnesses met replay"},
				filepath.Join(report, "timings.tsv"): {
					"phase\telapsed_ms\tstatus", "image pull", "PostgreSQL readiness", "replay area device-management",
					"replay compare device-management 123\t125\tcomplete",
					"verify stage bulk_change", "replay and witnesses",
				},
				summary: {"| replay compare device-management | 0.375 | complete |", "| verify stage bulk_change |"},
			} {
				data, err := os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				for _, marker := range markers {
					if !strings.Contains(string(data), marker) {
						t.Errorf("%s missing %q\n%s", file, marker, data)
					}
				}
			}
		})
	}
}

func TestMigrationTimingEvents(t *testing.T) {
	events := filepath.Join(t.TempDir(), "events")
	if err := os.WriteFile(events, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MDIFF_TIMING_EVENTS", events)
	migrationProgress("replay", "device-management", "area")()
	migrationProgress("replay", "device-management", "123 compare snapshots")()
	migrationProgress("verify", "device-management", "compare golden")()
	migrationProgress("replay", "device-management", "123 reset schemas")()

	data, err := os.ReadFile(events)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		_, event, ok := strings.Cut(line, "\t")
		if !ok {
			t.Fatalf("invalid timing event %q", line)
		}
		got = append(got, event)
	}
	want := []string{
		"start\treplay area device-management", "end\treplay area device-management",
		"start\treplay compare device-management 123", "end\treplay compare device-management 123",
		"start\tcompare golden device-management", "end\tcompare golden device-management",
	}
	if !slices.Equal(got, want) {
		t.Errorf("timing events = %q, want %q", got, want)
	}
}

func TestMigrationProgressWritesBeforeThePhaseEnds(t *testing.T) {
	log, err := os.CreateTemp(t.TempDir(), "migration-progress")
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	stderr := os.Stderr
	os.Stderr = log
	defer func() { os.Stderr = stderr }()

	end := migrationProgress("replay", "device-management", "123 reapply migration")
	out, err := os.ReadFile(log.Name())
	if err != nil {
		t.Fatal(err)
	}
	const timestamp = `\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ`
	const label = ` migrationdiff replay area=device-management `
	start := timestamp + label + "start 123 reapply migration\n"
	if !regexp.MustCompile("^" + start + "$").Match(out) {
		t.Errorf("during the phase, got %q, want a timestamped start", out)
	}
	end()
	out, err = os.ReadFile(log.Name())
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile("^" + start + timestamp + label + "end 123 reapply migration\n$").Match(out) {
		t.Errorf("after the phase, got %q, want timestamped start and end markers", out)
	}
}

// hostFixtureCommand runs the fixture with these arguments. It goes through a file: Git Bash cuts
// a -c script of this size short.
func hostFixtureCommand(t *testing.T, args ...string) *exec.Cmd {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fixture.sh")
	fixture := strings.Replace(migrationDiffHostFixture, "# AREA_WITNESS_STUBS\n", areaWitnessStubs(t), 1)
	if err := os.WriteFile(path, []byte(fixture), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "bash", append([]string{filepath.ToSlash(path)}, args...)...)
	cmd.Env = append(cmd.Environ(), "MDIFF_EXPECT_PG_MAJOR=16")
	return cmd
}

// harnessWitnessStub supplies fixed pass output. Cases that coordinate workers,
// inject a failure, or inspect tags stay in the shell fixture.
type harnessWitnessStub struct {
	selector string
	passes   []string
}

var harnessWitnessByArea = map[string][]harnessWitnessStub{
	"migrationdiff":     harnessWitnessMigrationdiff,
	"core":              harnessWitnessCore,
	"device-management": harnessWitnessDeviceManagement,
	"user-management":   harnessWitnessUserManagement,
}

func areaWitnessStubs(t *testing.T) string {
	t.Helper()
	var script strings.Builder
	selectors := make(map[string]bool)
	passes := make(map[string]bool)
	for _, area := range slices.Sorted(maps.Keys(harnessWitnessByArea)) {
		stubs := harnessWitnessByArea[area]
		if len(stubs) == 0 {
			t.Fatalf("empty harness witness area %q", area)
		}
		for _, stub := range stubs {
			if stub.selector == "" || selectors[stub.selector] || len(stub.passes) == 0 {
				t.Fatalf("empty or duplicate harness witness stub %q in %s", stub.selector, area)
			}
			selectors[stub.selector] = true
			fmt.Fprintf(&script, "    *'%s'*)\n", stub.selector)
			for _, name := range stub.passes {
				if name == "" || passes[name] {
					t.Fatalf("empty or duplicate harness witness %q in %s", name, area)
				}
				passes[name] = true
				fmt.Fprintf(&script, "      echo \"--- PASS: %s (0.01s)\"\n", name)
			}
			script.WriteString("      ;;\n")
		}
	}
	return script.String()
}

func TestHarnessWitnessFiles(t *testing.T) {
	known := map[string]bool{"core": true, "migrationdiff": true}
	for _, area := range areas {
		known[area.name] = true
	}
	const prefix, suffix = "harness_witness_", "_test.go"
	files, err := filepath.Glob(prefix + "*" + suffix)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		area := strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(file, prefix), suffix), "_", "-")
		if !known[area] || len(harnessWitnessByArea[area]) == 0 {
			t.Errorf("unknown or empty harness witness file %s", file)
		}
	}
	for area := range harnessWitnessByArea {
		file := prefix + strings.ReplaceAll(area, "-", "_") + suffix
		if !slices.Contains(files, file) {
			t.Errorf("missing harness witness file %s", file)
		}
	}
	areaWitnessStubs(t)
}

const migrationDiffHostFixture = `
unset MDIFF_HOST
if [[ -n "$2" ]]; then export MDIFF_HOST="$2"; fi
export MDIFF_IMAGE=fixture MDIFF_LAUNCH=entrypoint
unset DC_F6S_REPORT_DIR
if [[ -z "${WORKER_FIXTURE:-}" ]]; then unset GITHUB_STEP_SUMMARY MDIFF_REPORT_DIR; fi

docker() {
  case "$1" in
    pull|run|rm) return 0 ;;
    exec) if [[ "$*" == *'SHOW server_version_num'* ]]; then printf '%s\n' "${SERVER_VERSION_FIXTURE-160000}"; fi ;;
    port) printf '127.0.0.1:49153\n' ;;
    inspect) [[ "$*" == *OOMKilled* ]] && echo 'status=running OOMKilled=false exit_code=0' ;;
    logs) [[ -v PG_FAILURE_LOG ]] && printf '%s' "$PG_FAILURE_LOG" >&2 ;;
    *) return 1 ;;
  esac
}

if [[ -n "${WORKER_FIXTURE:-}" ]]; then
  # Exercise the pinned pull branch without reaching a registry. The pull
  # helper calls timeout in its own shell, so export both fixture functions.
  MDIFF_IMAGE=fixture@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
  timeout() { shift; "$@"; }
  export -f docker timeout
  if [[ "$WORKER_PLANT" == claims-empty ]]; then
    export CLAIMS_FIXTURE_MANIFEST="$WORKER_FIXTURE/claims-fixture-tests.txt"
    grep -v '^backend/services/command-delivery unit ' "$(dirname "$1")/claims-fixture-tests.txt" > "$CLAIMS_FIXTURE_MANIFEST"
  fi
fi

go() {
  if [[ "$2" == ./verifyplan ]]; then command go "$@"; return; fi
  local status=0
  if [[ -n "${SCHEMA_FIXTURE:-}" && "$1" == test ]]; then
    case "${!#}" in
      ./...)
        if [[ "$SCHEMA_FIXTURE" != purge ]]; then echo '--- PASS: TestPurgeDrillErasesOneTenantAndLeavesTheOther (0.01s)'; fi
        return 0 ;;
      ./rdb/...)
        if [[ "$SCHEMA_FIXTURE" != guest ]]; then
          printf '%s\n' '--- PASS: TestAGuestConnectsToADatabaseItDoesNotOwn (0.01s)' \
            '--- PASS: TestARealMissingDatabaseSurvivesEveryLayerAsOne (0.01s)'
          witness_passes guest-pg ""
        fi
        return 0 ;;
      ./rolloutfence) witness_passes rollout-fence ""; return ;;
      ./schema) witness_passes rollout-fence-migration ""; return ;;
      ./bootstrap) witness_passes instance-logins ""; return ;;
    esac
  fi
  if [[ "$*" == *"-mode replay "* ]]; then
    status="${REPLAY_STATUS:-0}"
    if [[ -n "${WORKER_FIXTURE:-}" ]]; then
      meet_worker replay witnesses || return
      printf '%s\n' \
        $'1.0\tstart\treplay area device-management' \
        $'1.0\tstart\treplay compare device-management 123' \
        $'1.125\tend\treplay compare device-management 123' \
        $'1.125\tstart\treplay compare device-management 456' \
        $'1.375\tend\treplay compare device-management 456' \
        $'1.375\tend\treplay area device-management' >> "$MDIFF_TIMING_EVENTS"
      if [[ "$WORKER_PLANT" == replay ]]; then status=1; fi
    fi
    if [[ -z "${NO_REPLAY_SUMMARY:-}" ]]; then echo "replay   1 migration(s) replay cleanly across 1 area(s); 0 known-bad confirmed still bad; 0 failing"; fi
  fi
  if [[ "$1" == list && -n "${WORKER_FIXTURE:-}" ]]; then
    # The tag adds a file to ./model and to nothing else.
    echo "fixture/config [config_test.go] []"
    if [[ "$3" == *claimsfixture* ]]; then echo "fixture/model [model_test.go owner_test.go] []"; else echo "fixture/model [model_test.go] []"; fi
    return
  fi
  if [[ "$1" == test && "$*" == *' -list '* && -n "${WORKER_FIXTURE:-}" ]]; then
    fixture_list "$4"
    return
  fi
  if [[ "$1" == test && -n "${WORKER_FIXTURE:-}" ]]; then
    witness_test "$@"
    return
  fi
  if [[ "$1" == test || "$1" == build ]]; then return 99; fi
  while (( $# )); do
    if [[ "$1" == -host ]]; then printf 'host=%s\n' "$2"; return "$status"; fi
    shift
  done
  return 1
}

# fixture_names <kind pattern>: this module's tests in the real list.
fixture_names() {
  awk -v m="${PWD#"$ROOT"/}" -v k="^($1)$" '$1 == m && $2 ~ k { print $3 }' "$ROOT/hack/claims-fixture-tests.txt"
}

# fixture_list <tags>: go test -list ./model, with the real list's tests when the tag is on.
fixture_list() {
  echo TestAlwaysThere
  if [[ "$1" == *claimsfixture* ]]; then
    fixture_names 'unit|postgres'
    if [[ "$WORKER_PLANT" == claims-unlisted ]]; then echo TestUnlistedFixture; fi
  fi
  printf 'ok  \tfixture/model\t0.01s\n'
}

# fixture_passes <planted TestName>: every listed test but the planted one passes.
fixture_passes() {
  fixture_names 'unit|postgres' | { grep -vxF -- "$1" || true; } | sed 's/.*/--- PASS: & (0.01s)/'
}

meet_worker() {
  local attempt
  : > "$WORKER_FIXTURE/$1.started"
  for (( attempt = 0; attempt < 100; attempt++ )); do
    if [[ -f "$WORKER_FIXTURE/$2.started" ]]; then
      echo "$1 met $2"
      return 0
    fi
    sleep .05
  done
  echo "$1 could not find $2 running" >&2
  return 1
}

witness_test() {
  local n omit="" count=15
  case "$*" in
    *'^TestMigrationLock'*)
      for suffix in BatchOrder DevicePurge Resumes Successor ContinuousWriters; do
        if [[ "$WORKER_PLANT" == guard-traffic && "$suffix" == ContinuousWriters ]]; then continue; fi
        echo "--- PASS: TestMigrationLock$suffix (0.01s)"
      done
      ;;
# AREA_WITNESS_STUBS
    *'-tags integration,claims_dormant '*'ClaimsV20OTA'*)
      if [[ "$WORKER_PLANT" == claims-off-ota ]]; then omit=TestClaimsV20OTADormantPostgres; fi
      witness_passes claims-dormant-update-management "$omit"
      ;;
    *'-tags integration,claims_dormant '*'TestIssuerRegistry'*)
      if [[ "$WORKER_PLANT" == claims-off-issuer-startup ]]; then omit=TestIssuerRegistryStaysEmptyThroughStartup; fi
      witness_passes claims-dormant-update-management-startup "$omit"
      ;;
    *'-tags integration,claims_dormant '*'ClaimsV20CD'*)
      if [[ "$WORKER_PLANT" == claims-off-cd ]]; then omit=TestClaimsV20CDBrokerDormantPostgres; fi
      witness_passes claims-dormant-command-delivery "$omit"
      ;;
    *'^TestPurgeTwoSlots'*)
      if [[ "$WORKER_PLANT" == purge-two-slots ]]; then omit=TestPurgeTwoSlotsCompletes; fi
      witness_passes purge-two-slots "$omit"
      ;;
    *'^TestFleetPGBulkChange'*)
      meet_worker witnesses replay >&2 || return
      if [[ "$WORKER_PLANT" == count ]]; then count=14; fi
      for (( n = 1; n <= count; n++ )); do
        printf '{"Action":"pass","Test":"TestFleetPGBulkChange%d"}\n' "$n"
      done
      ;;
    *'^TestFleetPG(OTA|Commands)'*)
      count=16
      if [[ "$WORKER_PLANT" == ota-count ]]; then count=15; fi
      for (( n = 1; n <= count; n++ )); do
        printf '{"Action":"pass","Test":"TestFleetPGOTA%d"}\n' "$n"
      done
      ;;
    *'^TestAttributeOrphanSweep'*)
      if [[ "$WORKER_PLANT" == orphan-sweep ]]; then omit=TestAttributeOrphanSweepRunsOnOneReplicaPostgres; fi
      witness_passes attribute-orphan-sweep "$omit"
      ;;
    *'^TestClaimsV20OTA'*)
      if [[ "$WORKER_PLANT" == claims-ota ]]; then omit=TestClaimsV20OTAReplacementPostgres; fi
      witness_passes claims-update-management "$omit"
      ;;
    *'ClaimsV20CD'*)
      case "$WORKER_PLANT" in
        writer) omit=TestClaimsV20CDWriterRaceAndReplay ;;
        history) omit=TestClaimsV20CDExternalPurgePostgres ;;
      esac
      witness_passes claims-command-delivery "$omit"
      # The owner fixture tests exist only under the claimsfixture tag.
      if [[ "$*" == *'-tags integration,claimsfixture '* ]]; then
        case "$WORKER_PLANT" in
          claims-cd) fixture_passes TestClaimsV20CDRecoveryPostgres ;;
          claims-cd-fixture) fixture_passes TestShadowObservationRestart ;;
          *) fixture_passes none ;;
        esac
        if [[ "$WORKER_PLANT" == claims-subtest ]]; then echo "    --- SKIP: TestShadowObservationBlockers/planted (0.00s)"; fi
      fi
      ;;
    *'ClaimsV20DM'*)
      if [[ "$WORKER_PLANT" == claims-dm ]]; then omit=TestClaimsV20DMRequiresReadCommitted; fi
      witness_passes claims-device-management "$omit"
      if [[ "$*" == *'-tags integration,claimsfixture '* ]]; then
        if [[ "$WORKER_PLANT" == claims-dm-fixture ]]; then fixture_passes TestApplyControlOperation; else fixture_passes none; fi
      fi
      ;;
    *'^TestClaimsV20ActivationSigner'*)
      if [[ "$WORKER_PLANT" == claims-signer ]]; then omit=TestClaimsV20ActivationSignerOldPodPostgres; fi
      witness_passes claims-signer "$omit"
      if [[ "$WORKER_PLANT" == claims-signer-subtest ]]; then
        echo "    --- SKIP: TestClaimsV20ActivationSignerOldPodPostgres/planted (0.00s)"
      fi
      ;;
    *'^TestClaimsV20'*)
      case "$WORKER_PLANT" in
        claims) omit=TestClaimsV20UMCrashReplayAndTenantErasure ;;
        claims-policy) omit=TestClaimsV20LegacyPolicyIsolation ;;
      esac
      witness_passes claims-journal "$omit"
      ;;
    *'^TestEffectPermitPostgres'*)
      witness_passes effect-permit "" || return
      if [[ "$WORKER_PLANT" == permit ]]; then return 97; fi
      ;;
    *'^TestFleetExecutionV2Postgres'*)
      if [[ "$WORKER_PLANT" == storage ]]; then omit=TestFleetExecutionV2PostgresOldPurgePlannerRace; fi
      witness_passes protocol-storage "$omit"
      ;;
    *'^TestProviderCreateHidesRowUntilKeyCommitPG'*)
      echo "--- PASS: TestProviderCreateHidesRowUntilKeyCommitPG (0.01s)"
      ;;
    *'^TestResolveProviderCredentialPairPG'*)
      echo "--- PASS: TestResolveProviderCredentialPairPG (0.01s)"
      ;;
    *'^TestChannelPair'*)
      witness_passes notification-channel-pair ""
      ;;
    *) return 99 ;;
  esac
}

# The positive fixture follows the manifest. Each omitted pass is planted by an
# independent hard-coded name so removing that name from the manifest fails the control.
witness_passes() {
  local names name
  names="$(read_witnesses "$1")" || return
  while IFS= read -r name; do
    if [[ "$name" == "$2" ]]; then continue; fi
    if [[ "$name" == */* ]]; then printf '    '; fi
    printf -- '--- PASS: %s (0.01s)\n' "$name"
  done <<<"$names"
}

python3() {
  if [[ -n "${WORKER_FIXTURE:-}" ]]; then return 0; fi
  if [[ -n "${SCHEMA_FIXTURE:-}" && "$1" == */upgrade-overlap.py ]]; then witness_passes upgrade-overlap ""; return; fi
  return 99
}

if [[ -n "${3:-}" ]]; then source "$1" verify "$3"; else source "$1" verify; fi
`
