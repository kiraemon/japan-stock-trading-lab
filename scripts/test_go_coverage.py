"""Check that the two coverage metrics apply the same exclusions."""

from contextlib import redirect_stderr, redirect_stdout
from io import StringIO
import json
import os
import sys
from hashlib import sha256
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest

from unittest.mock import patch

import go_coverage
from go_coverage import ARCHIVED_RESEARCH, ROOT, scoped_branches, statement_coverage, statement_exclusions, verify_paper_demo_record


class CoverageScopeTests(unittest.TestCase):
    def test_only_listed_source_files_are_excluded(self):
        packages = [
            {"Dir": str(ROOT / package), "ImportPath": f"example.test/{package}",
             "GoFiles": sorted(files) + ["shared.go", "new_study.go"]}
            for package, files in ARCHIVED_RESEARCH.items()
        ]
        excluded = statement_exclusions(packages)
        self.assertIn("example.test/cmd/kabu-research/study.go", excluded)
        self.assertNotIn("example.test/cmd/kabu-research/shared.go", excluded)
        self.assertNotIn("example.test/cmd/kabu-research/new_study.go", excluded)
        with self.assertRaisesRegex(ValueError, "absent from"):
            statement_exclusions(packages[1:])

    def test_statement_profile_keeps_shared_code_and_merges_duplicate_spans(self):
        with TemporaryDirectory() as temporary:
            profile = Path(temporary) / "cover.out"
            profile.write_text(
                "mode: atomic\n"
                "example.test/cmd/study.go:1.1,2.1 9 0\n"
                "example.test/cmd/shared.go:1.1,2.1 2 0\n"
                "example.test/cmd/shared.go:1.1,2.1 2 1\n"
                "example.test/cmd/shared.go:3.1,4.1 1 0\n",
                encoding="utf-8",
            )
            self.assertEqual(statement_coverage(profile, {"example.test/cmd/study.go"}), (2, 3))

    def test_command_profile_adds_hits_with_the_same_statement_scope(self):
        with TemporaryDirectory() as temporary:
            profile = Path(temporary) / "cover.out"
            command = Path(temporary) / "command.out"
            profile.write_text(
                "mode: atomic\n"
                "example.test/cmd/study.go:1.1,2.1 9 0\n"
                "example.test/cmd/main.go:1.1,2.1 2 0\n"
                "example.test/cmd/main.go:3.1,4.1 1 1\n",
                encoding="utf-8",
            )
            command.write_text(
                "mode: atomic\n"
                "example.test/cmd/study.go:1.1,2.1 9 1\n"
                "example.test/cmd/main.go:1.1,2.1 2 1\n"
                "example.test/cmd/main.go:3.1,4.1 1 0\n",
                encoding="utf-8",
            )
            excluded = {"example.test/cmd/study.go"}
            self.assertEqual(statement_coverage(profile, excluded), (1, 3))
            self.assertEqual(statement_coverage(profile, excluded, command), (3, 3))

    def test_command_profile_rejects_unmatched_counts_or_positions(self):
        with TemporaryDirectory() as temporary:
            profile = Path(temporary) / "cover.out"
            command = Path(temporary) / "command.out"
            profile.write_text("mode: atomic\nexample.test/cmd/main.go:1.1,2.1 2 0\n", encoding="utf-8")
            for invalid in ("example.test/cmd/main.go:1.1,2.1 3 1", "example.test/cmd/main.go:3.1,4.1 2 1"):
                with self.subTest(invalid=invalid):
                    command.write_text(f"mode: atomic\n{invalid}\n", encoding="utf-8")
                    with self.assertRaisesRegex(ValueError, "does not match the Go test profile"):
                        statement_coverage(profile, set(), command)
            command.write_text("mode: atomic\nexample.test/cmd/main.go:1.1,2.1 2 0\n", encoding="utf-8")
            with self.assertRaisesRegex(ValueError, "no executed statements"):
                statement_coverage(profile, set(), command)

    def test_branch_profile_excludes_only_archive_and_checks_raw_counts(self):
        rows = [
            {"Start": "cmd/study.go:1:3", "TrueCount": 0, "FalseCount": 1},
            {"Start": "cmd/shared.go:2:3", "TrueCount": 1, "FalseCount": 1},
            {"Start": "cmd/shared.go:3:3", "TrueCount": 0, "FalseCount": 0},
        ]
        with TemporaryDirectory() as temporary:
            profile = Path(temporary) / "branches.json"
            profile.write_text(json.dumps(rows), encoding="utf-8")
            source = {"study.go", "shared.go"}
            self.assertEqual(scoped_branches(profile, source, {"study.go"}, (3, 6)), (2, 4))
            with self.assertRaisesRegex(ValueError, "do not match"):
                scoped_branches(profile, source, {"study.go"}, (2, 6))
            with self.assertRaisesRegex(ValueError, "Unexpected gobco source position"):
                scoped_branches(profile, {"study.go"}, {"study.go"}, (3, 6))

    def test_compiled_paper_demo_requires_its_revision_and_artifact_hashes(self):
        with TemporaryDirectory() as temporary:
            directory = Path(temporary)
            artifacts = directory / "data" / "research"
            artifacts.mkdir(parents=True)
            source = artifacts / "synthetic-ledger-events-test.json"
            report = artifacts / "paper-simulation-test.json"
            record = artifacts / "research-run-test.json"
            source.write_bytes(b'{"events": []}\n')
            report.write_bytes(b'{"cases": []}\n')
            revision = "a" * 40
            manifest = {
                "command": "paper-demo", "code_revision": revision, "working_tree_at_build": "false",
                "input_file": source.name, "input_sha256": sha256(source.read_bytes()).hexdigest(),
                "report_file": report.name, "report_sha256": sha256(report.read_bytes()).hexdigest(),
            }
            record.write_text(json.dumps(manifest), encoding="utf-8")
            verify_paper_demo_record(directory, revision)
            with self.assertRaisesRegex(RuntimeError, "build revision"):
                verify_paper_demo_record(directory, "b" * 40)
            report.write_bytes(b'{"cases": [1]}\n')
            with self.assertRaisesRegex(RuntimeError, "artifact hashes"):
                verify_paper_demo_record(directory, revision)


class CoverageGateTests(unittest.TestCase):
    def test_run_exit_status_and_measurement_outputs(self):
        cases = (
            ("both thresholds", ["--metric", "all"], (125, 125), (90, 100), 0),
            ("c0 rounds up", ["--metric", "c0"], (99999, 100000), (90, 100), 1),
            ("c1 rounds up", ["--metric", "c1"], (125, 125), (89999, 100000), 1),
            ("diagnostic reporting", ["--metric", "all", "--report-only"], (124, 125), (89, 100), 0),
            ("required measurement failure", ["--metric", "c0"], (0, 0), (90, 100), 2),
            ("reported measurement failure", ["--metric", "c0", "--report-only"], (0, 0), (90, 100), 2),
        )
        for label, arguments, c0, c1, expected_exit in cases:
            with self.subTest(label=label), TemporaryDirectory() as temporary:
                output = Path(temporary) / "github-output"
                diagnostics = StringIO()

                def statements(*_):
                    return go_coverage.print_result("c0", "C0 statements", *c0, go_coverage.STATEMENT_FLOOR)

                def branches(*_):
                    return go_coverage.print_result("c1", "C1 gobco branches", *c1, go_coverage.BRANCH_FLOOR)

                with (
                    patch.object(sys, "argv", ["go_coverage.py", *arguments]),
                    patch.dict(os.environ, {"GITHUB_OUTPUT": str(output)}),
                    patch.multiple(
                        go_coverage,
                        go_packages=lambda: [],
                        statement_exclusions=lambda _: set(),
                        measure_statements=statements,
                        measure_branches=branches,
                    ),
                    redirect_stdout(StringIO()),
                    redirect_stderr(diagnostics),
                ):
                    self.assertEqual(go_coverage.main(), expected_exit)

                if expected_exit == 2:
                    self.assertIn("Coverage measurement failed", diagnostics.getvalue())
                    self.assertFalse(output.exists())
                else:
                    results = []
                    if arguments[1] in ("all", "c0"):
                        results.append(f"c0={c0[0]}/{c0[1]}/100")
                    if arguments[1] in ("all", "c1"):
                        results.append(f"c1={c1[0]}/{c1[1]}/90")
                    self.assertEqual(output.read_text(encoding="utf-8").splitlines(), results)
