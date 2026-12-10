# Copyright Solace Corporation
#
# Use of this software is governed by the Apache License, Version 2.0
# (Apache-2.0) included in the LICENSE-APACHE file.

"""Exercise publication verification with local archives and Warehouse response fixtures."""

import base64
import io
import json
import subprocess
import sys
import tarfile
import zipfile
from pathlib import Path
from urllib.error import HTTPError

import pytest

CI = Path(__file__).resolve().parents[1] / "ci"
sys.path.insert(0, str(CI))
import publication  # noqa: E402

sys.path.remove(str(CI))

VERSION = "0.3.0"
CANDIDATE = "a" * 40
WHEEL = "sam_link_sdk-0.3.0-py3-none-any.whl"
SDIST = "sam_link_sdk-0.3.0.tar.gz"


def write_wheel(path, files):
    with zipfile.ZipFile(path, "w", compression=zipfile.ZIP_DEFLATED) as wheel:
        for name, data in files.items():
            wheel.writestr(name, data)


def write_sdist(path, files):
    with tarfile.open(path, "w:gz") as source:
        for name, data in files.items():
            entry = tarfile.TarInfo(f"sam_link_sdk-{VERSION}/{name}")
            entry.size = len(data)
            source.addfile(entry, io.BytesIO(data))


@pytest.fixture
def build(tmp_path):
    dist = tmp_path / "dist"
    dist.mkdir()
    write_wheel(dist / WHEEL, {"sam_link_sdk-0.3.0.dist-info/METADATA": b"Name: sam-link-sdk\nVersion: 0.3.0\n"})
    write_sdist(dist / SDIST, {"PKG-INFO": b"Name: sam-link-sdk\nVersion: 0.3.0\n", "README.md": b"# Link SDK\n"})
    manifest = tmp_path / "manifest.json"
    publication.write_manifest(dist, manifest, VERSION, CANDIDATE)
    return dist, manifest


@pytest.fixture
def release(build):
    expected = publication.load_manifest(*build, VERSION, CANDIDATE)
    return [
        {"filename": name, "packagetype": kind, "digests": {"sha256": expected[name]}, "yanked": False}
        for name, kind in [(WHEEL, "bdist_wheel"), (SDIST, "sdist")]
    ]


@pytest.fixture
def prepare(monkeypatch, tmp_path, build, release):
    pending, output = tmp_path / "pending", tmp_path / "output"
    monkeypatch.setattr(publication, "release_files", lambda registry, version: release)
    monkeypatch.setattr(
        sys,
        "argv",
        ["publication.py", *map(str, build), VERSION, CANDIDATE, "prepare", "pypi", str(pending), str(output)],
    )
    return pending, output


def test_exact_complete_release_needs_no_upload(build, prepare):
    pending, output = prepare
    publication.main()
    assert output.read_text() == "needed=false\n"
    assert not pending.exists()
    expected = publication.load_manifest(*build, VERSION, CANDIDATE)
    for registry in ("pypi", "testpypi"):
        assert publication.verify_registry(registry, VERSION, expected, complete=True) == set()


@pytest.mark.parametrize("missing_index", [0, 1])
def test_partial_release_stages_only_the_missing_archive(build, release, prepare, missing_index):
    pending, output = prepare
    missing = release.pop(missing_index)["filename"]
    publication.main()
    assert output.read_text() == "needed=true\n"
    assert sorted(path.name for path in pending.iterdir()) == [missing]
    assert (pending / missing).read_bytes() == (build[0] / missing).read_bytes()

    expected = publication.load_manifest(*build, VERSION, CANDIDATE)
    with pytest.raises(ValueError, match="Missing distributions"):
        publication.verify_registry("pypi", VERSION, expected, complete=True)


def test_retry_recognizes_a_completed_upload(build, release, prepare):
    pending, output = prepare
    missing = release.pop()
    publication.main()
    assert (pending / SDIST).exists()

    release.append(missing)
    publication.main()
    assert output.read_text().splitlines() == ["needed=true", "needed=false"]
    expected = publication.load_manifest(*build, VERSION, CANDIDATE)
    assert publication.verify_registry("pypi", VERSION, expected, complete=True) == set()


def test_first_upload_stages_both_archives(release, prepare):
    pending, output = prepare
    release.clear()
    publication.main()
    assert output.read_text() == "needed=true\n"
    assert {path.name for path in pending.iterdir()} == {WHEEL, SDIST}


@pytest.mark.parametrize(
    ("change", "message"),
    [
        ({"filename": "another_project-0.3.0.tar.gz"}, "Unexpected registry distribution"),
        ({"filename": "sam_link_sdk-0.3.0-py2-none-any.whl"}, "Unexpected registry distribution"),
        ({"digests": {"sha256": "0" * 64}}, "Registry SHA-256 mismatch"),
        ({"digests": {"sha256": "invalid"}}, "Registry SHA-256 mismatch"),
        ({"digests": {}}, "Invalid registry distribution record"),
        ({"packagetype": "bdist_wheel"}, "Invalid registry distribution record"),
        ({"yanked": True}, "Yanked distribution"),
        ({"yanked": 0}, "invalid yank status"),
    ],
)
def test_invalid_registry_records_fail_before_staging(release, prepare, capsys, change, message):
    pending, output = prepare
    release[1].update(change)
    with pytest.raises(SystemExit) as exc:
        publication.main()
    assert exc.value.code == 1
    assert message in capsys.readouterr().err
    assert not pending.exists()
    assert not output.exists()


def test_duplicate_registry_records_fail(build, release):
    expected = publication.load_manifest(*build, VERSION, CANDIDATE)
    with pytest.raises(ValueError, match="Duplicate registry distribution"):
        publication.missing_files([release[0], release[0]], expected, VERSION)


def test_candidate_and_downloaded_bytes_must_match_the_manifest(build):
    with pytest.raises(ValueError, match="expected release candidate"):
        publication.load_manifest(*build, VERSION, "b" * 40)
    (build[0] / WHEEL).write_bytes(b"replaced wheel")
    with pytest.raises(ValueError, match="Local distributions do not match"):
        publication.load_manifest(*build, VERSION, CANDIDATE)


def test_unrelated_local_file_cannot_enter_the_manifest(build):
    (build[0] / "other.txt").touch()
    with pytest.raises(ValueError, match="exactly two regular distribution files"):
        publication.write_manifest(*build, VERSION, CANDIDATE)


@pytest.mark.parametrize(
    ("archive", "write", "name", "contents"),
    [
        (WHEEL, write_wheel, "sam_link_sdk-0.3.0.dist-info/METADATA", b"Project-URL: https://team.atlassian.net/"),
        (WHEEL, write_wheel, "sam_link_sdk/docs/guide.md", b"See %s-%d for details." % (b"datago", 123)),
        (SDIST, write_sdist, "PKG-INFO", b"See (DATAGOMILE-456)."),
        (SDIST, write_sdist, "README.md", b"More: https://team.atlassian.net/browse/issues"),
        (SDIST, write_sdist, "README.md", b"See DATAGO&#45;123."),
        (WHEEL, write_wheel, "sam_link_sdk-0.3.0.dist-info/METADATA", b"See https://team.atlassian%2enet/browse/x."),
    ],
)
def test_publication_does_not_record_or_stage_archive_containing_jira_references(build, archive, write, name, contents):
    dist, manifest = build
    manifest.unlink()
    write(dist / archive, {name: contents})

    with pytest.raises(ValueError, match="Remove internal Jira references") as exc:
        publication.write_manifest(*build, VERSION, CANDIDATE)
    assert contents.decode() not in str(exc.value)
    assert not manifest.exists()

    old_record = {
        **publication.candidate_metadata(VERSION, CANDIDATE),
        "sha256": publication.local_digests(dist, VERSION),
    }
    manifest.write_text(json.dumps(old_record))
    with pytest.raises(ValueError, match="Remove internal Jira references"):
        publication.load_manifest(*build, VERSION, CANDIDATE)


@pytest.mark.parametrize("archive", [WHEEL, SDIST])
def test_manifest_cannot_record_an_unreadable_archive(build, archive):
    dist, manifest = build
    manifest.unlink()
    (dist / archive).write_bytes(b"not an archive")
    with pytest.raises(ValueError, match="Could not inspect the distribution"):
        publication.write_manifest(*build, VERSION, CANDIDATE)
    assert not manifest.exists()


@pytest.mark.parametrize(("registry", "host"), [("pypi", "pypi.org"), ("testpypi", "test.pypi.org")])
def test_registry_reads_are_unauthenticated_and_use_only_the_fixed_host(monkeypatch, release, registry, host):
    class FixtureOpener:
        def open(self, request, *, timeout):
            assert request.full_url == f"https://{host}/pypi/sam-link-sdk/{VERSION}/json"
            assert request.header_items() == [("Accept", "application/json"), ("Cache-control", "no-cache")]
            assert timeout == 15
            info = {"name": "sam-link-sdk", "version": VERSION, "yanked": False}
            return io.BytesIO(json.dumps({"info": info, "urls": release}).encode())

    def fixture_opener(proxy, redirects):
        assert proxy.proxies == {}
        assert redirects.redirect_request(None, None, 302, "", {}, "https://elsewhere.invalid") is None
        return FixtureOpener()

    monkeypatch.setattr(publication, "build_opener", fixture_opener)
    assert publication.release_files(registry, VERSION) == release


@pytest.mark.parametrize("status", [404, 403, 302, 503])
def test_only_a_registry_404_means_no_release(monkeypatch, status):
    class FixtureOpener:
        def open(self, request, *, timeout):
            raise HTTPError(request.full_url, status, "fixture", {}, None)

    monkeypatch.setattr(publication, "build_opener", lambda *handlers: FixtureOpener())
    if status == 404:
        assert publication.release_files("pypi", VERSION) == []
    else:
        with pytest.raises(HTTPError):
            publication.release_files("pypi", VERSION)


@pytest.mark.parametrize(
    ("change", "message"),
    [
        ({"name": "another-project"}, "did not return metadata"),
        ({"version": "9.9.9"}, "did not return metadata"),
        ({"yanked": True}, "returned a yanked release"),
    ],
)
def test_unrelated_or_yanked_release_metadata_is_rejected(monkeypatch, change, message):
    info = {"name": "sam-link-sdk", "version": VERSION, "yanked": False, **change}

    class FixtureOpener:
        def open(self, request, *, timeout):
            return io.BytesIO(json.dumps({"info": info, "urls": []}).encode())

    monkeypatch.setattr(publication, "build_opener", lambda *handlers: FixtureOpener())
    with pytest.raises(ValueError, match=message):
        publication.release_files("pypi", VERSION)


RELEASE_REF = f"refs/tags/sam-link-sdk-v{VERSION}"
RECEIPT_TAG = f"sam-link-sdk-publication-v{VERSION}"
RECEIPT_REF = f"refs/tags/{RECEIPT_TAG}"
REPOSITORY = "Example/SDK"


def git(*args):
    return subprocess.check_output(["git", *args], encoding="utf-8").strip()


@pytest.fixture
def signing_key():
    return subprocess.check_output(["openssl", "genpkey", "-algorithm", "ED25519"], encoding="utf-8")


def public_key(private_key):
    return base64.b64encode(publication.signing_public_key(private_key.encode())).decode("ascii")


@pytest.fixture
def tag_run(tmp_path, monkeypatch, build, release, signing_key):
    monkeypatch.chdir(tmp_path)
    monkeypatch.setenv("GIT_COMMITTER_NAME", "Release Fixture")
    monkeypatch.setenv("GIT_COMMITTER_EMAIL", "fixture@example.com")
    git("init", "--bare", "--object-format=sha1", "--template=", "remote.git")
    git("init", "--object-format=sha1", "--template=", "checkout")
    monkeypatch.chdir(tmp_path / "checkout")
    git("remote", "add", "origin", (tmp_path / "remote.git").as_uri())
    git("commit", "--allow-empty", "--no-gpg-sign", "--author=Release Fixture <fixture@example.com>", "-m", "Candidate")
    candidate = git("rev-parse", "HEAD")
    git("push", "origin", "HEAD:refs/heads/main")
    publication.write_manifest(*build, VERSION, candidate)
    monkeypatch.setattr(publication, "release_files", lambda registry, version: release)
    receipt = tmp_path / "publication-receipt.json"
    pinned_keys = (public_key(signing_key),)

    def run(command, *, attempt=1, key=signing_key, keys=pinned_keys):
        with monkeypatch.context() as step:
            step.setenv("GITHUB_REPOSITORY", REPOSITORY)
            step.setenv("GITHUB_RUN_ID", "998")
            step.setenv("GITHUB_RUN_ATTEMPT", str(attempt))
            step.setenv("LINK_SDK_PUBLICATION_PUBLIC_KEYS", json.dumps(list(keys)))
            if command == "prepare-receipt":
                step.setenv("LINK_SDK_PUBLICATION_SIGNING_KEY", key)
            step.setattr(sys, "argv", ["publication.py", *map(str, build), VERSION, candidate, command, str(receipt)])
            publication.main()

    return candidate, receipt, run


@pytest.mark.parametrize("legacy_tag", [False, True])
def test_publication_tags_the_candidate_and_accepts_an_exact_retry(tag_run, release, legacy_tag):
    candidate, receipt, run = tag_run
    if legacy_tag:
        git("push", "origin", f"{candidate}:{RELEASE_REF}")

    run("prepare-receipt")
    original = receipt.read_text()
    run("tag")

    refs = git("ls-remote", "--refs", "origin", RELEASE_REF, RECEIPT_REF)
    assert git("--git-dir=../remote.git", "rev-parse", RELEASE_REF) == candidate
    tag = subprocess.check_output(["git", "--git-dir=../remote.git", "cat-file", "tag", RECEIPT_REF], encoding="utf-8")
    header, annotation = tag.split("\n\n", 1)
    assert header.splitlines()[:3] == [f"object {candidate}", "type commit", f"tag {RECEIPT_TAG}"]
    assert annotation == original
    record = json.loads(annotation)
    assert len(base64.b64decode(record.pop("signature"), validate=True)) == 64
    assert record == {
        "schema_version": 2,
        "project": "sam-link-sdk",
        "version": VERSION,
        "candidate": candidate,
        "sha256": {entry["filename"]: entry["digests"]["sha256"] for entry in release},
        "run": 998,
        "attempt": 1,
    }
    run("prepare-receipt", attempt=2)
    assert receipt.read_text() == original
    run("tag", attempt=2)
    assert git("ls-remote", "--refs", "origin", RELEASE_REF, RECEIPT_REF) == refs


def test_receipt_payload_uses_the_shared_canonical_order():
    expected = f"sam-link-sdk-publication-v2\nexample/sdk\n{VERSION}\n{CANDIDATE}\n998\n2\n"
    expected += f"{WHEEL}={'1' * 64}\n{SDIST}={'2' * 64}\n"
    hashes = {SDIST: "2" * 64, WHEEL: "1" * 64}
    assert publication.receipt_payload(REPOSITORY, VERSION, CANDIDATE, hashes, 998, 2) == expected.encode("utf-8")


def test_publication_preserves_a_receipt_signed_with_a_retained_key(tag_run, signing_key):
    _, receipt, run = tag_run
    run("prepare-receipt")
    original = receipt.read_text()
    run("tag")
    rotated = subprocess.check_output(["openssl", "genpkey", "-algorithm", "ED25519"], encoding="utf-8")
    rotated_public = public_key(rotated)
    with pytest.raises(SystemExit):
        run("prepare-receipt", key=rotated, attempt=2, keys=[rotated_public])
    keys = [rotated_public, public_key(signing_key)]
    run("prepare-receipt", key=rotated, attempt=2, keys=keys)
    assert receipt.read_text() == original
    run("tag", attempt=2, keys=keys)


def test_publication_rejects_an_invalid_key_before_upload(tag_run):
    _, receipt, run = tag_run
    with pytest.raises(SystemExit):
        run("prepare-receipt", key="")
    assert not receipt.exists()


def test_publication_rejects_an_unpinned_key_before_upload(tag_run):
    _, receipt, run = tag_run
    different = subprocess.check_output(["openssl", "genpkey", "-algorithm", "ED25519"], encoding="utf-8")
    with pytest.raises(SystemExit):
        run("prepare-receipt", key=different)
    assert not receipt.exists()


def test_publication_rejects_a_tampered_staged_receipt(tag_run):
    _, receipt, run = tag_run
    run("prepare-receipt")
    record = json.loads(receipt.read_text())
    record["attempt"] += 1
    receipt.write_text(json.dumps(record) + "\n")
    with pytest.raises(SystemExit):
        run("tag")
    assert git("ls-remote", "--refs", "origin", RELEASE_REF, RECEIPT_REF) == ""


@pytest.mark.parametrize("registry", publication.HOSTS)
def test_legacy_tag_never_gets_a_receipt_without_current_checks(tag_run, release, monkeypatch, registry):
    candidate, _, run = tag_run
    git("push", "origin", f"{candidate}:{RELEASE_REF}")
    run("prepare-receipt")
    monkeypatch.setattr(
        publication, "release_files", lambda name, version: release[:-1] if name == registry else release
    )
    with pytest.raises(SystemExit):
        run("tag")
    assert git("ls-remote", "--refs", "origin", RECEIPT_REF) == ""


@pytest.mark.parametrize("existing", ["none", "release", "receipt", "both"])
def test_check_tags_accepts_absent_or_exact_refs_without_writing(tag_run, monkeypatch, existing):
    candidate, _, run = tag_run
    if existing in ("receipt", "both"):
        run("prepare-receipt")
        run("tag")
        if existing == "receipt":
            git("push", "origin", f":{RELEASE_REF}")
    elif existing == "release":
        git("push", "origin", f"{candidate}:{RELEASE_REF}")

    refs = git("ls-remote", "--refs", "origin", RELEASE_REF, RECEIPT_REF)

    def no_registry_read(registry, version):
        pytest.fail("The tag check must work before the registries have the release")

    monkeypatch.setattr(publication, "release_files", no_registry_read)
    run("prepare-receipt")
    assert git("ls-remote", "--refs", "origin", RELEASE_REF, RECEIPT_REF) == refs
    assert git("tag", "--list") == ""


@pytest.mark.parametrize(
    ("conflicting_ref", "alteration"),
    [
        (RELEASE_REF, {}),
        (RECEIPT_REF, {"schema_version": 1}),
        (RECEIPT_REF, {"version": "0.9.0"}),
        (RECEIPT_REF, {"run": 999}),
    ],
)
def test_publication_rejects_conflicting_refs_before_upload_and_rechecks(tag_run, conflicting_ref, alteration):
    candidate, staged, run = tag_run
    run("prepare-receipt")

    tag = conflicting_ref.removeprefix("refs/tags/")
    receipt = {**json.loads(staged.read_text()), **alteration}
    git("tag", "-a", "--no-sign", "-m", json.dumps(receipt), tag, candidate)
    git("push", "origin", conflicting_ref)
    refs = git("ls-remote", "--refs", "origin", RELEASE_REF, RECEIPT_REF)

    with pytest.raises(SystemExit):
        run("prepare-receipt")

    assert git("ls-remote", "--refs", "origin", RELEASE_REF, RECEIPT_REF) == refs
    with pytest.raises(SystemExit):
        run("tag")

    assert git("ls-remote", "--refs", "origin", RELEASE_REF, RECEIPT_REF) == refs


def test_publication_requires_atomic_push(tag_run):
    _, _, run = tag_run
    run("prepare-receipt")
    git("--git-dir=../remote.git", "config", "receive.advertiseAtomic", "false")
    with pytest.raises(SystemExit):
        run("tag")
    assert git("ls-remote", "--refs", "origin", RELEASE_REF, RECEIPT_REF) == ""


@pytest.mark.parametrize("header_line", [f"object {'b' * 40}", "type tag", "tag another-receipt"])
def test_receipt_requires_the_exact_tag_name_and_direct_commit_target(header_line):
    header = {"object": CANDIDATE, "type": "commit", "tag": RECEIPT_TAG}
    key, value = header_line.split(" ", 1)
    header[key] = value
    tag = "\n".join(f"{field} {value}" for field, value in header.items()) + "\n\n{}"
    with pytest.raises(ValueError, match="targeting the published commit"):
        publication.receipt_annotation(tag, RECEIPT_TAG, CANDIDATE)


@pytest.mark.parametrize("alteration", [{"schema_version": 2.0}, {"run": True}, {"attempt": 0}])
def test_receipt_requires_positive_integer_schema_and_run_fields(alteration):
    expected = {"schema_version": 2}
    receipt = {**expected, "run": 998, "attempt": 1, "signature": base64.b64encode(bytes(64)).decode(), **alteration}
    with pytest.raises(ValueError, match="does not match"):
        publication.validate_receipt(json.dumps(receipt), expected)
