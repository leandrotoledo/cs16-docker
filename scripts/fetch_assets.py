#!/usr/bin/env python3
"""Download, SHA-256 verify, and install third-party assets from manifest.json.

Also generates missing maps/<mapname>.res files for custom map dependencies and
optionally stages public client-downloadable assets (+ .bz2 copies) for FastDL.
Fails loudly on any HTTP error, checksum mismatch, or missing expected file.
"""

from __future__ import annotations

import argparse
import bz2
import hashlib
import json
import shutil
import struct
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request
from pathlib import Path
from typing import NoReturn

USER_AGENT = "cs16-docker-builder/1.0 (+https://github.com/leandrotoledo/cs16-docker)"
DOWNLOAD_TIMEOUT = 60
MAX_RETRIES = 3
NON_RETRYABLE_HTTP_CODES = frozenset({400, 401, 403, 404, 410})
GOLDSRC_BSP_VERSION = 30


def fail(message: str) -> NoReturn:
    print(f"ERROR: {message}", file=sys.stderr, flush=True)
    sys.exit(1)


def safe_resolve_within(base: Path, relative_path: str) -> Path:
    base_resolved = base.resolve()
    target = (base_resolved / relative_path).resolve()
    if target != base_resolved and base_resolved not in target.parents:
        fail(f"Unsafe destination path escapes target root: {relative_path!r}")
    return target


def _download_once(url: str, destination: Path) -> str:
    request = urllib.request.Request(url, headers={"User-Agent": USER_AGENT})
    with urllib.request.urlopen(request, timeout=DOWNLOAD_TIMEOUT) as response:
        status = getattr(response, "status", 200)
        if status != 200:
            raise RuntimeError(f"HTTP {status} for {url}")
        hasher = hashlib.sha256()
        total_bytes = 0
        with destination.open("wb") as output:
            for chunk in iter(lambda: response.read(65536), b""):
                output.write(chunk)
                hasher.update(chunk)
                total_bytes += len(chunk)
        if total_bytes == 0:
            raise RuntimeError(f"Empty response body from {url}")
        return hasher.hexdigest()


def download_and_verify(url: str, destination: Path, expected_sha256: str, label: str) -> str:
    """Download URL with bounded retries and abort on SHA-256 mismatch."""
    actual_sha: str | None = None
    last_error: Exception | None = None
    for attempt in range(1, MAX_RETRIES + 1):
        try:
            actual_sha = _download_once(url, destination)
            break
        except (urllib.error.HTTPError, urllib.error.URLError, TimeoutError, OSError, RuntimeError) as exc:
            last_error = exc
            if isinstance(exc, urllib.error.HTTPError) and exc.code in NON_RETRYABLE_HTTP_CODES:
                break
            if attempt < MAX_RETRIES:
                wait_seconds = attempt * 2
                print(
                    f"  Retry {attempt}/{MAX_RETRIES} after error: {exc} (waiting {wait_seconds}s)",
                    file=sys.stderr,
                    flush=True,
                )
                time.sleep(wait_seconds)

    if actual_sha is None:
        fail(f"Failed to download {url}: {last_error}")

    expected = expected_sha256.lower()
    if actual_sha != expected:
        fail(
            f"SHA-256 mismatch for {label} ({url}):\n"
            f"  expected: {expected}\n"
            f"  actual:   {actual_sha}"
        )
    return actual_sha


def _copy_overwrite(src: str, dst: str) -> None:
    dst_path = Path(dst)
    if dst_path.exists() or dst_path.is_symlink():
        dst_path.unlink()
    shutil.copy2(src, dst)


def _extract_archive(asset_id: str, archive_path: Path, install: dict, root_dir: Path, dest: Path) -> None:
    with tempfile.TemporaryDirectory(prefix=f"cs16-{asset_id}-") as tmp:
        tmp_dir = Path(tmp)
        result = subprocess.run(
            ["bsdtar", "-xf", str(archive_path), "-C", str(tmp_dir)],
            check=False,
            capture_output=True,
            text=True,
        )
        if result.returncode != 0:
            fail(f"bsdtar failed extracting {asset_id} ({archive_path.name}):\n{result.stderr.strip()}")

        include = install.get("include")
        if include:
            dest.mkdir(parents=True, exist_ok=True)
            for item in include:
                src = safe_resolve_within(tmp_dir, item)
                if not src.exists():
                    fail(f"Asset {asset_id}: expected entry {item!r} not found in archive")
                _copy_overwrite(str(src), str(dest / src.name))
            print(f"  Extracted {len(include)} selected file(s) -> {dest.relative_to(root_dir)}", flush=True)
            return

        subdir = install.get("subdir")
        src_root = safe_resolve_within(tmp_dir, subdir) if subdir else tmp_dir
        if not src_root.is_dir():
            fail(f"Asset {asset_id}: expected archive directory {subdir!r} not found")

        file_count = sum(1 for entry in src_root.rglob("*") if entry.is_file())
        if file_count == 0:
            fail(f"Asset {asset_id}: archive extracted 0 files from {src_root}")

        shutil.copytree(src_root, dest, dirs_exist_ok=True, copy_function=_copy_overwrite)
        rel_dest = "." if dest == root_dir.resolve() else str(dest.relative_to(root_dir))
        print(f"  Extracted {file_count} file(s) -> {rel_dest}", flush=True)


def install_asset(asset: dict, downloaded_path: Path, root_dir: Path) -> None:
    asset_id = asset["id"]
    install = asset["install"]
    mode = install["mode"]
    dest = safe_resolve_within(root_dir, install["dest"])

    if mode == "copy":
        dest.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(downloaded_path, dest)
        print(f"  Installed file -> {dest.relative_to(root_dir)}", flush=True)
        return

    if mode == "extract":
        _extract_archive(asset_id, downloaded_path, install, root_dir, dest)
        return

    fail(f"Asset {asset_id}: unsupported install mode {mode!r}")


def _verify_bsp_header(asset_id: str, bsp_path: Path) -> None:
    if not bsp_path.is_file() or bsp_path.stat().st_size < 4:
        fail(f"Map {asset_id}: expected BSP missing or empty at {bsp_path}")
    magic = bsp_path.read_bytes()[:4]
    if magic == b"VBSP":
        fail(f"Map {asset_id}: {bsp_path.name} is a Source Engine VBSP map, not GoldSrc BSP v30")
    version = struct.unpack("<I", magic)[0]
    if version != GOLDSRC_BSP_VERSION:
        fail(f"Map {asset_id}: unsupported BSP version {version} in {bsp_path.name} (expected 30)")


def ensure_res_file(asset: dict, cstrike_dir: Path) -> None:
    """Create maps/<mapname>.res if a map declares non-stock client dependencies."""
    map_name = asset.get("map_name", asset["name"])
    non_res_deps = [dep["path"] for dep in asset.get("dependencies", []) if dep.get("type") != "res"]
    res_path = cstrike_dir / "maps" / f"{map_name}.res"
    if not non_res_deps or res_path.is_file():
        return
    lines = [f"// Auto-generated by cs16-docker fetch_assets.py for {map_name}", *non_res_deps, ""]
    res_path.write_text("\n".join(lines), encoding="utf-8")
    print(f"  Generated maps/{map_name}.res ({len(non_res_deps)} dep(s))", flush=True)


def verify_and_install_map_dependencies(asset: dict, download_dir: Path, root_dir: Path) -> None:
    """Verify the map BSP v30 header, fetch any external deps, and ensure .res exists."""
    if asset.get("category") != "map":
        return

    cstrike_dir = safe_resolve_within(root_dir, "cstrike")
    asset_id = asset["id"]

    if bsp_rel := asset.get("bsp"):
        _verify_bsp_header(asset_id, safe_resolve_within(cstrike_dir, bsp_rel))

    dependencies = asset.get("dependencies", [])
    for index, dep in enumerate(dependencies):
        dep_rel = dep["path"]
        dep_type = dep.get("type", "asset")
        dep_source = dep.get("source", "bundled")
        dep_target = safe_resolve_within(cstrike_dir, dep_rel)

        if dep_source == "external":
            print(f"  [dep:{dep_type}] Downloading {dep_rel} from {dep['url']}", flush=True)
            dep_archive = download_dir / f"{asset_id}-dep-{index}.bin"
            download_and_verify(dep["url"], dep_archive, dep["sha256"], f"{asset_id} dependency {dep_rel}")
            if "install" in dep:
                install_asset({"id": f"{asset_id}-dep-{index}", "install": dep["install"]}, dep_archive, root_dir)
            else:
                dep_target.parent.mkdir(parents=True, exist_ok=True)
                shutil.copy2(dep_archive, dep_target)
            print(f"  [dep:{dep_type}] SHA-256 OK -> cstrike/{dep_rel}", flush=True)
        elif dep_source != "bundled":
            fail(f"Map {asset_id}: unsupported dependency source {dep_source!r} for {dep_rel!r}")

        if not dep_target.is_file() or dep_target.stat().st_size == 0:
            fail(f"Map {asset_id}: required {dep_type} dependency {dep_rel!r} missing at {dep_target}")

    ensure_res_file(asset, cstrike_dir)
    if dependencies:
        print(f"  Verified {len(dependencies)} declared map dependency file(s).", flush=True)


def stage_fastdl(manifest: dict, hlds_root: Path, stage_dir: Path) -> None:
    """Stage only public client-downloadable custom assets (+ .bz2) for FastDL HTTP serving."""
    cstrike_dir = hlds_root / "cstrike"
    if stage_dir.exists():
        shutil.rmtree(stage_dir)
    stage_dir.mkdir(parents=True, exist_ok=True)

    staged: set[str] = set()
    total_raw_bytes = 0
    total_bz2_bytes = 0

    def stage_one(relative_path: str) -> None:
        nonlocal total_raw_bytes, total_bz2_bytes
        normalized = relative_path.replace("\\", "/").lstrip("/")
        if normalized in staged:
            return
        source = cstrike_dir / normalized
        if not source.is_file():
            return
        destination = stage_dir / normalized
        destination.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(source, destination)
        raw_bytes = source.read_bytes()
        compressed = bz2.compress(raw_bytes, compresslevel=9)
        destination.with_name(destination.name + ".bz2").write_bytes(compressed)
        staged.add(normalized)
        total_raw_bytes += len(raw_bytes)
        total_bz2_bytes += len(compressed)

    for asset in manifest.get("assets", []):
        if asset.get("category") != "map":
            continue
        map_name = asset.get("map_name", asset["name"])
        stage_one(asset.get("bsp", f"maps/{map_name}.bsp"))
        stage_one(f"maps/{map_name}.res")
        for dep in asset.get("dependencies", []):
            stage_one(dep["path"])

    aqs_sound_dir = cstrike_dir / "sound" / "AQS"
    if aqs_sound_dir.is_dir():
        for wav_file in sorted(aqs_sound_dir.rglob("*.wav")):
            stage_one(str(wav_file.relative_to(cstrike_dir)))

    print(
        f"Staged {len(staged)} FastDL file(s) (+ .bz2) in {stage_dir}: "
        f"{total_raw_bytes / 1024:.1f} KiB raw -> {total_bz2_bytes / 1024:.1f} KiB bz2",
        flush=True,
    )


def main() -> None:
    parser = argparse.ArgumentParser(description="Fetch, verify, and stage cs16-docker assets.")
    parser.add_argument("--manifest", required=True, type=Path, help="Path to manifest.json")
    parser.add_argument("--target", required=True, type=Path, help="HLDS root directory")
    parser.add_argument(
        "--category",
        action="append",
        help="Optional category filter (may be specified multiple times)",
    )
    parser.add_argument(
        "--fastdl-stage",
        type=Path,
        help="Optional directory to stage public FastDL assets (+ .bz2 copies)",
    )
    args = parser.parse_args()

    if not args.manifest.is_file():
        fail(f"Manifest not found: {args.manifest}")

    manifest = json.loads(args.manifest.read_text(encoding="utf-8"))
    assets = manifest.get("assets", [])
    if not assets:
        fail("Manifest contains no assets")

    if args.category:
        allowed = set(args.category)
        assets = [asset for asset in assets if asset.get("category") in allowed]

    root_dir = args.target.resolve()
    root_dir.mkdir(parents=True, exist_ok=True)

    with tempfile.TemporaryDirectory(prefix="cs16-downloads-") as tmp_downloads:
        download_dir = Path(tmp_downloads)
        for asset in assets:
            asset_id = asset["id"]
            print(f"[{asset_id}] Downloading {asset['name']} ({asset['version']})", flush=True)
            print(f"  URL: {asset['url']}", flush=True)

            downloaded = download_dir / f"{asset_id}.bin"
            actual_sha = download_and_verify(asset["url"], downloaded, asset["sha256"], asset_id)
            print(f"  SHA-256 OK: {actual_sha}", flush=True)
            install_asset(asset, downloaded, root_dir)
            verify_and_install_map_dependencies(asset, download_dir, root_dir)

    print(f"Successfully verified and installed {len(assets)} asset(s).", flush=True)

    if args.fastdl_stage:
        stage_fastdl(manifest, root_dir, args.fastdl_stage.resolve())


if __name__ == "__main__":
    main()
