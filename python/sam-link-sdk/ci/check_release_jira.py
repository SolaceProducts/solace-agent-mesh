# Copyright Solace Corporation
#
# Use of this software is governed by the Apache License, Version 2.0
# (Apache-2.0) included in the LICENSE-APACHE file.

"""Verify Jira metadata for the reviewed release and every SDK change it ships."""

import argparse
import json
import os
import re
import subprocess
import sys
import tomllib
from urllib.error import HTTPError, URLError
from urllib.parse import urlencode, urlsplit
from urllib.request import HTTPRedirectHandler, Request, build_opener
from uuid import UUID

SDK_PATH = "python/sam-link-sdk"
SDK_LABEL = "sam-automation-link-sdk"
STABLE_VERSION = re.compile(r"[0-9]+\.[0-9]+\.[0-9]+")
COMMIT = re.compile(r"[a-f0-9]{40}")


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


class JiraSDKIssues:
    def __init__(self, cloud_id, token):
        try:
            self.cloud_id = UUID(cloud_id)
        except ValueError as error:
            raise ValueError("Set LINK_SDK_JIRA_CLOUD_ID to the Jira site's cloud ID.") from error
        if not token:
            raise ValueError("Set the LINK_SDK_JIRA_READ_TOKEN secret in the pypi environment.")
        self.headers = {"Accept": "application/json", "Authorization": f"Bearer {token}"}
        self.http = build_opener(NoRedirect())
        self.cache = {}

    def tagged(self, key):
        if key not in self.cache:
            self.cache[key] = self.read_tagged(key)
        return self.cache[key]

    def read_tagged(self, key):
        url = f"https://api.atlassian.com/ex/jira/{self.cloud_id}/rest/api/3/issue/{key}?fields=labels"
        try:
            with self.http.open(Request(url, headers=self.headers), timeout=15) as response:
                issue = json.load(response)
        except HTTPError as error:
            if error.code == 404:
                return False
            raise ValueError(f"Jira returned HTTP {error.code} for {key}.") from error
        except (TimeoutError, URLError) as error:
            raise ValueError(f"Could not reach Jira to verify {key}.") from error
        return issue.get("key") == key and SDK_LABEL in issue["fields"]["labels"]


class ReleaseJiraGate:
    def __init__(self, repo, jira_browse_url, verify_issue=None):
        self.repo = repo
        self.jira_browse_url = jira_browse_url.rstrip("/")
        self.verify_issue = verify_issue

    def request(self, endpoint, *, raw=False):
        args = ["gh", "api", f"repos/{self.repo}/{endpoint}"]
        if raw:
            args.extend(["-H", "Accept: application/vnd.github.raw+json"])
        output = subprocess.check_output(args, text=True)
        return output if raw else json.loads(output)

    def check_pull(self, pull):
        base = urlsplit(self.jira_browse_url)
        if base.scheme != "https" or not base.hostname or base.path != "/browse":
            raise ValueError("Set LINK_SDK_JIRA_BROWSE_URL to the Jira site's HTTPS /browse URL.")
        jira_link = re.compile(rf"(?<![^\s(<]){re.escape(self.jira_browse_url)}/(DATAGO-[1-9][0-9]*)(?=$|[\s)>])")
        number = pull["number"]
        keys = jira_link.findall(pull.get("body") or "")
        if not keys:
            return f"PR #{number} needs a DATAGO Jira link in its description."
        if SDK_LABEL not in {label["name"] for label in pull["labels"]}:
            return f"PR #{number} needs the {SDK_LABEL} label."
        if self.verify_issue and not any(self.verify_issue(key) for key in keys):
            return f"PR #{number} must link to a Jira issue with the {SDK_LABEL} label."
        return None

    def check_open_pull(self, number, expected_head):
        entries = 0
        for page in range(1, 31):
            files = self.request(f"pulls/{number}/files?per_page=100&page={page}")
            entries += len(files)
            sdk_changed = any(
                str(file.get(key, "")).startswith(f"{SDK_PATH}/")
                for file in files
                for key in ("filename", "previous_filename")
            )
            if sdk_changed or (len(files) < 100 and entries < 3000):
                pull = self.request(f"pulls/{number}")
                if pull["head"]["sha"] != expected_head:
                    raise ValueError("The pull request head changed. Check the latest run.")
                return self.check_pull(pull) if sdk_changed else None
        raise ValueError("Could not rule out SDK changes within the pull request files API limit.")

    def changes_since(self, prior, candidate):
        compare = self.request(f"compare/{prior}...{candidate}?per_page=1")
        if compare["merge_base_commit"]["sha"] != prior:
            raise ValueError("The preceding SDK release tag is outside this release's history.")
        query = {"sha": prior, "path": SDK_PATH, "per_page": 1}
        baseline = self.request(f"commits?{urlencode(query)}")
        if len(baseline) != 1:
            raise ValueError("The previous SDK release has no recorded SDK history.")
        stop = baseline[0]["sha"]
        query.update(sha=candidate, per_page=100)
        for page in range(1, 101):
            query["page"] = page
            commits = self.request(f"commits?{urlencode(query)}")
            for commit in commits:
                if commit["sha"] == stop:
                    return
                yield commit["sha"]
            if len(commits) < query["per_page"]:
                break
        raise ValueError("The candidate's SDK history does not reach the previous release.")

    def check(self, number, candidate):
        release = self.request(f"pulls/{number}")
        if not release["merged"] or release["merge_commit_sha"] != candidate:
            raise ValueError("The candidate must match the release PR's merge commit.")
        candidate_commit = self.request(f"commits/{candidate}")
        parents = candidate_commit["parents"]
        if len(parents) != 1 or not COMMIT.fullmatch(parents[0]["sha"]):
            raise ValueError("The SDK release PR must be squash-merged.")
        previous_changes_end = parents[0]["sha"]
        previous_project = self.request(f"contents/{SDK_PATH}/pyproject.toml?ref={previous_changes_end}", raw=True)
        previous_version = tomllib.loads(previous_project)["project"]["version"]
        if not STABLE_VERSION.fullmatch(previous_version):
            raise ValueError("The previous SDK version must be a stable version.")
        tag = self.request(f"git/ref/tags/sam-link-sdk-v{previous_version}")["object"]
        if tag["type"] != "commit" or not COMMIT.fullmatch(tag["sha"]):
            raise ValueError("The previous SDK tag must identify a commit.")

        failures = []
        if problem := self.check_pull(release):
            failures.append(problem)
        for sha in self.changes_since(tag["sha"], previous_changes_end):
            pulls = self.request(f"commits/{sha}/pulls?per_page=100")
            merged = [
                pull
                for pull in pulls
                if pull.get("merged_at")
                and pull.get("merge_commit_sha") == sha
                and pull.get("base", {}).get("ref") == "main"
            ]
            if len(merged) != 1:
                failures.append(f"SDK commit {sha} needs a unique PR merged to main.")
            elif problem := self.check_pull(merged[0]):
                failures.append(problem)
        return failures


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--repo", required=True)
    inputs = parser.add_mutually_exclusive_group(required=True)
    inputs.add_argument("--release-pr", type=int)
    inputs.add_argument("--pull", type=int)
    parser.add_argument("--candidate")
    parser.add_argument("--head")
    parser.add_argument("--jira-browse-url", required=True)
    parser.add_argument("--verify-jira", action="store_true")
    args = parser.parse_args()
    if (args.release_pr or args.pull or 0) < 1:
        parser.error("A valid pull request number is required.")
    if args.release_pr and not COMMIT.fullmatch(args.candidate or ""):
        parser.error("A valid release candidate commit is required.")
    if args.pull and not COMMIT.fullmatch(args.head or ""):
        parser.error("The pull request head commit is required.")
    try:
        verify_issue = None
        if args.verify_jira:
            verify_issue = JiraSDKIssues(
                os.environ.get("LINK_SDK_JIRA_CLOUD_ID", ""), os.environ.get("LINK_SDK_JIRA_READ_TOKEN", "")
            ).tagged
        gate = ReleaseJiraGate(args.repo, args.jira_browse_url, verify_issue)
        if args.pull:
            problem = gate.check_open_pull(args.pull, args.head)
            failures = [problem] if problem else []
        else:
            failures = gate.check(args.release_pr, args.candidate)
    except (ValueError, KeyError, subprocess.CalledProcessError) as error:
        sys.exit(f"Could not verify SDK Jira metadata: {error}")
    if failures:
        sys.exit("SDK Jira metadata is incomplete.\n" + "\n".join(failures))


if __name__ == "__main__":
    main()
