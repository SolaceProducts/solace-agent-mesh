# Copyright Solace Corporation
#
# Use of this software is governed by the Apache License, Version 2.0
# (Apache-2.0) included in the LICENSE-APACHE file.

"""Release docs name the exact framework versions installed by wheel verification."""

import json
import sys
from pathlib import Path
from shutil import copyfile

import pytest

CI = Path(__file__).resolve().parents[1] / "ci"
sys.path.insert(0, str(CI))
from release_readme import MARKER, framework_version, render, verify_install  # noqa: E402

sys.path.remove(str(CI))


def test_packaged_readme_and_candidate_share_framework_versions(tmp_path):
    readme = tmp_path / "README.md"
    readme.write_text(f"# SDK\n\n{MARKER}\n\nOther docs.\n")
    copyfile(CI.parent / "pyproject.toml", tmp_path / "pyproject.toml")
    (tmp_path / "compat").mkdir()
    copyfile(CI.parent / "compat" / "frameworks.json", tmp_path / "compat" / "frameworks.json")
    (tmp_path / "openai-agents.txt").write_text("openai-agents==0.26.2\n")
    (tmp_path / "strands.txt").write_text("strands-agents==1.68.0\n")
    render(readme, tmp_path, "0.3.0", "3.13")
    generated = readme.read_text()
    assert "sam-link-sdk==0.3.0" in generated
    assert "Python 3.13" in generated
    assert "| OpenAI Agents SDK | `openai-agents` | `openai-agents>=0.20.0` | `openai-agents==0.26.2` |" in generated
    assert "| Strands Agents | `strands` | `strands-agents>=1.61.1` | `strands-agents==1.68.0` |" in generated
    assert (
        "| LangGraph | `langgraph` | `langchain-core>=1.6.9`, `langgraph>=1.2.14` | No release-wheel result |"
        in generated
    )
    assert "| Hermes Agent (experimental) | None | Checkout on Python 3.14 | No release-wheel result |" in generated
    assert "Other docs." in generated
    assert MARKER not in generated

    installed = tmp_path / "installed.json"
    installed.write_text(json.dumps([{"name": "openai_agents", "version": "0.26.2"}]))
    verify_install(tmp_path, "openai-agents", installed)
    installed.write_text(json.dumps([{"name": "openai-agents", "version": "0.26.3"}]))
    with pytest.raises(ValueError, match="must install the README version"):
        verify_install(tmp_path, "openai-agents", installed)


def test_an_unresolved_or_ambiguous_version_cannot_reach_the_readme(tmp_path):
    pins = tmp_path / "openai-agents.txt"
    for text in ("openai==2.1.0\n", "openai-agents==0.26.2\nopenai-agents==0.26.3\n"):
        pins.write_text(text)
        with pytest.raises(ValueError, match="Expected one resolved version"):
            framework_version(pins, "openai-agents")


def test_prerelease_version_cannot_reach_the_release_matrix(tmp_path):
    pins = tmp_path / "openai-agents.txt"
    pins.write_text("openai-agents==0.26.2rc1\n")
    with pytest.raises(ValueError, match="Expected a stable version"):
        framework_version(pins, "openai-agents")
