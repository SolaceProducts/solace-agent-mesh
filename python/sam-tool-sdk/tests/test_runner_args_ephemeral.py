# Copyright Solace Corporation
#
# Use of this software is governed by the Apache License, Version 2.0
# (Apache-2.0) included in the LICENSE-APACHE file.

"""Under the STR the runner args file is deleted once parsed, since it carries the
toolset's secret config and the tool's own children share its work dir."""

from __future__ import annotations

import json
import os
import sys
from pathlib import Path

import pytest

from sam_tool_sdk import tool_runner
from sam_tool_sdk.cli import _read_argsfile
from sam_tool_sdk.tool_runner import RUNNER_ARGS_EPHEMERAL_ENV, consume_runner_args

_TOOL_MODULE = '''
def noop(ctx) -> dict:
    """Does nothing."""
    return {"ran": True}
'''


def _write_args(directory: Path, result_file: Path) -> Path:
    path = directory / "runner_args.json"
    path.write_text(
        json.dumps(
            {
                "module": "runner_args_noop_tool",
                "function": "noop",
                "tool_name": "noop",
                "args": {},
                "tool_config": {"github_token": "secret"},
                "result_file": str(result_file),
                "output_dir": str(directory / "output"),
            }
        )
    )
    return path


def test_args_file_is_removed_when_the_str_launched_the_tool(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv(RUNNER_ARGS_EPHEMERAL_ENV, "1")
    path = _write_args(tmp_path, tmp_path / "result.json")

    args, error = consume_runner_args(path)

    assert (args["tool_name"], error) == ("noop", "")
    assert not path.exists()
    assert RUNNER_ARGS_EPHEMERAL_ENV not in os.environ


def test_args_file_is_kept_when_run_by_hand(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.delenv(RUNNER_ARGS_EPHEMERAL_ENV, raising=False)
    path = _write_args(tmp_path, tmp_path / "result.json")

    consume_runner_args(path)

    assert path.exists()


def test_tool_runner_main_removes_the_args_file_and_runs_the_tool(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    (tmp_path / "runner_args_noop_tool.py").write_text(_TOOL_MODULE)
    monkeypatch.syspath_prepend(str(tmp_path))
    monkeypatch.setenv(RUNNER_ARGS_EPHEMERAL_ENV, "1")
    result_file = tmp_path / "result.json"
    path = _write_args(tmp_path, result_file)
    monkeypatch.setattr(sys, "argv", ["tool_runner", str(path)])

    tool_runner.main()

    assert not path.exists()
    assert json.loads(result_file.read_text())["error"] == ""


@pytest.mark.skipif(sys.platform == "win32" or os.geteuid() == 0, reason="needs a directory the test user cannot delete from")
@pytest.mark.parametrize("entry_point", ["tool_runner.main", "cli._read_argsfile"])
def test_undeletable_args_file_stops_the_tool(entry_point: str, tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    (tmp_path / "runner_args_noop_tool.py").write_text(_TOOL_MODULE)
    monkeypatch.syspath_prepend(str(tmp_path))
    monkeypatch.setenv(RUNNER_ARGS_EPHEMERAL_ENV, "1")
    args_dir = tmp_path / "args"
    args_dir.mkdir()
    result_file = tmp_path / "result.json"
    path = _write_args(args_dir, result_file)
    args_dir.chmod(0o500)
    try:
        if entry_point == "tool_runner.main":
            monkeypatch.setattr(sys, "argv", ["tool_runner", str(path)])
            tool_runner.main()
        else:
            assert _read_argsfile(str(path)) is None
    finally:
        args_dir.chmod(0o700)

    result = json.loads(result_file.read_text())
    assert result["result"] is None
    assert f"could not delete {path}" in result["error"]
    assert path.exists()
