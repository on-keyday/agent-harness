#!/usr/bin/env python3
"""Summarize `go test -json` output: every failure with its output, and every
skipped test with its reason.

    go test -json ./... > test.json; python3 scripts/go_test_report.py test.json

Exits 1 when a test or package failed, when one never finished, when the file
holds a line that is no test event (an error of go itself), or no test at all.
Two options turn "skipped" and "never compiled in" into failures as well:

    --no-skip REGEX    a skip whose reason matches fails the report
    --must-pass NAME   the test NAME (Test or Test/sub, in any package) must
                       have passed, and not been skipped or absent

`go test` itself prints neither the skipped tests nor their reasons without -v,
and a test behind a build tag that does not hold is not mentioned at all.
"""

import argparse
import json
import re
import sys
from collections import defaultdict

FRAME = re.compile(r"\s*(=== |--- |PASS$|FAIL$|ok\s)")


def read(lines):
    """Returns (result by (package, test), output lines by the same key, the
    lines that are not test events)."""
    result, output, other = {}, defaultdict(list), []
    for line in lines:
        try:
            ev = json.loads(line)
        except ValueError:
            ev = None
        if not isinstance(ev, dict) or "Action" not in ev:
            if line.strip():
                other.append(line.rstrip("\n"))
            continue
        key = (ev.get("Package") or ev.get("ImportPath", ""), ev.get("Test", ""))
        if ev["Action"] in ("output", "build-output"):
            output[key].append(ev.get("Output", "").rstrip("\n"))
        elif ev["Action"] in ("pass", "fail", "skip", "build-fail"):
            result[key] = ev["Action"]
        elif ev["Action"] in ("run", "start"):
            result.setdefault(key, "unfinished")
    return result, output, other


def report(result, output, other, no_skip, must_pass, out):
    """Prints the summary and returns the reasons to fail."""
    problems = []

    def text(key):
        return [l for l in output[key] if l.strip() and not FRAME.match(l)]

    failed = [k for k in sorted(result) if result[k] in ("fail", "build-fail", "unfinished")]
    for key in failed:
        print(f"=== {result[key].upper()} {' '.join(key).strip()}", file=out)
        for line in text(key):
            print(f"    {line}", file=out)
    if failed:
        problems.append(f"{len(failed)} failed (tests and packages)")
    for line in other:
        print(line, file=out)
    if other:  # an error of go itself, or an event cut short
        problems.append(f"{len(other)} lines are not test events: {other[0][:200]}")

    skips = [k for k in sorted(result) if k[1] and result[k] == "skip"]
    print(f"=== {len(skips)} skipped", file=out)
    for key in skips:
        reason = " / ".join(l.strip() for l in text(key)) or "(no reason given)"
        print(f"    {key[0]} {key[1]}: {reason}", file=out)
        if no_skip and re.search(no_skip, reason, re.IGNORECASE):
            problems.append(f"{key[1]} must run here, and was skipped: {reason}")

    for name in must_pass:
        got = [r for (_, test), r in result.items() if test == name]
        if "pass" not in got:
            problems.append(f"{name} must pass here: {', '.join(got) or 'not in this run'}")

    passed = sum(1 for (_, test), r in result.items() if test and r == "pass")
    if not passed:
        problems.append("no test passed")
    print(f"=== {passed} passed, {len(skips)} skipped, {len(failed)} failed", file=out)
    for p in problems:
        print(f"PROBLEM: {p}", file=out)
    return problems


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("file", help="the output of go test -json")
    ap.add_argument("--no-skip", metavar="REGEX")
    ap.add_argument("--must-pass", metavar="NAME", action="append", default=[])
    a = ap.parse_args(argv)
    if hasattr(sys.stdout, "reconfigure"):  # a Windows console's code page lacks most characters
        sys.stdout.reconfigure(encoding="utf-8", errors="replace")
    with open(a.file, encoding="utf-8", errors="replace") as f:
        result, output, other = read(f)
    return 1 if report(result, output, other, a.no_skip, a.must_pass, sys.stdout) else 0


if __name__ == "__main__":
    sys.exit(main())
