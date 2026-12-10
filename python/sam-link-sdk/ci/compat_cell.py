# Copyright Solace Corporation
#
# Use of this software is governed by the Apache License, Version 2.0
# (Apache-2.0) included in the LICENSE-APACHE file.

"""Writes the result of one compatibility cell (.github/actions/link-sdk-compat-cell) as compat-<cell>-<point>.json.

The file is read by the bot that maintains the SDK, so it holds only fields of a fixed shape: versions, pass or fail,
and the ids of the tests that failed. Nothing a framework release prints reaches it.

The workflow runs it with python3 -I, which leaves its own directory off the import path, so that directory is put
back for check_skips.

Usage: python3 ci/compat_cell.py <cell> <point> <python> <resolved|unresolvable> <installed.json> <out.json> [junit.xml ...]
Each required JUnit report has a sibling .exit file recording pytest's exit status or unexpected_skip.
"""

from __future__ import annotations

import json
import os
import re
import sys
import xml.etree.ElementTree as ElementTree
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
from check_skips import module_path

POINTS = ("floor", "newest", "published", "prerelease")
TEST_ID = re.compile(r"^(?:tests|ci)/[\w/]+\.py(::[\w\[\]\-.]+)+$")
VERSION = re.compile(r"^[\w.+!-]+$")
MAX_FAILED = 50


def failed_tests(reports: list[Path]) -> tuple[list[str], int]:
    """Check each suite independently and require every selected end-to-end test to run."""
    failed, ran = [], 0
    for report in reports:
        try:
            cases = list(ElementTree.parse(report).getroot().iter("testcase"))
        except FileNotFoundError:
            failed.append(f"ci/{report.stem}.py::report_missing")
            continue
        except (OSError, ElementTree.ParseError):
            failed.append(f"ci/{report.stem}.py::report_unreadable")
            continue
        try:
            status = report.with_suffix(".exit").read_text().strip()
        except OSError:
            status = ""
        suite_failed, passed, skipped = [], 0, 0
        for case in cases:
            if case.find("skipped") is not None:
                skipped += 1
                continue
            ran += 1
            if case.find("failure") is None and case.find("error") is None:
                passed += 1
                continue
            module, classes = module_path(case.get("classname", ""), Path.cwd())
            test_id = "::".join([module, *classes, case.get("name", "")])
            suite_failed.append(test_id if TEST_ID.match(test_id) else "tests/unknown.py::unreadable_test_id")
        failed.extend(suite_failed)
        if status == "unexpected_skip":
            failed.append(f"ci/{report.stem}.py::unexpected_skip")
        elif not re.fullmatch(r"[0-9]{1,3}", status):
            failed.append(f"ci/{report.stem}.py::exit_status_missing")
        elif status != "0" and (status != "1" or not suite_failed):
            failed.append(f"ci/{report.stem}.py::pytest_exit_{status}")
        elif not passed and not suite_failed:
            failed.append(f"ci/{report.stem}.py::no_tests_ran")
        if report.stem == "e2e" and skipped and (passed or suite_failed):
            failed.append("ci/e2e.py::unexpected_skip")
    return sorted(set(failed))[:MAX_FAILED], ran


def main(argv: list[str]) -> int:
    if len(argv) < 7:
        print(__doc__, file=sys.stderr)
        return 2
    cell, point, python, resolution, installed_path, out = argv[1:7]
    cells = json.loads(Path("compat/frameworks.json").read_text())
    if cell not in cells["cells"] or point not in POINTS or not re.fullmatch(r"3\.\d+", python):
        print(f"unknown cell {cell!r}, point {point!r} or Python {python!r}", file=sys.stderr)
        return 2
    definition = cells["cells"][cell]
    packages = set(definition.get("record", [])) or {
        p for extra in definition["extras"] for p in cells["frameworks"][extra]["packages"]
    }
    versions = {}
    if resolution == "resolved":
        for dist in json.loads(Path(installed_path).read_text()):
            name = dist["name"].lower()
            if name in packages and VERSION.match(dist["version"]):
                versions[name] = dist["version"]
    failed, ran = failed_tests([Path(r) for r in argv[7:]]) if resolution == "resolved" else ([], 0)
    if resolution != "resolved":
        result = "unresolvable"
    elif failed or ran == 0:
        result = "fail"
    else:
        result = "pass"
    record = {
        "cell": cell,
        "point": point,
        "python": python,
        "result": result,
        "versions": dict(sorted(versions.items())),
        "tests": ran,
        "failed": failed,
        "commit": os.environ.get("GITHUB_SHA", ""),
        "run": f"{os.environ.get('GITHUB_SERVER_URL', '')}/{os.environ.get('GITHUB_REPOSITORY', '')}/actions/runs/{os.environ.get('GITHUB_RUN_ID', '')}",
    }
    Path(out).write_text(json.dumps(record, indent=1) + "\n")
    print(json.dumps(record, indent=1))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
