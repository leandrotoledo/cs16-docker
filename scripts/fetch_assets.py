#!/usr/bin/env python3
"""Download, SHA-256 verify, and install all third-party assets from manifest.json.

Fails loudly (non-zero exit) on any HTTP error, network failure, checksum
mismatch, or missing expected archive path so a broken upstream URL can never
produce a half-built server image.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import shutil
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request
from pathlib import Path

USER_AGENT = "cs16-docker-builder/1.0 (+https://github.com/leandrotoledo/cs16-docker)"
DOWNLOAD_TIMEOUT = 60
MAX_RETRIES = 3


def fail(msg: str) -> None:
    print(f"ERROR: {msg}", file=sys.stderr, flush=True)
    sys.exit(1)


def download_file(url: str, dest: Path) -> str:
    """Download URL to dest and return its lowercase SHA-256 hex digest."""
    last_err: Exception | None = None
    for attempt in range(1, MAX_RETRIES + 1):
        try:
            req = urllib.request.Request(url, headers={"User-Agent": USER_AGENT})
            with urllib.request.urlopen(req, timeout=DOWNLOAD_TIMEOUT) as resp:
                status = getattr(resp, "status", 200)
                if status != 200:
                    raise RuntimeError(f"HTTP {status} for {url}")
                hasher = hashlib.sha256()
                size = 0
                with dest.open("wb") as fh:
                    while True:
                        chunk = resp.read(65536)
                        if not chunk:
                            break
                        fh.write(chunk)
                        hasher.update(chunk)
                        size += len(chunk)
                if size == 0:
                    raise RuntimeError(f"Empty response body from {url}")
                return hasher.hexdigest()
        except (urllib.error.HTTPError, urllib.error.URLError, TimeoutError, OSError, RuntimeError) as exc:
            last_err = exc
            if isinstance(exc, urllib.error.HTTPError) and exc.code in (400, 401, 403, 404, 410):
                # Hard HTTP client error: do not retry dead URLs.
                break
            if attempt < MAX_RETRIES:
                wait = attempt * 2
                print(
                    f"  Retry {attempt}/{MAX_RETRIES} after error: {exc} (waiting {wait}s)",
                    file=sys.stderr,
                    flush=True,
                )
                time.sleep(wait)
    fail(f"Failed to download {url}: {last_err}")
    raise AssertionError("unreachable")


def safe_resolve_within(base: Path, rel: str) -> Path:
    target = (base / rel).resolve()
    base_resolved = base.resolve()
    if target != base_resolved and base_resolved not in target.parents:
        fail(f"Unsafe destination path escapes target root: {rel!r}")
    return target


def copy_tree(src: Path, dst: Path) -> int:
    """Recursively copy src directory contents into dst, returning file count."""
    count = 0
    dst.mkdir(parents=True, exist_ok=True)
    for root, dirs, files in os.walk(src):
        rel = Path(root).relative_to(src)
        target_dir = dst / rel
        target_dir.mkdir(parents=True, exist_ok=True)
        for name in files:
            s = Path(root) / name
            d = target_dir / name
            if d.exists() or d.is_symlink():
                d.unlink()
            shutil.copy2(s, d)
            count += 1
    return count


def install_asset(asset: dict, downloaded: Path, root_dir: Path) -> None:
    asset_id = asset["id"]
    install = asset["install"]
    mode = install["mode"]
    dest = safe_resolve_within(root_dir, install["dest"])

    if mode == "copy":
        dest.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(downloaded, dest)
        print(f"  Installed file -> {dest.relative_to(root_dir)}", flush=True)
        return

    if mode == "extract":
        with tempfile.TemporaryDirectory(prefix=f"cs16-{asset_id}-") as tmp:
            tmp_path = Path(tmp)
            proc = subprocess.run(
                ["bsdtar", "-xf", str(downloaded), "-C", str(tmp_path)],
                capture_output=True,
                text=True,
            )
            if proc.returncode != 0:
                fail(
                    f"bsdtar failed extracting {asset_id} ({downloaded.name}):\n"
                    f"{proc.stderr.strip()}"
                )

            include = install.get("include")
            subdir = install.get("subdir")

            if include:
                dest.mkdir(parents=True, exist_ok=True)
                installed = 0
                for item in include:
                    src = safe_resolve_within(tmp_path, item)
                    if not src.exists():
                        fail(
                            f"Asset {asset_id}: expected entry {item!r} not found in archive"
                        )
                    target = dest / src.name
                    shutil.copy2(src, target)
                    installed += 1
                print(
                    f"  Extracted {installed} selected file(s) -> {dest.relative_to(root_dir)}",
                    flush=True,
                )
                return

            src_root = safe_resolve_within(tmp_path, subdir) if subdir else tmp_path
            if not src_root.is_dir():
                fail(
                    f"Asset {asset_id}: expected archive directory {subdir!r} not found"
                )
            count = copy_tree(src_root, dest)
            if count == 0:
                fail(f"Asset {asset_id}: archive extracted 0 files from {src_root}")
            rel_dest = "." if dest == root_dir.resolve() else str(dest.relative_to(root_dir))
            print(f"  Extracted {count} file(s) -> {rel_dest}", flush=True)
            return

    fail(f"Asset {asset_id}: unsupported install mode {mode!r}")


def verify_and_install_map_dependencies(asset: dict, dl_dir: Path, root_dir: Path) -> None:
    """Verify the map's .bsp and all declared dependencies exist (or fetch external deps)."""
    if asset.get("category") != "map":
        return

    cstrike_dir = safe_resolve_within(root_dir, "cstrike")
    asset_id = asset["id"]

    bsp_rel = asset.get("bsp")
    if bsp_rel:
        bsp_path = safe_resolve_within(cstrike_dir, bsp_rel)
        if not bsp_path.is_file() or bsp_path.stat().st_size == 0:
            fail(f"Map {asset_id}: expected BSP {bsp_rel!r} missing after install")

    deps = asset.get("dependencies", [])
    for idx, dep in enumerate(deps):
        dep_rel = dep["path"]
        dep_type = dep.get("type", "asset")
        dep_source = dep.get("source", "bundled")
        dep_target = safe_resolve_within(cstrike_dir, dep_rel)

        if dep_source == "external":
            dep_url = dep["url"]
            dep_sha = dep["sha256"].lower()
            print(f"  [dep:{dep_type}] Downloading {dep_rel} from {dep_url}", flush=True)
            dep_dl = dl_dir / f"{asset_id}-dep-{idx}.bin"
            actual_sha = download_file(dep_url, dep_dl)
            if actual_sha != dep_sha:
                fail(
                    f"SHA-256 mismatch for {asset_id} dependency {dep_rel} ({dep_url}):\n"
                    f"  expected: {dep_sha}\n"
                    f"  actual:   {actual_sha}"
                )
            if "install" in dep:
                install_asset(
                    {"id": f"{asset_id}-dep-{idx}", "install": dep["install"]},
                    dep_dl,
                    root_dir,
                )
            else:
                dep_target.parent.mkdir(parents=True, exist_ok=True)
                shutil.copy2(dep_dl, dep_target)
            print(f"  [dep:{dep_type}] SHA-256 OK -> cstrike/{dep_rel}", flush=True)
        elif dep_source != "bundled":
            fail(f"Map {asset_id}: unsupported dependency source {dep_source!r} for {dep_rel!r}")

        if not dep_target.is_file() or dep_target.stat().st_size == 0:
            fail(
                f"Map {asset_id}: required {dep_type} dependency {dep_rel!r} is missing "
                f"at {dep_target} after installation"
            )

    if deps:
        print(f"  Verified {len(deps)} declared map dependency file(s).", flush=True)


def main() -> None:
    parser = argparse.ArgumentParser(description="Fetch and verify cs16-docker assets.")
    parser.add_argument("--manifest", required=True, type=Path, help="Path to manifest.json")
    parser.add_argument("--target", required=True, type=Path, help="HLDS root directory")
    parser.add_argument(
        "--category",
        action="append",
        help="Optional category filter (may be specified multiple times)",
    )
    args = parser.parse_args()

    if not args.manifest.is_file():
        fail(f"Manifest not found: {args.manifest}")

    with args.manifest.open("r", encoding="utf-8") as fh:
        manifest = json.load(fh)

    assets = manifest.get("assets", [])
    if not assets:
        fail("Manifest contains no assets")

    if args.category:
        allowed = set(args.category)
        assets = [a for a in assets if a.get("category") in allowed]

    root_dir = args.target.resolve()
    root_dir.mkdir(parents=True, exist_ok=True)

    with tempfile.TemporaryDirectory(prefix="cs16-downloads-") as dl_tmp:
        dl_dir = Path(dl_tmp)
        for asset in assets:
            asset_id = asset["id"]
            url = asset["url"]
            expected_sha = asset["sha256"].lower()
            print(f"[{asset_id}] Downloading {asset['name']} ({asset['version']})", flush=True)
            print(f"  URL: {url}", flush=True)

            dl_file = dl_dir / f"{asset_id}.bin"
            actual_sha = download_file(url, dl_file)
            if actual_sha != expected_sha:
                fail(
                    f"SHA-256 mismatch for {asset_id} ({url}):\n"
                    f"  expected: {expected_sha}\n"
                    f"  actual:   {actual_sha}"
                )
            print(f"  SHA-256 OK: {actual_sha}", flush=True)
            install_asset(asset, dl_file, root_dir)
            verify_and_install_map_dependencies(asset, dl_dir, root_dir)

    print(f"Successfully verified and installed {len(assets)} asset(s).", flush=True)


if __name__ == "__main__":
    main()
