#!/usr/bin/env bash
# HoneyComb three-platform GoReleaser snapshot verification script.
#
# Validates .goreleaser.yaml with `goreleaser check`, builds a full snapshot into
# an isolated temporary dist directory (never polluting the repository), and
# asserts that every claimed binary, archive, and SHA-256 checksum exists and is
# valid. On hosts matching a release platform (for example darwin/arm64 locally
# or linux/amd64 in CI), it also runs a non-interactive smoke check on all 8
# built binaries.
#
# Release tagging policy:
#   - Root monorepo release tag: v* (triggers GoReleaser for all 8 binaries
#     across darwin/arm64, linux/amd64, and windows/amd64 with CGO_ENABLED=0).
#   - Module-scoped tags for standalone Go consumption (none pushed yet):
#       hivework/v*, workbee/v*, honeycomb/v*
#     A module-scoped tag becomes consumable from outside this repository only
#     after pkg/protocol carries a published version; until then the snapshot
#     builds from the workspace. CONTRIBUTING.md owns that order.
#
# Usage: bash scripts/release-snapshot.sh
#
# This script never creates or pushes git tags and never publishes a release.

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

for tool in goreleaser go tar python3; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    printf 'scripts/release-snapshot.sh: required tool not found in PATH: %s\n' "$tool" >&2
    exit 1
  fi
done

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/honeycomb-release-snapshot.XXXXXX")"
TMP_DIST="$TMP_DIR/dist"
TMP_CFG="$TMP_DIR/goreleaser.yaml"

cleanup() {
  if [ -n "${TMP_DIR:-}" ] && [ -d "$TMP_DIR" ]; then
    rm -rf "$TMP_DIR"
  fi
}
trap cleanup EXIT

printf '== 1/5 goreleaser check (.goreleaser.yaml)\n'
goreleaser check -f "$REPO_ROOT/.goreleaser.yaml"

printf '\n== 2/5 prepare temporary dist config (%s)\n' "$TMP_DIST"
python3 - "$REPO_ROOT/.goreleaser.yaml" "$TMP_CFG" "$TMP_DIST" <<'PY'
import pathlib
import sys

src_path, dst_path, dist_dir = sys.argv[1:4]
text = pathlib.Path(src_path).read_text(encoding="utf-8")
marker = "project_name: honeycomb\n"
if marker not in text:
    sys.stderr.write("expected 'project_name: honeycomb' in .goreleaser.yaml\n")
    sys.exit(1)
patched = text.replace(marker, f"{marker}dist: {dist_dir}\n", 1)
pathlib.Path(dst_path).write_text(patched, encoding="utf-8")
PY

printf '\n== 3/5 goreleaser release --snapshot --clean --skip=publish\n'
goreleaser release --snapshot --clean --skip=publish -f "$TMP_CFG"

printf '\n== 4/5 verify binaries, archives, and sha256 checksums\n'
python3 - "$TMP_DIST" "$REPO_ROOT/.goreleaser.yaml" <<'PY'
import json
import os
import pathlib
import shutil
import stat
import subprocess
import sys
import tarfile

dist_dir = pathlib.Path(sys.argv[1])
config_path = pathlib.Path(sys.argv[2])
metadata_path = dist_dir / "metadata.json"
artifacts_path = dist_dir / "artifacts.json"

if not metadata_path.is_file():
    sys.exit(f"missing metadata.json at {metadata_path}")
if not artifacts_path.is_file():
    sys.exit(f"missing artifacts.json at {artifacts_path}")

metadata = json.loads(metadata_path.read_text(encoding="utf-8"))
version = metadata.get("version", "").strip()
if not version:
    sys.exit("metadata.json is missing version")

artifacts = json.loads(artifacts_path.read_text(encoding="utf-8"))

expected_ids = [
    "hivework",
    "workbee",
    "honeycombd",
    "hc",
    "honeycomb-desktop",
    "honeycomb-studio",
    "honeycomb-mobile",
    "honeycomb-companion",
]

# The list above is only worth asserting while it matches the builds that
# .goreleaser.yaml declares: a build added to the configuration without a line
# here, or a name that drifted, has to fail the snapshot instead of shipping.
declared_ids = []
in_builds = False
for config_line in config_path.read_text(encoding="utf-8").splitlines():
    stripped_line = config_line.strip()
    if not stripped_line or stripped_line.startswith("#"):
        continue
    if not config_line.startswith(" "):
        in_builds = stripped_line == "builds:"
        continue
    if in_builds and stripped_line.startswith("- id:"):
        declared_ids.append(stripped_line.split(":", 1)[1].strip())

if sorted(declared_ids) != sorted(expected_ids):
    sys.exit(
        "binary list mismatch: .goreleaser.yaml builds "
        f"{sorted(declared_ids)}, this script expects {sorted(expected_ids)}"
    )
expected_platforms = [
    ("darwin", "arm64"),
    ("linux", "amd64"),
    ("windows", "amd64"),
]
expected_pairs = {
    (build_id, goos, goarch)
    for build_id in expected_ids
    for goos, goarch in expected_platforms
}

binaries = {}
archives = {}
checksums = []

for item in artifacts:
    atype = item.get("type")
    extra = item.get("extra") or {}
    if atype == "Binary":
        build_id = extra.get("ID")
        goos = item.get("goos")
        goarch = item.get("goarch")
        binaries[(build_id, goos, goarch)] = item
    elif atype == "Archive":
        archive_id = extra.get("ID")
        goos = item.get("goos")
        goarch = item.get("goarch")
        archives[(archive_id, goos, goarch)] = item
    elif atype == "Checksum":
        checksums.append(item)

missing_bins = sorted(expected_pairs - set(binaries.keys()))
extra_bins = sorted(set(binaries.keys()) - expected_pairs)
if missing_bins or extra_bins:
    sys.exit(f"binary matrix mismatch: missing={missing_bins}, extra={extra_bins}")

missing_arch = sorted(expected_pairs - set(archives.keys()))
extra_arch = sorted(set(archives.keys()) - expected_pairs)
if missing_arch or extra_arch:
    sys.exit(f"archive matrix mismatch: missing={missing_arch}, extra={extra_arch}")

has_file_cmd = shutil.which("file") is not None
expected_file_markers = {
    "darwin": ("Mach-O", "arm64"),
    "linux": ("ELF", "x86-64"),
    "windows": ("PE32+", "Windows"),
}

for build_id, goos, goarch in sorted(expected_pairs):
    item = binaries[(build_id, goos, goarch)]
    bin_path = pathlib.Path(item["path"])
    if not bin_path.is_absolute():
        bin_path = dist_dir / bin_path
    if not bin_path.is_file() or bin_path.stat().st_size == 0:
        sys.exit(f"missing or empty binary: {bin_path}")

    expected_name = f"{build_id}.exe" if goos == "windows" else build_id
    if bin_path.name != expected_name:
        sys.exit(f"unexpected binary name {bin_path.name}, want {expected_name}")

    if goos != "windows" and not (bin_path.stat().st_mode & stat.S_IXUSR):
        sys.exit(f"unix binary is not executable: {bin_path}")

    proc = subprocess.run(
        ["go", "version", "-m", str(bin_path)],
        capture_output=True,
        text=True,
        check=False,
    )
    if proc.returncode != 0:
        sys.exit(f"go version -m failed for {bin_path}: {proc.stderr}")
    meta_out = proc.stdout
    for needle in ("CGO_ENABLED=0", f"GOOS={goos}", f"GOARCH={goarch}"):
        if needle not in meta_out:
            sys.exit(f"{bin_path}: go version -m missing {needle!r}")

    if has_file_cmd:
        fproc = subprocess.run(
            ["file", str(bin_path)],
            capture_output=True,
            text=True,
            check=False,
        )
        if fproc.returncode != 0:
            sys.exit(f"file command failed for {bin_path}: {fproc.stderr}")
        for marker in expected_file_markers[goos]:
            if marker not in fproc.stdout:
                sys.exit(f"{bin_path}: unexpected file type {fproc.stdout.strip()!r}, want {marker!r}")

    arch_item = archives[(build_id, goos, goarch)]
    arch_path = pathlib.Path(arch_item["path"])
    if not arch_path.is_absolute():
        arch_path = dist_dir / arch_path
    expected_stem = f"{build_id}_{version}_{goos}_{goarch}"
    expected_arch_name = f"{expected_stem}.tar.gz"
    if arch_path.name != expected_arch_name:
        sys.exit(f"unexpected archive name {arch_path.name}, want {expected_arch_name}")
    if not arch_path.is_file() or arch_path.stat().st_size == 0:
        sys.exit(f"missing or empty archive: {arch_path}")

    expected_member = f"{expected_stem}/{expected_name}"
    with tarfile.open(arch_path, "r:gz") as tf:
        names = tf.getnames()
    if expected_member not in names:
        sys.exit(f"archive {arch_path.name} missing member {expected_member}; got {names}")

    print(f"  ok  {build_id:18s} {goos}/{goarch:6s} -> {arch_path.name} ({bin_path.stat().st_size} bytes)")

if len(checksums) != 1:
    sys.exit(f"expected 1 checksum artifact, got {len(checksums)}")

checksum_path = pathlib.Path(checksums[0]["path"])
if not checksum_path.is_absolute():
    checksum_path = dist_dir / checksum_path
expected_checksum_name = f"honeycomb_{version}_checksums.txt"
if checksum_path.name != expected_checksum_name:
    sys.exit(f"unexpected checksum filename {checksum_path.name}, want {expected_checksum_name}")
if not checksum_path.is_file() or checksum_path.stat().st_size == 0:
    sys.exit(f"missing or empty checksum file: {checksum_path}")

checksum_lines = [line for line in checksum_path.read_text(encoding="utf-8").splitlines() if line.strip()]
if len(checksum_lines) != len(expected_pairs):
    sys.exit(f"checksum file has {len(checksum_lines)} entries, want {len(expected_pairs)}")

if shutil.which("sha256sum"):
    cproc = subprocess.run(["sha256sum", "-c", checksum_path.name], cwd=dist_dir, capture_output=True, text=True)
elif shutil.which("shasum"):
    cproc = subprocess.run(["shasum", "-a", "256", "-c", checksum_path.name], cwd=dist_dir, capture_output=True, text=True)
else:
    sys.exit("neither sha256sum nor shasum found to verify checksums")

if cproc.returncode != 0:
    sys.exit(f"checksum verification failed:\n{cproc.stdout}\n{cproc.stderr}")

print(f"  ok  checksums verified ({checksum_path.name}, {len(checksum_lines)} archives)")
PY

HOST_GOOS="$(go env GOOS)"
HOST_GOARCH="$(go env GOARCH)"
printf '\n== 5/5 host smoke check (%s/%s)\n' "$HOST_GOOS" "$HOST_GOARCH"

python3 - "$TMP_DIST" "$HOST_GOOS" "$HOST_GOARCH" <<'PY'
import json
import pathlib
import subprocess
import sys

dist_dir = pathlib.Path(sys.argv[1])
host_goos, host_goarch = sys.argv[2], sys.argv[3]
metadata = json.loads((dist_dir / "metadata.json").read_text(encoding="utf-8"))
version = metadata["version"]
artifacts = json.loads((dist_dir / "artifacts.json").read_text(encoding="utf-8"))

host_bins = {}
for item in artifacts:
    if item.get("type") != "Binary":
        continue
    if item.get("goos") == host_goos and item.get("goarch") == host_goarch:
        build_id = (item.get("extra") or {}).get("ID")
        p = pathlib.Path(item["path"])
        if not p.is_absolute():
            p = dist_dir / p
        host_bins[build_id] = p

if not host_bins:
    print(f"  skip  no built binaries match host {host_goos}/{host_goarch}")
    sys.exit(0)

smoke_cmds = {
    "hivework": (["--version"], f"hivework {version}"),
    "workbee": (["version"], f"workbee {version} "),
    "honeycombd": (["-version"], f"honeycombd {version}"),
    "hc": (["version"], f"hc {version} "),
    "honeycomb-desktop": (["--version"], f'"version": "{version}"'),
    "honeycomb-studio": (["-version"], f"HoneyComb Studio {version}"),
    "honeycomb-mobile": (["-status"], f"honeycomb-mobile {version} "),
    "honeycomb-companion": (["-version"], f"honeycomb-companion {version}"),
}

for build_id, (args, expected_substr) in smoke_cmds.items():
    bin_path = host_bins.get(build_id)
    if not bin_path:
        sys.exit(f"missing host binary for {build_id} ({host_goos}/{host_goarch})")
    proc = subprocess.run([str(bin_path), *args], capture_output=True, text=True, check=False)
    if proc.returncode != 0:
        sys.exit(f"smoke run failed: {bin_path} {' '.join(args)} -> rc={proc.returncode}\n{proc.stderr}")
    combined = (proc.stdout + proc.stderr).strip()
    if expected_substr not in combined:
        sys.exit(f"smoke run output mismatch for {build_id}: got {combined!r}, want substring {expected_substr!r}")
    first_line = combined.splitlines()[0] if combined else ""
    print(f"  ok  {build_id:18s} {' '.join(args):10s} -> {first_line}")
PY

printf '\nscripts/release-snapshot.sh: all release snapshot checks passed\n'
