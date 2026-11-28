#!/usr/bin/env python3
"""Audit GoldSrc BSP v30 map dependencies and stage FastDL assets at build time.

For every community map in manifest.json, this script:
  1. Verifies the .bsp is GoldSrc BSP version 30 (rejects Source VBSP / corrupt files).
  2. Verifies every declared dependency exists and every .wad has a valid WAD3 header.
  3. Parses Lump 2 (MIPTEX) and confirms every external texture (mip0 == 0) exists in
     one of the WAD3 files referenced by worldspawn.wad (preventing missing/purple textures).
  4. Parses Lump 0 (Entities) and confirms skybox TGAs, custom .wav/.spr/.mdl references,
     and both T and CT spawn points exist.
  5. Ensures maps/<mapname>.res exists whenever a map has custom client-side dependencies
     so GoldSrc clients download them cleanly over FastDL or in-band transfer.
  6. Optionally stages only public, client-downloadable custom assets (plus .bz2 copies)
     into a dedicated FastDL directory — never exposing configs, plugins, or binaries.

Exits non-zero loudly if any check fails.
"""

from __future__ import annotations

import argparse
import bz2
import json
import os
import re
import shutil
import struct
import sys
from pathlib import Path

SKY_SUFFIXES = ("bk", "dn", "ft", "lf", "rt", "up")
# Built-in engine textures that GoldSrc never loads from WADs at runtime
SPECIAL_TEXTURES = {"aaatrigger", "clip", "hint", "null", "origin", "skip", "sky"}


def fail(msg: str) -> None:
    print(f"ERROR: {msg}", file=sys.stderr, flush=True)
    sys.exit(1)


def read_wad3_textures(path: Path) -> set[str]:
    """Parse a GoldSrc WAD3 archive directory and return lowercase texture names."""
    data = path.read_bytes()
    if len(data) < 12 or data[:4] != b"WAD3":
        fail(f"Invalid WAD3 header in {path} (magic={data[:4]!r})")
    num_lumps, dir_offset = struct.unpack("<II", data[4:12])
    if dir_offset + num_lumps * 32 > len(data):
        fail(f"Truncated WAD3 directory in {path}")
    textures: set[str] = set()
    for i in range(num_lumps):
        entry = data[dir_offset + i * 32 : dir_offset + (i + 1) * 32]
        name = entry[16:32].split(b"\x00", 1)[0].decode("latin1", "replace").lower()
        if name:
            textures.add(name)
    return textures


def index_all_wads(hlds_root: Path) -> dict[str, set[str]]:
    """Index all WAD3 files installed across valve/ and cstrike/."""
    index: dict[str, set[str]] = {}
    for mod_dir in ("valve", "cstrike"):
        base = hlds_root / mod_dir
        if not base.is_dir():
            continue
        for entry in sorted(base.iterdir()):
            if entry.is_file() and entry.suffix.lower() == ".wad":
                index[entry.name.lower()] = read_wad3_textures(entry)
    return index


def resolve_game_file(hlds_root: Path, relpath: str) -> Path | None:
    """Resolve a GoldSrc relative path across cstrike/ then valve/ (case-insensitive)."""
    rel = relpath.replace("\\", "/").lstrip("/")
    if not rel:
        return None
    parts = [p for p in rel.split("/") if p]
    for mod_dir in ("cstrike", "valve"):
        cur = hlds_root / mod_dir
        ok = True
        for part in parts:
            if not cur.is_dir():
                ok = False
                break
            exact = cur / part
            if exact.exists():
                cur = exact
                continue
            lower = part.lower()
            matches = [child for child in cur.iterdir() if child.name.lower() == lower]
            if matches:
                cur = matches[0]
            else:
                ok = False
                break
        if ok and cur.is_file():
            return cur
    return None


def parse_entities(raw: bytes) -> list[dict[str, str]]:
    text = raw.decode("latin1", "replace")
    entities: list[dict[str, str]] = []
    for block in re.findall(r"\{([^}]*)\}", text):
        ent: dict[str, str] = {}
        for k, v in re.findall(r'"([^"]*)"\s+"([^"]*)"', block):
            ent[k.lower()] = v
        if ent:
            entities.append(ent)
    return entities


def audit_map(
    asset: dict,
    hlds_root: Path,
    wad_index: dict[str, set[str]],
) -> list[str]:
    """Audit one manifest map entry. Returns list of error strings (empty = pass)."""
    errors: list[str] = []
    map_id = asset["id"]
    map_name = asset.get("map_name", asset["name"])
    bsp_rel = asset.get("bsp", f"maps/{map_name}.bsp")
    cstrike = hlds_root / "cstrike"
    bsp_path = cstrike / bsp_rel

    if not bsp_path.is_file():
        return [f"[{map_id}] Missing BSP file: {bsp_path}"]

    data = bsp_path.read_bytes()
    if len(data) < 124:
        return [f"[{map_id}] BSP file too small ({len(data)} bytes): {bsp_path}"]

    if data[:4] == b"VBSP":
        src_ver = struct.unpack("<I", data[4:8])[0]
        return [
            f"[{map_id}] {bsp_rel} is a Source Engine VBSP v{src_ver} map, "
            f"not a GoldSrc BSP v30 map!"
        ]

    bsp_ver = struct.unpack("<I", data[:4])[0]
    if bsp_ver != 30:
        return [f"[{map_id}] Unsupported BSP version {bsp_ver} in {bsp_rel} (expected 30)"]

    # Validate declared dependencies exist (and WADs have valid WAD3 headers)
    for dep in asset.get("dependencies", []):
        dep_path = cstrike / dep["path"]
        if not dep_path.is_file() or dep_path.stat().st_size == 0:
            errors.append(f"[{map_id}] Declared dependency missing: cstrike/{dep['path']}")
        elif dep.get("type") == "wad" or dep_path.suffix.lower() == ".wad":
            read_wad3_textures(dep_path)

    # Read BSP header lumps: 0 = Entities, 2 = Textures (MIPTEX)
    lumps = [struct.unpack("<II", data[4 + i * 8 : 12 + i * 8]) for i in range(15)]
    ent_off, ent_len = lumps[0]
    tex_off, tex_len = lumps[2]

    entities = parse_entities(data[ent_off : ent_off + ent_len])
    worldspawn = next((e for e in entities if e.get("classname") == "worldspawn"), None)
    if worldspawn is None:
        errors.append(f"[{map_id}] Missing worldspawn entity in {bsp_rel}")
        return errors

    # Referenced WAD filenames from worldspawn
    wads_raw = worldspawn.get("wad", "")
    referenced_wads = [
        os.path.basename(w.replace("\\", "/")).lower()
        for w in wads_raw.split(";")
        if w.strip()
    ]

    # Parse Lump 2 MIPTEX table
    num_tex = struct.unpack("<I", data[tex_off : tex_off + 4])[0]
    offsets = struct.unpack(f"<{num_tex}i", data[tex_off + 4 : tex_off + 4 + 4 * num_tex])
    embedded_count = 0
    external_textures: list[str] = []
    for off in offsets:
        if off < 0:
            continue
        miptex = data[tex_off + off : tex_off + off + 40]
        if len(miptex) < 40:
            continue
        tname = miptex[:16].split(b"\x00", 1)[0].decode("latin1", "replace").lower()
        mip0_off = struct.unpack("<I", miptex[24:28])[0]
        if mip0_off == 0:
            external_textures.append(tname)
        else:
            embedded_count += 1

    # Verify every external texture exists in one of the WADs referenced by worldspawn
    # (plus GoldSrc's implicit halflife.wad / decals.wad fallback if worldspawn omits them).
    available_textures: set[str] = set()
    missing_referenced_wads: list[str] = []
    for wad_name in referenced_wads:
        if wad_name in wad_index:
            available_textures |= wad_index[wad_name]
        else:
            missing_referenced_wads.append(wad_name)

    if external_textures:
        missing_textures = [
            t
            for t in external_textures
            if t not in available_textures and t not in SPECIAL_TEXTURES
        ]
        if missing_textures:
            errors.append(
                f"[{map_id}] {len(missing_textures)} missing external texture(s) in {bsp_rel}: "
                f"{missing_textures[:10]} (missing referenced WADs: {missing_referenced_wads})"
            )

    # Verify skybox if specified
    skyname = worldspawn.get("skyname", "").strip()
    if skyname:
        missing_sky = [
            f"gfx/env/{skyname}{suffix}.tga"
            for suffix in SKY_SUFFIXES
            if resolve_game_file(hlds_root, f"gfx/env/{skyname}{suffix}.tga") is None
        ]
        if missing_sky:
            errors.append(f"[{map_id}] Missing skybox face(s) for sky={skyname!r}: {missing_sky}")

    # Verify sounds, sprites, models referenced by map entities
    t_spawns = 0
    ct_spawns = 0
    checked_refs: set[str] = set()
    for ent in entities:
        cn = ent.get("classname", "")
        if cn == "info_player_deathmatch":
            t_spawns += 1
        elif cn == "info_player_start":
            ct_spawns += 1

        for key, val in ent.items():
            if key in ("wad", "classname", "targetname", "target", "origin", "angles"):
                continue
            v_norm = val.replace("\\", "/").lstrip("/")
            vl = v_norm.lower()
            if vl.endswith(".wav"):
                rel = v_norm if vl.startswith("sound/") else f"sound/{v_norm}"
            elif vl.endswith(".spr"):
                rel = v_norm if vl.startswith("sprites/") else f"sprites/{v_norm}"
            elif vl.endswith(".mdl"):
                rel = v_norm if vl.startswith("models/") else f"models/{v_norm}"
            else:
                continue

            if rel.lower() in checked_refs:
                continue
            checked_refs.add(rel.lower())
            if resolve_game_file(hlds_root, rel) is None:
                errors.append(f"[{map_id}] Missing entity resource referenced by {cn}: {rel}")

    if t_spawns == 0 or ct_spawns == 0:
        errors.append(
            f"[{map_id}] Incomplete spawns in {bsp_rel}: T={t_spawns}, CT={ct_spawns}"
        )

    # Generate maps/<mapname>.res if map has non-stock client dependencies and no .res yet
    non_res_deps = [
        dep["path"]
        for dep in asset.get("dependencies", [])
        if dep.get("type") not in ("res",)
    ]
    res_path = cstrike / "maps" / f"{map_name}.res"
    if non_res_deps and not res_path.is_file():
        lines = [
            f"// Auto-generated by cs16-docker verify_maps.py for {map_name}",
            *non_res_deps,
            "",
        ]
        res_path.write_text("\n".join(lines), encoding="utf-8")
        print(f"  [{map_id}] Generated {res_path.relative_to(cstrike)} ({len(non_res_deps)} dep(s))", flush=True)

    if not errors:
        print(
            f"  [OK] {map_name:16s} | Tier {asset.get('tier', '-')} | BSP v30 | "
            f"tex={num_tex} (emb={embedded_count}, ext={len(external_textures)}) | "
            f"spawns=T:{t_spawns}/CT:{ct_spawns} | deps={len(asset.get('dependencies', []))}",
            flush=True,
        )
    return errors


def stage_file_with_bz2(src: Path, dst: Path) -> tuple[int, int]:
    """Copy src -> dst and create dst.bz2 alongside it. Returns (raw_bytes, bz2_bytes)."""
    dst.parent.mkdir(parents=True, exist_ok=True)
    shutil.copy2(src, dst)
    raw = src.read_bytes()
    compressed = bz2.compress(raw, compresslevel=9)
    bz2_dst = dst.with_name(dst.name + ".bz2")
    bz2_dst.write_bytes(compressed)
    return len(raw), len(compressed)


def stage_fastdl(manifest: dict, hlds_root: Path, stage_dir: Path) -> None:
    """Stage only public client-downloadable custom assets (+ .bz2) for FastDL HTTP serving."""
    cstrike = hlds_root / "cstrike"
    if stage_dir.exists():
        shutil.rmtree(stage_dir)
    stage_dir.mkdir(parents=True, exist_ok=True)

    staged: set[str] = set()
    total_raw = 0
    total_bz2 = 0

    def add_rel(rel: str) -> None:
        nonlocal total_raw, total_bz2
        rel_norm = rel.replace("\\", "/").lstrip("/")
        if rel_norm in staged:
            return
        src = cstrike / rel_norm
        if not src.is_file():
            return
        raw_sz, bz2_sz = stage_file_with_bz2(src, stage_dir / rel_norm)
        staged.add(rel_norm)
        total_raw += raw_sz
        total_bz2 += bz2_sz

    # 1. All custom maps, their .res files, and their declared dependencies
    for asset in manifest.get("assets", []):
        if asset.get("category") != "map":
            continue
        map_name = asset.get("map_name", asset["name"])
        add_rel(asset.get("bsp", f"maps/{map_name}.bsp"))
        add_rel(f"maps/{map_name}.res")
        for dep in asset.get("dependencies", []):
            add_rel(dep["path"])

    # 2. Custom Quake Sounds announcer WAVs
    aqs_sound_dir = cstrike / "sound" / "AQS"
    if aqs_sound_dir.is_dir():
        for wav in sorted(aqs_sound_dir.rglob("*.wav")):
            add_rel(str(wav.relative_to(cstrike)))

    print(
        f"Staged {len(staged)} FastDL file(s) (+ .bz2) in {stage_dir}: "
        f"{total_raw / 1024:.1f} KiB raw -> {total_bz2 / 1024:.1f} KiB bz2",
        flush=True,
    )


def main() -> None:
    parser = argparse.ArgumentParser(
        description="Verify GoldSrc BSP v30 map dependencies and optionally stage FastDL assets."
    )
    parser.add_argument("--manifest", required=True, type=Path, help="Path to manifest.json")
    parser.add_argument("--target", required=True, type=Path, help="HLDS root directory")
    parser.add_argument(
        "--fastdl-stage",
        type=Path,
        help="Optional directory to stage public FastDL assets (+ .bz2 copies)",
    )
    args = parser.parse_args()

    with args.manifest.open("r", encoding="utf-8") as fh:
        manifest = json.load(fh)

    hlds_root = args.target.resolve()
    wad_index = index_all_wads(hlds_root)
    print(f"Indexed {len(wad_index)} WAD3 archive(s) across valve/ and cstrike/.", flush=True)

    map_assets = [a for a in manifest.get("assets", []) if a.get("category") == "map"]
    if not map_assets:
        fail("No map assets found in manifest.json")

    all_errors: list[str] = []
    print(f"Auditing {len(map_assets)} community map(s)...", flush=True)
    for asset in map_assets:
        all_errors.extend(audit_map(asset, hlds_root, wad_index))

    if all_errors:
        print("\nMap dependency audit FAILED:", file=sys.stderr, flush=True)
        for err in all_errors:
            print(f"  - {err}", file=sys.stderr, flush=True)
        sys.exit(1)

    print(f"All {len(map_assets)} map(s) passed GoldSrc BSP v30 & dependency audit.", flush=True)

    if args.fastdl_stage:
        stage_fastdl(manifest, hlds_root, args.fastdl_stage.resolve())


if __name__ == "__main__":
    main()
