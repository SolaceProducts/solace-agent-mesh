# Copyright Solace Corporation
#
# Use of this software is governed by the Apache License, Version 2.0
# (Apache-2.0) included in the LICENSE-APACHE file.

"""Verify Link SDK distributions and tag the published candidate."""

import argparse
import base64
import gzip
import hashlib
import html
import io
import json
import os
import re
import shutil
import stat
import subprocess
import tarfile
import tempfile
import zipfile
import zlib
from pathlib import Path
from urllib.error import HTTPError
from urllib.parse import unquote_to_bytes
from urllib.request import HTTPRedirectHandler, ProxyHandler, Request, build_opener

PROJECT = "sam-link-sdk"
HOSTS = {"pypi": "pypi.org", "testpypi": "test.pypi.org"}
VERSION = re.compile(r"(?:[0-9]+!)?[0-9]+(?:\.[0-9]+)*(?:(?:a|b|rc)[0-9]+)?(?:\.post[0-9]+)?(?:\.dev[0-9]+)?")
SHA256 = re.compile(r"[0-9a-f]{64}")
INTERNAL_JIRA_REFERENCE = re.compile(rb"\b(?:DATAGO|DATAGOMILE)-[0-9]+\b|[a-z0-9-]+\.atlassian\.net\b", re.IGNORECASE)
MAX_DISTRIBUTION_BYTES = 32 * 1024 * 1024
RECEIPT_SCHEMA = 2
RECEIPT_DOMAIN = "sam-link-sdk-publication-v2"
ED25519_PUBLIC_KEY_PREFIX = bytes.fromhex("302a300506032b6570032100")


def read_digest(path: Path) -> str:
    with path.open("rb") as archive:
        return hashlib.file_digest(archive, "sha256").hexdigest()


def distribution_type(filename: str, version: str) -> str:
    prefix = f"sam_link_sdk-{version}"
    if filename == f"{prefix}.tar.gz":
        return "sdist"
    tags = r"(?:[0-9][a-zA-Z0-9_]*-)?[a-zA-Z0-9_.]+-[a-zA-Z0-9_.]+-[a-zA-Z0-9_.]+"
    if re.fullmatch(rf"{re.escape(prefix)}-{tags}\.whl", filename):
        return "bdist_wheel"
    raise ValueError(f"Unexpected distribution filename {filename!r} for {PROJECT} {version}")


def local_digests(dist: Path, version: str) -> dict[str, str]:
    files = sorted(dist.iterdir())
    if len(files) != 2 or any(path.is_symlink() or not path.is_file() for path in files):
        raise ValueError("Expected exactly two regular distribution files")
    if {distribution_type(path.name, version) for path in files} != {"sdist", "bdist_wheel"}:
        raise ValueError("Expected one wheel and one source distribution")
    return {path.name: read_digest(path) for path in files}


def reject_jira_references(content: bytes) -> None:
    if b"&" in content:
        content = html.unescape(content.decode("utf-8", errors="replace")).encode()
    if b"%" in content:
        content = unquote_to_bytes(content)
    if INTERNAL_JIRA_REFERENCE.search(content):
        raise ValueError("Remove internal Jira references from the public distribution.")


def verify_distribution_privacy(path: Path) -> None:
    if path.stat().st_size > MAX_DISTRIBUTION_BYTES:
        raise ValueError("Distribution is too large to scan for internal Jira references.")
    try:
        if path.suffix == ".whl":
            with zipfile.ZipFile(path) as wheel:
                entries = wheel.infolist()
                if sum(entry.file_size for entry in entries) > MAX_DISTRIBUTION_BYTES:
                    raise ValueError("Wheel is too large to scan for internal Jira references.")
                for entry in entries:
                    reject_jira_references(entry.filename.encode())
                    if stat.S_ISLNK(entry.external_attr >> 16):
                        raise ValueError("Expected regular files in the wheel.")
                    if not entry.is_dir():
                        reject_jira_references(wheel.read(entry))
        else:
            with gzip.open(path, "rb") as compressed:
                contents = compressed.read(MAX_DISTRIBUTION_BYTES + 1)
            if len(contents) > MAX_DISTRIBUTION_BYTES:
                raise ValueError("Source distribution is too large to scan for internal Jira references.")
            with tarfile.open(fileobj=io.BytesIO(contents), mode="r:") as source:
                for entry in source:
                    reject_jira_references(entry.name.encode())
                    if entry.isdir():
                        continue
                    if not entry.isfile() or entry.issparse() or entry.size > len(contents):
                        raise ValueError("Expected regular files in the source distribution.")
                    member = source.extractfile(entry)
                    if member is None:
                        raise ValueError("Could not read a source distribution member.")
                    with member:
                        reject_jira_references(member.read())
    except (EOFError, OSError, RuntimeError, tarfile.TarError, zipfile.BadZipFile, zlib.error):
        raise ValueError("Could not inspect the distribution for internal Jira references.") from None


def candidate_metadata(version: str, candidate: str) -> dict[str, str]:
    if not VERSION.fullmatch(version) or not re.fullmatch(r"[0-9a-f]{40}", candidate):
        raise ValueError("Expected a normalized release version and a full candidate commit SHA")
    return {"project": PROJECT, "version": version, "candidate": candidate}


def write_manifest(dist: Path, manifest: Path, version: str, candidate: str) -> None:
    record = candidate_metadata(version, candidate)
    digests = local_digests(dist, version)
    for filename in digests:
        verify_distribution_privacy(dist / filename)
    manifest.write_text(json.dumps({**record, "sha256": digests}, indent=2, sort_keys=True) + "\n", encoding="utf-8")


def load_manifest(dist: Path, manifest: Path, version: str, candidate: str) -> dict[str, str]:
    expected = candidate_metadata(version, candidate)
    record = json.loads(manifest.read_text(encoding="utf-8"), object_pairs_hook=unique_fields)
    if not isinstance(record, dict) or any(record.get(key) != value for key, value in expected.items()):
        raise ValueError("Manifest does not identify the expected release candidate")
    digests = local_digests(dist, version)
    if record.get("sha256") != digests:
        raise ValueError("Local distributions do not match the build manifest")
    for filename in digests:
        verify_distribution_privacy(dist / filename)
    return digests


def unique_fields(pairs: list[tuple[str, object]]) -> dict[str, object]:
    fields: dict[str, object] = {}
    for key, value in pairs:
        if key in fields:
            raise ValueError(f"Duplicate JSON field {key!r}")
        fields[key] = value
    return fields


class NoRedirects(HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def release_files(registry: str, version: str) -> list[object]:
    if not VERSION.fullmatch(version):
        raise ValueError("Invalid release version")
    host = HOSTS[registry]
    request = Request(
        f"https://{host}/pypi/{PROJECT}/{version}/json",
        headers={"Accept": "application/json", "Cache-Control": "no-cache"},
    )
    opener = build_opener(ProxyHandler({}), NoRedirects())
    try:
        with opener.open(request, timeout=15) as response:
            record = json.load(response, object_pairs_hook=unique_fields)
    except HTTPError as exc:
        if exc.code == 404:
            return []
        raise
    info = record.get("info") if isinstance(record, dict) else None
    if not isinstance(info, dict) or info.get("version") != version:
        raise ValueError(f"{host} did not return metadata for {PROJECT} {version}")
    name = info.get("name")
    if not isinstance(name, str) or re.sub(r"[-_.]+", "-", name).lower() != PROJECT:
        raise ValueError(f"{host} did not return metadata for {PROJECT} {version}")
    if info.get("yanked") is not False:
        raise ValueError(f"{host} returned a yanked release or invalid yank status for {PROJECT} {version}")
    files = record.get("urls")
    if not isinstance(files, list):
        raise ValueError(f"{host} did not return a distribution list")
    return files


def missing_files(files: list[object], expected: dict[str, str], version: str) -> set[str]:
    missing = set(expected)
    for file in files:
        filename = file.get("filename") if isinstance(file, dict) else None
        if not isinstance(filename, str):
            raise ValueError("Invalid registry distribution record")
        if filename not in expected:
            raise ValueError(f"Unexpected registry distribution {filename!r}")
        if filename not in missing:
            raise ValueError(f"Duplicate registry distribution {filename!r}")
        if file.get("yanked") is not False:
            raise ValueError(f"Yanked distribution or invalid yank status for {filename!r}")
        digests = file.get("digests")
        digest = digests.get("sha256") if isinstance(digests, dict) else None
        if file.get("packagetype") != distribution_type(filename, version) or not isinstance(digest, str):
            raise ValueError(f"Invalid registry distribution record for {filename!r}")
        if not SHA256.fullmatch(digest) or digest != expected[filename]:
            raise ValueError(f"Registry SHA-256 mismatch for {filename!r}")
        missing.remove(filename)
    return missing


def prepare_upload(dist: Path, pending: Path, missing: set[str]) -> bool:
    if not missing:
        return False
    pending.mkdir()
    for filename in sorted(missing):
        shutil.copyfile(dist / filename, pending / filename)
    return True


def verify_registry(registry: str, version: str, expected: dict[str, str], *, complete: bool) -> set[str]:
    try:
        missing = missing_files(release_files(registry, version), expected, version)
        if complete and missing:
            raise ValueError(f"Missing distributions {', '.join(sorted(missing))}")
    except (OSError, ValueError) as exc:
        raise ValueError(f"{registry} verification failed: {exc}") from exc
    return missing


def git(*args: str, stdin: str | None = None) -> str:
    result = subprocess.run(
        ["git", *args], input=stdin.encode("utf-8") if stdin is not None else None, stdout=subprocess.PIPE, check=True
    )
    return result.stdout.decode("utf-8")


def receipt_annotation(tag_object: str, tag: str, candidate: str) -> str:
    header, _, annotation = tag_object.partition("\n\n")
    if header.split("\n", 3)[:3] != [f"object {candidate}", "type commit", f"tag {tag}"]:
        raise ValueError(f"Expected {tag} to be an annotated tag targeting the published commit")
    return annotation


def decode_base64(value: object, size: int) -> bytes:
    if not isinstance(value, str):
        raise ValueError("Expected a base64 Ed25519 key or signature")
    decoded = base64.b64decode(value, validate=True)
    if len(decoded) != size or base64.b64encode(decoded).decode("ascii") != value:
        raise ValueError("Invalid base64 Ed25519 key or signature")
    return decoded


def validate_receipt(annotation: str, expected: dict[str, object]) -> dict[str, object]:
    try:
        receipt = json.loads(annotation, object_pairs_hook=unique_fields)
    except ValueError as exc:
        raise ValueError("Publication receipt has an invalid JSON annotation") from exc
    if (
        not isinstance(receipt, dict)
        or set(receipt) != expected.keys() | {"run", "attempt", "signature"}
        or type(receipt.get("schema_version")) is not int
        or any(receipt[key] != value for key, value in expected.items())
        or any(type(receipt[key]) is not int or receipt[key] <= 0 for key in ("run", "attempt"))
    ):
        raise ValueError("Publication receipt does not match the verified build manifest or receipt schema")
    decode_base64(receipt["signature"], 64)
    return receipt


def receipt_payload(
    repository: str, version: str, candidate: str, digests: dict[str, str], run: int, attempt: int
) -> bytes:
    if not re.fullmatch(r"[a-zA-Z0-9_.-]+/[a-zA-Z0-9_.-]+", repository):
        raise ValueError("Expected an owner/repository name for the publication receipt")
    if run <= 0 or attempt <= 0:
        raise ValueError("Expected positive GitHub run and attempt numbers")
    lines = [RECEIPT_DOMAIN, repository.lower(), version, candidate, str(run), str(attempt)]
    lines.extend(f"{filename}={digest}" for filename, digest in sorted(digests.items()))
    return ("\n".join(lines) + "\n").encode("utf-8")


def signing_public_key(private_key: bytes) -> bytes:
    result = subprocess.run(
        ["openssl", "pkey", "-passin", "pass:", "-pubout", "-outform", "DER"],
        input=private_key,
        stdout=subprocess.PIPE,
        stderr=subprocess.DEVNULL,
    )
    encoded = result.stdout
    if (
        result.returncode
        or not encoded.startswith(ED25519_PUBLIC_KEY_PREFIX)
        or len(encoded) != len(ED25519_PUBLIC_KEY_PREFIX) + 32
    ):
        raise ValueError("LINK_SDK_PUBLICATION_SIGNING_KEY must contain an unencrypted Ed25519 private key")
    return encoded[len(ED25519_PUBLIC_KEY_PREFIX) :]


def sign_receipt(private_key: bytes, payload: bytes) -> str:
    with tempfile.TemporaryDirectory() as directory:
        data = Path(directory) / "payload"
        data.write_bytes(payload)
        result = subprocess.run(
            ["openssl", "pkeyutl", "-sign", "-rawin", "-in", str(data), "-inkey", "/dev/stdin", "-passin", "pass:"],
            input=private_key,
            stdout=subprocess.PIPE,
            stderr=subprocess.DEVNULL,
        )
    if result.returncode or len(result.stdout) != 64:
        raise ValueError("Could not sign the Link SDK publication receipt")
    return base64.b64encode(result.stdout).decode("ascii")


def verify_receipt_signature(keys: list[bytes], payload: bytes, signature: bytes) -> None:
    with tempfile.TemporaryDirectory() as directory:
        data, key, sig = (Path(directory) / name for name in ("payload", "key.der", "signature"))
        data.write_bytes(payload)
        sig.write_bytes(signature)
        for public_key in keys:
            key.write_bytes(ED25519_PUBLIC_KEY_PREFIX + public_key)
            result = subprocess.run(
                [
                    "openssl",
                    "pkeyutl",
                    "-verify",
                    "-rawin",
                    "-pubin",
                    "-keyform",
                    "DER",
                    "-inkey",
                    str(key),
                    "-in",
                    str(data),
                    "-sigfile",
                    str(sig),
                ],
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
            )
            if result.returncode == 0:
                return
    raise ValueError("Publication receipt signature does not match a configured signing key")


def publication_public_keys() -> list[bytes]:
    keys = json.loads(os.environ.get("LINK_SDK_PUBLICATION_PUBLIC_KEYS") or "[]")
    if not isinstance(keys, list) or not keys:
        raise ValueError("LINK_SDK_PUBLICATION_PUBLIC_KEYS must be a nonempty JSON array of Ed25519 public keys")
    return [decode_base64(key, 32) for key in keys]


def verify_signed_receipt(
    annotation: str, version: str, candidate: str, digests: dict[str, str], keys: list[bytes]
) -> None:
    expected = {"schema_version": RECEIPT_SCHEMA, **candidate_metadata(version, candidate), "sha256": digests}
    receipt = validate_receipt(annotation, expected)
    repository = os.environ.get("GITHUB_REPOSITORY", "")
    payload = receipt_payload(repository, version, candidate, digests, receipt["run"], receipt["attempt"])
    verify_receipt_signature(keys, payload, decode_base64(receipt["signature"], 64))


def publication_tags(version: str, candidate: str) -> tuple[str, str, str | None, str | None]:
    release_ref = f"refs/tags/{PROJECT}-v{version}"
    receipt_tag = f"{PROJECT}-publication-v{version}"
    receipt_ref = f"refs/tags/{receipt_tag}"
    refs = git("ls-remote", "--refs", "origin", release_ref, receipt_ref).splitlines()
    remote = {ref: object_id for object_id, ref in (line.split("\t") for line in refs)}
    if remote.get(release_ref, candidate) != candidate:
        raise ValueError(f"{release_ref} already points at a different object")

    receipt_id = remote.get(receipt_ref)
    annotation = None
    if receipt_id is not None:
        git("fetch", "--no-tags", "--depth=1", "origin", receipt_ref)
        if git("rev-parse", "FETCH_HEAD").strip() != receipt_id:
            raise ValueError(f"{receipt_ref} changed during verification")
        annotation = receipt_annotation(git("cat-file", "tag", receipt_id), receipt_tag, candidate)
    return release_ref, receipt_tag, receipt_id, annotation


def prepare_receipt(path: Path, version: str, candidate: str, digests: dict[str, str]) -> None:
    private_key = os.environ.pop("LINK_SDK_PUBLICATION_SIGNING_KEY", "").encode("utf-8")
    keys = publication_public_keys()
    if signing_public_key(private_key) not in keys:
        raise ValueError("LINK_SDK_PUBLICATION_SIGNING_KEY does not match a configured public key")
    _, _, _, annotation = publication_tags(version, candidate)
    if annotation is None:
        repository = os.environ.get("GITHUB_REPOSITORY", "")
        run = int(os.environ.get("GITHUB_RUN_ID", "0"))
        attempt = int(os.environ.get("GITHUB_RUN_ATTEMPT", "0"))
        payload = receipt_payload(repository, version, candidate, digests, run, attempt)
        signature = sign_receipt(private_key, payload)
        receipt = {
            "schema_version": RECEIPT_SCHEMA,
            **candidate_metadata(version, candidate),
            "sha256": digests,
            "run": run,
            "attempt": attempt,
            "signature": signature,
        }
        annotation = json.dumps(receipt, sort_keys=True) + "\n"
    verify_signed_receipt(annotation, version, candidate, digests, keys)
    path.write_bytes(annotation.encode("utf-8"))


def push_publication_tags(path: Path, version: str, candidate: str, digests: dict[str, str]) -> None:
    annotation = path.read_bytes().decode("utf-8")
    verify_signed_receipt(annotation, version, candidate, digests, publication_public_keys())
    release_ref, receipt_tag, receipt_id, remote_annotation = publication_tags(version, candidate)
    if remote_annotation is not None and remote_annotation != annotation:
        raise ValueError("Publication receipt changed after preparation")
    if receipt_id is None:
        git("fetch", "--no-tags", "--depth=1", "origin", candidate)
        tagger = git("var", "GIT_COMMITTER_IDENT").strip()
        receipt_id = git(
            "mktag",
            stdin=f"object {candidate}\ntype commit\ntag {receipt_tag}\ntagger {tagger}\n\n" + annotation,
        ).strip()

    git("push", "--atomic", "origin", f"{candidate}:{release_ref}", f"{receipt_id}:refs/tags/{receipt_tag}")


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("dist", type=Path)
    parser.add_argument("manifest", type=Path)
    parser.add_argument("version")
    parser.add_argument("candidate")
    commands = parser.add_subparsers(dest="command", required=True)
    commands.add_parser("record")
    prepare = commands.add_parser("prepare")
    prepare.add_argument("registry", choices=HOSTS)
    prepare.add_argument("pending", type=Path)
    prepare.add_argument("output", type=Path)
    verify = commands.add_parser("verify")
    verify.add_argument("registries", nargs="+", choices=HOSTS)
    for command in ("prepare-receipt", "tag"):
        commands.add_parser(command).add_argument("receipt", type=Path)
    args = parser.parse_args()

    try:
        if args.command == "record":
            write_manifest(args.dist, args.manifest, args.version, args.candidate)
            return
        expected = load_manifest(args.dist, args.manifest, args.version, args.candidate)
        if args.command == "prepare":
            missing = verify_registry(args.registry, args.version, expected, complete=False)
            needed = prepare_upload(args.dist, args.pending, missing)
            with args.output.open("a", encoding="utf-8") as output:
                output.write(f"needed={str(needed).lower()}\n")
        elif args.command == "prepare-receipt":
            prepare_receipt(args.receipt, args.version, args.candidate, expected)
        elif args.command == "tag":
            for registry in ("testpypi", "pypi"):
                verify_registry(registry, args.version, expected, complete=True)
            push_publication_tags(args.receipt, args.version, args.candidate, expected)
        else:
            for registry in args.registries:
                verify_registry(registry, args.version, expected, complete=True)
    except (OSError, ValueError) as exc:
        parser.exit(1, f"{exc}\n")
    except subprocess.CalledProcessError as exc:
        parser.exit(1, f"git {exc.cmd[1]} failed with exit code {exc.returncode}\n")


if __name__ == "__main__":
    main()
