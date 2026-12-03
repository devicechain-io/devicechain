# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""End-to-end tests of the CLI with real Git landings and a tiny Go workspace."""

import json
import os
from pathlib import Path
import runpy
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch


CLI = Path(__file__).with_name("check-migration-chains.py").resolve()
MARKER = "backend/core/rdb/migrationreg/chain.go"
TOOL = "backend/tools/migrationdiff"
READER = TOOL + "/chaincheck"
SCHEMA = "area/area.go"
ENTRYPOINT = "backend/services/area/main.go"
FIRST = "20240102000000"
SECOND = "20240101000000"
LOW = "20240201000000"
HIGH = "20240301000000"


class RepositoryTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.git("init", "-q")
        self.git("config", "user.name", "Migration Test")
        self.git("config", "user.email", "test@example.invalid")

    def git(self, *args):
        return subprocess.check_output(["git", *args], cwd=self.root, text=True).strip()

    def write(self, name, content):
        path = self.root / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(content, encoding="utf-8")

    def commit(self, message):
        self.git("add", "-A")
        self.git("commit", "-qm", message)
        return self.git("rev-parse", "HEAD")


class ReaderSelectionTests(RepositoryTest):
    def setUp(self):
        super().setUp()
        self.reader_sources = runpy.run_path(str(CLI))["reader_sources"]
        self.dst = self.root / ".git"
        self.undecided = self.reader_sources.__globals__["Undecided"]
        self.write("README", "pre-registry")
        self.base = self.commit("pre-registry")

    def read_from(self, base, reader=READER):
        def git(*args):
            return subprocess.check_output(["git", *args], cwd=self.root)

        with patch.dict(self.reader_sources.__globals__, {"READER": reader, "git": git}):
            return self.reader_sources(base, self.dst)

    def test_fallback_requires_a_pre_registry_base(self):
        sources = self.read_from(self.base)
        self.assertEqual([CLI.parents[1] / READER / name for name in ("main.go", "listing.go", "sources.go")], sources)
        self.write(MARKER, "package migrationreg\n")
        registered = self.commit("register chains")
        with self.assertRaisesRegex(self.undecided, "base commit.*reader"):
            self.read_from(registered)

    def test_relocated_reader_cannot_replace_registered_base_reader(self):
        self.write(MARKER, "package migrationreg\n")
        for name in ("main.go", "listing.go", "sources.go"):
            self.write(READER + "/" + name, "base reader " + name)
        registered = self.commit("register chains and install reader")
        self.assertEqual("base reader main.go", self.read_from(registered)[0].read_text())

        relocated = TOOL + "/relocated-reader"
        (self.root / READER).rename(self.root / relocated)
        self.write(relocated + "/main.go", "candidate reader")
        self.commit("move reader to the candidate's configured reader path")
        with self.assertRaisesRegex(self.undecided, "base commit.*reader"):
            self.read_from(registered, relocated)

    def test_missing_marker_at_registered_base_cannot_reopen_fallback(self):
        self.write(MARKER, "package migrationreg\n")
        self.commit("register chains")
        (self.root / MARKER).unlink()
        removed = self.commit("remove marker")
        with self.assertRaisesRegex(self.undecided, "base commit.*reader"):
            self.read_from(removed)


class LandingTests(RepositoryTest):
    def setUp(self):
        super().setUp()
        self.write("go.work", "go 1.21.0\nuse (\n ./area\n ./" + TOOL + "\n)\n")
        self.write(TOOL + "/go.mod", "module example.invalid/tool\ngo 1.21.0\n")
        self.write("area/go.mod", "module example.invalid/area\ngo 1.21.0\n")
        self.write(TOOL + "/registry.go", """package main
import a "example.invalid/area"
var areas = []area{{name: "area", migrations: a.Migrations}}
var fleetAreas = []area{}
""")
        self.write_wiring("area", "area")
        self.schema([FIRST, SECOND])
        self.base = self.commit("unregistered chain with an order inversion")

    def write_wiring(self, area, package, migrations="a.Migrations"):
        self.write(f"backend/services/{area}/main.go", f"""package main
import a "example.invalid/{package}"
func main() {{ _ = struct{{ Migrations []*a.Migration }}{{Migrations: {migrations}}} }}
""")

    def schema(self, legacy, registered=None):
        def entries(ids):
            return ", ".join("{ID: " + json.dumps(i) + "}" for i in ids)

        src = "package area\n"
        if registered == "embedded":
            src += 'import _ "embed"\n'
        src += "type migration struct { ID string }\n"
        src += "type Migration = migration\n"
        src += "var legacy = []*migration{" + entries(legacy) + "}\n"
        if registered is None:
            src += "var Migrations = legacy\n"
        else:
            src += """type chain struct{}
var MigrationChain chain
func (chain) Area() string { return "area" }
func (chain) Legacy() []*migration { return legacy }
func (chain) Assemble() ([]*migration, error) { return assembled, nil }
"""
            if registered == "embedded":
                src += """//go:embed tail.txt
var tail string
var assembled = append(append([]*migration{}, legacy...), &migration{ID: tail})
"""
            else:
                src += "var assembled = append(append([]*migration{}, legacy...), []*migration{" + entries(registered) + "}...)\n"
            src += "var Migrations = append([]*migration(nil), assembled...)\n"
        self.write(SCHEMA, src)

    def cutover(self, legacy=(FIRST, SECOND), name="area"):
        self.write(MARKER, "package migrationreg\n")
        self.schema(legacy, [])
        self.write(SCHEMA, (self.root / SCHEMA).read_text().replace('return "area"', f'return "{name}"'))
        self.write_wiring(name, "area")
        self.write(TOOL + "/registry.go", f"""package main
import a "example.invalid/area"
var areas = []area{{{{name: "{name}", migrations: a.Migrations, chain: a.MigrationChain}}}}
var fleetAreas = []area{{}}
""")
        # A changed emitter can print an unchanged, plausible chain even if the
        # migrations actually shipped by the area changed.
        self.write(TOOL + "/main.go", """package main
import "fmt"
func main() { fmt.Print("chain\\tarea\\t%s\\nchain\\tarea\\t%s\\nlegacy\\tarea\\t%s\\nlegacy\\tarea\\t%s\\n") }
""" % (FIRST, SECOND, FIRST, SECOND))
        for source in ("main.go", "listing.go", "sources.go"):
            path = READER + "/" + source
            self.write(path, (CLI.parents[1] / path).read_text(encoding="utf-8"))
        return self.commit("cut over")

    def check(self, result, base=None, head="HEAD", contains=None, event=None):
        args = ["--base", base or self.base, "--head", head] if event is None else ["--github-event"]
        env = dict(os.environ)
        if event is not None:
            self.write(".git/event.json", json.dumps(event[1]))
            env.update(GITHUB_EVENT_NAME=event[0], GITHUB_EVENT_PATH=str(self.root / ".git/event.json"),
                       GITHUB_SHA=self.git("rev-parse", head))
        run = subprocess.run([sys.executable, str(CLI), *args], cwd=self.root, env=env,
                             capture_output=True, text=True, timeout=180)
        output = run.stdout + run.stderr
        self.assertEqual(result, run.returncode, output)
        if contains:
            self.assertIn(contains, output)

    def test_cutover_reads_base_even_if_candidate_emitter_lies(self):
        self.cutover()
        self.check(0)
        self.git("reset", "--hard", self.base)
        self.cutover((FIRST,))
        self.check(1, contains=SECOND)

    def test_cutover_requires_base_area_inventory(self):
        self.cutover(name="other")
        self.check(1, contains="area area")

    def test_two_landing_insertion_and_embedded_inputs(self):
        cutover = self.cutover()
        self.schema([FIRST, SECOND], "embedded")
        self.write(".gitattributes", "area/tail.txt export-ignore\n")
        self.write("area/tail.txt", HIGH)
        first = self.commit("land higher ID")
        self.schema([FIRST, SECOND], [LOW, HIGH])
        (self.root / SCHEMA).rename(self.root / "area/migration-\u00e9.go")
        head = self.commit("insert lower ID before the landed ID")
        self.check(0, cutover, first)
        self.check(1, cutover, contains=HIGH)
        self.check(1, event=("merge_group", {"merge_group": {"base_sha": cutover, "head_sha": head}}))
        self.git("reset", "--hard", first)
        self.write("area/tail.txt", LOW)
        self.commit("change only the embedded ID")
        self.check(1, cutover, contains=HIGH)

    def test_two_merge_commits_check_each_landing_for_merge_group_and_push(self):
        self.cutover()
        schema = (self.root / SCHEMA).read_text().split("var assembled =")[0]
        schema = schema.replace("package area\n", 'package area\nimport "sort"\n')
        schema = schema.replace("return assembled, nil", "return assemble(), nil")
        self.write(SCHEMA, schema + """var tail []*migration
func (chain) Register(m *migration) *migration {
    tail = append(tail, m)
    return m
}
func assemble() []*migration {
    ordered := append([]*migration(nil), tail...)
    sort.Slice(ordered, func(i, j int) bool { return ordered[i].ID < ordered[j].ID })
    return append(append([]*migration(nil), legacy...), ordered...)
}
var Migrations []*migration
func init() { Migrations = assemble() }
""")
        base = self.commit("enable independent fixture registrations")
        for branch, migration_id in (("higher", HIGH), ("lower", LOW)):
            self.git("checkout", "-qb", branch, base)
            self.write(f"area/{branch}.go", f"""package area
var _ = MigrationChain.Register(&migration{{ID: "{migration_id}"}})
""")
            self.commit(f"register the {branch} ID in its own PR")
        self.git("checkout", "-qb", "queue", base)
        self.git("merge", "--no-ff", "-qm", "land higher ID", "higher")
        first = self.git("rev-parse", "HEAD")
        self.check(0, event=("merge_group", {"merge_group": {"base_sha": base, "head_sha": first}}))
        self.git("merge", "--no-ff", "-qm", "land lower ID", "lower")
        head = self.git("rev-parse", "HEAD")
        second_edge = f"{first[:12]}..{head[:12]}"
        self.check(1, contains=second_edge, event=("merge_group", {"merge_group": {"base_sha": base, "head_sha": head}}))
        self.check(1, contains=second_edge, event=("push", {"before": base, "after": head}))

    def test_removing_then_restoring_marker_still_fails(self):
        self.cutover()
        (self.root / MARKER).unlink()
        self.commit("remove registry marker")
        self.write(MARKER, "package migrationreg\n")
        self.commit("restore registry marker")
        self.check(2, contains="registry marker")

    def test_second_parent_and_shallow_history_are_undecided(self):
        self.git("checkout", "-qb", "side")
        self.write("side", "side branch")
        side = self.commit("side branch")
        self.git("checkout", "-qb", "landing", self.base)
        self.cutover()
        self.git("merge", "--no-ff", "-qm", "merge side", side)
        self.check(2, side, contains="first-parent")
        self.write(".git/shallow", self.git("rev-parse", "HEAD") + "\n")
        self.check(2, contains="shallow")

    def test_listing_failure_is_undecided(self):
        cutover = self.cutover()
        self.write(SCHEMA, "package area\nthis cannot build\n")
        self.commit("break listing")
        self.check(2, cutover)

    def test_candidate_cannot_replace_the_reader_used_to_check_it(self):
        cutover = self.cutover()
        self.write(READER + "/main.go", "package main\nfunc main() {}\n")
        self.schema([FIRST], [])
        self.commit("replace the candidate reader and remove a migration")
        self.check(1, cutover, contains=SECOND)

    def test_service_wiring_cannot_shorten_the_chain(self):
        cutover = self.cutover()
        self.write_wiring("area", "area", "a.Migrations[:1]")
        self.commit("wire a shorter service chain")
        self.check(2, cutover, contains="production migration wiring")

    def test_service_entrypoint_cannot_move_without_a_witness(self):
        cutover = self.cutover()
        moved = self.root / "backend/services/area/cmd/area/main.go"
        moved.parent.mkdir(parents=True)
        (self.root / ENTRYPOINT).rename(moved)
        self.commit("move the service entrypoint")
        self.check(2, cutover, contains="main.go")

    def test_production_slice_must_contain_the_assembled_objects(self):
        cutover = self.cutover()
        schema = (self.root / SCHEMA).read_text().replace(
            "append([]*migration(nil), assembled...)",
            f'[]*migration{{{{ID: "{FIRST}"}}, {{ID: "{SECOND}"}}}}')
        self.write(SCHEMA, schema)
        self.commit("replace production migrations with different objects sharing the same IDs")
        self.check(2, cutover, contains="Migrations differs from assembly")

    def test_registered_predecessor_rejects_a_coordinated_frozen_prefix_edit(self):
        cutover = self.cutover()
        manifest = "area/testdata/frozen-migration-ids.txt"
        self.write(manifest, f"{FIRST}\n{SECOND}\n")
        base = self.commit("record the registered chain's manifest")
        self.check(0, cutover, base)
        self.schema([FIRST, SECOND, LOW], [])
        self.write(manifest, f"{FIRST}\n{SECOND}\n{LOW}\n")
        self.commit("append the same third legacy ID to the constructor list and manifest")
        self.check(1, base, contains="frozen legacy prefix changed")

    def test_conditional_registration_is_refused_before_build(self):
        cutover = self.cutover()
        self.write("area/register_windows.go", "package area\nvar _ = MigrationChain.Register(nil)\n")
        self.commit("register from a platform-only file")
        self.check(2, cutover, contains="unconditional production file")

    def test_push_event_requires_endpoints(self):
        head = self.cutover()
        self.check(0, event=("push", {"before": self.base, "after": head}))
        self.check(2, event=("push", {"after": head}), contains="before")
        self.check(2, event=("merge_group", {"merge_group": {"base_sha": self.base}}), contains="head_sha")

    def test_pull_request_requires_the_event_parents_in_order(self):
        self.git("checkout", "-qb", "pr")
        pr = self.cutover()
        self.git("checkout", "-qb", "target", self.base)
        self.git("merge", "--no-ff", "-qm", "synthetic test merge", pr)
        event = {"pull_request": {"base": {"sha": self.base}, "head": {"sha": pr}}}
        self.check(0, event=("pull_request", event))
        event["pull_request"]["head"]["sha"] = self.base
        self.check(2, event=("pull_request", event), contains="two parents")

    def test_pull_request_accepts_a_test_merge_built_on_a_newer_base(self):
        # GitHub builds the test merge on the base branch's current tip, while
        # pull_request.base.sha is the base as of the PR's last update.
        self.git("checkout", "-qb", "pr")
        pr = self.cutover()
        self.git("checkout", "-qb", "target", self.base)
        self.write("unrelated.txt", "main moved on\n")
        self.commit("the base branch moves after the PR was opened")
        self.git("merge", "--no-ff", "-qm", "synthetic test merge on the newer base", pr)
        event = {"pull_request": {"base": {"sha": self.base}, "head": {"sha": pr}}}
        self.check(0, event=("pull_request", event))

    def test_pull_request_refuses_an_event_base_the_merge_does_not_descend_from(self):
        self.git("checkout", "-qb", "pr")
        pr = self.cutover()
        self.git("checkout", "-qb", "elsewhere", self.base)
        self.write("elsewhere.txt", "history the test merge never saw\n")
        stray = self.commit("a commit on unrelated history")
        self.git("checkout", "-qb", "target", self.base)
        self.git("merge", "--no-ff", "-qm", "synthetic test merge", pr)
        event = {"pull_request": {"base": {"sha": stray}, "head": {"sha": pr}}}
        self.check(2, event=("pull_request", event), contains="does not descend")

    def test_cutover_with_an_explicit_empty_legacy_prefix_for_a_new_area(self):
        cutover = self.cutover()
        self.write("new-area/go.mod", "module example.invalid/newarea\ngo 1.21.0\n")
        self.write("new-area/area.go", """package newarea
type migration struct { ID string }
type Migration = migration
type chain struct{}
var MigrationChain chain
var assembled = []*migration{{ID: "%s"}}
var Migrations = append([]*migration(nil), assembled...)
func (chain) Area() string { return "new-area" }
func (chain) Legacy() []*migration { return nil }
func (chain) Assemble() ([]*migration, error) { return assembled, nil }
""" % LOW)
        self.write("go.work", (self.root / "go.work").read_text() + "use ./new-area\n")
        self.write_wiring("new-area", "newarea")
        registry = (self.root / TOOL / "registry.go").read_text()
        self.write(TOOL + "/registry.go", registry.replace("var areas", 'import n "example.invalid/newarea"\nvar areas')
                   .replace('chain: a.MigrationChain}}', 'chain: a.MigrationChain}, {name: "new-area", migrations: n.Migrations, chain: n.MigrationChain}}'))
        self.commit("add an area without historical migrations")
        self.check(0, cutover)


if __name__ == "__main__":
    unittest.main()
