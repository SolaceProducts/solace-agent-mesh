# Copyright Solace Corporation
#
# Use of this software is governed by the Apache License, Version 2.0
# (Apache-2.0) included in the LICENSE-APACHE file.

"""The publishing gate verifies the metadata of every PR in the candidate."""

import io
import re
import sys
from pathlib import Path
from urllib.error import HTTPError

import pytest

CI = Path(__file__).resolve().parents[1] / "ci"
sys.path.insert(0, str(CI))
from check_release_jira import SDK_LABEL, JiraSDKIssues, ReleaseJiraGate  # noqa: E402

sys.path.remove(str(CI))

PRIOR = "a" * 40
CHANGE = "b" * 40
PARENT = "c" * 40
CANDIDATE = "d" * 40
JIRA = "https://jira.example/browse"


@pytest.fixture
def release_gate(monkeypatch):
    release = {
        "number": 42,
        "merged": True,
        "merge_commit_sha": CANDIDATE,
        "body": f"Jira: {JIRA}/DATAGO-42",
        "labels": [{"name": SDK_LABEL}],
    }
    change = {
        "number": 7,
        "merged_at": "2026-12-02T00:00:00Z",
        "merge_commit_sha": CHANGE,
        "base": {"ref": "main"},
        "body": f"Jira: [DATAGO-7]({JIRA}/DATAGO-7)",
        "labels": [{"name": SDK_LABEL}],
    }
    responses = {
        "pulls/42": release,
        f"commits/{CANDIDATE}": {"parents": [{"sha": PARENT}]},
        f"contents/python/sam-link-sdk/pyproject.toml?ref={PARENT}": '[project]\nversion = "0.2.0"\n',
        "git/ref/tags/sam-link-sdk-v0.2.0": {"object": {"type": "commit", "sha": PRIOR}},
        f"compare/{PRIOR}...{PARENT}?per_page=1": {"merge_base_commit": {"sha": PRIOR}},
        f"commits?sha={PRIOR}&path=python%2Fsam-link-sdk&per_page=1": [{"sha": PRIOR}],
        f"commits?sha={PARENT}&path=python%2Fsam-link-sdk&per_page=100&page=1": [
            {"sha": CHANGE},
            {"sha": PRIOR},
        ],
        f"commits/{CHANGE}/pulls?per_page=100": [change],
    }
    gate = ReleaseJiraGate("example/sdk", JIRA)
    monkeypatch.setattr(gate, "request", lambda endpoint, raw=False: responses[endpoint])
    return gate, release, change


def test_reviewed_release_and_every_included_change_can_publish(release_gate):
    gate, _, _ = release_gate
    assert gate.check(42, CANDIDATE) == []


def test_a_jira_key_without_the_real_url_and_a_missing_label_hold_publication(release_gate):
    gate, release, change = release_gate
    change["body"] = "Jira: DATAGO-7 or https://unrelated.example/browse/DATAGO-7"
    release["labels"] = []
    failures = gate.check(42, CANDIDATE)
    assert len(failures) == 2
    assert "#42" in failures[0] and SDK_LABEL in failures[0]
    assert "#7" in failures[1] and "Jira link" in failures[1]


def test_a_direct_commit_or_unrelated_pr_cannot_supply_the_link(release_gate):
    gate, _, change = release_gate
    change["merge_commit_sha"] = PARENT
    assert gate.check(42, CANDIDATE) == [f"SDK commit {CHANGE} needs a unique PR merged to main."]


def test_a_jira_url_embedded_in_a_different_link_does_not_count(release_gate):
    gate, _, change = release_gate
    change["body"] = f"[Jira](https://unrelated.example/?redirect={JIRA}/DATAGO-7)"
    assert gate.check(42, CANDIDATE) == ["PR #7 needs a DATAGO Jira link in its description."]


def test_a_missing_jira_site_holds_publication():
    with pytest.raises(ValueError, match="LINK_SDK_JIRA_BROWSE_URL"):
        ReleaseJiraGate("example/sdk", "").check_pull({"number": 42})


def test_a_non_sdk_pull_needs_no_jira_configuration(monkeypatch):
    gate = ReleaseJiraGate("example/sdk", "")
    responses = {
        "pulls/42/files?per_page=100&page=1": [{"filename": "README.md"}],
        "pulls/42": {"head": {"sha": CANDIDATE}},
    }
    monkeypatch.setattr(gate, "request", responses.__getitem__)
    assert gate.check_open_pull(42, CANDIDATE) is None
    with pytest.raises(ValueError, match="head changed"):
        gate.check_open_pull(42, PARENT)


def test_renaming_a_file_out_of_the_sdk_still_requires_jira(monkeypatch):
    gate = ReleaseJiraGate("example/sdk", JIRA)
    renames = {"filename": "docs/page.md", "previous_filename": "python/sam-link-sdk/docs/page.md"}
    responses = {
        "pulls/42/files?per_page=100&page=1": [renames],
        "pulls/42": {"number": 42, "body": "", "labels": [], "head": {"sha": CANDIDATE}},
    }
    monkeypatch.setattr(gate, "request", responses.__getitem__)
    assert gate.check_open_pull(42, CANDIDATE) == "PR #42 needs a DATAGO Jira link in its description."


def test_publication_needs_a_real_tagged_jira_issue_for_each_pull(release_gate, monkeypatch):
    gate, _, change = release_gate
    verifier = JiraSDKIssues("00000000-0000-4000-8000-000000000000", "test-token")
    requests = []

    def read_jira(request, timeout):
        requests.append(request.full_url)
        assert request.host == "api.atlassian.com"
        assert request.get_header("Authorization") == "Bearer test-token"
        if "/issue/DATAGO-7?" in request.full_url:
            raise HTTPError(request.full_url, 404, "missing", {}, None)
        return io.BytesIO(b'{"key":"DATAGO-42","fields":{"labels":["sam-automation-link-sdk"]}}')

    monkeypatch.setattr(verifier.http, "open", read_jira)
    gate.verify_issue = verifier.tagged
    assert gate.check(42, CANDIDATE) == [f"PR #7 must link to a Jira issue with the {SDK_LABEL} label."]
    change["body"] += f"\nJira: {JIRA}/DATAGO-42"
    assert gate.check(42, CANDIDATE) == []
    assert len(requests) == 2


def test_public_changelog_excludes_internal_jira_tracking():
    changelog = (CI.parent / "CHANGELOG.md").read_text()
    internal_jira = re.compile(r"\b(?:DATAGO|DATAGOMILE)-[0-9]+\b|\b[a-z0-9-]+\.atlassian\.net\b", re.IGNORECASE)
    assert not internal_jira.search(changelog), "Keep Jira tracking in the internal release PR."
