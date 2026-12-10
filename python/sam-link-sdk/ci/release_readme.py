# Copyright Solace Corporation
#
# Use of this software is governed by the Apache License, Version 2.0
# (Apache-2.0) included in the LICENSE-APACHE file.

"""Render the packaged README from the framework pins used by release tests."""

import argparse
import json
import re
import tomllib
from pathlib import Path

MARKER = "<!-- release-tested-frameworks -->"
WHEEL_CHECKS = {
    "openai-agents": "openai-agents",
    "strands": "strands-agents",
}
VERSION = r"[0-9][0-9A-Za-z.+!-]*"
STABLE_VERSION = r"(?:[0-9]+!)?[0-9]+(?:\.[0-9]+)*(?:\.post[0-9]+)?"
MINIMUM = re.compile(rf"^([A-Za-z0-9_.-]+)(?:\[[^]]+\])?\s*>=\s*({VERSION})(?=\s*(?:[,;]|$))")


def framework_version(pins: Path, package: str) -> str:
    pattern = rf"^{re.escape(package)}==({VERSION})(?:\s*;[^\n]+)?\s*$"
    versions = set(re.findall(pattern, pins.read_text(), re.MULTILINE))
    if len(versions) != 1:
        raise ValueError(f"Expected one resolved version of {package} in {pins.name}.")
    version = versions.pop()
    if not re.fullmatch(STABLE_VERSION, version):
        raise ValueError(f"Expected a stable version of {package} in {pins.name}.")
    return version


def render(readme: Path, plan: Path, sdk: str, python: str) -> None:
    source = readme.read_text()
    if source.count(MARKER) != 1 or not re.fullmatch(VERSION, sdk) or not re.fullmatch(r"3\.\d+", python):
        raise ValueError("Expected one README release marker and valid SDK and Python versions.")
    project = tomllib.loads((readme.parent / "pyproject.toml").read_text())["project"]
    frameworks = json.loads((readme.parent / "compat" / "frameworks.json").read_text())["frameworks"]
    extras = project["optional-dependencies"]
    if set(frameworks) - {"hermes"} != set(extras):
        raise ValueError("The framework source map must match the SDK extras.")

    rows = [
        "| Framework or integration | SDK extra | Minimum supported | Verified with this wheel |",
        "|---|---|---|---|",
    ]
    for extra, framework in frameworks.items():
        name = framework["name"]
        if extra == "hermes":
            rows.append(f"| {name} (experimental) | None | Checkout on Python 3.14 | No release-wheel result |")
            continue
        minimums = []
        for requirement in extras[extra]:
            match = MINIMUM.match(requirement)
            if not match:
                raise ValueError(f"Expected a lower bound for {requirement} in the {extra} extra.")
            package, minimum = match.groups()
            minimums.append(f"`{package}>={minimum}`")
        tested = "No release-wheel result"
        if extra in WHEEL_CHECKS:
            package = WHEEL_CHECKS[extra]
            version = framework_version(plan / f"{extra}.txt", package)
            tested = f"`{package}=={version}`"
        rows.append(f"| {name} | `{extra}` | {', '.join(minimums)} | {tested} |")
    heading = f"The release checks for `sam-link-sdk=={sdk}` run on Python {python}."
    explanation = (
        "The minimum comes from the dependencies declared by each extra. "
        "A verified version is the exact stable version installed and exercised by that release's wheel tests. "
        "Versions newer than the ones listed can install if they satisfy the package constraints. "
        "See the [changelog](https://github.com/SolaceProducts/solace-agent-mesh/blob/main/python/"
        "sam-link-sdk/CHANGELOG.md) for release-specific fixes and dependency restrictions."
    )
    readme.write_text(source.replace(MARKER, f"{heading}\n\n{explanation}\n\n" + "\n".join(rows)))


def verify_install(plan: Path, extra: str, installed: Path) -> None:
    package = WHEEL_CHECKS[extra]
    expected = framework_version(plan / f"{extra}.txt", package)
    versions = {dist["name"].lower().replace("_", "-"): dist["version"] for dist in json.loads(installed.read_text())}
    if versions.get(package) != expected:
        raise ValueError(f"Release tests must install the README version of {package} ({expected}).")


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    generate = commands.add_parser("render")
    generate.add_argument("readme", type=Path)
    generate.add_argument("plan", type=Path)
    generate.add_argument("sdk")
    generate.add_argument("python")
    verify = commands.add_parser("verify-install")
    verify.add_argument("plan", type=Path)
    verify.add_argument("extra", choices=WHEEL_CHECKS)
    verify.add_argument("installed", type=Path)
    args = parser.parse_args()
    try:
        if args.command == "render":
            render(args.readme, args.plan, args.sdk, args.python)
        else:
            verify_install(args.plan, args.extra, args.installed)
    except (OSError, ValueError, KeyError) as error:
        parser.exit(1, f"{error}\n")


if __name__ == "__main__":
    main()
