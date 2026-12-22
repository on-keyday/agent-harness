#!/usr/bin/env python3
import contextlib
import io
import json
import os
import sys
import tempfile
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import go_test_report


def ev(action, test="", output="", pkg="p"):
    d = {"Action": action, "Package": pkg}
    if test:
        d["Test"] = test
    if output:
        d["Output"] = output + "\n"
    return json.dumps(d)


PASS = [ev("run", "TestA"), ev("output", "TestA", "--- PASS: TestA"), ev("pass", "TestA"), ev("pass")]
SKIP = [ev("run", "TestL"), ev("output", "TestL", "    l_test.go:3: symlink create failed: no privilege"),
        ev("output", "TestL", "--- SKIP: TestL"), ev("skip", "TestL")]


class ReportTest(unittest.TestCase):
    def run_on(self, lines, *args):
        with tempfile.TemporaryDirectory() as d:
            path = os.path.join(d, "t.json")
            with open(path, "w", encoding="utf-8") as f:
                f.write("\n".join(lines) + "\n")
            out = io.StringIO()
            with contextlib.redirect_stdout(out):
                code = go_test_report.main([path, *args])
            return code, out.getvalue()

    def test_a_pass_with_a_harmless_skip(self):
        code, out = self.run_on(PASS + SKIP)
        self.assertEqual(code, 0, out)
        self.assertIn("p TestL: l_test.go:3: symlink create failed: no privilege", out)
        self.assertIn("1 passed, 1 skipped, 0 failed", out)

    def test_a_skip_that_may_not_happen(self):
        code, out = self.run_on(PASS + SKIP, "--no-skip", "symlink|no console")
        self.assertEqual(code, 1, out)
        self.assertIn("PROBLEM: TestL must run here", out)
        self.assertEqual(self.run_on(PASS + SKIP, "--no-skip", "no console")[0], 0)

    def test_must_pass(self):
        self.assertEqual(self.run_on(PASS + SKIP, "--must-pass", "TestA")[0], 0)
        for name, why in (("TestL", "skip"), ("TestGone", "not in this run")):
            code, out = self.run_on(PASS + SKIP, "--must-pass", name)
            self.assertEqual(code, 1, out)
            self.assertIn(f"{name} must pass here: {why}", out)

    def test_a_failure_carries_its_output(self):
        code, out = self.run_on(PASS + [ev("run", "TestF"), ev("output", "TestF", "    f_test.go:9: boom"), ev("fail", "TestF"), ev("fail")])
        self.assertEqual(code, 1, out)
        self.assertIn("f_test.go:9: boom", out)

    def test_a_package_that_does_not_build(self):
        build = json.dumps({"ImportPath": "q [q.test]", "Action": "build-output", "Output": "q_test.go:5: undefined: x\n"})
        code, out = self.run_on(PASS + [build, json.dumps({"ImportPath": "q [q.test]", "Action": "build-fail"}), ev("fail", pkg="q")])
        self.assertEqual(code, 1, out)
        self.assertIn("undefined: x", out)

    def test_a_test_the_process_never_finished(self):
        code, out = self.run_on(PASS + [ev("run", "TestHang")])
        self.assertEqual(code, 1, out)
        self.assertIn("UNFINISHED p TestHang", out)

    def test_a_package_that_never_finished(self):
        code, out = self.run_on(PASS + [ev("start", pkg="q")])
        self.assertEqual(code, 1, out)
        self.assertIn("UNFINISHED q", out)

    def test_a_line_that_is_no_event(self):
        for line in ("pattern ./...: directory prefix . does not contain main module", '{"Action":"out'):
            code, out = self.run_on(PASS + [line])
            self.assertEqual(code, 1, out)
            self.assertIn(f"PROBLEM: 1 lines are not test events: {line}", out)

    def test_nothing_ran(self):
        for lines in ([], ["go: cannot find main module"], [ev("skip")]):
            self.assertEqual(self.run_on(lines)[0], 1)


if __name__ == "__main__":
    unittest.main()
