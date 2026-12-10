# Copyright Solace Corporation
#
# Use of this software is governed by the Apache License, Version 2.0
# (Apache-2.0) included in the LICENSE-APACHE file.

"""The compat record requires evidence from each suite the cell was meant to run."""

from __future__ import annotations

import json
import runpy
from pathlib import Path

import pytest

ROOT = Path(__file__).resolve().parents[1]
RECORD = runpy.run_path(str(ROOT / "ci" / "compat_cell.py"))["main"]

PASS = '<testsuite><testcase classname="tests.test_compat_cell" name="test_task"/></testsuite>'
FAIL = '<testsuite><testcase classname="tests.test_compat_cell" name="test_task"><failure/></testcase></testsuite>'
SKIP = '<testsuite><testcase classname="tests.test_compat_cell" name="test_task"><skipped/></testcase></testsuite>'


@pytest.mark.parametrize(
    ("xml", "status", "failure"),
    [
        (PASS, "0", ""),
        ("<testsuite/>", "0", "ci/e2e.py::no_tests_ran"),
        (SKIP, "0", "ci/e2e.py::no_tests_ran"),
        (
            PASS.replace("</testsuite>", '<testcase name="test_other"><skipped/></testcase></testsuite>'),
            "0",
            "ci/e2e.py::unexpected_skip",
        ),
        (PASS, "1", "ci/e2e.py::pytest_exit_1"),
        (PASS, "2", "ci/e2e.py::pytest_exit_2"),
        (PASS, None, "ci/e2e.py::exit_status_missing"),
        ("<testsuite>", "0", "ci/e2e.py::report_unreadable"),
        (None, "0", "ci/e2e.py::report_missing"),
        (FAIL, "1", "tests/test_compat_cell.py::test_task"),
    ],
)
def test_cell_result_requires_a_passing_e2e_suite_even_with_passing_unit_tests(
    tmp_path, monkeypatch, xml, status, failure
):
    monkeypatch.chdir(ROOT)
    (tmp_path / "installed.json").write_text('[{"name":"openai-agents","version":"0.26.2"}]')
    (tmp_path / "unit.xml").write_text(PASS)
    (tmp_path / "unit.exit").write_text("0")
    if xml is not None:
        (tmp_path / "e2e.xml").write_text(xml)
    if status is not None:
        (tmp_path / "e2e.exit").write_text(status)
    output = tmp_path / "result.json"
    assert (
        RECORD(
            [
                "compat_cell.py",
                "openai-agents",
                "published",
                "3.14",
                "resolved",
                str(tmp_path / "installed.json"),
                str(output),
                str(tmp_path / "unit.xml"),
                str(tmp_path / "e2e.xml"),
            ]
        )
        == 0
    )
    record = json.loads(output.read_text())
    assert record["result"] == ("fail" if failure else "pass")
    assert record["failed"] == ([failure] if failure else [])
