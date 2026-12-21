import io
import json
import tempfile
import unittest
from pathlib import Path

import harness_regression as gate


class HarnessRegressionTests(unittest.TestCase):
    def test_only_executed_passing_contracts_pass(self):
        manifest = {"cases": [{"id": "example", "package": "pkg", "test": "TestCase"}]}
        for events, expected in [
            (["run", "pass"], "pass"),
            (["run", "skip"], "skip"),
            (["run", "fail"], "fail"),
            ([], "missing"),
        ]:
            with self.subTest(expected=expected):
                cases, passed = gate.evaluate(manifest, {("pkg", "TestCase"): events}, 0)
                self.assertEqual(cases[0]["status"], expected)
                self.assertEqual(passed, expected == "pass")
        _, passed = gate.evaluate(manifest, {("pkg", "TestCase"): ["run", "pass"]}, 1)
        self.assertFalse(passed)

    def test_report_has_replay_command_without_test_output(self):
        secret = "synthetic-private-output-not-for-artifacts"
        events = [
            {"Action": "run", "Package": "squadron/mission/runtime", "Test": "TestExample/case"},
            {"Action": "output", "Output": secret},
            {"Action": "fail", "Package": "squadron/mission/runtime", "Test": "TestExample/case"},
        ]
        results = gate.collect_results(io.StringIO("\n".join(json.dumps(event) for event in events)))
        self.assertNotIn(secret, repr(results))
        report = {
            "passed": False, "passed_count": 0, "total_count": 1, "pass_rate": 0.0, "commit": "abc123", "go_version": "go test", "manifest_version": 1,
            "manifest_sha256": "hash", "scenario_version": 1, "scenario_sha256": "fixturehash",
            "model_provider": "none", "prompt_version": "none", "test_command": "go test",
            "test_exit_code": 1, "failed_tests": ["squadron/mission/runtime.TestExample/case"],
            "cases": [{"id": "example", "status": "fail", "package": "squadron/mission/runtime", "test": "TestExample/case"}],
        }
        with tempfile.TemporaryDirectory() as directory:
            gate.write_report(Path(directory), report)
            markdown = (Path(directory) / "harness-contracts.md").read_text()
            self.assertIn("go test ./mission/runtime -run '^TestExample/case$' -count=1", markdown)
            self.assertIn("fixturehash", markdown)
            self.assertNotIn(secret, markdown)

    def test_compare_reports_added_removed_and_changed_cases(self):
        before = {"cases": [{"id": "changed", "status": "pass"}, {"id": "removed", "status": "pass"}]}
        after = [{"id": "changed", "status": "fail"}, {"id": "added", "status": "pass"}]
        self.assertEqual(gate.compare_results(after, before), [
            {"id": "added", "before": "absent", "after": "pass"},
            {"id": "changed", "before": "pass", "after": "fail"},
            {"id": "removed", "before": "pass", "after": "absent"},
        ])

    def test_empty_or_duplicate_manifest_fails_closed(self):
        with self.assertRaises(ValueError):
            gate.evaluate({"cases": []}, {}, 0)
        with self.assertRaises(ValueError):
            gate.evaluate({"cases": [{"id": "same"}, {"id": "same"}]}, {}, 0)


if __name__ == "__main__":
    unittest.main()
